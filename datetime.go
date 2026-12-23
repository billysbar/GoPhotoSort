package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// sighting is one library file that shows where the library's owner was.
type sighting struct {
	path     string
	location string    // "country/city"
	when     time.Time // capture time to the minute; midnight if not timed
	timed    bool      // when has a usable time of day
}

// DateLocationDB records which places the library has for each date. A day can
// have several (a train journey, a day trip), so every file is kept and
// locate picks the one taken closest in time.
type DateLocationDB struct {
	byDate map[string][]sighting // YYYY-MM-DD -> sightings, in path order

	// withGPS returns which of the files have GPS coordinates.
	withGPS func(paths []string) map[string]bool
	gps     map[string][]sighting // date -> its sightings with GPS, once read
}

// NewDateLocationDB creates a new date-location database
func (ses *session) NewDateLocationDB() *DateLocationDB {
	return &DateLocationDB{
		byDate:  make(map[string][]sighting),
		withGPS: ses.filesWithGPS,
		gps:     make(map[string][]sighting),
	}
}

// gpsSightings returns a date's sightings whose files have GPS coordinates.
func (db *DateLocationDB) gpsSightings(date string) []sighting {
	if located, done := db.gps[date]; done {
		return located
	}
	var located []sighting
	if all := db.byDate[date]; len(all) > 0 {
		paths := make([]string, len(all))
		for i, s := range all {
			paths[i] = s.path
		}
		withGPS := db.withGPS(paths)
		for _, s := range all {
			if withGPS[s.path] {
				located = append(located, s)
			}
		}
	}
	db.gps[date] = located
	return located
}

// evidence returns the sightings to trust for a date. When the day has more
// than one place and some of its files have GPS, only those count: the others
// may have been placed by an earlier run's guess, which must not back itself up.
func (db *DateLocationDB) evidence(date string) []sighting {
	all := db.byDate[date]
	for _, s := range all {
		if s.location != all[0].location {
			if located := db.gpsSightings(date); len(located) > 0 {
				return located
			}
			break
		}
	}
	return all
}

// guessOverride is how close in time a GPS photo from the same day must be to
// outweigh a city that this tool wrote into a filename.
const guessOverride = 2 * time.Hour

// gpsNearby reports whether the library has a photo with GPS taken on the same
// day as when and within guessOverride of it.
func (db *DateLocationDB) gpsNearby(when time.Time) bool {
	for _, s := range db.gpsSightings(when.Format("2006-01-02")) {
		if s.timed && when.Sub(s.when).Abs() <= guessOverride {
			return true
		}
	}
	return false
}

// matchDays is how many days either side of a file's date are searched when
// the library has nothing from the day itself.
const matchDays = 3

// locate returns the place for a file taken at when, and the date of the
// library photos it was matched to. Photos from the same day win; otherwise
// those within ±matchDays are used. With a time of day (timed), the photo
// taken closest in time decides. Without one, it is the place with the most
// photos on the nearest day.
func (db *DateLocationDB) locate(when time.Time, timed bool) (location, date string, found bool) {
	day := time.Date(when.Year(), when.Month(), when.Day(), 0, 0, 0, 0, time.UTC)
	if location, date, found = locateIn([][]sighting{db.evidence(day.Format("2006-01-02"))}, when, timed); found {
		return location, date, true
	}
	var nearby [][]sighting // nearest day first; the earlier day on a tie
	for d := 1; d <= matchDays; d++ {
		for _, offset := range []int{-d, d} {
			nearby = append(nearby, db.evidence(day.AddDate(0, 0, offset).Format("2006-01-02")))
		}
	}
	return locateIn(nearby, when, timed)
}

// locateIn picks a place from days, which are in order of preference.
func locateIn(days [][]sighting, when time.Time, timed bool) (location, date string, found bool) {
	if timed {
		var best time.Duration
		for _, day := range days {
			for _, s := range day {
				if !s.timed {
					continue
				}
				if diff := when.Sub(s.when).Abs(); !found || diff < best {
					location, date, found, best = s.location, s.when.Format("2006-01-02"), true, diff
				}
			}
		}
		if found {
			return location, date, true
		}
	}
	for _, day := range days {
		counts := make(map[string]int)
		for _, s := range day {
			counts[s.location]++
		}
		most := 0
		for _, place := range sortedKeys(counts) {
			if counts[place] > most {
				location, most = place, counts[place]
			}
		}
		if most > 0 {
			return location, day[0].when.Format("2006-01-02"), true
		}
	}
	return "", "", false
}

