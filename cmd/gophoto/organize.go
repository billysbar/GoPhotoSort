package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

// LocationMapping represents a single city-country mapping
type LocationMapping struct {
	CityName      string    `json:"city_name"`
	Country       string    `json:"country"`
	UserConfirmed bool      `json:"user_confirmed"`
	CreatedAt     time.Time `json:"created_at"`
}

// LocationDB holds the places the user has named. Entries that aren't
// UserConfirmed were guessed from filenames by earlier versions; they stay in
// the file but are never used, since one wrong guess would repeat for good.
type LocationDB struct {
	filePath string
	mappings map[string]LocationMapping // city_name -> LocationMapping
}

// locationDBPath returns the location database path: $GOPHOTO_LOCATIONS_DB
// if set, otherwise <user config dir>/gophoto/photo-locations.json (or the
// current folder when there is no user config dir).
func locationDBPath() string {
	const name = "photo-locations.json"
	if p := getenv("LOCATIONS_DB"); p != "" {
		return p
	}
	cfg, err := os.UserConfigDir()
	if err != nil {
		return name
	}
	return filepath.Join(cfg, appName, name)
}

// NewLocationDB opens (or starts) the persistent city -> country database.
func NewLocationDB() (*LocationDB, error) {
	dbPath := locationDBPath()

	ldb := &LocationDB{
		filePath: dbPath,
		mappings: make(map[string]LocationMapping),
	}

	// Try to load existing data
	if err := ldb.loadFromFile(); err != nil {
		// If file doesn't exist, that's okay - we'll create it on save
		if !os.IsNotExist(err) {
			return nil, fmt.Errorf("failed to load location database: %v", err)
		}
	}

	return ldb, nil
}

// loadFromFile loads the location mappings from the JSON file
func (ldb *LocationDB) loadFromFile() error {
	data, err := os.ReadFile(ldb.filePath)
	if err != nil {
		return err
	}

	if err := json.Unmarshal(data, &ldb.mappings); err != nil {
		return err
	}
	if ldb.mappings == nil { // the file holds "null"
		ldb.mappings = make(map[string]LocationMapping)
	}
	return nil
}

// saveToFile adds one place to the JSON file. It reads the file again first,
// because another sort may have saved places since this one started, and
// replaces it in one step, so a crash can't leave half of it.
func (ldb *LocationDB) saveToFile(city string, mapping LocationMapping) (err error) {
	if ldb.filePath == "" {
		return nil // in-memory only (see processOrganizeByLocation)
	}
	path := ldb.filePath
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real // replace the file, not the link to it
	}
	saved := &LocationDB{filePath: path, mappings: make(map[string]LocationMapping)}
	if err := saved.loadFromFile(); err != nil && !os.IsNotExist(err) {
		return err
	}
	saved.mappings[city] = mapping
	data, err := json.MarshalIndent(saved.mappings, "", "  ")
	if err != nil {
		return err
	}

	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), partialPrefix+"*"+partialSuffix)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			tmp.Close()
			os.Remove(tmp.Name())
		}
	}()
	if info, err := os.Stat(path); err == nil {
		if err := tmp.Chmod(info.Mode().Perm()); err != nil {
			return err
		}
	}
	if _, err := tmp.Write(data); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// placeLookupKey is how names are written in the saved and built-in lists:
// lower-case, without accents, words joined with hyphens as in filenames.
func placeLookupKey(name string) string { return slugPlace(name) }

// GetCountryForCity looks up the country for a given city
func (ldb *LocationDB) GetCountryForCity(city string) (country string, found bool, err error) {
	city = placeLookupKey(city)

	mapping, exists := ldb.mappings[city]
	if !exists || !mapping.UserConfirmed {
		return "", false, nil // Not found, but no error
	}

	return mapping.Country, true, nil
}

