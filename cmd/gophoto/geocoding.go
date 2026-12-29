package main

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// defaultGeocodeUserAgent identifies this app to online geocoders. Nominatim's
// usage policy *requires* a non-default User-Agent (it returns 403 for Go's
// default Go-http-client UA) and asks for a contact handle. Override it with
// GOPHOTO_USER_AGENT (e.g. to put your own contact address in it).
var defaultGeocodeUserAgent = appName + "/" + programVersion() + " (+" + repoURL + ")"

// geocodeUserAgent returns the User-Agent to send to online geocoders.
func geocodeUserAgent() string {
	if ua := getenv("USER_AGENT"); ua != "" {
		return ua
	}
	return defaultGeocodeUserAgent
}

// parseOffline reads the value of GOPHOTO_OFFLINE. A value it doesn't know is an
// error, which stops every command, and means offline.
func parseOffline(value string) (bool, error) {
	switch strings.ToLower(value) {
	case "", "0", "false", "no", "off":
		return false, nil
	case "1", "true", "yes", "on":
		return true, nil
	}
	return true, fmt.Errorf("GOPHOTO_OFFLINE is %q; use 1 to stay offline, or 0", value)
}

// showGeocodingNotice tells the user, once per install, that sort may send
// coordinates to an online service. Call it before the user commits to a run,
// so they can still back out. A marker in the config dir records that it was
// shown; if that can't be written, the notice simply appears again next time.
// It reports whether the notice was printed.
func (ses *session) showGeocodingNotice() bool {
	if ses.offlineGeocoding {
		return false
	}
	marker := ""
	if cfg, err := os.UserConfigDir(); err == nil {
		marker = filepath.Join(cfg, appName, "geocoding-notice-shown")
		if _, err := os.Stat(marker); err == nil {
			return false
		}
	}
	outln("🌍 About place names: places outside the built-in list are looked up online")
	outf("   with %s. Only GPS coordinates, rounded to about 110 m, are sent,\n", geocoderName())
	outln("   never your photos. To prevent this, cancel and add --offline to your command.")
	outln("   Place data © OpenStreetMap contributors (openstreetmap.org/copyright).")
	outln("   (This notice is shown once.)")
	outln()
	if marker != "" && os.MkdirAll(filepath.Dir(marker), 0700) == nil {
		_ = os.WriteFile(marker, nil, 0600)
	}
	return true
}

// errNoAddress means the coordinates resolved to no usable place (open sea,
// remote area) or could not be resolved offline. Callers treat the file as
// unplaced rather than inventing a location; it does not count as a service
// failure for the circuit breaker.
var errNoAddress = errors.New("no address found for coordinates")

// geocodeRequestPrecision is the decimal places sent to the online geocoder.
// 3 dp (~110 m) is ample for city/town resolution and avoids sending exact
// positions to a third party.
const geocodeRequestPrecision = 3

// defaultNominatimURL is the public geocoder. Its usage policy requires that
// people can switch to another one without a new version of the program.
const defaultNominatimURL = "https://nominatim.openstreetmap.org/reverse"

// nominatimURL returns the address online lookups go to: $GOPHOTO_NOMINATIM_URL,
// the /reverse address of another Nominatim server, or the public one.
func nominatimURL() (*url.URL, error) {
	s := getenv("NOMINATIM_URL")
	if s == "" {
		s = defaultNominatimURL
	}
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		// The value isn't shown: it may contain an access key.
		return nil, errors.New("GOPHOTO_NOMINATIM_URL is not a web address (example: https://nominatim.example.org/reverse)")
	}
	return u, nil
}

// warnPlainHTTP tells the user if coordinates would be sent unencrypted.
func (ses *session) warnPlainHTTP() {
	u, err := nominatimURL()
	if ses.offlineGeocoding || err != nil || u.Scheme != "http" || u.Hostname() == "localhost" {
		return
	}
	if ip := net.ParseIP(u.Hostname()); ip != nil && ip.IsLoopback() {
		return
	}
	outf("⚠️  GOPHOTO_NOMINATIM_URL uses http, so others on the network can see the coordinates sent to %s. Use https if it can.\n", u.Host)
}

// geocoderName says whose service lookups go to, for messages.
func geocoderName() string {
	if u, err := nominatimURL(); err == nil && getenv("NOMINATIM_URL") != "" {
		return u.Host
	}
	return "OpenStreetMap"
}

