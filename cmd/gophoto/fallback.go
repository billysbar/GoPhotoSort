package main

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"
)

// processFallbackOrganization is pass 4 of `sort`, the last resort: files are
// placed by date alone into YEAR/Month, without prompting, since there is no
// GPS or place name to base an answer on.
func (ses *session) processFallbackOrganization(sourcePath, destPath string, dryRun bool, showProgress bool) error {
	ses.verbosef("📅 Fallback Organization Mode\n")
	ses.verbosef("🔍 Source: %s\n", sourcePath)
	ses.verbosef("📁 Destination: %s\n", destPath)

	outln()

	// Process files in source path
	ses.verbosef("🔄 Processing files for fallback organization...\n")
	return ses.processFilesWithFallbackOrganization(sourcePath, destPath, dryRun, showProgress)
}

// processFilesWithFallbackOrganization processes source files using fallback year/month organization
func (ses *session) processFilesWithFallbackOrganization(sourcePath, destPath string, dryRun bool, showProgress bool) error {
	processedCount := 0
	videoCount := 0
	photoCount := 0
	unmatchedFiles := []string{}

	filesToProcess, walked, err := ses.mediaFilesUnder(sourcePath, nil)
	if err != nil {
		return err
	}

	failures := newFileFailures("date-only")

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

		// Parse the date to extract year and month
		dateParts := strings.Split(date, "-")
		if len(dateParts) >= 3 {
			year := dateParts[0]
			monthNum := dateParts[1]
			monthName := getMonthName(monthNum)

			// Create fallback location as YYYY/MonthName
			location := fmt.Sprintf("%s/%s", year, monthName)

			ses.verbosef("📅 File: %s -> Date: %s -> Location: %s\n", filepath.Base(path), date, location)

			// Move file to its date-only location (YEAR/Month)
			when, err := ses.captureTimeOn(path, date)
			if err != nil {
				failures.add(path, err)
				continue
			}
			if err := ses.moveFileToFallbackAt(path, destPath, location, when, "", "", dryRun); err != nil {
				failures.add(path, err)
				continue
			}

			processedCount++
			if ses.isVideoFile(path) {
				videoCount++
			} else {
				photoCount++
			}
		} else {
			// If we can't parse the date properly, add to unmatched
			unmatchedFiles = append(unmatchedFiles, path)
			continue
		}
	}

	// Summary
	if !ses.quietMode {
		outf("\n📊 Fallback Processing Summary:\n")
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

// getMonthName converts a month number (01-12) to full English month name
func getMonthName(monthNum string) string {
	months := map[string]string{
		"01": "January", "02": "February", "03": "March", "04": "April",
		"05": "May", "06": "June", "07": "July", "08": "August",
		"09": "September", "10": "October", "11": "November", "12": "December",
	}
	if name, exists := months[monthNum]; exists {
		return name
	}
	return "Unknown"
}

// moveFileToFallbackAt places a file by date. With a country/city (from a
// prompt) it goes to YEAR/COUNTRY/CITY; without one it goes to the date-only
// location YEAR/Month. The time of parsedDate becomes the HHMM in the name.
func (ses *session) moveFileToFallbackAt(sourcePath, destBasePath, location string, parsedDate time.Time, country, city string, dryRun bool) error {
	if country != "" && city != "" {
		country, city = canonicalPlace(country, city)
	}
	newFilename := generateFilenameWithTime(sourcePath, parsedDate, city)

	var destDir string
	if country != "" && city != "" {
		destDir = libraryDir(destBasePath, parsedDate.Format("2006"), country, city, ses.isVideoFile(sourcePath))
	} else if ses.isVideoFile(sourcePath) {
		destDir = filepath.Join(destBasePath, "VIDEO-FILES", filepath.FromSlash(location))
	} else {
		destDir = filepath.Join(destBasePath, filepath.FromSlash(location))
	}

	return ses.reportPlacement(sourcePath, destDir, newFilename, dryRun)
}

// minCaptureYear is the earliest year a stored capture date is trusted. Exif
// dates from 1995; earlier values are clock-never-set defaults (cameras reset
// to 1980-01-01 00:00), not when the photo was taken.
const minCaptureYear = 1995

// plausibleCaptureDate reports whether a metadata capture date can be used to
// file a photo: not a reset-clock default and not in the future.
func plausibleCaptureDate(t time.Time) bool {
	return t.Year() >= minCaptureYear && !t.After(time.Now().AddDate(0, 0, 1))
}
