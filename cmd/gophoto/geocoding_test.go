package main

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// tempConfigDir points the user config dir at a temp folder and returns it.
func tempConfigDir(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	cfg, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

// geocodingNoticeOutput returns what showGeocodingNotice prints.
func (ses *session) geocodingNoticeOutput(t *testing.T, offline bool) string {
	t.Helper()
	f, err := os.Create(filepath.Join(t.TempDir(), "out"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	oldOut, oldOffline := os.Stdout, ses.offlineGeocoding
	os.Stdout, ses.offlineGeocoding = f, offline
	defer func() { os.Stdout, ses.offlineGeocoding = oldOut, oldOffline }()
	ses.showGeocodingNotice()
	data, err := os.ReadFile(f.Name())
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestGeocodingNoticeShownOnce(t *testing.T) {
	ses := newSession()
	tempConfigDir(t)
	if got := ses.geocodingNoticeOutput(t, false); !strings.Contains(got, "OpenStreetMap") || !strings.Contains(got, "--offline") {
		t.Errorf("first run printed %q, want the notice", got)
	}
	if got := ses.geocodingNoticeOutput(t, false); got != "" {
		t.Errorf("second run printed %q, want nothing", got)
	}
}

func TestGeocodingNoticeSkippedOffline(t *testing.T) {
	ses := newSession()
	cfg := tempConfigDir(t)
	if got := ses.geocodingNoticeOutput(t, true); got != "" {
		t.Errorf("offline run printed %q, want nothing", got)
	}
	if _, err := os.Stat(filepath.Join(cfg, appName)); !os.IsNotExist(err) {
		t.Errorf("offline run touched the config dir (stat error: %v)", err)
	}
	// An offline run must not use up the notice for a later online one.
	if got := ses.geocodingNoticeOutput(t, false); got == "" {
		t.Error("online run after an offline one printed nothing")
	}
}

func TestGeocodingNoticeSurvivesUnwritableConfig(t *testing.T) {
	ses := newSession()
	cfg := tempConfigDir(t)
	if err := os.MkdirAll(cfg, 0o755); err != nil {
		t.Fatal(err)
	}
	// A file where the folder should go makes the marker unwritable.
	if err := os.WriteFile(filepath.Join(cfg, appName), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if got := ses.geocodingNoticeOutput(t, false); got == "" {
			t.Errorf("run %d printed nothing, want the notice", i+1)
		}
	}
}

func TestTryOfflineMapping(t *testing.T) {
	// London bounding box (51.3–51.7, -0.3–0.2).
	for _, c := range []struct {
		name     string
		lat, lon float64
		want     place
	}{
		{"London", 51.5, -0.1, place{"united-kingdom", "london"}},
		{"The Hague", 52.07, 4.31, place{"netherlands", "hague"}},
		{"Yokohama", 35.444, 139.638, place{"japan", "yokohama"}}, // was Tokyo
		{"Tokyo", 35.68, 139.76, place{"japan", "tokyo"}},
		{"Singapore, Marina Bay", 1.283, 103.86, place{"singapore", "singapore"}},
		{"Singapore, Woodlands", 1.437, 103.786, place{"singapore", "singapore"}},
		{"Singapore, Changi", 1.364, 103.991, place{"singapore", "singapore"}},
		{"Johor Bahru, Malaysia", 1.4927, 103.7414, place{}}, // was Singapore
		{"Basel", 47.5596, 7.5886, place{"switzerland", "basel"}},
		{"Geneva", 46.2044, 6.1432, place{"switzerland", "geneva"}},

		// Cities next to a big one are left to the online lookup, but the big
		// one's own districts are not: the lookup calls Shinjuku a city.
		{"Kawasaki", 35.531, 139.697, place{}},                 // was Tokyo
		{"Kawasaki, Musashi-Kosugi", 35.576, 139.659, place{}}, // was Tokyo
		{"Saitama, Urawa", 35.858, 139.657, place{}},           // was Tokyo
		{"Tokyo, Shinjuku", 35.690, 139.700, place{"japan", "tokyo"}},
		{"Tokyo, Asakusa", 35.715, 139.797, place{"japan", "tokyo"}},
		{"Tokyo, Haneda Terminal 3", 35.5446, 139.7686, place{"japan", "tokyo"}},
		{"Tokyo, Kamata", 35.5625, 139.716, place{"japan", "tokyo"}},
		{"Tokyo, Futako-Tamagawa", 35.6116, 139.6265, place{"japan", "tokyo"}},
		{"Kamakura", 35.319, 139.550, place{}}, // was Yokohama
		{"Yokohama, Hakkeijima", 35.337, 139.646, place{"japan", "yokohama"}},
		{"Otsu", 35.004, 135.868, place{}}, // was Kyoto
		{"Kyoto, Gion", 35.0037, 135.7752, place{"japan", "kyoto"}},
		{"Kyoto, Daigo-ji", 34.951, 135.8196, place{"japan", "kyoto"}},
		{"Versailles", 48.804, 2.134, place{}}, // was Paris
		{"Paris, Louvre", 48.861, 2.336, place{"france", "paris"}},
		{"Paris, Bois de Boulogne", 48.862, 2.249, place{"france", "paris"}},
		{"Berkeley", 37.870, -122.268, place{}}, // was San Francisco
		{"Oakland", 37.804, -122.271, place{}},  // was San Francisco
		{"San Francisco, Golden Gate Bridge", 37.8199, -122.4783, place{"united-states", "san-francisco"}},
		{"San Francisco, Treasure Island", 37.8235, -122.3706, place{"united-states", "san-francisco"}},
		{"Santa Monica", 34.019, -118.491, place{}}, // was Los Angeles
		{"Los Angeles, Hollywood", 34.1016, -118.3267, place{"united-states", "los-angeles"}},
		{"Los Angeles, Venice Beach", 33.985, -118.473, place{"united-states", "los-angeles"}},
		{"Los Angeles, Getty Center", 34.078, -118.474, place{"united-states", "los-angeles"}},
		{"Jersey City", 40.728, -74.078, place{}},                  // was New York
		{"Jersey City, Exchange Place", 40.7163, -74.033, place{}}, // was New York
		{"New York, Times Square", 40.758, -73.985, place{"united-states", "new-york"}},
		{"New York, Battery Park", 40.7033, -74.017, place{"united-states", "new-york"}},
		{"New York, Statue of Liberty", 40.6892, -74.0445, place{"united-states", "new-york"}},
		{"New York, Brooklyn", 40.678, -73.944, place{"united-states", "new-york"}},
		{"New York, St. George", 40.6437, -74.0736, place{"united-states", "new-york"}},
	} {
		if got, ok := tryOfflineMapping(c.lat, c.lon); got != c.want || ok != (c.want != place{}) {
			t.Errorf("%s = %v (%v), want %v", c.name, got, ok, c.want)
		}
	}
	// Middle of the Atlantic — no offline match.
	if got, ok := tryOfflineMapping(0, -30); ok {
		t.Errorf("open ocean = %q, want empty", got)
	}
}

func TestPlaceFromLookup(t *testing.T) {
	// Regression: city and country were joined into one string and split again,
	// which put Skopje under "macedonia/skopje-north", and letters missing from
	// the accent table were dropped, turning Tromsø into "troms".
	cases := []struct {
		city, country string
		want          place
	}{
		{"Palma", "Spain", place{"spain", "palma"}},
		{"San Sebastian", "Spain", place{"spain", "san-sebastian"}},
		{"", "France", place{"france", ""}},
		{"", "Monaco", place{"monaco", "monaco"}},
		{"", "", place{}},
		{"Tromsø", "Norway", place{"norway", "tromso"}},
		{"Brașov", "Romania", place{"romania", "brasov"}},
		{"Bucureşti", "Romania", place{"romania", "bucharest"}},
		{"İzmir", "Türkiye", place{"turkey", "izmir"}},
		{"Huế", "Vietnam", place{"vietnam", "hue"}},
		{"Quảng Nam", "Việt Nam", place{"vietnam", "quang-nam"}},
		{"Da Nang City", "Vietnam", place{"vietnam", "da-nang"}},
		{"Ho Chi Minh City", "Vietnam", place{"vietnam", "ho-chi-minh-city"}},
		{"Kuwait City", "Kuwait", place{"kuwait", "kuwait-city"}},
		{"Marseille", "France", place{"france", "marseilles"}},
		{"Wiener Neustadt", "Austria", place{"austria", "wiener-neustadt"}}, // was vienna
		{"Bagno di Romagna", "Italy", place{"italy", "bagno-di-romagna"}},   // was rome
		{"Wien", "Austria", place{"austria", "vienna"}},
		{"Skopje", "North Macedonia", place{"north-macedonia", "skopje"}},
		{"Abidjan", "Côte d'Ivoire", place{"cote-divoire", "abidjan"}},
		{"Douglas", "Isle of Man", place{"isle-of-man", "douglas"}},
		{"Dili", "Timor-Leste", place{"timor-leste", "dili"}},
		{"Praia", "Cape Verde", place{"cape-verde", "praia"}},
		{"Vatican City", "Vatican City", place{"vatican-city", "vatican-city"}},
		{"Port of Spain", "Trinidad and Tobago", place{"trinidad-tobago", "port-of-spain"}},
		{"North Holland", "Netherlands", place{"netherlands", "north-holland"}},
		{"白川村", "Japan", place{"japan", "白川村"}}, // was no name at all
		{"Αθήνα", "Greece", place{"greece", "αθήνα"}},
	}
	for _, c := range cases {
		var r NominatimResponse
		r.Address.City, r.Address.Country = c.city, c.country
		got := r.place()
		if got != c.want {
			t.Errorf("%s, %s = %+v, want %+v", c.city, c.country, got, c.want)
		}
		if again := newPlace(got.Country, got.City); again != got {
			t.Errorf("not stable: %+v becomes %+v", got, again)
		}
	}

	// Town is used when there is no city.
	var r NominatimResponse
	r.Address.Town, r.Address.State, r.Address.Country = "Sitges", "Catalonia", "Spain"
	if got := r.place(); got != (place{"spain", "sitges"}) {
		t.Errorf("town = %+v", got)
	}
}

func TestFoldLatinHandlesDecomposedNames(t *testing.T) {
	if got := foldLatin("Malmo\u0308 Łódź Þingvellir"); got != "Malmo Lodz THingvellir" {
		t.Errorf("got %q", got)
	}
	if got := cleanPlaceName("Hawaiʻi – Big Island, USA"); got != "Hawaii - Big Island USA" {
		t.Errorf("got %q", got)
	}
}

func TestGeocodeCacheKeyRounding(t *testing.T) {
	// Two coordinates within ~110 m must collapse to the same 3-dp key.
	if geocodeCacheKey(48.8582, 2.2943) != geocodeCacheKey(48.8584, 2.2944) {
		t.Error("nearby coords should produce the same rounded cache key")
	}
	// Clearly different places must not.
	if geocodeCacheKey(51.5, -0.1) == geocodeCacheKey(48.85, 2.35) {
		t.Error("London and Paris should not share a cache key")
	}
}

func TestGeocodeCachePutGet(t *testing.T) {
	c := newGeocodeCache()
	if _, ok := c.get(10.0, 20.0); ok {
		t.Fatal("empty cache should miss")
	}
	c.put(10.0, 20.0, place{"spain", "palma"})
	if v, ok := c.get(10.0, 20.0); !ok || v != (place{"spain", "palma"}) {
		t.Fatalf("get after put = (%v, %v), want spain/palma", v, ok)
	}
	// A within-rounding nearby coordinate hits the same entry.
	if v, ok := c.get(10.0004, 19.9997); !ok || v != (place{"spain", "palma"}) {
		t.Fatalf("nearby get = (%v, %v), want cache hit", v, ok)
	}
}

func TestRateLimiterSpacing(t *testing.T) {
	rl := newRateLimiter(200 * time.Millisecond)
	start := time.Now()
	for i := 0; i < 3; i++ {
		rl.wait()
	}
	// First call is immediate, then +200ms, +200ms => at least 400ms total.
	if elapsed := time.Since(start); elapsed < 400*time.Millisecond {
		t.Fatalf("3 throttled calls took %v, want >= 400ms", elapsed)
	}
}

func TestServiceHealthTripsAndResets(t *testing.T) {
	h := newServiceHealth()
	const name = "svc"

	for i := 0; i < maxServiceFailures-1; i++ {
		if h.recordFailure(name) {
			t.Fatalf("tripped early at failure %d", i+1)
		}
		if h.isDown(name) {
			t.Fatalf("down early at failure %d", i+1)
		}
	}
	if !h.recordFailure(name) {
		t.Fatal("expected trip on the maxServiceFailures-th consecutive failure")
	}
	if !h.isDown(name) {
		t.Fatal("expected service down after tripping")
	}

	// A success before the threshold resets the consecutive counter.
	h2 := newServiceHealth()
	for i := 0; i < maxServiceFailures-1; i++ {
		h2.recordFailure(name)
	}
	h2.recordSuccess(name)
	if h2.recordFailure(name) {
		t.Fatal("success should have reset the consecutive failure count")
	}
}

// fakeGeocoder answers online lookups with handler for one test, without the
// real service's pauses, and counts the requests.
func (ses *session) fakeGeocoder(t *testing.T, handler func(n int32, w http.ResponseWriter, r *http.Request)) *atomic.Int32 {
	t.Helper()
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handler(requests.Add(1), w, r)
	}))
	delay, limiter, health, cache, offline := geocodeRetryDelay, geocodeLimiter, geocodeHealth, geocodeResultCache, ses.offlineGeocoding
	t.Setenv("GOPHOTO_NOMINATIM_URL", server.URL+"/reverse?key=k1")
	geocodeRetryDelay, ses.offlineGeocoding = time.Millisecond, false
	geocodeLimiter, geocodeHealth, geocodeResultCache = newRateLimiter(0), newServiceHealth(), newGeocodeCache()
	t.Cleanup(func() {
		server.Close()
		geocodeRetryDelay, geocodeLimiter, geocodeHealth, geocodeResultCache, ses.offlineGeocoding = delay, limiter, health, cache, offline
	})
	return &requests
}

func TestOnlineLookup(t *testing.T) {
	ses := newSession()
	t.Setenv("GOPHOTO_USER_AGENT", "")
	requests := ses.fakeGeocoder(t, func(n int32, w http.ResponseWriter, r *http.Request) {
		// Privacy: nothing more precise than about 110 m may leave the computer.
		if q := r.URL.Query(); q.Get("lat") != "45.123" || q.Get("lon") != "7.988" {
			t.Errorf("sent lat=%s lon=%s, want 3 decimal places", q.Get("lat"), q.Get("lon"))
		}
		if r.URL.Path != "/reverse" || r.URL.Query().Get("key") != "k1" {
			t.Errorf("asked for %s, want the configured address", r.URL.Path)
		}
		if ua := r.UserAgent(); !strings.HasPrefix(ua, "gophoto/") {
			t.Errorf("User-Agent %q doesn't identify the program", ua)
		}
		if n == 1 {
			w.WriteHeader(http.StatusTooManyRequests) // must be retried
			return
		}
		w.Write([]byte(`{"address":{"town":"Vercelli","country":"Italy"}}`))
	})
	for i := 0; i < 2; i++ { // the second is answered from the cache
		got, err := ses.getLocationFromCoordinates(45.123456, 7.987654)
		if err != nil || got != (place{"italy", "vercelli"}) {
			t.Fatalf("got %v, %v", got, err)
		}
	}
	if n := requests.Load(); n != 2 {
		t.Errorf("%d requests, want 2 (one refused, one answered)", n)
	}
}

func TestPhotosOfOneSpotShareALookup(t *testing.T) {
	ses := newSession()
	requests := ses.fakeGeocoder(t, func(_ int32, w http.ResponseWriter, _ *http.Request) {
		time.Sleep(50 * time.Millisecond) // long enough for the others to ask too
		w.Write([]byte(`{"address":{"town":"Vercelli","country":"Italy"}}`))
	})
	var workers sync.WaitGroup
	for i := 0; i < 8; i++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			if got, err := ses.getLocationFromCoordinates(45.123, 7.988); err != nil || got != (place{"italy", "vercelli"}) {
				t.Errorf("got %v, %v", got, err)
			}
		}()
	}
	workers.Wait()
	if n := requests.Load(); n != 1 {
		t.Errorf("%d requests, want 1", n)
	}
}