// geocodeRetryDelay is the wait before the first retry; it doubles each time.
var geocodeRetryDelay = 2 * time.Second

// geocodeHTTPClient is shared across requests so connections are reused.
var geocodeHTTPClient = &http.Client{Timeout: 15 * time.Second}

// maxServiceFailures is the number of consecutive failures after which an online
// geocoding service is disabled for the rest of the run, so we stop hammering a
// dead/blocked endpoint once per file.
const maxServiceFailures = 5

// geocodeLimiter enforces a global request cadence across all workers. Nominatim
// caps usage at ~1 request/second regardless of concurrency, so a process-wide
// limiter (not a per-worker one) is required — bumping --workers must not bump
// the request rate. Offline lookups bypass it.
var geocodeLimiter = newRateLimiter(time.Second)

// geocodeHealth tracks consecutive failures per service so a hard-down endpoint
// (e.g. 403/400) is skipped after maxServiceFailures instead of being retried
// for every single photo.
var geocodeHealth = newServiceHealth()

// rateLimiter spaces out events to at most one per interval, process-wide.
type rateLimiter struct {
	mu       sync.Mutex
	interval time.Duration
	next     time.Time
}

func newRateLimiter(interval time.Duration) *rateLimiter {
	return &rateLimiter{interval: interval}
}

// wait blocks until the caller's reserved slot is due, reserving the next slot
// before releasing the lock so concurrent callers are spaced by interval. It
// stops waiting and reports false if the user presses Ctrl+C.
func (r *rateLimiter) wait() bool {
	r.mu.Lock()
	now := time.Now()
	if now.Before(r.next) {
		sleep := r.next.Sub(now)
		r.next = r.next.Add(r.interval)
		r.mu.Unlock()
		return sleepUnlessStopped(sleep)
	}
	r.next = now.Add(r.interval)
	r.mu.Unlock()
	return !stopRequested()
}

// serviceHealth records consecutive failures per service and disables a service
// once it crosses maxServiceFailures.
type serviceHealth struct {
	mu       sync.Mutex
	failures map[string]int
	down     map[string]bool
}

func newServiceHealth() *serviceHealth {
	return &serviceHealth{
		failures: make(map[string]int),
		down:     make(map[string]bool),
	}
}

func (s *serviceHealth) isDown(name string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.down[name]
}

// recordFailure bumps the failure count and returns true if this failure is the
// one that tripped the service into the disabled state (for a one-time message).
func (s *serviceHealth) recordFailure(name string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failures[name]++
	if s.failures[name] >= maxServiceFailures && !s.down[name] {
		s.down[name] = true
		return true
	}
	return false
}

func (s *serviceHealth) recordSuccess(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failures[name] = 0
}

// geocodeCachePrecision is the number of decimal places coordinates are rounded
// to when used as a result-cache key. 3 dp ≈ 110 m, which groups photos shot at
// the same place (whose raw coordinates drift by a few metres) into one key
// while staying well within Nominatim's city/town-level granularity.
const geocodeCachePrecision = 3

// geocodeResultCache memoizes coordinate→location results for the duration of a
// run so a directory of photos taken at the same spot triggers a single online
// lookup instead of one per file. Combined with the ≤1 req/sec throttle this is
// what keeps bulk runs from serializing hundreds of identical Nominatim calls.
var geocodeResultCache = newGeocodeCache()

type geocodeCache struct {
	mu      sync.RWMutex
	entries map[string]place // the zero place means nothing is there
	lookups map[string]*sync.Mutex
}

func newGeocodeCache() *geocodeCache {
	return &geocodeCache{entries: make(map[string]place), lookups: make(map[string]*sync.Mutex)}
}

// lockSpot makes other workers with a photo from the same spot wait until
// unlock is called, so that they find the answer here instead of asking too.
func (c *geocodeCache) lockSpot(lat, lon float64) (unlock func()) {
	key := geocodeCacheKey(lat, lon)
	c.mu.Lock()
	l, ok := c.lookups[key]
	if !ok {
		l = &sync.Mutex{}
		c.lookups[key] = l
	}
	c.mu.Unlock()
	l.Lock()
	return l.Unlock
}

func geocodeCacheKey(lat, lon float64) string {
	return fmt.Sprintf("%.*f,%.*f", geocodeCachePrecision, lat, geocodeCachePrecision, lon)
}

func (c *geocodeCache) get(lat, lon float64) (place, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	v, ok := c.entries[geocodeCacheKey(lat, lon)]
	return v, ok
}