// processDateTimeMatching is pass 3 of `sort`: it places files dated within
// ±3 days of photos already in the library into the same COUNTRY/CITY.
func (ses *session) processDateTimeMatching(sourcePath, destPath string, dryRun bool, showProgress bool) error {
	ses.verbosef("🕒 DateTime Matching Mode\n")
	ses.verbosef("🔍 Source: %s\n", sourcePath)
	ses.verbosef("📁 Destination: %s\n", destPath)

	outln()

	// Step 1: Build date-location database from destination
	ses.verbosef("📚 Step 1: Building date-location database from destination...\n")
	db, err := ses.buildDateLocationDB(destPath)
	if err != nil {
		return fmt.Errorf("failed to build date-location database: %v", err)
	}

	ses.verbosef("✅ Built database with places for %d dates\n", len(db.byDate))
	if len(db.byDate) == 0 {
		outln("⚠️  No sorted photos in the library yet to match dates against.")
		return nil
	}

	if !ses.quietMode {
		dates := make([]string, 0, len(db.byDate))
		for date := range db.byDate {
			dates = append(dates, date)
		}
		sort.Strings(dates)
		outln("\n📋 Date-Location Database:")
		for _, date := range dates {
			counts := make(map[string]int)
			for _, s := range db.byDate[date] {
				counts[s.location]++
			}
			for _, place := range sortedKeys(counts) {
				outf("  %s -> %s (%d files)\n", date, place, counts[place])
			}
		}
		outln()
	}

	// Step 2: Process files in source path
	ses.verbosef("🔄 Step 2: Processing files in source path...\n")
	return ses.processFilesWithDateTimeMatching(sourcePath, destPath, db, dryRun, showProgress)
}

// buildDateLocationDB scans the library and records where it was on each date.
// Only canonical placements ([VIDEO-FILES/]YYYY/COUNTRY/CITY/file)
// are learned from: date-only fallback folders (YYYY/Month), the NO-GPS
// staging area and any other ad-hoc folders are ignored, so the tool never
// "learns" a location from its own last-resort output.
func (ses *session) buildDateLocationDB(destPath string) (*DateLocationDB, error) {
	db := ses.NewDateLocationDB()

	// A library folder that can't be read is reported; the rest still counts.
	_, err := ses.walkFiles(destPath, isStagingDir, func(path string, _ os.FileInfo) error {
		if !ses.isMediaFile(path) {
			return nil
		}

		date, location, err := extractDateLocationFromPath(path, destPath)
		if err != nil {
			if !errors.Is(err, errNotCanonicalPlacement) {
				outf("⚠️  Could not parse %s: %v\n", filepath.Base(path), err)
			}
			return nil
		}

		day, err := time.Parse("2006-01-02", date)
		if err != nil {
			return nil // matches the pattern but is no real date (2024-02-31)
		}
		s := sighting{path: path, location: location, when: day}
		// Video times are converted to this computer's time zone, not the one
		// they were filmed in, so they can't be compared with photo times.
		if t, ok := libraryNameTime(filepath.Base(path), date); ok && !ses.isVideoFile(path) {
			s.when, s.timed = t, true
		}
		db.byDate[date] = append(db.byDate[date], s)
		return nil
	})

	return db, err
}

// errNotCanonicalPlacement marks library files that are not in a
// YEAR/COUNTRY/CITY folder and so carry no location information.
var errNotCanonicalPlacement = errors.New("not in a YEAR/COUNTRY/CITY folder")

// extractDateLocationFromPath returns the file's date (from its name) and the
// "country/city" of its library folder.
func extractDateLocationFromPath(filePath, basePath string) (string, string, error) {
	relPath, err := filepath.Rel(basePath, filePath)
	if err != nil {
		return "", "", err
	}

	parts := strings.Split(filepath.ToSlash(filepath.Dir(relPath)), "/")
	if len(parts) > 0 && parts[0] == "VIDEO-FILES" {
		parts = parts[1:]
	}
	if len(parts) != 3 || len(parts[0]) != 4 || !isValidYear(parts[0]) ||
		isMonthName(parts[1]) || isMonthName(parts[2]) {
		return "", "", errNotCanonicalPlacement
	}

	filename := filepath.Base(filePath)
	date, err := extractDateFromFilename(filename)
	if err != nil {
		return "", "", fmt.Errorf("no date found in filename: %s", filename)
	}

	return date, parts[1] + "/" + parts[2], nil
}