func TestSortSaysWhatToDoWhenLookupsFail(t *testing.T) {
	requireExiftoolForTest(t)
	ses := newSession()
	ses.hermetic(t)
	ses.fakeGeocoder(t, func(_ int32, w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	})
	src, lib := t.TempDir(), t.TempDir()
	photo := filepath.Join(src, "a.jpg")
	writeTestJPEG(t, photo, 10, 45.123, 7.988, "2024:06:01 09:00:00")
	var err error
	out := captureStdout(t, func() { err = ses.runSort(src, lib, 1, false, false, false) })
	if err == nil {
		t.Error("sort reported success")
	}
	if !strings.Contains(out, "Not sorted because the place lookup failed: 1") || !strings.Contains(out, "--offline") {
		t.Errorf("the summary doesn't say what to do:\n%s", out)
	}
	mustExist(t, photo)
}

func TestOnlineLookupGivesUpOnAFailingService(t *testing.T) {
	ses := newSession()
	requests := ses.fakeGeocoder(t, func(_ int32, w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	})
	for i := 0; i < maxServiceFailures+5; i++ {
		if _, err := ses.getLocationFromCoordinates(-50, float64(i)); err == nil {
			t.Fatal("a refused lookup reported success")
		}
	}
	if n := requests.Load(); n != maxServiceFailures {
		t.Errorf("%d requests, want it to stop after %d", n, maxServiceFailures)
	}
}