func (c *geocodeCache) put(lat, lon float64, location place) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries[geocodeCacheKey(lat, lon)] = location
}

// NominatimResponse represents the response from OpenStreetMap's Nominatim API
type NominatimResponse struct {
	Error       string `json:"error"` // set (with HTTP 200) when nothing is found, e.g. at sea
	DisplayName string `json:"display_name"`
	Address     struct {
		City    string `json:"city"`
		Town    string `json:"town"`
		Village string `json:"village"`
		County  string `json:"county"`
		State   string `json:"state"`
		Country string `json:"country"`
	} `json:"address"`
}

// getLocationFromCoordinates converts GPS coordinates to location using reverse geocoding with retry logic
func (ses *session) getLocationFromCoordinates(lat, lon float64) (place, error) {
	// Check offline mapping first (for common locations)
	if offlineLocation, ok := tryOfflineMapping(lat, lon); ok {
		return offlineLocation, nil
	}

	defer geocodeResultCache.lockSpot(lat, lon)()

	// Reuse a result already resolved this run for the same place (rounded
	// coordinates) before making any network call.
	if cached, ok := geocodeResultCache.get(lat, lon); ok {
		if cached == (place{}) {
			return place{}, errNoAddress
		}
		return cached, nil
	}

	if ses.offlineGeocoding {
		return place{}, errNoAddress
	}

	// Online geocoding services tried in order (offline mapping is checked above).
	services := []func(float64, float64, int) (place, error){
		geocodeWithNominatim,
	}
	serviceNames := []string{geocoderName()}

	var lastErr error
	for i, service := range services {
		serviceName := serviceNames[i]

		// Skip a service that has been disabled for this run after too many
		// consecutive failures — avoids re-hitting a dead endpoint per photo.
		if geocodeHealth.isDown(serviceName) {
			continue
		}

		ses.verbosef("🌍 Trying %s geocoding service...\n", serviceName)

		result, err := service(lat, lon, 3)
		if errors.Is(err, errInterrupted) {
			return place{}, err
		}
		if err == nil || errors.Is(err, errNoAddress) {
			// "Nothing here" is a valid answer from a healthy service: cache it
			// (as the zero place) so the same spot is not re-queried, and don't trip the breaker.
			geocodeHealth.recordSuccess(serviceName)
			geocodeResultCache.put(lat, lon, result)
			return result, err
		}

		if geocodeHealth.recordFailure(serviceName) {
			outf("⛔ %s disabled for the rest of this run after %d consecutive failures (last: %v)\n", serviceName, maxServiceFailures, err)
		} else {
			outf("❌ %s failed: %v\n", serviceName, err)
		}
		lastErr = err
	}

	if lastErr == nil {
		// Every service was already disabled this run.
		return place{}, fmt.Errorf("all geocoding services disabled after repeated failures")
	}
	return place{}, fmt.Errorf("all geocoding services failed, last error: %v", lastErr)
}

// geocodeWithNominatim performs geocoding using OpenStreetMap Nominatim API with retry logic
func geocodeWithNominatim(lat, lon float64, maxRetries int) (place, error) {
	address, err := nominatimURL()
	if err != nil {
		return place{}, err
	}
	query := address.Query() // another server may need a key in it
	query.Set("lat", fmt.Sprintf("%.*f", geocodeRequestPrecision, lat))
	query.Set("lon", fmt.Sprintf("%.*f", geocodeRequestPrecision, lon))
	query.Set("format", "json")
	query.Set("addressdetails", "1")
	query.Set("accept-language", "en")
	address.RawQuery = query.Encode()

	var lastErr error
	for attempt := 0; attempt < maxRetries; attempt++ {
		// Add delay between attempts with exponential backoff
		if attempt > 0 {
			backoffDelay := geocodeRetryDelay << (attempt - 1)
			if backoffDelay > 30*time.Second {
				backoffDelay = 30 * time.Second // Cap at 30 seconds
			}
			outf("⏳ Geocoding retry %d/%d after %v delay...\n", attempt+1, maxRetries, backoffDelay)
			if !sleepUnlessStopped(backoffDelay) {
				return place{}, errInterrupted
			}
		}

		// Throttle to the global cadence (Nominatim allows ~1 req/sec total).
		if !geocodeLimiter.wait() {
			return place{}, errInterrupted
		}

		req, err := http.NewRequest(http.MethodGet, address.String(), nil)
		if err != nil {
			return place{}, fmt.Errorf("failed to build geocoding request: %v", err)
		}
		// Nominatim requires an identifying User-Agent; the default Go UA is 403'd.
		req.Header.Set("User-Agent", geocodeUserAgent())

		resp, err := geocodeHTTPClient.Do(req)
		if err != nil {
			// The full error quotes the address, with the photo's coordinates.
			var ue *url.Error
			if errors.As(err, &ue) {
				err = ue.Err
			}
			lastErr = fmt.Errorf("geocoding request failed: %v", err)
			continue // Retry on network error
		}

		result, retry, err := decodeNominatimResponse(resp)
		if err == nil {
			return result, nil
		}
		lastErr = err
		if !retry {
			return place{}, err
		}
	}

	return place{}, fmt.Errorf("geocoding failed after %d attempts: %v", maxRetries, lastErr)
}

