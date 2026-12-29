package main

import (
	"bufio"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func mustWrite(t *testing.T, path, content string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
	return path
}

func mustExist(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Stat(path); err != nil {
		t.Errorf("expected %s to exist: %v", path, err)
	}
}

func mustNotExist(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Stat(path); err == nil {
		t.Errorf("expected %s to be gone", path)
	}
}

// --- placement ---------------------------------------------------------------

func TestPlaceFileSameFileIsNeverDeleted(t *testing.T) {
	ses := newSession()
	// Regression: re-sorting a library in place used to hash a file against
	// itself, decide it was "already present" and delete the only copy.
	dir := t.TempDir()
	lib := mustWrite(t, filepath.Join(dir, "2024-06-01-1000-palma.jpg"), "photo")

	final, outcome, err := ses.placeFile(lib, dir, "2024-06-01-1000-palma.jpg", false)
	if err != nil {
		t.Fatal(err)
	}
	if outcome != placeInPlace || final != lib {
		t.Errorf("outcome=%v final=%s, want placeInPlace at %s", outcome, final, lib)
	}
	mustExist(t, lib)
}

func TestPlaceFileSameFileWithCounterSuffix(t *testing.T) {
	ses := newSession()
	// The -1 copy is found via the counter loop after the base name (different
	// content); it must still be recognised as itself.
	dir := t.TempDir()
	mustWrite(t, filepath.Join(dir, "a.jpg"), "original")
	dup := mustWrite(t, filepath.Join(dir, "a-1.jpg"), "different")

	_, outcome, err := ses.placeFile(dup, dir, "a.jpg", false)
	if err != nil {
		t.Fatal(err)
	}
	if outcome != placeInPlace {
		t.Errorf("outcome=%v, want placeInPlace", outcome)
	}
	mustExist(t, dup)
}

func TestPlaceFileIdenticalCopyRemovesOnlySource(t *testing.T) {
	ses := newSession()
	src := mustWrite(t, filepath.Join(t.TempDir(), "IMG_1.jpg"), "same")
	lib := t.TempDir()
	existing := mustWrite(t, filepath.Join(lib, "photo.jpg"), "same")

	_, outcome, err := ses.placeFile(src, lib, "photo.jpg", false)
	if err != nil {
		t.Fatal(err)
	}
	if outcome != placeAlreadyPresent {
		t.Errorf("outcome=%v, want placeAlreadyPresent", outcome)
	}
	mustNotExist(t, src)
	mustExist(t, existing)
}

func TestPlaceFileDryRunTouchesNothing(t *testing.T) {
	ses := newSession()
	src := mustWrite(t, filepath.Join(t.TempDir(), "IMG_1.jpg"), "same")
	lib := t.TempDir()
	mustWrite(t, filepath.Join(lib, "photo.jpg"), "same")
	if _, _, err := ses.placeFile(src, lib, "photo.jpg", true); err != nil {
		t.Fatal(err)
	}
	mustExist(t, src)
}

func TestPlaceFileNeverOverwrites(t *testing.T) {
	ses := newSession()
	src := mustWrite(t, filepath.Join(t.TempDir(), "new.jpg"), "new-content")
	lib := t.TempDir()
	existing := mustWrite(t, filepath.Join(lib, "photo.jpg"), "existing-content")

	final, outcome, err := ses.placeFile(src, filepath.Join(lib), "photo.jpg", false)
	if err != nil {
		t.Fatal(err)
	}
	if outcome != placeMoved || filepath.Base(final) != "photo-1.jpg" {
		t.Errorf("got %s (%v), want photo-1.jpg", final, outcome)
	}
	if b, _ := os.ReadFile(existing); string(b) != "existing-content" {
		t.Error("existing file was modified")
	}
}

func TestSafeFileMoveRefusesOverwrite(t *testing.T) {
	ses := newSession()
	dir := t.TempDir()
	src := mustWrite(t, filepath.Join(dir, "a.jpg"), "a")
	dst := mustWrite(t, filepath.Join(dir, "b.jpg"), "b")
	if err := ses.safeFileMove(src, dst); err == nil {
		t.Fatal("expected an error when destination exists")
	}
	if b, _ := os.ReadFile(dst); string(b) != "b" {
		t.Error("destination was overwritten")
	}
	mustExist(t, src)
}

func TestCopyFileAtomic(t *testing.T) {
	dir := t.TempDir()
	src := mustWrite(t, filepath.Join(dir, "src.jpg"), "payload")
	mtime := time.Date(2019, 3, 2, 10, 0, 0, 0, time.UTC)
	if err := os.Chtimes(src, mtime, mtime); err != nil {
		t.Fatal(err)
	}
	dstDir := t.TempDir()
	dst := filepath.Join(dstDir, "dst.jpg")

	if err := copyFileAtomic(src, dst); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(dst); string(b) != "payload" {
		t.Errorf("content = %q", b)
	}
	if info, _ := os.Stat(dst); !info.ModTime().Equal(mtime) {
		t.Errorf("mtime = %v, want %v", info.ModTime(), mtime)
	}
	entries, _ := os.ReadDir(dstDir)
	if len(entries) != 1 {
		t.Errorf("temp file left behind: %v", entries)
	}
	if err := copyFileAtomic(src, dst); err == nil {
		t.Error("second copy should refuse to overwrite")
	}
}

// --- source/destination validation -----------------------------------------

func TestValidateSourceDest(t *testing.T) {
	dir := t.TempDir()
	if err := validateSourceDest(dir, dir); err == nil {
		t.Error("identical source and destination must be rejected")
	}
	if err := validateSourceDest(dir, filepath.Join(dir, "Sorted")); err != nil {
		t.Errorf("destination inside source should be allowed (and skipped): %v", err)
	}
}

// --- empty-directory cleanup -------------------------------------------------

func TestCleanupNeverDeletesNonMediaFiles(t *testing.T) {
	ses := newSession()
	// Regression: directories without recognised media used to have every file
	// deleted (sidecars, RAW formats, documents).
	base := t.TempDir()
	keep := []string{
		mustWrite(t, filepath.Join(base, "DCIM", "100CANON", "IMG_0001.xmp"), "edits"),
		mustWrite(t, filepath.Join(base, "DCIM", "100CANON", "IMG_0001.aae"), "edits"),
		mustWrite(t, filepath.Join(base, "taxes", "2024", "return.pdf"), "pdf"),
		mustWrite(t, filepath.Join(base, "clips", "home.mpg"), "video"),
	}
	mustWrite(t, filepath.Join(base, "junk-only", ".DS_Store"), "x")
	mustWrite(t, filepath.Join(base, "junk-only", "._IMG_1.jpg"), "x")
	mustWrite(t, filepath.Join(base, "stale", partialPrefix+"123"+partialSuffix), "x")
	os.MkdirAll(filepath.Join(base, "empty", "nested", "deeper"), 0755)

	if err := ses.cleanupEmptyDirectories(base, false); err != nil {
		t.Fatal(err)
	}
	for _, f := range keep {
		mustExist(t, f)
	}
	mustNotExist(t, filepath.Join(base, "junk-only"))
	mustNotExist(t, filepath.Join(base, "stale"))
	mustNotExist(t, filepath.Join(base, "empty"))
	mustExist(t, base)
}

func TestCleanupPreviewChangesNothing(t *testing.T) {
	ses := newSession()
	base := t.TempDir()
	os.MkdirAll(filepath.Join(base, "empty"), 0755)
	if err := ses.cleanupEmptyDirectories(base, true); err != nil {
		t.Fatal(err)
	}
	mustExist(t, filepath.Join(base, "empty"))
}

// --- date matching -----------------------------------------------------------

func TestExtractDateLocationFromPathCanonicalOnly(t *testing.T) {
	lib := "/lib"
	cases := []struct {
		path, wantLoc string
		ok            bool
	}{
		{"/lib/2019/spain/palma/2019-03-02-1000-palma.jpg", "spain/palma", true},
		{"/lib/VIDEO-FILES/2019/spain/palma/2019-03-02-1000-palma.mov", "spain/palma", true},
		{"/lib/2019/March/2019-03-02-0000.jpg", "", false},             // date-only fallback
		{"/lib/2019-03-02-0000.jpg", "", false},                        // library root
		{"/lib/misc/holiday/stuff/2019-03-02-0000.jpg", "", false},     // not a year folder
		{"/lib/2019/spain/palma/extra/2019-03-02-1000.jpg", "", false}, // too deep
	}
	for _, c := range cases {
		_, loc, err := extractDateLocationFromPath(c.path, lib)
		if c.ok && (err != nil || loc != c.wantLoc) {
			t.Errorf("%s: loc=%q err=%v, want %q", c.path, loc, err, c.wantLoc)
		}
		if !c.ok && !errors.Is(err, errNotCanonicalPlacement) {
			t.Errorf("%s: want errNotCanonicalPlacement, got loc=%q err=%v", c.path, loc, err)
		}
	}
}

func TestYearNamedLibraryKeepsYearLevel(t *testing.T) {
	// Regression: a library named after a year (".../2024") left out the
	// year level for that year only, so other years nested as 2024/2023/...
	// The layout is now YEAR/COUNTRY/CITY everywhere.
	lib := "/photos/2024"
	for _, year := range []string{"2023", "2024"} {
		want := filepath.Join(lib, year, "spain", "palma")
		if got := libraryDir(lib, year, "spain", "palma", false); got != want {
			t.Errorf("libraryDir(%s, %s) = %s, want %s", lib, year, got, want)
		}
	}
	// Date matching reads the same layout back.
	if _, loc, err := extractDateLocationFromPath("/photos/2024/2024/spain/palma/2024-03-02-1000-palma.jpg", lib); err != nil || loc != "spain/palma" {
		t.Errorf("YEAR/COUNTRY/CITY under a year-named library: loc=%q err=%v", loc, err)
	}
	// Two levels are not a placement, whatever the library is called.
	for _, base := range []string{"/lib", lib} {
		if _, _, err := extractDateLocationFromPath(base+"/spain/palma/2024-03-02-1000.jpg", base); !errors.Is(err, errNotCanonicalPlacement) {
			t.Errorf("%s: two levels: got %v", base, err)
		}
	}
}

func TestBuildDateLocationDBIgnoresFallbackAndStaging(t *testing.T) {
	ses := newSession()
	// Regression: YEAR/Month folders sort before YEAR/country lexically, so they
	// used to shadow the real location for that date.
	lib := t.TempDir()
	mustWrite(t, filepath.Join(lib, "2019", "March", "2019-03-02-0000.jpg"), "a")
	mustWrite(t, filepath.Join(lib, "2019", "spain", "palma", "2019-03-02-1000-palma.jpg"), "b")
	mustWrite(t, filepath.Join(lib, noGPSDirName, "2019", "x", "y", "2019-03-05-0000.jpg"), "c")

	db, err := ses.buildDateLocationDB(lib)
	if err != nil {
		t.Fatal(err)
	}
	if got := db.byDate["2019-03-02"]; len(got) != 1 || got[0].location != "spain/palma" {
		t.Errorf("2019-03-02 -> %+v, want only spain/palma", got)
	}
	if _, ok := db.byDate["2019-03-05"]; ok {
		t.Error("NO-GPS staging content must not be learned from")
	}
}

func TestMoveFileToLocationUsesFileYear(t *testing.T) {
	ses := newSession()
	// A proximity match across New Year must land in the file's own year.
	lib := t.TempDir()
	src := mustWrite(t, filepath.Join(t.TempDir(), "2020-01-01-0930.jpg"), "x")
	if err := ses.moveFileToLocation(src, lib, "spain/palma", time.Date(2020, 1, 1, 9, 30, 0, 0, time.UTC), false); err != nil {
		t.Fatal(err)
	}
	mustExist(t, filepath.Join(lib, "2020", "spain", "palma", "2020-01-01-0930-palma.jpg"))
}

func TestFallbackWithoutLocationUsesYearMonth(t *testing.T) {
	ses := newSession()
	lib := t.TempDir()
	src := mustWrite(t, filepath.Join(t.TempDir(), "2018-10-10-0000.jpg"), "x")
	if err := ses.moveFileToFallbackAt(src, lib, "2018/October", time.Date(2018, 10, 10, 0, 0, 0, 0, time.UTC), "", "", false); err != nil {
		t.Fatal(err)
	}
	mustExist(t, filepath.Join(lib, "2018", "October", "2018-10-10-0000.jpg"))
}

// --- filename location heuristic ---------------------------------------------

func TestFilenameHeuristicRequiresKnownPlace(t *testing.T) {
	known := func(w string) bool { return w == "brighton" }
	if _, _, found := extractLocationFromFilename("Screenshots", "2022", "04", known); found {
		t.Error("a generic folder name must not be treated as a city")
	}
	if _, _, found := extractLocationFromFilename("WhatsApp Images", "2022", "04", known); found {
		t.Error("a generic folder name must not be treated as a city")
	}
	_, city, found := extractLocationFromFilename("trip_brighton_day2.jpg", "2008", "09", known)
	if !found || city != "brighton" {
		t.Errorf("known place: found=%v city=%q", found, city)
	}
}

func TestFilenameHeuristicIgnoresUnknownText(t *testing.T) {
	// Regression: any text after the date prefix was taken as a city, so camera
	// names, counters and descriptions each triggered an interactive prompt.
	known := func(w string) bool { return w == "london" || w == "new-york" || w == "malmö" }
	for _, name := range []string{
		"2020-01-15-1000-15-01-2020-010203 001.jpg",
		"2020-01-15-0900-15-01-2020-DSC00001.JPG",
		"2020-01-15-1100-15-01-2020-Cover.jpg",
		"2020-01-15-1200-15-01-2020-Three red balloons.jpg",
		"20200115140000.HEIC",
	} {
		if c, city, found := extractLocationFromFilename(name, "2000", "01", known); found {
			t.Errorf("%s: detected %s/%s, want no location", name, c, city)
		}
	}

	cases := []struct{ name, wantCountry, wantCity string }{
		{"2020-01-15-1300-15-01-2020-trip london bridge 15012020.jpg", "unknown-country", "london"},
		{"2019-05-01-1200-New York trip.jpg", "unknown-country", "new-york"},
		{"2019-05-01 - Airport & Malmö", "unknown-country", "malmö"},
		{"2024-06-01-1000-palma-spain.jpg", "spain", "palma"}, // explicit city-country
	}
	for _, c := range cases {
		country, city, found := extractLocationFromFilename(c.name, "2024", "06", known)
		if !found || country != c.wantCountry || city != c.wantCity {
			t.Errorf("%s: got %q/%q found=%v, want %q/%q", c.name, country, city, found, c.wantCountry, c.wantCity)
		}
	}
	// The explicit city-country form needs the tool's date-prefixed naming.
	if _, _, found := extractLocationFromFilename("Holiday Spain", "2024", "06", known); found {
		t.Error("undated 'Holiday Spain' must not become city 'holiday'")
	}
}

func TestValidateLocationUsesOfflineTable(t *testing.T) {
	ses := newSession()
	t.Setenv("GOPHOTO_LOCATIONS_DB", filepath.Join(t.TempDir(), "locations.json"))
	ldb, err := NewLocationDB()
	if err != nil {
		t.Fatal(err)
	}
	country, city, needsPrompt := ses.validateLocationWithDB(ldb, "unknown-country", "porto", "x.jpg")
	if needsPrompt || country != "portugal" || city != "porto" {
		t.Errorf("got %q/%q prompt=%v, want portugal/porto without prompt", country, city, needsPrompt)
	}
}

// --- repair ------------------------------------------------------------------

func TestNeedsTimestampFixOnlyMidnight(t *testing.T) {
	cases := []struct {
		name            string
		info            DateTimeInfo
		wantOK, wantFix bool
		wantTime        string
	}{
		{"edited later keeps capture time",
			DateTimeInfo{DateTimeOriginal: "2015:06:01 10:00:00", ModifyDate: "2023:02:01 18:22:00"},
			true, false, "2015-06-01 10:00"},
		{"midnight + same-day modify is fixed",
			DateTimeInfo{DateTimeOriginal: "2015:06:01 00:00:00", ModifyDate: "2015:06:01 14:30:00"},
			true, true, "2015-06-01 14:30"},
		{"midnight + other-day modify is left alone",
			DateTimeInfo{DateTimeOriginal: "2015:06:01 00:00:00", ModifyDate: "2023:02:01 18:22:00"},
			true, false, "2015-06-01 00:00"},
		{"no capture time is not processed",
			DateTimeInfo{ModifyDate: "2023:02:01 18:22:00"},
			false, false, ""},
	}
	for _, c := range cases {
		ok, got, fix := needsTimestampFix(&c.info)
		if ok != c.wantOK || fix != c.wantFix {
			t.Errorf("%s: ok=%v fix=%v, want ok=%v fix=%v", c.name, ok, fix, c.wantOK, c.wantFix)
			continue
		}
		if ok && got.Format("2006-01-02 15:04") != c.wantTime {
			t.Errorf("%s: time=%s, want %s", c.name, got.Format("2006-01-02 15:04"), c.wantTime)
		}
	}
}

func TestRenameWithoutClobber(t *testing.T) {
	ses := newSession()
	dir := t.TempDir()
	existing := mustWrite(t, filepath.Join(dir, "2024-06-01-1000-palma.jpg"), "gps-photo")
	src := mustWrite(t, filepath.Join(dir, "2024-06-01-0000-palma.jpg"), "other-photo")

	got, err := ses.renameWithoutClobber(src, "2024-06-01-1000-palma.jpg")
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(got) != "2024-06-01-1000-palma-1.jpg" {
		t.Errorf("renamed to %s, want -1 suffix", filepath.Base(got))
	}
	if b, _ := os.ReadFile(existing); string(b) != "gps-photo" {
		t.Error("existing photo was overwritten")
	}
}

func TestRenameWithoutClobberSkipsOrphanedBackup(t *testing.T) {
	ses := newSession()
	// Regression: a free name whose "<name>_original" slot held an orphaned
	// backup was used anyway, so `exiftool -restore_original` on the renamed
	// photo restored an unrelated image over it.
	dir := t.TempDir()
	orphan := mustWrite(t, filepath.Join(dir, "2024-06-01-1000-palma.jpg"+exiftoolBackupSuffix), "unrelated-backup")
	src := mustWrite(t, filepath.Join(dir, "IMG_1.jpg"), "photo")
	mustWrite(t, src+exiftoolBackupSuffix, "photo-backup")

	got, err := ses.renameWithoutClobber(src, "2024-06-01-1000-palma.jpg")
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(got) != "2024-06-01-1000-palma-1.jpg" {
		t.Fatalf("renamed to %s, want -1 suffix", filepath.Base(got))
	}
	if b, _ := os.ReadFile(got + exiftoolBackupSuffix); string(b) != "photo-backup" {
		t.Errorf("backup not paired with renamed photo: %q", b)
	}
	if b, _ := os.ReadFile(orphan); string(b) != "unrelated-backup" {
		t.Error("orphaned backup was touched")
	}
	mustNotExist(t, src)
	mustNotExist(t, src+exiftoolBackupSuffix)
}

// --- metadata parsing ----------------------------------------------------------

func TestParseGPSRejectsNullIsland(t *testing.T) {
	if _, _, err := parseGPS(map[string]interface{}{"GPSLatitude": 0.0, "GPSLongitude": 0.0}); err == nil {
		t.Error("0,0 must be treated as no GPS")
	}
	lat, lon, err := parseGPS(map[string]interface{}{"GPSLatitude": 35.6, "GPSLongitude": 139.7})
	if err != nil || lat != 35.6 || lon != 139.7 {
		t.Errorf("valid GPS: %v %v %v", lat, lon, err)
	}
}

func TestParseExifTimestampKeepsWallClock(t *testing.T) {
	// QuickTime dates converted with -api QuickTimeUTC carry an offset; the
	// local wall-clock time is what the photo/video should be filed under.
	got, ok := parseExifTimestamp("2024:12:31 23:30:00+01:00")
	if !ok || got.Format("2006-01-02 15:04") != "2024-12-31 23:30" {
		t.Errorf("got %v ok=%v", got, ok)
	}
	if _, ok := parseExifTimestamp("0000:00:00 00:00:00"); ok {
		t.Error("zero date must be rejected")
	}
}

func TestDecodeNominatimResponse(t *testing.T) {
	resp := func(status int, body string) *http.Response {
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}
	}
	// Nominatim answers 200 + {"error":...} for open sea; that must not become
	// a fake "unknown/location" folder.
	if _, _, err := decodeNominatimResponse(resp(200, `{"error":"Unable to geocode"}`)); !errors.Is(err, errNoAddress) {
		t.Errorf("error body: err=%v, want errNoAddress", err)
	}
	if _, _, err := decodeNominatimResponse(resp(200, `{"address":{}}`)); !errors.Is(err, errNoAddress) {
		t.Errorf("empty address: err=%v, want errNoAddress", err)
	}
	loc, _, err := decodeNominatimResponse(resp(200, `{"address":{"city":"Palma","country":"Spain"}}`))
	if err != nil || loc != (place{"spain", "palma"}) {
		t.Errorf("valid: loc=%q err=%v", loc, err)
	}
	if _, retry, err := decodeNominatimResponse(resp(429, ``)); err == nil || !retry {
		t.Errorf("429 should be a retryable error, got retry=%v err=%v", retry, err)
	}
}