// SaveLocationMapping saves a place the user has confirmed.
func (ldb *LocationDB) SaveLocationMapping(city, country string) error {
	city, country = placeLookupKey(city), placeLookupKey(country)

	if city == "" || country == "" {
		return fmt.Errorf("city and country cannot be empty")
	}

	mapping := LocationMapping{
		CityName:      city,
		Country:       country,
		UserConfirmed: true,
		CreatedAt:     time.Now(),
	}

	ldb.mappings[city] = mapping
	return ldb.saveToFile(city, mapping)
}

// ListAllMappings returns the places the user has confirmed.
func (ldb *LocationDB) ListAllMappings() (map[string]string, error) {
	mappings := make(map[string]string)

	for city, mapping := range ldb.mappings {
		if mapping.UserConfirmed {
			mappings[city] = mapping.Country
		}
	}

	return mappings, nil
}

// isKnownPlace reports whether word is a city or country we already know —
// from the user's saved mappings or the built-in offline table. Used to keep
// the "any word in the filename" heuristic from treating folder names like
// "screenshots" or "whatsapp" as cities.
func (ldb *LocationDB) isKnownPlace(word string) bool {
	word = placeLookupKey(word)
	if word == "" {
		return false
	}
	if ldb != nil {
		if ldb.mappings[word].UserConfirmed {
			return true
		}
		for _, m := range ldb.mappings {
			if m.UserConfirmed && m.Country == word {
				return true
			}
		}
	}
	return offlinePlaceNames()[word]
}

var (
	offlinePlaceNamesOnce sync.Once
	offlinePlaceNamesSet  map[string]bool
	offlineCityCountry    map[string]string
)

func loadOfflinePlaceNames() {
	offlinePlaceNamesOnce.Do(func() {
		offlinePlaceNamesSet = make(map[string]bool)
		offlineCityCountry = make(map[string]string)
		for _, loc := range offlineLocations {
			offlinePlaceNamesSet[loc.city] = true
			offlinePlaceNamesSet[loc.country] = true
			if _, dup := offlineCityCountry[loc.city]; !dup {
				offlineCityCountry[loc.city] = loc.country
			}
		}
	})
}

// offlinePlaceNames returns the city and country names in the offline table.
func offlinePlaceNames() map[string]bool {
	loadOfflinePlaceNames()
	return offlinePlaceNamesSet
}

// offlineCountryForCity returns the country of a city in the offline table.
func offlineCountryForCity(city string) (string, bool) {
	loadOfflinePlaceNames()
	country, ok := offlineCityCountry[placeLookupKey(city)]
	return country, ok
}

// processOrganizeByLocation is pass 2 of `sort`: it places files that have a
// place name in their filename (or folder name) into YEAR/COUNTRY/CITY.
func (ses *session) processOrganizeByLocation(sourcePath, destPath string, dryRun bool, showProgress bool) error {
	ses.verbosef("📍 Location-Based Organization Mode\n")
	ses.verbosef("🔍 Source: %s\n", sourcePath)
	ses.verbosef("📁 Destination: %s\n", destPath)

	outln()

	// Initialize location database
	locationDB, err := NewLocationDB()
	if err != nil {
		// Don't let a damaged mappings file stop the whole sort. Continue with
		// an empty, unsaved database so the damaged file is not overwritten.
		outf("⚠️  Location database unreadable (%v); continuing without saved mappings\n", err)
		locationDB = &LocationDB{mappings: make(map[string]LocationMapping)}
	}

	// Show existing mappings
	if mappings, err := locationDB.ListAllMappings(); !ses.quietMode && err == nil && len(mappings) > 0 {
		outf("📚 Found %d existing location mappings in database:\n", len(mappings))
		for city, country := range mappings {
			outf("  %s → %s\n", city, country)
		}
		outln()
	}

	// Process files in source path that have location in filename
	ses.verbosef("🔄 Processing files with location information in filename...\n")
	return ses.processFilesWithLocationInFilename(sourcePath, destPath, locationDB, dryRun, showProgress)
}

// FileGroupKey represents a key for grouping files by directory, date, and location pattern
type FileGroupKey struct {
	Directory       string
	Date            string // YYYY-MM-DD format
	LocationPattern string // extracted location string from filename
}