// isMonthName reports whether s is an English month name, i.e. a fallback
// YEAR/Month folder rather than a country or city.
func isMonthName(s string) bool {
	_, err := parseMonth(s)
	return err == nil && len(s) > 3
}

// processFilesWithDateTimeMatching processes source files using datetime matching
func (ses *session) processFilesWithDateTimeMatching(sourcePath, destPath string, db *DateLocationDB, dryRun bool, showProgress bool) error {
	processedCount := 0
	videoCount := 0
	photoCount := 0
	unmatchedFiles := []string{}

	filesToProcess, walked, err := ses.mediaFilesUnder(sourcePath, nil)
	if err != nil {
		return err
	}

	failures := newFileFailures("date-match")

	// Process the collected files
	for _, path := range filesToProcess {
		if interrupted.Load() {
			return errInterrupted
		}
		date, err := ses.sortDate(path)
		if err != nil {
			ses.verbosef("   %s: %v\n", filepath.Base(path), err)
			unmatchedFiles = append(unmatchedFiles, path)
			continue
		}

		when, timed, err := ses.captureMomentOn(path, date)
		if err != nil {
			ses.verbosef("   %s: %v\n", filepath.Base(path), err)
			unmatchedFiles = append(unmatchedFiles, path)
			continue
		}
		// See buildDateLocationDB: a video's time of day isn't comparable.
		location, matched, found := db.locate(when, timed && !ses.isVideoFile(path))
		if !found {
			unmatchedFiles = append(unmatchedFiles, path)
			continue
		}
		ses.verbosef("📅 %s (%s): matched library photos from %s -> %s\n", filepath.Base(path), date, matched, location)

		// Move file to matched location
		if err := ses.moveFileToLocation(path, destPath, location, when, dryRun); err != nil {
			failures.add(path, err)
			continue
		}

		processedCount++
		if ses.isVideoFile(path) {
			videoCount++
		} else {
			photoCount++
		}
	}

	// Summary
	if !ses.quietMode {
		outf("\n📊 DateTime Processing Summary:\n")
		outf("✅ Total files processed: %d\n", processedCount)
		outf("📷 Photos processed: %d\n", photoCount)
		outf("🎥 Videos processed: %d (moved to VIDEO-FILES/)\n", videoCount)
		outf("⚠️  Files unmatched: %d\n", len(unmatchedFiles))
	}

	if !ses.quietMode && len(unmatchedFiles) > 0 {
		outln("\n📋 Unmatched Files:")
		for _, file := range unmatchedFiles {
			outf("  - %s\n", filepath.Base(file))
		}
	}

	return joinFailures(walked.unreadable.errOrNil(), failures.errOrNil())
}

// isValidYear checks if a year is reasonable for photo dates
func isValidYear(yearStr string) bool {
	year, err := strconv.Atoi(yearStr)
	if err != nil {
		return false
	}
	currentYear := time.Now().Year()
	// Accept years from 1900 to current year + 5
	return year >= 1900 && year <= (currentYear+5)
}

// Filename date patterns, compiled once (this runs for every file).
var (
	fullDatePatterns = []*regexp.Regexp{
		regexp.MustCompile(`^(\d{4})(\d{2})(\d{2})\d{6}`),      // YYYYMMDDHHMMSS
		regexp.MustCompile(`(\d{4})-(\d{2})-(\d{2})`),          // YYYY-MM-DD
		regexp.MustCompile(`^(\d{4})(\d{2})(\d{2})`),           // YYYYMMDD
		regexp.MustCompile(`^IMG_(\d{4})(\d{2})(\d{2})_\d{6}`), // IMG_YYYYMMDD_HHMMSS
		regexp.MustCompile(`^IMG-(\d{4})(\d{2})(\d{2})-`),      // IMG-YYYYMMDD-*
	}
	yearLastPattern = regexp.MustCompile(`^(\d{2})-(\d{2})-(\d{4})`) // DD-MM-YYYY or MM-DD-YYYY
)

// validDate returns YYYY-MM-DD if the parts make a real date.
func validDate(year, month, day string) (string, bool) {
	date := year + "-" + month + "-" + day
	_, err := time.Parse("2006-01-02", date)
	return date, err == nil && isValidYear(year)
}