// --- small helpers -------------------------------------------------------------

func TestClampWorkersAndShortHash(t *testing.T) {
	if clampWorkers(0) != 1 || clampWorkers(-3) != 1 || clampWorkers(99) != 16 || clampWorkers(8) != 8 {
		t.Error("clampWorkers bounds")
	}
	if shortHash("") != "" || shortHash("abc") != "abc" || len(shortHash(strings.Repeat("a", 64))) != 16 {
		t.Error("shortHash")
	}
}

func TestCLIPathArg(t *testing.T) {
	if got := cliPathArg("-overwrite_original.jpg"); !strings.HasPrefix(got, ".") {
		t.Errorf("leading dash not neutralised: %s", got)
	}
	if got := cliPathArg("/abs/a.jpg"); got != "/abs/a.jpg" {
		t.Errorf("unexpected change: %s", got)
	}
}

func TestLibraryDirCannotEscape(t *testing.T) {
	lib := t.TempDir()
	for _, c := range [][2]string{{"..", ".."}, {"../../etc", "x"}, {"spain", "../.."}, {"", ""}} {
		dir := libraryDir(lib, "2024", c[0], c[1], false)
		if !isWithin(dir, lib) || dir == lib {
			t.Errorf("libraryDir(%q, %q) = %s escapes %s", c[0], c[1], dir, lib)
		}
	}
	if got := libraryDir(lib, "2024", "spain", "palma", true); got != filepath.Join(lib, "VIDEO-FILES", "2024", "spain", "palma") {
		t.Errorf("video dir = %s", got)
	}
}