// FileGroup represents a group of files that share the same directory, date, and location pattern
type FileGroup struct {
	Files           []string
	LocationPattern string
	Country         string // resolved country (empty if not yet resolved)
	City            string // resolved city (empty if not yet resolved)
	UserConfirmed   bool   // whether location was confirmed by user
}

// filenamePass is one run of the pass that places files by the place in their
// name.
type filenamePass struct {
	ses      *session
	dest     string
	dryRun   bool
	places   *LocationDB
	library  *DateLocationDB // see gpsDecides
	failures *fileFailures

	unmatched      []string // files left for the date-based passes
	photos, videos int      // files placed

	// Answers that apply to the rest of this run.
	skippedCities map[string]bool
	stopAsking    bool
}

// processFilesWithLocationInFilename processes files that have location info in their filename
func (ses *session) processFilesWithLocationInFilename(sourcePath, destPath string, locationDB *LocationDB, dryRun bool, showProgress bool) error {
	paths, walked, err := ses.mediaFilesUnder(sourcePath, nil)
	if err != nil {
		return err
	}
	p := &filenamePass{
		ses: ses, dest: destPath, dryRun: dryRun, places: locationDB,
		failures: newFileFailures("filename-location"), skippedCities: map[string]bool{},
	}
	groups, err := p.group(paths)
	if err != nil {
		return err
	}
	ses.verbosef("🔍 Found %d file groups based on directory/date/location patterns\n", len(groups))
	keys := sortedGroupKeys(groups)
	ses.verbosef("   %d groups will need user confirmation\n", p.countPrompts(keys, groups))

	for _, key := range keys {
		if err := p.placeGroup(key, groups[key]); err != nil {
			return err
		}
	}
	ses.verbosef("   All file groups have been processed during location resolution\n")
	p.printSummary()
	return joinFailures(walked.unreadable.errOrNil(), p.failures.errOrNil())
}

// leave leaves files for the date-based passes.
func (p *filenamePass) leave(paths ...string) { p.unmatched = append(p.unmatched, paths...) }

// group groups the files that name a place by directory, date and place.
func (p *filenamePass) group(paths []string) (map[FileGroupKey]*FileGroup, error) {
	groups := make(map[FileGroupKey]*FileGroup)
	for _, path := range paths {
		filename := filepath.Base(path)

		// Only files whose name or folder has a date are considered; which date
		// they are filed under is sortDate's decision.
		if _, err := extractDateFromPath(path); err != nil {
			p.ses.verbosef("   %s - no date found: %v\n", filename, err)
			p.leave(path)
			continue
		}
		date, err := p.ses.sortDate(path)
		if err != nil {
			p.leave(path)
			continue
		}
		country, city, found := p.placeIn(path, date)
		if !found {
			p.ses.verbosef("   %s - no location found in filename\n", filename)
			p.leave(path)
			continue
		}
		decided, err := p.gpsDecides(path, date)
		if err != nil {
			return nil, err
		}
		if decided {
			p.ses.verbosef("   %s - GPS photos from around that time decide instead of the name\n", filename)
			p.leave(path)
			continue
		}

		pattern := city
		if country != "unknown-country" {
			pattern = country + "-" + city // Include country if known
		}
		key := FileGroupKey{Directory: filepath.Dir(path), Date: date, LocationPattern: pattern}
		if groups[key] == nil {
			groups[key] = &FileGroup{LocationPattern: pattern}
		}
		groups[key].Files = append(groups[key].Files, path)
	}
	return groups, nil
}

// placeIn returns the place named in the filename, or else in its folder's name.
func (p *filenamePass) placeIn(path, date string) (country, city string, found bool) {
	parts := strings.Split(date, "-")
	if len(parts) < 3 {
		return "", "", false
	}
	return extractLocationFromPath(path, parts[0], parts[1], p.places.isKnownPlace)
}

