package main

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// sightingsOn adds one timed library file per HHMM in times.
func sightingsOn(t *testing.T, db *DateLocationDB, date, location, times string) {
	t.Helper()
	for _, hhmm := range strings.Fields(times) {
		db.byDate[date] = append(db.byDate[date], sighting{
			path: location + "/" + date + "-" + hhmm, location: location, when: at(t, date, hhmm), timed: true,
		})
	}
}

func at(t *testing.T, date, hhmm string) time.Time {
	t.Helper()
	when, err := time.Parse("2006-01-02 1504", date+" "+hhmm)
	if err != nil {
		t.Fatal(err)
	}
	return when
}

// allGPS stands in for exiftool: every file has coordinates.
func allGPS(paths []string) map[string]bool {
	m := make(map[string]bool)
	for _, p := range paths {
		m[p] = true
	}
	return m
}

func TestDateMatchFollowsATravelDay(t *testing.T) {
	ses := newSession()
	// Regression: a day kept only its alphabetically first place. On a train
	// journey, one photo taken on the way pulled in every photo without GPS.
	const day = "2024-06-01"
	db := ses.NewDateLocationDB()
	db.withGPS = allGPS
	sightingsOn(t, db, day, "france/dijon", "1100")
	sightingsOn(t, db, day, "france/lyon", "1300 1330 1400 1400 1500 1600 1700 1800 1900 2000 2100")
	sightingsOn(t, db, day, "france/macon", "1200 1200")
	sightingsOn(t, db, day, "france/paris", "0800 0815 0830 0900")

	for want, times := range map[string]string{
		"france/paris": "0730 0805 0820 0845 0930",
		"france/lyon":  "1245 1300 1310 1405 1405 1550 1725 1830 2010 2200",
	} {
		for _, hhmm := range strings.Fields(times) {
			if got, _, _ := db.locate(at(t, day, hhmm), true); got != want {
				t.Errorf("%s -> %q, want %s", hhmm, got, want)
			}
		}
	}
	// No time of day: the place with the most photos, not the first by name.
	if got, _, _ := db.locate(at(t, day, "0000"), false); got != "france/lyon" {
		t.Errorf("untimed -> %q, want france/lyon", got)
	}
}

func TestDateMatchNearbyDays(t *testing.T) {
	ses := newSession()
	db := ses.NewDateLocationDB()
	db.withGPS = allGPS
	sightingsOn(t, db, "2024-06-01", "france/paris", "0900 2200")
	sightingsOn(t, db, "2024-06-03", "spain/palma", "2000 2100")

	for _, c := range []struct {
		name, date, hhmm string
		timed            bool
		want             string
	}{
		{"closest is the evening before", "2024-06-02", "0800", true, "france/paris"},
		{"closest is the next evening", "2024-06-02", "2300", true, "spain/palma"},
		{"same day beats a closer photo from another day", "2024-06-03", "0100", true, "spain/palma"},
		{"untimed, equally near days: the earlier one", "2024-06-02", "0000", false, "france/paris"},
		{"untimed, nearest day", "2024-06-05", "0000", false, "spain/palma"},
		{"three days away", "2024-06-06", "1200", true, "spain/palma"},
		{"four days away", "2024-06-07", "1200", true, ""},
	} {
		if got, _, found := db.locate(at(t, c.date, c.hhmm), c.timed); got != c.want || found != (c.want != "") {
			t.Errorf("%s: got %q (found %v), want %q", c.name, got, found, c.want)
		}
	}
}

func TestLibraryNameTime(t *testing.T) {
	for name, want := range map[string]string{
		"2024-06-01-0930-paris.jpg": "0930",
		"2024-06-01-0930.jpg":       "0930",
		"2024-06-01-0000-paris.jpg": "", // unknown time
		"2024-06-01-2599-paris.jpg": "",
		"2024-06-01-09301.jpg":      "",
		"2024-06-02-0930-paris.jpg": "", // another day
		"IMG_0930.jpg":              "",
	} {
		got, ok := libraryNameTime(name, "2024-06-01")
		if ok != (want != "") || (ok && got.Format("1504") != want) {
			t.Errorf("libraryNameTime(%q) = %v, %v; want %q", name, got, ok, want)
		}
	}
}