func TestLocationSkipIsRememberedForTheRun(t *testing.T) {
	ses := newSession()
	// Regression: "skip" applied to one directory/date group only, so the same
	// unresolvable place was asked about again for every group.
	t.Setenv("GOPHOTO_LOCATIONS_DB", filepath.Join(t.TempDir(), "locations.json"))
	oldNI, oldStdin := ses.nonInteractive, ses.stdin
	ses.nonInteractive = false
	// First answer skips "greece"; if it were asked again, the second answer
	// would place the file under greece/greece.
	ses.stdin = bufio.NewReader(strings.NewReader("skip\ngreece\n\n"))
	t.Cleanup(func() { ses.nonInteractive, ses.stdin = oldNI, oldStdin })

	src, lib := t.TempDir(), t.TempDir()
	a := mustWrite(t, filepath.Join(src, "a", "2020-01-01-1000-greece.jpg"), "one")
	b := mustWrite(t, filepath.Join(src, "b", "2020-01-02-1000-greece.jpg"), "two")

	if err := ses.processOrganizeByLocation(src, lib, false, false); err != nil {
		t.Fatal(err)
	}
	mustExist(t, a)
	mustExist(t, b)
	mustNotExist(t, filepath.Join(lib, "2020", "greece"))
}

func TestSortDateOnlyPassNeverPrompts(t *testing.T) {
	ses := newSession()
	// Regression: in interactive runs the date-only pass asked for a country
	// for every file, and "skip" left the file unplaced in NO-GPS.
	t.Setenv("GOPHOTO_LOCATIONS_DB", filepath.Join(t.TempDir(), "locations.json"))
	oldNI, oldStdin := ses.nonInteractive, ses.stdin
	ses.nonInteractive = false
	ses.stdin = bufio.NewReader(strings.NewReader("")) // any read would fail with EOF
	t.Cleanup(func() { ses.nonInteractive, ses.stdin = oldNI, oldStdin })

	staging, lib := t.TempDir(), t.TempDir()
	src := mustWrite(t, filepath.Join(staging, "2020-01-15-1500-DSCF0001.JPG"), "photo")

	if err := ses.processFallbackOrganization(staging, lib, false, false); err != nil {
		t.Fatal(err)
	}
	mustNotExist(t, src)
	entries, err := os.ReadDir(filepath.Join(lib, "2020", "January"))
	if err != nil || len(entries) != 1 {
		t.Fatalf("want the file in 2020/January, got %v (err %v)", entries, err)
	}
}

