package main

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// mediaMeta is the subset of metadata the organizer needs from a file.
type mediaMeta struct {
	Lat, Lon float64
	HasGPS   bool
	GPSErr   error // why HasGPS is false
	Date     time.Time
	DateErr  error // why Date is zero
	ReadErr  error // exiftool itself failed, so nothing is known about the file
	// IsScreenshot is true for images iOS tagged as screenshots
	// (EXIF UserComment "Screenshot").
	IsScreenshot bool
}

// readMediaMeta reads GPS and capture date in a single exiftool invocation
// (previously two processes per file, which dominated run time).
//
// -api QuickTimeUTC makes exiftool treat QuickTime (MOV/MP4) timestamps as UTC,
// as the spec requires, and convert them to local time; without it video
// dates were off by the local UTC offset. That local time is this computer's,
// not that of the place where the video was filmed, so parseExifDate prefers
// CreationDate, which iPhones write with the local time and offset.
func (ses *session) readMediaMeta(path string) mediaMeta {
	if m, ok := ses.prefetchedMeta(path); ok {
		return m
	}
	args := append([]string{"-j", "-n"}, mediaMetaTags...)
	out, err := toolOutput(toolLimit, "exiftool", append(args, cliPathArg(ses.realPath(path)))...) // stdout only: stderr warnings must not corrupt parsing

	// exiftool also fails for a damaged or empty file, but still prints a record.
	var records []map[string]interface{}
	if jsonErr := json.Unmarshal(out, &records); jsonErr != nil || len(records) == 0 {
		e := fmt.Errorf("exiftool failed: %w", cmp.Or(err, jsonErr, errors.New("it printed nothing")))
		return mediaMeta{GPSErr: e, DateErr: e, ReadErr: e}
	}
	return parseMediaMeta(records[0])
}

// mediaMetaTags are the exiftool options that read what mediaMeta needs.
var mediaMetaTags = []string{
	"-api", "QuickTimeUTC",
	"-GPSLatitude", "-GPSLongitude",
	"-DateTimeOriginal", "-CreationDate", "-CreateDate", "-DateTime",
	"-UserComment",
}

func parseMediaMeta(rec map[string]interface{}) mediaMeta {
	var m mediaMeta
	m.Lat, m.Lon, m.GPSErr = parseGPS(rec)
	m.HasGPS = m.GPSErr == nil
	m.Date, m.DateErr = parseExifDate(rec)
	m.IsScreenshot = isScreenshotComment(rec["UserComment"])
	return m
}

// isScreenshotComment reports whether an EXIF UserComment value is the marker
// iOS writes on screenshots.
func isScreenshotComment(v interface{}) bool {
	s, ok := v.(string)
	return ok && strings.EqualFold(strings.TrimSpace(s), "Screenshot")
}

func parseGPS(rec map[string]interface{}) (float64, float64, error) {
	lat, okLat := jsonFloat(rec["GPSLatitude"])
	lon, okLon := jsonFloat(rec["GPSLongitude"])
	if !okLat || !okLon {
		return 0, 0, errors.New("no GPS data found")
	}
	if lat < -90 || lat > 90 {
		return 0, 0, fmt.Errorf("latitude %f out of valid range [-90, 90]", lat)
	}
	if lon < -180 || lon > 180 {
		return 0, 0, fmt.Errorf("longitude %f out of valid range [-180, 180]", lon)
	}
	// (0,0) is what many cameras write for "no fix"; it is in the Atlantic and
	// would otherwise produce bogus location folders.
	if lat == 0 && lon == 0 {
		return 0, 0, errors.New("GPS coordinates are 0,0 (no fix)")
	}
	return lat, lon, nil
}

func jsonFloat(v interface{}) (float64, bool) {
	switch t := v.(type) {
	case float64:
		return t, true
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(t), 64)
		return f, err == nil
	}
	return 0, false
}

// exiftoolRecords reads tags from many files with one exiftool run and returns
// the records by path. Files that exiftool can't read are missing.
func (ses *session) exiftoolRecords(tags, paths []string) map[string]map[string]interface{} {
	args := append([]string{"-j", "-n", "-q"}, tags...)
	byArg := make(map[string]string, len(paths))
	for _, p := range paths {
		arg := cliPathArg(ses.realPath(p))
		byArg[arg] = p
		args = append(args, arg)
	}
	// exiftool exits non-zero if any one file is unreadable but still reports
	// the rest, so its output is what counts.
	out, _ := toolOutput(toolBulkLimit, "exiftool", args...)
	var records []map[string]interface{}
	if json.Unmarshal(out, &records) != nil {
		return nil
	}
	found := make(map[string]map[string]interface{}, len(records))
	for _, rec := range records {
		src, _ := rec["SourceFile"].(string)
		if p, ok := byArg[src]; ok && rec["Error"] == nil {
			found[p] = rec
		}
	}
	return found
}

// filesWithGPS returns which files have usable GPS coordinates. Files that
// can't be read count as having none.
func (ses *session) filesWithGPS(paths []string) map[string]bool {
	found := make(map[string]bool)
	for len(paths) > 0 {
		n := min(200, len(paths))
		for p, rec := range ses.exiftoolRecords([]string{"-GPSLatitude", "-GPSLongitude"}, paths[:n]) {
			if _, _, err := parseGPS(rec); err == nil {
				found[p] = true
			}
		}
		paths = paths[n:]
	}
	return found
}