func TestOnlineLookupStopsOnInterrupt(t *testing.T) {
	ses := newSession()
	requests := ses.fakeGeocoder(t, func(_ int32, w http.ResponseWriter, _ *http.Request) {
		interrupted.Store(true) // Ctrl+C while the request is out
		w.WriteHeader(http.StatusTooManyRequests)
	})
	t.Cleanup(func() { interrupted.Store(false) })
	if _, err := ses.getLocationFromCoordinates(-50, 1); !errors.Is(err, errInterrupted) {
		t.Errorf("err = %v, want errInterrupted", err)
	}
	if n := requests.Load(); n != 1 {
		t.Errorf("%d requests, want no retry after Ctrl+C", n)
	}
}

func TestOfflineNeverContactsTheService(t *testing.T) {
	ses := newSession()
	requests := ses.fakeGeocoder(t, func(int32, http.ResponseWriter, *http.Request) {})
	ses.offlineGeocoding = true
	if _, err := ses.getLocationFromCoordinates(-50, 1); !errors.Is(err, errNoAddress) {
		t.Errorf("err = %v, want errNoAddress", err)
	}
	if n := requests.Load(); n != 0 {
		t.Errorf("%d requests in offline mode", n)
	}
}

func TestLookupAddress(t *testing.T) {
	t.Setenv("GOPHOTO_NOMINATIM_URL", "")
	if u, err := nominatimURL(); err != nil || u.String() != defaultNominatimURL {
		t.Errorf("default: got %v, %v", u, err)
	}
	for _, bad := range []string{"nominatim.example.org", "file:///etc/hosts", "https://"} {
		t.Setenv("GOPHOTO_NOMINATIM_URL", bad)
		if u, err := nominatimURL(); err == nil {
			t.Errorf("%q was accepted as %v", bad, u)
		}
	}
}