// maxGeocodeReply is far more than any answer needs. Whatever a faulty server
// sends beyond it isn't read.
const maxGeocodeReply = 1 << 20

// decodeNominatimResponse reads and closes resp. retry reports whether the
// failure is transient (rate limiting).
func decodeNominatimResponse(resp *http.Response) (location place, retry bool, err error) {
	defer resp.Body.Close()
	body := io.LimitReader(resp.Body, maxGeocodeReply)
	defer io.Copy(io.Discard, body) // drain so the connection can be reused

	if resp.StatusCode == http.StatusTooManyRequests {
		return place{}, true, fmt.Errorf("geocoding API rate limited (status: %d)", resp.StatusCode)
	}
	if resp.StatusCode != http.StatusOK {
		return place{}, false, fmt.Errorf("geocoding API returned status: %d", resp.StatusCode)
	}

	var result NominatimResponse
	if err := json.NewDecoder(body).Decode(&result); err != nil {
		return place{}, false, fmt.Errorf("failed to parse geocoding response: %v", err)
	}
	if result.Error != "" {
		return place{}, false, errNoAddress
	}
	location = result.place()
	if location == (place{}) {
		return place{}, false, errNoAddress
	}
	return location, false, nil
}

// place returns the most local name in the result that identifies a place,
// with its country.
func (r NominatimResponse) place() place {
	a := r.Address
	return newPlace(a.Country, cmp.Or(a.City, a.Town, a.Village, a.County, a.State))
}

// offlineLocation is a bounding box for a well-known city/region. Boxes are
// checked in order and the first match wins, so more specific boxes must come
// before broader ones that contain them.
type offlineLocation struct {
	city    string
	country string
	latMin  float64
	latMax  float64
	lonMin  float64
	lonMax  float64
}

