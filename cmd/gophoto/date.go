package main

import (
	"errors"
	"strings"
	"time"
)

// exifDateFormats are the timestamp layouts exiftool emits. With
// -api QuickTimeUTC, QuickTime dates carry an offset suffix.
var exifDateFormats = []string{
	"2006:01:02 15:04:05Z07:00",
	"2006:01:02 15:04:05.999999999Z07:00",
	"2006:01:02 15:04:05",
	"2006:01:02 15:04:05.999999999",
	"2006-01-02 15:04:05",
	"2006:01:02",
	"2006-01-02",
}

func parseExifDate(rec map[string]interface{}) (time.Time, error) {
	for _, tag := range []string{"DateTimeOriginal", "CreationDate", "CreateDate", "DateTime"} {
		s, ok := rec[tag].(string)
		if !ok {
			continue
		}
		if t, ok := parseExifTimestamp(s); ok {
			return t, nil
		}
	}
	return time.Time{}, errors.New("could not parse any date from metadata")
}

// parseExifTimestamp parses an exiftool timestamp, keeping the wall-clock time
// in whatever offset the value carries (the local time the photo was taken).
func parseExifTimestamp(s string) (time.Time, bool) {
	s = strings.TrimSpace(s)
	if s == "" || s == "-" || strings.HasPrefix(s, "0000") {
		return time.Time{}, false
	}
	for _, layout := range exifDateFormats {
		if t, err := time.Parse(layout, s); err == nil {
			return time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), t.Second(), 0, time.UTC), true
		}
	}
	return time.Time{}, false
}