// gpsDecides reports whether to leave a file to the date-match pass although its
// name has a city: this tool wrote the name, so the city may have been a guess,
// and a GPS photo was taken around the same time.
func (p *filenamePass) gpsDecides(path, date string) (bool, error) {
	filename := filepath.Base(path)
	if !isOwnName(filename) || p.ses.isVideoFile(path) {
		return false, nil
	}
	if p.library == nil { // only names this tool wrote are checked against it
		library, err := p.ses.buildDateLocationDB(p.dest)
		if err != nil {
			return false, fmt.Errorf("failed to read the library's dates: %w", err)
		}
		p.library = library
	}
	when, timed := libraryNameTime(filename, date)
	if !timed {
		var err error
		if when, timed, err = p.ses.captureMomentOn(path, date); err != nil {
			return false, nil // the name is all there is to go by
		}
	}
	return timed && p.library.gpsNearby(when), nil
}

// sortedGroupKeys puts groups in a stable order, so that prompts and output are
// reproducible.
func sortedGroupKeys(groups map[FileGroupKey]*FileGroup) []FileGroupKey {
	keys := make([]FileGroupKey, 0, len(groups))
	for k := range groups {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		a, b := keys[i], keys[j]
		if a.Directory != b.Directory {
			return a.Directory < b.Directory
		}
		if a.Date != b.Date {
			return a.Date < b.Date
		}
		return a.LocationPattern < b.LocationPattern
	})
	return keys
}

// countPrompts returns how many groups are in a place the user must confirm.
func (p *filenamePass) countPrompts(keys []FileGroupKey, groups map[FileGroupKey]*FileGroup) int {
	n := 0
	for _, key := range keys {
		first := groups[key].Files[0]
		if country, city, found := p.placeIn(first, key.Date); found {
			if _, _, ask := p.ses.validateLocationWithDB(p.places, country, city, filepath.Base(first)); ask {
				n++
			}
		}
	}
	return n
}

// placeGroup finds out where a group belongs, asking the user if needed, and
// moves its files there straight away.
func (p *filenamePass) placeGroup(key FileGroupKey, group *FileGroup) error {
	first := group.Files[0]
	country, city, found := p.placeIn(first, key.Date)
	if !found {
		p.leave(group.Files...)
		return nil
	}
	finalCountry, finalCity, ask := p.ses.validateLocationWithDB(p.places, country, city, filepath.Base(first))
	if ask {
		if finalCountry, finalCity, found = p.ask(group, country, city); !found {
			p.leave(group.Files...)
			return nil
		}
	}
	group.Country, group.City, group.UserConfirmed = finalCountry, finalCity, ask
	if err := p.moveGroup(key, group); err != nil {
		return fmt.Errorf("failed to process file group: %w", err)
	}
	return nil
}

// ask asks once for the place of a whole group and remembers the answer. ok is
// false if the group stays where it is, as it does in a preview.
func (p *filenamePass) ask(group *FileGroup, country, city string) (newCountry, newCity string, ok bool) {
	filename, files := filepath.Base(group.Files[0]), len(group.Files)
	if p.dryRun {
		if !p.ses.nonInteractive {
			outf("🤔 sort would ask you where %q is, for %d file(s) such as %s; shown here as if you skip it\n", city, files, filename)
		}
		return "", "", false
	}
	if p.stopAsking || p.skippedCities[city] {
		return "", "", false
	}
	outf("\n📂 Found %d files in same directory/date with location pattern '%s'\n", files, group.LocationPattern)
	outf("Sample file: %s\n", filename)
	outf("Detected location: %s\n", city)
	outf("This location will be applied to all %d files in this group.\n", files)

	newCountry, newCity, err := p.ses.promptUserForLocation(country, city, filename)
	switch {
	case err != nil:
		outf("⚠️ Skipping %d files in group due to user input error: %v\n", files, err)
		return "", "", false
	case newCountry == promptSkipAll:
		outln("⏭️ Not asking again this run; remaining unknown locations will be placed by date")
		p.stopAsking = true
		return "", "", false
	case newCountry == "skip":
		p.skippedCities[city] = true
		outf("⏭️ Skipping %d files in group as requested (won't ask about '%s' again this run)\n", files, city)
		return "", "", false
	}
	if err := p.places.SaveLocationMapping(newCity, newCountry); err != nil {
		outf("⚠️ Warning: Failed to save location mapping for %s->%s: %v\n", newCity, newCountry, err)
	} else {
		outf("💾 Saved location mapping: %s -> %s (applies to %d files)\n", newCity, newCountry, files)
	}
	return newCountry, newCity, true
}