func TestAppleDoubleFilesAreNotMedia(t *testing.T) {
	ses := newSession()
	// Regression: "._IMG_1.jpg" metadata stubs on exFAT volumes were sorted as photos.
	for _, p := range []string{"/v/._IMG_1.jpg", "._clip.MOV", "/v/2020/._2020-02-22-1537.heic"} {
		if ses.isMediaFile(p) || ses.isPhotoFile(p) || ses.isVideoFile(p) {
			t.Errorf("%s must not be treated as media", p)
		}
	}
	for _, p := range []string{"/v/IMG_1.jpg", "/v/clip.MOV", "/v/.hidden_but_real.jpg"} {
		if !ses.isMediaFile(p) {
			t.Errorf("%s must be treated as media", p)
		}
	}
}

func TestSortLeavesAppleDoubleFilesAlone(t *testing.T) {
	ses := newSession()
	staging, lib := t.TempDir(), t.TempDir()
	stub := mustWrite(t, filepath.Join(staging, "._2020-01-15-1500-DSCF0001.JPG"), "Mac OS X metadata")

	if err := ses.processFallbackOrganization(staging, lib, false, false); err != nil {
		t.Fatal(err)
	}
	mustExist(t, stub)
	if n := ses.countMediaFiles(lib); n != 0 {
		t.Errorf("library has %d media files, want 0", n)
	}
}