// offlineLocations maps coordinates to places without a network call. It is used
// before the online lookup, which gives some big cities' districts as cities
// (Shinjuku, City of Westminster). So a box should leave out the separate cities
// around it; one that can't is in parts.
var offlineLocations = []offlineLocation{
	// Japan major cities
	// Yokohama without Kamakura.
	{"yokohama", "japan", 35.3, 35.37, 139.6, 139.7},
	{"yokohama", "japan", 35.37, 35.5, 139.5, 139.7},
	// Tokyo without Saitama in the north and Kawasaki, which lies along the
	// river that runs from the north-west to the bay at Haneda.
	{"tokyo", "japan", 35.645, 35.795, 139.4, 139.9},
	{"tokyo", "japan", 35.625, 35.645, 139.585, 139.9},
	{"tokyo", "japan", 35.605, 35.625, 139.62, 139.9},
	{"tokyo", "japan", 35.585, 35.605, 139.665, 139.9},
	{"tokyo", "japan", 35.56, 35.585, 139.685, 139.9},
	{"tokyo", "japan", 35.55, 35.56, 139.71, 139.9},
	{"tokyo", "japan", 35.532, 35.55, 139.765, 139.9},
	{"osaka", "japan", 34.5, 34.8, 135.3, 135.7},
	{"kyoto", "japan", 34.9, 35.1, 135.6, 135.83}, // not Otsu
	{"kanazawa", "japan", 36.5, 36.7, 136.5, 136.8},
	{"hiroshima", "japan", 34.3, 34.5, 132.3, 132.6},
	{"nagoya", "japan", 35.0, 35.3, 136.7, 137.1},
	{"kobe", "japan", 34.6, 34.8, 135.1, 135.3},
	{"fukuoka", "japan", 33.5, 33.7, 130.3, 130.5},

	// Southeast Asia
	// Singapore in parts, to leave out Johor Bahru across the strait.
	{"singapore", "singapore", 1.2, 1.35, 103.6, 104.0},
	{"singapore", "singapore", 1.35, 1.445, 103.69, 103.87},
	{"singapore", "singapore", 1.35, 1.425, 103.87, 104.0},
	{"singapore", "singapore", 1.445, 1.472, 103.79, 103.87},
	{"bangkok", "thailand", 13.6, 13.9, 100.4, 100.7},
	{"chiang-mai", "thailand", 18.7, 18.9, 98.9, 99.1},
	{"phuket", "thailand", 7.8, 8.1, 98.3, 98.4},
	{"pattaya", "thailand", 12.9, 13.0, 100.8, 100.9},
	{"siem-reap", "cambodia", 13.2, 13.5, 103.7, 104.0},
	{"phnom-penh", "cambodia", 11.4, 11.7, 104.8, 105.1},
	{"battambang", "cambodia", 13.0, 13.2, 103.1, 103.3},
	{"hanoi", "vietnam", 20.9, 21.1, 105.7, 106.0},
	{"ho-chi-minh-city", "vietnam", 10.6, 10.9, 106.5, 106.9},
	{"da-nang", "vietnam", 15.9, 16.1, 108.1, 108.3},
	{"hue", "vietnam", 16.4, 16.5, 107.5, 107.6},
	{"can-tho", "vietnam", 10.0, 10.1, 105.7, 105.8},
	{"hai-phong", "vietnam", 20.8, 20.9, 106.6, 106.7},
	{"kuala-lumpur", "malaysia", 3.0, 3.3, 101.6, 101.8},
	{"penang", "malaysia", 5.3, 5.5, 100.2, 100.4},
	{"jakarta", "indonesia", -6.3, -6.0, 106.7, 107.0},
	{"bali", "indonesia", -8.8, -8.1, 115.0, 115.7},
	{"yogyakarta", "indonesia", -7.9, -7.7, 110.3, 110.4},

	// Europe - Western
	{"paris", "france", 48.7, 49.0, 2.18, 2.5}, // not Versailles
	{"marseilles", "france", 43.2, 43.4, 5.3, 5.4},
	{"nice", "france", 43.6, 43.8, 7.2, 7.3},
	{"lyon", "france", 45.7, 45.8, 4.8, 4.9},
	{"toulouse", "france", 43.5, 43.7, 1.4, 1.5},
	{"bordeaux", "france", 44.8, 44.9, -0.6, -0.5},

	{"london", "united-kingdom", 51.3, 51.7, -0.3, 0.2},
	{"manchester", "united-kingdom", 53.4, 53.5, -2.3, -2.2},
	{"liverpool", "united-kingdom", 53.3, 53.5, -3.0, -2.9},
	{"birmingham", "united-kingdom", 52.4, 52.5, -1.9, -1.8},
	{"glasgow", "united-kingdom", 55.8, 55.9, -4.3, -4.2},
	{"edinburgh", "united-kingdom", 55.9, 56.0, -3.2, -3.1},

	{"madrid", "spain", 40.2, 40.6, -3.9, -3.5},
	{"barcelona", "spain", 41.2, 41.5, 1.9, 2.3},
	{"seville", "spain", 37.3, 37.4, -6.0, -5.9},
	{"valencia", "spain", 39.4, 39.5, -0.4, -0.3},
	{"palma", "spain", 39.52, 39.62, 2.58, 2.73}, // Palma city (not the whole island)
	{"majorca", "spain", 39.2, 39.9, 2.3, 3.5},   // Majorca island
	{"ibiza", "spain", 38.9, 39.0, 1.4, 1.5},
	{"san-sebastian", "spain", 43.3, 43.4, -2.0, -1.9},

	{"rome", "italy", 41.7, 42.0, 12.3, 12.7},
	{"florence", "italy", 43.7, 43.8, 11.2, 11.3},
	{"venice", "italy", 45.4, 45.5, 12.3, 12.4},
	{"naples", "italy", 40.8, 40.9, 14.2, 14.3},
	{"milan", "italy", 45.4, 45.5, 9.1, 9.2},
	{"turin", "italy", 45.0, 45.1, 7.6, 7.7},
	{"bologna", "italy", 44.4, 44.5, 11.3, 11.4},

	{"lisbon", "portugal", 38.6, 38.8, -9.2, -9.1},
	{"porto", "portugal", 41.1, 41.2, -8.7, -8.6},

	// Europe - Central
	{"berlin", "germany", 52.3, 52.7, 13.2, 13.6},
	{"munich", "germany", 48.1, 48.2, 11.5, 11.6},
	{"hamburg", "germany", 53.5, 53.6, 9.9, 10.0},
	{"cologne", "germany", 50.9, 51.0, 6.9, 7.0},
	{"frankfurt", "germany", 50.1, 50.2, 8.6, 8.7},
	{"stuttgart", "germany", 48.7, 48.8, 9.1, 9.2},
	{"dusseldorf", "germany", 51.2, 51.3, 6.7, 6.8},

	{"amsterdam", "netherlands", 52.2, 52.5, 4.7, 5.1},
	{"rotterdam", "netherlands", 51.9, 52.0, 4.4, 4.5},
	{"hague", "netherlands", 52.0, 52.1, 4.3, 4.4},
	{"utrecht", "netherlands", 52.0, 52.1, 5.1, 5.2},

	{"brussels", "belgium", 50.8, 50.9, 4.3, 4.4},
	{"antwerp", "belgium", 51.2, 51.3, 4.4, 4.5},
	{"ghent", "belgium", 51.0, 51.1, 3.7, 3.8},

	{"zurich", "switzerland", 47.3, 47.4, 8.5, 8.6},
	{"geneva", "switzerland", 46.17, 46.25, 6.11, 6.19},
	{"basel", "switzerland", 47.53, 47.575, 7.56, 7.62},
	{"bern", "switzerland", 46.9, 47.0, 7.4, 7.5},

	{"vienna", "austria", 48.1, 48.3, 16.2, 16.5},
	{"salzburg", "austria", 47.7, 47.8, 13.0, 13.1},
	{"innsbruck", "austria", 47.2, 47.3, 11.3, 11.4},

	// Europe - Eastern
	{"prague", "czech-republic", 49.9, 50.2, 14.2, 14.6},
	{"brno", "czech-republic", 49.1, 49.3, 16.5, 16.7},

	{"krakow", "poland", 50.0, 50.1, 19.9, 20.0},
	{"warsaw", "poland", 52.2, 52.3, 21.0, 21.1},
	{"gdansk", "poland", 54.3, 54.4, 18.6, 18.7},
	{"wroclaw", "poland", 51.1, 51.2, 17.0, 17.1},
	{"poznan", "poland", 52.4, 52.5, 16.9, 17.0},
	{"lodz", "poland", 51.7, 51.8, 19.4, 19.5},

	{"budapest", "hungary", 47.4, 47.6, 19.0, 19.1},

	{"bucharest", "romania", 44.4, 44.5, 26.0, 26.2},
	{"cluj-napoca", "romania", 46.7, 46.8, 23.5, 23.6},

	{"sofia", "bulgaria", 42.6, 42.8, 23.3, 23.4},

	{"belgrade", "serbia", 44.7, 44.9, 20.4, 20.5},

	{"zagreb", "croatia", 45.8, 45.9, 15.9, 16.0},
	{"split", "croatia", 43.5, 43.6, 16.4, 16.5},
	{"dubrovnik", "croatia", 42.6, 42.7, 18.1, 18.2},

	// Europe - Nordic
	{"stockholm", "sweden", 59.2, 59.4, 17.9, 18.2},
	{"gothenburg", "sweden", 57.7, 57.8, 11.9, 12.0},

	{"copenhagen", "denmark", 55.6, 55.7, 12.5, 12.6},

	{"oslo", "norway", 59.9, 60.0, 10.7, 10.8},
	{"bergen", "norway", 60.3, 60.4, 5.3, 5.4},

	{"helsinki", "finland", 60.1, 60.2, 24.9, 25.0},

	{"reykjavik", "iceland", 64.1, 64.2, -22.0, -21.9},

	// Europe - Mediterranean
	{"athens", "greece", 37.9, 38.0, 23.7, 23.8},
	{"thessaloniki", "greece", 40.6, 40.7, 22.9, 23.0},
	{"santorini", "greece", 36.3, 36.5, 25.4, 25.5},
	{"mykonos", "greece", 37.4, 37.5, 25.3, 25.4},

	{"istanbul", "turkey", 41.0, 41.1, 28.9, 29.0},
	{"ankara", "turkey", 39.9, 40.0, 32.8, 32.9},
	{"antalya", "turkey", 36.8, 37.0, 30.6, 30.8},
	{"cappadocia", "turkey", 38.6, 38.8, 34.8, 35.0},

	{"valletta", "malta", 35.8, 35.9, 14.5, 14.6},

	{"nicosia", "cyprus", 35.1, 35.2, 33.3, 33.4},
	{"limassol", "cyprus", 34.6, 34.7, 33.0, 33.1},

	// Russia
	{"moscow", "russia", 55.7, 55.8, 37.6, 37.7},
	{"saint-petersburg", "russia", 59.9, 60.0, 30.3, 30.4},

	// North America
	// New York in parts, to leave out Jersey City and Hoboken.
	{"new-york", "united-states", 40.5, 40.65, -74.1, -73.7},
	{"new-york", "united-states", 40.65, 40.7, -74.05, -73.7}, // with the Statue of Liberty
	{"new-york", "united-states", 40.7, 40.77, -74.02, -73.7},
	{"new-york", "united-states", 40.77, 40.9, -74.0, -73.7},
	// Los Angeles in parts, to leave out Santa Monica.
	{"los-angeles", "united-states", 33.9, 33.995, -118.5, -118.1},
	{"los-angeles", "united-states", 33.995, 34.05, -118.443, -118.1},
	{"los-angeles", "united-states", 34.05, 34.3, -118.5, -118.1},
	{"san-francisco", "united-states", 37.6, 37.9, -122.6, -122.35}, // not Oakland and Berkeley
	{"chicago", "united-states", 41.7, 42.1, -87.9, -87.5},
	{"las-vegas", "united-states", 36.1, 36.2, -115.2, -115.1},
	{"miami", "united-states", 25.7, 25.8, -80.3, -80.2},
	{"seattle", "united-states", 47.5, 47.7, -122.4, -122.2},
	{"boston", "united-states", 42.3, 42.4, -71.1, -71.0},
	{"washington", "united-states", 38.8, 39.0, -77.1, -76.9},
	{"philadelphia", "united-states", 39.9, 40.0, -75.2, -75.1},
	{"phoenix", "united-states", 33.4, 33.5, -112.1, -112.0},
	{"denver", "united-states", 39.7, 39.8, -105.0, -104.9},
	{"atlanta", "united-states", 33.7, 33.8, -84.4, -84.3},

	{"toronto", "canada", 43.5, 43.9, -79.6, -79.2},
	{"vancouver", "canada", 49.2, 49.3, -123.2, -123.1},
	{"montreal", "canada", 45.4, 45.6, -73.7, -73.5},
	{"calgary", "canada", 51.0, 51.1, -114.1, -114.0},
	{"ottawa", "canada", 45.4, 45.5, -75.7, -75.6},

	{"mexico-city", "mexico", 19.3, 19.5, -99.2, -99.0},
	{"cancun", "mexico", 21.1, 21.2, -86.9, -86.8},
	{"guadalajara", "mexico", 20.6, 20.7, -103.4, -103.3},

	// South America
	{"buenos-aires", "argentina", -34.7, -34.5, -58.5, -58.3},
	{"rio-de-janeiro", "brazil", -22.9, -22.8, -43.3, -43.1},
	{"sao-paulo", "brazil", -23.6, -23.5, -46.7, -46.6},
	{"lima", "peru", -12.1, -12.0, -77.1, -77.0},
	{"santiago", "chile", -33.5, -33.4, -70.7, -70.6},
	{"bogota", "colombia", 4.5, 4.7, -74.1, -74.0},
	{"caracas", "venezuela", 10.4, 10.5, -66.9, -66.8},

	// Africa
	{"cairo", "egypt", 30.0, 30.1, 31.2, 31.3},
	{"marrakech", "morocco", 31.6, 31.7, -8.0, -7.9},
	{"casablanca", "morocco", 33.5, 33.6, -7.6, -7.5},
	{"cape-town", "south-africa", -34.1, -33.8, 18.3, 18.7},
	{"johannesburg", "south-africa", -26.2, -26.1, 28.0, 28.1},
	{"nairobi", "kenya", -1.3, -1.2, 36.8, 36.9},
	{"tunis", "tunisia", 36.8, 36.9, 10.1, 10.2},
	{"algiers", "algeria", 36.7, 36.8, 3.0, 3.1},

	// Oceania
	{"sydney", "australia", -34.1, -33.7, 150.9, 151.3},
	{"melbourne", "australia", -37.9, -37.7, 144.8, 145.2},
	{"brisbane", "australia", -27.5, -27.4, 153.0, 153.1},
	{"perth", "australia", -32.1, -31.8, 115.7, 116.0},
	{"adelaide", "australia", -35.0, -34.8, 138.5, 138.7},
	{"canberra", "australia", -35.4, -35.2, 149.0, 149.2},

	{"auckland", "new-zealand", -36.9, -36.8, 174.7, 174.8},
	{"wellington", "new-zealand", -41.35, -41.2, 174.7, 174.85},
	{"christchurch", "new-zealand", -43.6, -43.45, 172.5, 172.75},

	// India & South Asia
	{"mumbai", "india", 18.8, 19.3, 72.7, 73.1},
	{"delhi", "india", 28.4, 28.9, 77.0, 77.4},
	{"bangalore", "india", 12.9, 13.0, 77.5, 77.6},
	{"kolkata", "india", 22.5, 22.6, 88.3, 88.4},
	{"chennai", "india", 13.0, 13.1, 80.2, 80.3},
	{"hyderabad", "india", 17.3, 17.4, 78.4, 78.5},
	{"pune", "india", 18.5, 18.6, 73.8, 73.9},
	{"jaipur", "india", 26.9, 27.0, 75.8, 75.9},
	{"goa", "india", 15.2, 15.6, 73.8, 74.2},

	{"karachi", "pakistan", 24.8, 24.9, 67.0, 67.1},
	{"lahore", "pakistan", 31.5, 31.6, 74.3, 74.4},
	{"islamabad", "pakistan", 33.6, 33.7, 73.0, 73.1},

	{"dhaka", "bangladesh", 23.7, 23.8, 90.3, 90.4},

	{"colombo", "sri-lanka", 6.9, 7.0, 79.8, 79.9},

	{"kathmandu", "nepal", 27.7, 27.8, 85.3, 85.4},

	// China
	{"beijing", "china", 39.7, 40.1, 116.2, 116.6},
	{"shanghai", "china", 31.0, 31.4, 121.3, 121.7},
	{"guangzhou", "china", 23.1, 23.2, 113.2, 113.3},
	{"shenzhen", "china", 22.525, 22.6, 114.0, 114.1},
	{"chengdu", "china", 30.6, 30.7, 104.0, 104.1},
	{"xi-an", "china", 34.2, 34.3, 108.9, 109.0},
	{"hangzhou", "china", 30.2, 30.3, 120.1, 120.2},
	{"nanjing", "china", 32.0, 32.1, 118.7, 118.8},
	{"wuhan", "china", 30.5, 30.6, 114.3, 114.4},
	{"tianjin", "china", 39.1, 39.2, 117.2, 117.3},

	// Middle East
	{"dubai", "united-arab-emirates", 25.2, 25.3, 55.2, 55.3},
	{"abu-dhabi", "united-arab-emirates", 24.4, 24.5, 54.3, 54.4},
	{"doha", "qatar", 25.2, 25.3, 51.5, 51.6},
	{"kuwait-city", "kuwait", 29.3, 29.4, 47.9, 48.0},
	{"riyadh", "saudi-arabia", 24.6, 24.7, 46.7, 46.8},
	{"jeddah", "saudi-arabia", 21.4, 21.5, 39.2, 39.3},
	{"muscat", "oman", 23.5, 23.6, 58.4, 58.5},
	{"manama", "bahrain", 26.2, 26.3, 50.5, 50.6},
	{"beirut", "lebanon", 33.8, 33.9, 35.4, 35.5},
	{"damascus", "syria", 33.5, 33.6, 36.2, 36.3},
	{"amman", "jordan", 31.9, 32.0, 35.9, 36.0},
	{"jerusalem", "israel", 31.74, 31.8, 35.2, 35.3},
	{"tel-aviv", "israel", 32.0, 32.1, 34.7, 34.8},
	{"tehran", "iran", 35.6, 35.7, 51.3, 51.4},
	{"baghdad", "iraq", 33.3, 33.4, 44.3, 44.4},
}

// tryOfflineMapping attempts to map coordinates to known locations without
// network calls.
func tryOfflineMapping(lat, lon float64) (place, bool) {
	for _, loc := range offlineLocations {
		if lat >= loc.latMin && lat <= loc.latMax &&
			lon >= loc.lonMin && lon <= loc.lonMax {
			return place{Country: loc.country, City: loc.city}, true
		}
	}

	return place{}, false
}