// moveGroup moves the files of a group whose place is known.
func (p *filenamePass) moveGroup(key FileGroupKey, group *FileGroup) error {
	if group.Country == "" || group.City == "" {
		return fmt.Errorf("group missing country or city")
	}
	dateParts := strings.Split(key.Date, "-")
	if len(dateParts) < 3 {
		return fmt.Errorf("invalid date format: %s", key.Date)
	}
	group.Country, group.City = canonicalPlace(group.Country, group.City)
	location := fmt.Sprintf("%s/%s/%s", dateParts[0], group.Country, group.City)

	for _, path := range group.Files {
		if interrupted.Load() {
			return errInterrupted
		}
		p.ses.verbosef("📍 File: %s -> Date: %s -> Location: %s/%s", filepath.Base(path), key.Date, group.Country, group.City)
		if len(group.Files) > 1 {
			p.ses.verbosef(" (group of %d files)", len(group.Files))
		}
		p.ses.verbosef("\n")

		if err := p.ses.moveFileToLocationStructure(path, p.dest, location, key.Date, group.City, p.dryRun); err != nil {
			p.failures.add(path, err)
			continue
		}
		if p.ses.isVideoFile(path) {
			p.videos++
		} else {
			p.photos++
		}
	}
	return nil
}

func (p *filenamePass) printSummary() {
	if p.ses.quietMode {
		return
	}
	outf("\n📊 Location-Based Organization Summary:\n")
	outf("✅ Total files processed: %d\n", p.photos+p.videos)
	outf("📷 Photos processed: %d\n", p.photos)
	outf("🎥 Videos processed: %d (moved to VIDEO-FILES/)\n", p.videos)
	outf("⚠️  Files unmatched: %d\n", len(p.unmatched))
	if len(p.unmatched) > 0 {
		outln("\n📋 Unmatched Files (no location in filename):")
		for _, file := range p.unmatched {
			outf("  - %s\n", filepath.Base(file))
		}
		outln("\nℹ️ These files are left for the date-based passes.")
	}
}

// extractLocationFromFilename looks for a place name in a filename (or folder
// name). Only places we already know count — saved mappings and the offline
// table — because free text after the date is almost never a location: camera
// names ("DSC00001"), counters ("010203 001") and descriptions ("cover",
// "three red balloons") would otherwise each trigger an interactive prompt.
//
// The one exception is the explicit "...-<city>-<country>" naming convention,
// where the trailing word is a recognised country.
func extractLocationFromFilename(filename, year, month string, known func(string) bool) (country, city string, found bool) {
	name := strings.ToLower(strings.TrimSuffix(filename, filepath.Ext(filename)))
	name = strings.Map(func(r rune) rune {
		if isAccentMark(r) {
			return -1 // would split the word: macOS stores ö as o + accent
		}
		return r
	}, name)
	words := locationCandidateWords(name)
	if len(words) == 0 {
		return "", "", false
	}

	if known == nil {
		known = func(string) bool { return false }
	}

	// Explicit "<date>-...-<city>-<country>" naming: the trailing word is a
	// recognised country. Only for date-prefixed names, so a folder like
	// "Holiday Spain" is not read as city "holiday".
	if n := len(words); n >= 2 && datePrefixRe.MatchString(name) && isLikelyCountryName(words[n-1]) {
		country, before := words[n-1], words[:n-1]
		if city := longestKnownRun(before, func(c string) bool {
			return known(c) && !isLikelyCountryName(c) && (!everydayPlaceNames[c] || c == before[len(before)-1])
		}); city != "" {
			return country, city, true
		}
		// An unknown place: what is left once everyday words are gone. More
		// than three words is a description ("three red balloons outside england").
		var rest []string
		for _, w := range before {
			if !everydayWords[w] {
				rest = append(rest, w)
			}
		}
		if len(rest) >= 1 && len(rest) <= 3 {
			return country, strings.Join(rest, "-"), true
		}
		return "", "", false
	}

	// "a nice sunset" is not Nice: such a name must be all there is.
	alone := onlyWord(name)
	if city := longestKnownRun(words, func(c string) bool {
		return known(c) && (!everydayPlaceNames[c] || c == alone)
	}); city != "" {
		return "unknown-country", city, true
	}
	return "", "", false
}