func TestPlaceBeforeACountryName(t *testing.T) {
	known := func(w string) bool {
		return map[string]bool{"palma": true, "nice": true, "london": true, "spain": true, "new-york": true}[w]
	}
	cases := []struct{ name, country, city string }{
		{"2020-01-15-brighton-england.jpg", "england", "brighton"},
		{"2019-05-01-palma-beach-spain.jpg", "spain", "palma"}, // was spain/beach
		{"2019-05-01-summer holiday spain.jpg", "", ""},        // was spain/holiday
		{"2019-05-01-family trip torquay england.jpg", "england", "torquay"},
		{"2019-05-01-milton-keynes-england.jpg", "england", "milton-keynes"}, // asked about
		{"2019-05-01-east riverton england.jpg", "england", "east-riverton"}, // asked about
		{"2019-05-01-three red balloons outside england.jpg", "", ""},
		{"2019-05-01-nice-france.jpg", "france", "nice"},
		{"2019-05-01-1200-nice.jpg", "unknown-country", "nice"},
		{"2019-05-01 a nice sunset.jpg", "", ""},
		{"2019-05-01 nice photo.jpg", "", ""},
		{"2019-05-01 london bridge.jpg", "unknown-country", "london"},
	}
	for _, c := range cases {
		country, city, found := extractLocationFromFilename(c.name, "2019", "05", known)
		if country != c.country || city != c.city || found != (c.city != "") {
			t.Errorf("%s: got %q/%q (%v), want %q/%q", c.name, country, city, found, c.country, c.city)
		}
	}
}

