package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// processSummary is the read-only `scan` command: it reports what a folder
// contains and what `sort` would be able to do with it.
func (ses *session) processSummary(sourcePath string) error {
	outf("📋 Source Directory Summary\n")
	outf("🔍 Analyzing: %s\n\n", sourcePath)

	// Counters for different file types and categories
	var totalFiles int
	var totalPhotos int
	var totalVideos int
	var gpsPhotos int
	var gpsVideos int
	var nonGPSPhotos int
	var nonGPSVideos int
	var unsupportedFiles int

	// File extension breakdown
	photoExtCounts := make(map[string]int)
	videoExtCounts := make(map[string]int)
	unsupportedExtensions := make(map[string]int)

	// Date extraction stats
	var filesWithDates int
	var filesWithoutDates int
	dateRanges := make(map[string]int) // YYYY-MM format

	// Directory structure analysis
	subdirs := make(map[string]int) // relative path -> file count

	media, walked, err := ses.mediaFilesUnder(sourcePath, nil)
	if err != nil {
		return fmt.Errorf("failed to analyze directory: %v", err)
	}
	defer ses.prefetchMeta(media, 4)()

	// countDate records the date sort would use for a file without GPS.
	countDate := func(path string) {
		date, err := ses.sortDate(path)
		if err != nil {
			filesWithoutDates++
			return
		}
		filesWithDates++
		dateRanges[date[:7]]++ // YYYY-MM
	}

	walked.print()
	_, err = ses.walkFiles(sourcePath, nil, func(path string, info os.FileInfo) error {
		totalFiles++

		// Get file extension
		ext := strings.ToLower(filepath.Ext(path))

		// Get subdirectory
		relPath, err := filepath.Rel(sourcePath, path)
		if err == nil {
			subDir := filepath.Dir(relPath)
			if subDir == "." {
				subDir = "root"
			}
			subdirs[subDir]++
		}

		// Classify file type
		if ses.isPhotoFile(path) {
			totalPhotos++
			photoExtCounts[ext]++

			// Check for GPS data
			meta := ses.readMediaMeta(path)
			if meta.HasGPS {
				gpsPhotos++
			} else {
				nonGPSPhotos++
			}

			countDate(path)

		} else if ses.isVideoFile(path) {
			totalVideos++
			videoExtCounts[ext]++

			// Check for GPS data
			meta := ses.readMediaMeta(path)
			if meta.HasGPS {
				gpsVideos++
			} else {
				nonGPSVideos++
			}

			countDate(path)

		} else {
			unsupportedFiles++
			unsupportedExtensions[ext]++
		}

		return nil
	})

	if err != nil {
		return fmt.Errorf("failed to analyze directory: %v", err)
	}

	// Display summary
	outf("📊 File Type Summary:\n")
	outf("  📷 Photos: %d\n", totalPhotos)
	outf("  🎥 Videos: %d\n", totalVideos)
	outf("  ❌ Unsupported: %d\n", unsupportedFiles)
	outf("  📁 Total files: %d\n\n", totalFiles)

	outf("🗺️  GPS Processing Status:\n")
	outf("  📷 Photos with GPS: %d (placed by location)\n", gpsPhotos)
	outf("  📷 Photos without GPS: %d (placed by filename or date)\n", nonGPSPhotos)
	outf("  🎥 Videos with GPS: %d (placed by location)\n", gpsVideos)
	outf("  🎥 Videos without GPS: %d (placed by filename or date)\n", nonGPSVideos)
	outf("\n")

	outf("📅 Date Extraction Status:\n")
	outf("  ✅ Files with extractable dates: %d\n", filesWithDates)
	outf("  ❌ Files without extractable dates: %d\n", filesWithoutDates)
	outf("\n")

	if len(dateRanges) > 0 {
		outf("📆 Date Ranges Found:\n")
		for _, yearMonth := range sortedKeys(dateRanges) {
			outf("  %s: %d files\n", yearMonth, dateRanges[yearMonth])
		}
		outf("\n")
	}

	outf("📂 Directory Structure:\n")
	for _, subDir := range sortedKeys(subdirs) {
		count := subdirs[subDir]
		if subDir == "root" {
			outf("  📁 (root): %d files\n", count)
		} else {
			outf("  📁 %s: %d files\n", subDir, count)
		}
	}
	outf("\n")

	if totalPhotos > 0 {
		outf("📷 Photo Extensions:\n")
		for _, ext := range sortedKeys(photoExtCounts) {
			outf("  %s: %d files\n", ext, photoExtCounts[ext])
		}
		outf("\n")
	}

	if totalVideos > 0 {
		outf("🎥 Video Extensions:\n")
		for _, ext := range sortedKeys(videoExtCounts) {
			outf("  %s: %d files\n", ext, videoExtCounts[ext])
		}
		outf("\n")
	}

	if unsupportedFiles > 0 {
		outf("❌ Unsupported Extensions:\n")
		for _, ext := range sortedKeys(unsupportedExtensions) {
			count := unsupportedExtensions[ext]
			if ext == "" {
				outf("  (no extension): %d files\n", count)
			} else {
				outf("  %s: %d files\n", ext, count)
			}
		}
		outf("\n")
	}

	// Recommendations
	outf("💡 Next steps:\n")
	if totalPhotos+totalVideos > 0 {
		outf("  • Preview the sort:  %s sort %q <library> --preview\n", appName, sourcePath)
		outf("  • Then run it:       %s sort %q <library>\n", appName, sourcePath)
		outf("    %d files can be placed by GPS; the other %d are placed by filename\n",
			gpsPhotos+gpsVideos, nonGPSPhotos+nonGPSVideos)
		outf("    location or date, or left in NO-GPS/ for you to review.\n")
	}
	if filesWithoutDates > 0 {
		outf("  • %d files have no date in their filename or stored in the file\n", filesWithoutDates)
	}
	if unsupportedFiles > 0 {
		outf("  • %d unsupported files will be left where they are\n", unsupportedFiles)
	}

	return walked.unreadable.errOrNil()
}