func TestFailedLookupDoesNotShowCoordinates(t *testing.T) {
	ses := newSession()
	ses.fakeGeocoder(t, func(int32, http.ResponseWriter, *http.Request) {})
	t.Setenv("GOPHOTO_NOMINATIM_URL", "http://127.0.0.1:1/reverse?key=secret")
	_, err := ses.getLocationFromCoordinates(45.123, 7.988)
	if err == nil || strings.Contains(err.Error(), "45.1") || strings.Contains(err.Error(), "secret") {
		t.Errorf("err = %v; want one without coordinates or key", err)
	}
}

func TestRateLimiterStopsOnInterrupt(t *testing.T) {
	l := newRateLimiter(time.Hour)
	if !l.wait() {
		t.Fatal("the first caller had to wait")
	}
	withInterrupt(t)
	start := time.Now()
	if l.wait() || time.Since(start) > 5*time.Second {
		t.Error("kept waiting after Ctrl+C")
	}
}

func TestOversizedReplyIsCutOff(t *testing.T) {
	ses := newSession()
	ses.fakeGeocoder(t, func(_ int32, w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(`{"error":"` + strings.Repeat("x", maxGeocodeReply) + `"}`))
	})
	if _, err := ses.getLocationFromCoordinates(45.123, 7.988); err == nil || errors.Is(err, errNoAddress) {
		t.Errorf("err = %v; want the reply to be cut off", err)
	}
}

func TestPlainHTTPWarning(t *testing.T) {
	ses := newSession()
	ses.hermetic(t)
	ses.offlineGeocoding = false
	for address, want := range map[string]bool{
		"": false, "https://geo.example.org/reverse": false, "http://geo.example.org/reverse?key=secret": true,
		"http://localhost:8080/reverse": false, "http://127.0.0.1/reverse": false, "http://[::1]:80/reverse": false,
	} {
		t.Setenv("GOPHOTO_NOMINATIM_URL", address)
		out := captureStdout(t, ses.warnPlainHTTP)
		if (out != "") != want || strings.Contains(out, "secret") {
			t.Errorf("%q: warning = %q, want one: %v", address, out, want)
		}
	}
}