// nameDate finds a date in a file or folder name. ambiguous is true when the
// day and month could be the other way round (03-04-2023); it is then read day
// first.
func nameDate(name string) (date string, ambiguous, found bool) {
	for _, p := range fullDatePatterns {
		if m := p.FindStringSubmatch(name); m != nil {
			if date, ok := validDate(m[1], m[2], m[3]); ok {
				return date, false, true
			}
		}
	}
	if m := yearLastPattern.FindStringSubmatch(name); m != nil {
		dayFirst, ok1 := validDate(m[3], m[2], m[1])
		monthFirst, ok2 := validDate(m[3], m[1], m[2])
		switch {
		case ok1:
			return dayFirst, ok2 && dayFirst != monthFirst, true
		case ok2:
			return monthFirst, false, true
		}
	}
	return "", false, false
}

// extractDateFromFilename returns the date in a file or folder name.
func extractDateFromFilename(filename string) (string, error) {
	if date, _, ok := nameDate(filename); ok {
		return date, nil
	}
	return "", fmt.Errorf("no date pattern found in filename")
}

// extractDateFromPath extracts a date from the filename, falling back to the
// immediate parent directory name (e.g. "2019-05-01 - Lisbon & Porto").
// Staging folders are often named with an embedded trip date that individual
// files — especially video sequence names like IMG_022200.mp4 — don't carry.
func extractDateFromPath(path string) (string, error) {
	if date, err := extractDateFromFilename(filepath.Base(path)); err == nil {
		return date, nil
	}
	return extractDateFromFilename(filepath.Base(filepath.Dir(path)))
}

// storedDateTolerance is how far a stored capture date may be from a less
// certain date in a name and still be believed over it. Beyond that it is
// usually when an old print was scanned, or a camera clock that was never set.
const storedDateTolerance = 366 * 24 * time.Hour

// sortDate returns the date (YYYY-MM-DD) to file path under, from the best
// source it has:
//  1. a full date in the filename, chosen by a person or an earlier pass;
//  2. the capture date stored in the file;
//  3. a filename date whose day and month could be swapped (03-04-2023);
//  4. a date in the folder's name, which is often just the start of a trip.
//
// 3 and 4 still win over a stored date more than storedDateTolerance away.
func (ses *session) sortDate(path string) (string, error) {
	fromName, ambiguous, named := nameDate(filepath.Base(path))
	if named && !ambiguous {
		return fromName, nil
	}
	if !named {
		fromName, _, named = nameDate(filepath.Base(filepath.Dir(path)))
	}
	if meta := ses.readMediaMeta(path); meta.DateErr == nil && plausibleCaptureDate(meta.Date) {
		stored := meta.Date.Format("2006-01-02")
		if !named || daysApart(stored, fromName) <= storedDateTolerance {
			return stored, nil
		}
	}
	if named {
		return fromName, nil
	}
	return "", errors.New("no usable date in name or metadata")
}

// daysApart returns the time between two valid YYYY-MM-DD dates.
func daysApart(a, b string) time.Duration {
	ta, _ := time.Parse("2006-01-02", a)
	tb, _ := time.Parse("2006-01-02", b)
	return ta.Sub(tb).Abs()
}

// moveFileToLocation moves a file into the library at YEAR/<location>, where
// location is "country/city" and YEAR comes from when, the file's own date (so a
// proximity match across New Year lands in the right year).
func (ses *session) moveFileToLocation(sourcePath, destBasePath, location string, when time.Time, dryRun bool) error {
	locationParts := strings.Split(location, "/")
	if len(locationParts) != 2 {
		return fmt.Errorf("invalid location %q", location)
	}
	country, city := canonicalPlace(locationParts[0], locationParts[1])

	newFilename := generateFilenameWithTime(sourcePath, when, city)
	destDir := libraryDir(destBasePath, when.Format("2006"), country, city, ses.isVideoFile(sourcePath))

	return ses.reportPlacement(sourcePath, destDir, newFilename, dryRun)
}

// captureTimeOn returns the time to use in a file's new name when it is placed
// on date (YYYY-MM-DD): the photo's own capture time when that falls on the
// same day, else a time of day in the filename on that date
// (20240620_101500.jpg), otherwise midnight (named YYYY-MM-DD-0000).
func (ses *session) captureTimeOn(path, date string) (time.Time, error) {
	when, _, err := ses.captureMomentOn(path, date)
	return when, err
}

