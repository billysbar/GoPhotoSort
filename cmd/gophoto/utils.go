package main

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// parseMonth converts month name strings to month numbers
func parseMonth(monthStr string) (int, error) {
	monthStr = strings.ToLower(monthStr)

	months := map[string]int{
		"january": 1, "jan": 1,
		"february": 2, "feb": 2,
		"march": 3, "mar": 3,
		"april": 4, "apr": 4,
		"may":  5,
		"june": 6, "jun": 6,
		"july": 7, "jul": 7,
		"august": 8, "aug": 8,
		"september": 9, "sep": 9, "sept": 9,
		"october": 10, "oct": 10,
		"november": 11, "nov": 11,
		"december": 12, "dec": 12,
	}

	if month, exists := months[monthStr]; exists {
		return month, nil
	}

	return 0, fmt.Errorf("unknown month: %s", monthStr)
}

// generateFilenameWithTime creates a filename preserving existing hour+minute if
// present. 0000 means the time was unknown, so a time known now replaces it.
func generateFilenameWithTime(originalPath string, date time.Time, city string) string {
	currentFilename := filepath.Base(originalPath)
	ext := filepath.Ext(originalPath)

	// Check if filename already has time component (YYYY-MM-DD-HHMM pattern)
	timePattern := regexp.MustCompile(`^\d{4}-\d{2}-\d{2}-(\d{4})`)
	matches := timePattern.FindStringSubmatch(currentFilename)

	var dateComponent string
	if len(matches) > 1 && matches[1] != "0000" {
		// Preserve a time component already baked into the source filename.
		dateComponent = date.Format("2006-01-02") + "-" + matches[1]
	} else {
		// Always emit the HHMM slot for a uniform YYYY-MM-DD-HHMM name. A real
		// EXIF time (e.g. DateTimeOriginal) is kept for ordering and uniqueness;
		// callers that only know the date pass midnight, which formats as 0000.
		dateComponent = date.Format("2006-01-02-1504")
	}

	if city == "" {
		// Date-only fallback (no location): avoid a trailing dash before the ext.
		return dateComponent + ext
	}
	return fmt.Sprintf("%s-%s%s", dateComponent, city, ext)
}