func TestGuessedPlacesAreNeitherSavedNorUsed(t *testing.T) {
	ses := newSession()
	// Regression: "holiday spain" was saved as a city, and from then on every
	// name containing "holiday" was filed under spain/holiday.
	path := filepath.Join(t.TempDir(), "locations.json")
	t.Setenv("GOPHOTO_LOCATIONS_DB", path)
	const saved = `{"holiday":{"city_name":"holiday","country":"spain","user_confirmed":false},
		"torquay":{"city_name":"torquay","country":"england","user_confirmed":true}}`
	mustWrite(t, path, saved)
	ldb, err := NewLocationDB()
	if err != nil {
		t.Fatal(err)
	}
	if ldb.isKnownPlace("holiday") || ldb.isKnownPlace("spain-x") {
		t.Error("a guessed place counts as known")
	}
	if country, _, ask := ses.validateLocationWithDB(ldb, "unknown-country", "torquay", "x.jpg"); country != "england" || ask {
		t.Errorf("confirmed place: %q, prompt %v", country, ask)
	}
	// A country alone must not pick a city the user once named there.
	if _, city, ask := ses.validateLocationWithDB(ldb, "unknown-country", "england", "x.jpg"); city == "torquay" || !ask {
		t.Errorf("england resolved to %q without asking", city)
	}
	if _, _, ask := ses.validateLocationWithDB(ldb, "england", "brighton", "x.jpg"); ask {
		t.Error("a single word before a country should not need a prompt")
	}
	if _, _, ask := ses.validateLocationWithDB(ldb, "england", "milton-keynes", "x.jpg"); !ask {
		t.Error("several unknown words before a country should be asked about")
	}
	if _, ok := ldb.mappings["brighton"]; ok {
		t.Error("an unconfirmed place was saved")
	}

	mustWrite(t, path, "null")
	if ldb, err = NewLocationDB(); err != nil {
		t.Fatal(err)
	}
	if err := ldb.SaveLocationMapping("Torquay", "England"); err != nil {
		t.Error(err)
	}
}