// captureMomentOn is captureTimeOn, also reporting whether the time of day is
// known (timed) rather than a midnight placeholder. The result is in UTC with
// the clock reading as recorded, so it can be compared with other files' times.
func (ses *session) captureMomentOn(path, date string) (when time.Time, timed bool, err error) {
	day, err := time.Parse("2006-01-02", date)
	if err != nil {
		return time.Time{}, false, fmt.Errorf("invalid date %q: %v", date, err)
	}
	if meta := ses.readMediaMeta(path); meta.DateErr == nil && meta.Date.Format("2006-01-02") == date {
		d := meta.Date
		when = time.Date(d.Year(), d.Month(), d.Day(), d.Hour(), d.Minute(), d.Second(), 0, time.UTC)
		return when, !when.Equal(day), nil
	}
	if t, ok := filenameTimeOn(filepath.Base(path), day); ok {
		return t, true, nil
	}
	if t, ok := libraryNameTime(filepath.Base(path), date); ok {
		return t, true, nil
	}
	return day, false, nil
}

// libraryName matches the start of a YYYY-MM-DD-HHMM[-city] name, as
// generateFilenameWithTime writes it.
var libraryName = regexp.MustCompile(`^(\d{4}-\d{2}-\d{2})-(\d{4})(?:\D|$)`)

// ownName matches a whole YYYY-MM-DD-HHMM-city[-N] name, this tool's format.
var ownName = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}-\d{4}-\D+(?:-\d+)?$`)

// isOwnName reports whether filename looks like one this tool wrote. The city
// in such a name may be an earlier run's guess, not something a person typed.
func isOwnName(filename string) bool {
	return ownName.MatchString(strings.TrimSuffix(filename, filepath.Ext(filename)))
}

// libraryNameTime returns the time in a library-style filename dated date.
// 0000 stands for an unknown time of day, so it doesn't count.
func libraryNameTime(name, date string) (time.Time, bool) {
	m := libraryName.FindStringSubmatch(name)
	if m == nil || m[1] != date || m[2] == "0000" {
		return time.Time{}, false
	}
	t, err := time.Parse("2006-01-02 1504", m[1]+" "+m[2])
	return t, err == nil
}

// filenameDateTime matches a date followed by a time with seconds, as phones
// and cameras name files: 20240620_101500, PXL_20240620_101500123,
// 2024-06-20 10.15.00, "Screenshot 2024-06-20 at 10.15.00".
var filenameDateTime = regexp.MustCompile(`(?:^|\D)(\d{4})-?(\d{2})-?(\d{2})(?:[ _T-]| at )?(\d{2})[.:-]?(\d{2})[.:-]?(\d{2})`)

// filenameTimeOn returns day at the time of day written in name, if name
// carries a date-and-time that falls on day.
func filenameTimeOn(name string, day time.Time) (time.Time, bool) {
	for _, m := range filenameDateTime.FindAllStringSubmatch(name, -1) {
		t, err := time.Parse("20060102150405", m[1]+m[2]+m[3]+m[4]+m[5]+m[6])
		if err != nil || t.Format("2006-01-02") != day.Format("2006-01-02") {
			continue
		}
		return t, true
	}
	return time.Time{}, false
}

// reportPlacement places a file with placeFile and prints the outcome in the
// format shared by the sequential passes.
func (ses *session) reportPlacement(sourcePath, destDir, newFilename string, dryRun bool) error {
	kind := "Photo"
	icon := "📷"
	if ses.isVideoFile(sourcePath) {
		kind, icon = "Video", "🎥"
	}
	dry := ""
	if dryRun {
		dry = "[DRY RUN] "
	}
	if !ses.quietMode {
		outf("%s %sProcessing %s file: %s\n", icon, dry, strings.ToLower(kind), filepath.Base(sourcePath))
	}

	finalPath, outcome, err := ses.placeFile(sourcePath, destDir, newFilename, dryRun)
	if err != nil {
		return err
	}
	if ses.quietMode {
		outf("%s", ses.placementLine(sourcePath, finalPath, outcome))
		return nil
	}
	switch outcome {
	case placeInPlace:
		outf("⏭️  %sAlready in place: %s\n", dry, finalPath)
	case placeAlreadyPresent:
		outf("⏭️  %sAlready in library: %s\n", dry, finalPath)
	default:
		if dryRun {
			outf("✅ [DRY RUN] %s would be moved to: %s\n", kind, finalPath)
		} else {
			outf("✅ %s moved to: %s\n", kind, finalPath)
		}
	}
	return nil
}