func TestDateMatchTrustsGPSOverEarlierGuesses(t *testing.T) {
	ses := newSession()
	requireExiftoolForTest(t)
	ses.quietMode = true
	t.Cleanup(func() { ses.quietMode = false })

	lib := t.TempDir()
	staging := noGPSDir(lib)
	france := filepath.Join(lib, "2024", "france")
	writeTestJPEG(t, filepath.Join(france, "paris", "2024-06-01-0700-paris.jpg"), 10, 48.86, 2.34, "2024:06:01 07:00:00")
	writeTestJPEG(t, filepath.Join(france, "dijon", "2024-06-01-0849-dijon.jpg"), 20, 47.32, 5.04, "2024:06:01 08:49:00")
	writeTestJPEG(t, filepath.Join(france, "lyon", "2024-06-01-0946-lyon.jpg"), 30, 45.75, 4.85, "2024:06:01 09:46:00")
	// Filed in the wrong place by an earlier version: no GPS, so not evidence.
	writeTestJPEG(t, filepath.Join(france, "dijon", "2024-06-01-1300-dijon.jpg"), 40, 0, 0, "2024:06:01 13:00:00")

	writeTestJPEG(t, filepath.Join(staging, "IMG_1.jpg"), 50, 0, 0, "2024:06:01 06:36:00")
	writeTestJPEG(t, filepath.Join(staging, "IMG_2.jpg"), 60, 0, 0, "2024:06:01 13:01:00")
	writeTestJPEG(t, filepath.Join(staging, "IMG_3.jpg"), 70, 0, 0, "2024:06:01 08:50:00")

	if err := ses.processDateTimeMatching(staging, lib, false, false); err != nil {
		t.Fatal(err)
	}
	mustExist(t, filepath.Join(france, "paris", "2024-06-01-0636-paris.jpg"))
	mustExist(t, filepath.Join(france, "lyon", "2024-06-01-1301-lyon.jpg"))
	mustExist(t, filepath.Join(france, "dijon", "2024-06-01-0850-dijon.jpg"))
}

func TestIsOwnName(t *testing.T) {
	for name, want := range map[string]bool{
		"2024-04-08-1205-kyoto.jpg":        true,
		"2024-04-08-0000-kyoto-12.JPG":     true,
		"2024-04-08-1205-new-york-2.HEIC":  true,
		"2024-04-08-1205.jpg":              false, // no city
		"2020-01-15-brighton-2.jpg":        false, // typed by a person
		"2024-04-08-beach-kyoto-japan.jpg": false,
		"IMG_1205.jpg":                     false,
	} {
		if got := isOwnName(name); got != want {
			t.Errorf("isOwnName(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestResortCorrectsEarlierGuesses(t *testing.T) {
	ses := newSession()
	// Regression: sorting an already sorted folder again trusted the city in
	// each filename, so an earlier wrong guess was repeated for good.
	requireExiftoolForTest(t)
	oldOffline, oldNonInteractive := ses.offlineGeocoding, ses.nonInteractive
	ses.offlineGeocoding, ses.nonInteractive = true, true
	t.Cleanup(func() { ses.offlineGeocoding, ses.nonInteractive = oldOffline, oldNonInteractive })
	t.Setenv("GOPHOTO_LOCATIONS_DB", filepath.Join(t.TempDir(), "locations.json"))

	src, lib := t.TempDir(), t.TempDir()
	photo := func(name string, shade uint8, lat, lon float64, clock string) {
		writeTestJPEG(t, filepath.Join(src, name), shade, lat, lon, "2024:04:07 "+clock)
	}
	photo("IMG_1.jpg", 10, 34.65, 135.5, "12:00:00") // Osaka
	photo("IMG_2.jpg", 30, 35.0, 135.76, "22:00:00") // Kyoto
	photo("2024-04-07-1205-kyoto.jpg", 50, 0, 0, "12:05:00")
	photo("2024-04-07-0000-kyoto-1.jpg", 70, 0, 0, "12:07:00")
	photo("2024-04-07-0830-kyoto.jpg", 90, 0, 0, "08:30:00")
	photo("2024-04-07-beach-kyoto-japan.jpg", 110, 0, 0, "12:06:00")

	if err := ses.runSort(src, lib, 2, false, true, false); err != nil {
		t.Fatal(err)
	}
	japan := filepath.Join(lib, "2024", "japan")
	mustExist(t, filepath.Join(japan, "osaka", "2024-04-07-1205-osaka.jpg")) // GPS photo 5 minutes away
	mustExist(t, filepath.Join(japan, "osaka", "2024-04-07-1207-osaka.jpg")) // and its real time in the name
	mustExist(t, filepath.Join(japan, "kyoto", "2024-04-07-0830-kyoto.jpg")) // no GPS photo within two hours
	mustExist(t, filepath.Join(japan, "kyoto", "2024-04-07-1206-kyoto.jpg")) // a person's own naming is kept
}