func TestSavedPlacesSurviveAnotherRun(t *testing.T) {
	// Two sorts into different libraries can run at once. Each used to write
	// back everything it had read at its start, without the other's answers.
	ses := newSession()
	dir := t.TempDir()
	path := filepath.Join(dir, "locations.json")
	t.Setenv("GOPHOTO_LOCATIONS_DB", path)
	a, errA := NewLocationDB()
	b, errB := NewLocationDB()
	if errA != nil || errB != nil {
		t.Fatal(errA, errB)
	}
	if err := a.SaveLocationMapping("Torquay", "England"); err != nil {
		t.Fatal(err)
	}
	if err := b.SaveLocationMapping("Whitby", "England"); err != nil {
		t.Fatal(err)
	}
	after, err := NewLocationDB()
	if err != nil {
		t.Fatal(err)
	}
	for _, city := range []string{"torquay", "whitby"} {
		if _, found, _ := after.GetCountryForCity(city); !found {
			t.Errorf("the answer for %s was lost", city)
		}
	}

	// A sort with nothing to save doesn't write the file.
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, before.ModTime(), before.ModTime().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	before, _ = os.Stat(path)
	if err := ses.processOrganizeByLocation(t.TempDir(), t.TempDir(), false, false); err != nil {
		t.Fatal(err)
	}
	if now, err := os.Stat(path); err != nil || !now.ModTime().Equal(before.ModTime()) {
		t.Errorf("the file was written without a new answer (%v)", err)
	}

	// A file damaged since it was read is left for the user to repair.
	mustWrite(t, path, "{not json")
	if err := a.SaveLocationMapping("Hull", "England"); err == nil {
		t.Error("saving to a damaged file reported success")
	}
	if got, _ := os.ReadFile(path); string(got) != "{not json" {
		t.Errorf("the damaged file was overwritten: %q", got)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, partialPrefix+"*")); len(left) > 0 {
		t.Errorf("left behind: %v", left)
	}
}

func TestSavingPlacesKeepsLinkAndPermissions(t *testing.T) {
	dir := t.TempDir()
	real, link := filepath.Join(dir, "dotfiles", "places.json"), filepath.Join(dir, "locations.json")
	mustWrite(t, real, "{}")
	if err := os.Chmod(real, 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, link); err != nil {
		t.Skip("symlinks unsupported:", err)
	}
	t.Setenv("GOPHOTO_LOCATIONS_DB", link)
	ldb, err := NewLocationDB()
	if err != nil {
		t.Fatal(err)
	}
	if err := ldb.SaveLocationMapping("Torquay", "England"); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Errorf("the link was replaced (%v)", err)
	}
	if info, err := os.Stat(real); err != nil || info.Mode().Perm() != 0o640 {
		t.Errorf("permissions changed: %v (%v)", info.Mode(), err)
	}
	if got, _ := os.ReadFile(real); !strings.Contains(string(got), "torquay") {
		t.Errorf("the answer isn't in the linked file: %s", got)
	}
}