// longestKnownRun returns the longest run of up to three consecutive words
// that known accepts, joined with hyphens ("new-york" beats "york"), or "".
func longestKnownRun(words []string, known func(string) bool) string {
	for size := 3; size >= 1; size-- {
		for i := 0; i+size <= len(words); i++ {
			if run := strings.Join(words[i:i+size], "-"); known(run) {
				return run
			}
		}
	}
	return ""
}

// onlyWord returns the one word in name that isn't a number, or "" if there
// are several.
func onlyWord(name string) string {
	only := ""
	for _, w := range strings.FieldsFunc(name, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		if strings.IndexFunc(w, unicode.IsLetter) < 0 {
			continue
		}
		if only != "" {
			return ""
		}
		only = w
	}
	return only
}

// everydayPlaceNames are cities in the built-in list whose names are also
// ordinary words or first names.
var everydayPlaceNames = map[string]bool{
	"nice": true, "split": true, "hue": true, "florence": true, "sofia": true,
	"phoenix": true, "adelaide": true, "sydney": true, "santiago": true,
	"valencia": true, "chester": true, "victoria": true, "charlotte": true,
	"georgia": true, "chelsea": true, "bath": true, "reading": true,
}

// everydayWords are words that are never the place in "<words> <country>".
var everydayWords = map[string]bool{
	"holiday": true, "holidays": true, "vacation": true, "trip": true, "tour": true,
	"travel": true, "travels": true, "visit": true, "journey": true, "break": true,
	"honeymoon": true, "cruise": true, "weekend": true, "roadtrip": true,
	"family": true, "friends": true, "kids": true, "mum": true, "mom": true, "dad": true,
	"party": true, "birthday": true, "wedding": true, "anniversary": true, "christmas": true,
	"easter": true, "beach": true, "sunset": true, "sunrise": true, "view": true,
	"hotel": true, "airport": true, "dinner": true, "lunch": true, "football": true,
	"the": true, "and": true, "our": true, "from": true, "with": true, "for": true,
	"photos": true, "pictures": true, "pics": true, "images": true, "img": true,
	"dsc": true, "dscn": true, "video": true, "videos": true, "best": true,
}

// datePrefixRe matches names starting with a YYYY-MM-DD or YYYYMMDD date.
var datePrefixRe = regexp.MustCompile(`^\d{4}-?\d{2}-?\d{2}`)

// locationCandidateWords splits a name into the words that could be part of a
// place name: letters only (anything containing a digit is a camera name,
// counter or date), longer than two characters, and not a date or photo term.
func locationCandidateWords(name string) []string {
	fields := strings.FieldsFunc(name, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	var words []string
	for _, w := range fields {
		if isDateRelatedWord(w) || !isLikelyLocationName(w) {
			continue
		}
		words = append(words, w)
	}
	return words
}

// extractLocationFromPath tries the filename first, then falls back to the
// immediate parent directory name (e.g. "2019-05-01 - Lisbon & Porto"),
// since staging folders are often named with the trip's location while
// individual files aren't.
func extractLocationFromPath(path, year, month string, known func(string) bool) (country, city string, found bool) {
	if country, city, found = extractLocationFromFilename(filepath.Base(path), year, month, known); found {
		return
	}
	return extractLocationFromFilename(filepath.Base(filepath.Dir(path)), year, month, known)
}

// isDateRelatedWord checks if a word is likely a date-related term (month abbreviations, etc.)
func isDateRelatedWord(word string) bool {
	dateWords := map[string]bool{
		"jan": true, "feb": true, "mar": true, "apr": true, "may": true, "jun": true,
		"jul": true, "aug": true, "sep": true, "oct": true, "nov": true, "dec": true,
		"january": true, "february": true, "march": true, "april": true, "june": true,
		"july": true, "august": true, "september": true, "october": true, "november": true, "december": true,
		"spring": true, "summer": true, "autumn": true, "winter": true, "fall": true,
		"weekend": true, "week": true, "day": true, "night": true, "morning": true, "afternoon": true, "evening": true,
	}
	return dateWords[strings.ToLower(word)]
}

// isLikelyCountryName checks if a word looks like a country name
func isLikelyCountryName(word string) bool {
	// Very basic heuristics - in practice you might want a more comprehensive list
	commonCountries := map[string]bool{
		"usa": true, "uk": true, "france": true, "spain": true, "italy": true,
		"germany": true, "canada": true, "australia": true, "japan": true,
		"china": true, "india": true, "brazil": true, "mexico": true,
		"england": true, "scotland": true, "wales": true, "ireland": true,
	}
	return commonCountries[strings.ToLower(word)]
}

// isLikelyLocationName checks if a word looks like a location name
func isLikelyLocationName(word string) bool {
	// Simple heuristics for location names
	// - Longer than 2 characters
	// - Contains only letters (no numbers)
	// - Not common photography terms

	if utf8.RuneCountInString(word) <= 2 {
		return false
	}

	// Letters only (any script, so "malmö" qualifies); a digit means a
	// camera name, counter or date.
	for _, r := range word {
		if !unicode.IsLetter(r) {
			return false
		}
	}

	// Exclude common photography terms
	excludedWords := map[string]bool{
		"photo": true, "image": true, "picture": true, "shot": true,
		"camera": true, "lens": true, "flash": true, "digital": true,
		"copy": true, "edit": true, "final": true, "raw": true,
		"jpeg": true, "png": true, "heic": true,
	}

	return !excludedWords[word]
}

// validateLocationWithDB checks if the extracted location makes sense and whether we need to prompt user
// It uses the database to look up previously saved mappings
func (ses *session) validateLocationWithDB(locationDB *LocationDB, country, city, filename string) (finalCountry, finalCity string, needsPrompt bool) {
	// If country is "unknown-country", check database first
	if country == "unknown-country" {
		if dbCountry, found, err := locationDB.GetCountryForCity(city); err == nil && found {
			ses.verbosef("📚 Found %s in database: %s -> %s\n", city, city, dbCountry)
			return dbCountry, city, false
		}

		// Check if the detected "city" contains a known location as a prefix or substring
		// This handles cases like "australia-jun-aug" where "australia" is the actual location
		if mappings, err := locationDB.ListAllMappings(); err == nil {
			// Longest city first, so "new-york" beats "new"; ties broken by name
			// for a deterministic result.
			dbCities := make([]string, 0, len(mappings))
			for dbCity := range mappings {
				dbCities = append(dbCities, dbCity)
			}
			sort.Slice(dbCities, func(i, j int) bool {
				if len(dbCities[i]) != len(dbCities[j]) {
					return len(dbCities[i]) > len(dbCities[j])
				}
				return dbCities[i] < dbCities[j]
			})
			cityLower := strings.ToLower(city)
			for _, dbCity := range dbCities {
				dbCountry := mappings[dbCity]
				// The detected text starts with a known city as a whole
				// hyphen-separated word (e.g. "australia-jun-aug").
				if cityLower == dbCity || strings.HasPrefix(cityLower, dbCity+"-") {
					ses.verbosef("📚 Found %s as prefix in %s: %s -> %s\n", dbCity, city, dbCity, dbCountry)
					return dbCountry, dbCity, false
				}
			}
		}

		// A city from the offline table resolves without asking.
		if offlineCountry, ok := offlineCountryForCity(city); ok {
			return offlineCountry, city, false
		}

		// Not in database, need to prompt
		return country, city, true
	}

	// If we have both country and city, validate them
	if country != "" && city != "" {
		// Several unknown words may be a place ("milton-keynes") or a description,
		// so ask. The answer is only remembered if the user gives one.
		return country, city, strings.Contains(city, "-") && !locationDB.isKnownPlace(city)
	}

	// Something is missing, prompt user
	return country, city, true
}

// promptSkipAll is returned by promptUserForLocation when the user asks not to
// be prompted again for the rest of the run.
const promptSkipAll = "\x00skip-all"

// promptUserForLocation asks the user for the place. With a detectedCountry
// (not "unknown-country"), only the city is in doubt.
func (ses *session) promptUserForLocation(detectedCountry, detectedCity, filename string) (country, city string, err error) {
	// --yes / wizard runs must never block on stdin: skip the group instead.
	if ses.nonInteractive {
		return "skip", "", nil
	}
	// Serialize user input across all workers (defined in location.go)
	userInputMutex.Lock()
	defer userInputMutex.Unlock()

	// Pause any progress reporting during user input
	ses.pauseProgress()
	defer ses.resumeProgress()

	if detectedCountry != "unknown-country" {
		outf("Is '%s' a place in %s? File: %s\n", detectedCity, detectedCountry, filename)
		fmt.Print("Enter the city ('y' = use that name, 'skip' or Enter = skip this place, 'skip all' = stop asking this run): ")
		os.Stdout.Sync()
		answer, err := ses.stdin.ReadString('\n')
		if err != nil {
			return "", "", err
		}
		answer = strings.TrimSpace(answer)
		switch strings.ToLower(answer) {
		case "", "skip", "n", "no":
			return "skip", "", nil
		case "skip all", "skipall", "skip-all":
			return promptSkipAll, "", nil
		case "y", "yes":
			return detectedCountry, detectedCity, nil
		}
		if city = cleanPlaceName(answer); strings.Trim(city, " .-") == "" {
			return "skip", "", nil
		}
		return detectedCountry, city, nil
	}

	outf("Cannot determine country for location '%s' in file: %s\n", detectedCity, filename)
	fmt.Print("Enter country for this location ('skip' or Enter = skip this place, 'skip all' = stop asking this run): ")
	os.Stdout.Sync()

	countryInput, err := ses.stdin.ReadString('\n')
	if err != nil {
		return "", "", err
	}

	country = strings.TrimSpace(countryInput)
	switch strings.ToLower(country) {
	case "", "skip":
		return "skip", "", nil
	case "skip all", "skipall", "skip-all":
		return promptSkipAll, "", nil
	}

	fmt.Print("Enter city name (press Enter to use detected city): ")
	os.Stdout.Sync()
	cityInput, err := ses.stdin.ReadString('\n')
	if err != nil {
		return "", "", err
	}

	city = strings.TrimSpace(cityInput)
	if city == "" {
		city = detectedCity
	}

	country, city = cleanPlaceName(country), cleanPlaceName(city)
	if strings.Trim(country, " .-") == "" || strings.Trim(city, " .-") == "" { // nothing but punctuation
		return "skip", "", nil
	}

	return country, city, nil
}

// moveFileToLocationStructure moves a file to YEAR/COUNTRY/CITY (location is
// "YEAR/COUNTRY/CITY"), under VIDEO-FILES/ for videos.
func (ses *session) moveFileToLocationStructure(sourcePath, destBasePath, location, date, city string, dryRun bool) error {
	dateTime, err := ses.captureTimeOn(sourcePath, date)
	if err != nil {
		return err
	}
	newFilename := generateFilenameWithTime(sourcePath, dateTime, city)

	parts := strings.Split(location, "/")
	if len(parts) != 3 {
		return fmt.Errorf("invalid location %q", location)
	}
	destDir := libraryDir(destBasePath, parts[0], parts[1], parts[2], ses.isVideoFile(sourcePath))
	return ses.reportPlacement(sourcePath, destDir, newFilename, dryRun)
}
