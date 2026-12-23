package main

import (
	"errors"
	"fmt"
)

// findScreenshots lists the media files under dir that iOS tagged as
// screenshots (EXIF UserComment "Screenshot"). exiftool is given files that
// walkFiles found and answers in JSON, so a file or folder name containing a
// line break can't pass for the path of a file elsewhere.
func (ses *session) findScreenshots(dir string) ([]string, error) {
	files, _, err := ses.mediaFilesUnder(dir, nil)
	if err != nil {
		return nil, fmt.Errorf("screenshot scan of %s failed: %w", dir, err)
	}
	var found []string
	for len(files) > 0 {
		if stopRequested() {
			return nil, errInterrupted
		}
		n := min(200, len(files))
		records := ses.exiftoolRecords([]string{"-UserComment"}, files[:n])
		for _, p := range files[:n] {
			if isScreenshotComment(records[p]["UserComment"]) {
				found = append(found, p)
			}
		}
		files = files[n:]
	}
	return found, nil
}

// moveStagedScreenshots moves screenshots out of the NO-GPS staging folder into
// the library's screenshots folder. Files staged by earlier runs never pass
// through the GPS pass again, so without this the date passes would file them
// as ordinary photos.
func (ses *session) moveStagedScreenshots(stagingDir, dest string, dryRun bool) error {
	paths, err := ses.findScreenshots(stagingDir)
	if errors.Is(err, errInterrupted) {
		return errInterrupted
	}
	if err != nil {
		// Not worth aborting the sort over: they will simply be placed by date.
		outf("⚠️  %v; staged screenshots will be placed as normal photos\n", err)
		return nil
	}
	if len(paths) == 0 {
		return nil
	}
	verb := "Moving"
	if dryRun {
		verb = "[DRY RUN] Would move"
	}
	outf("🖼️  %s %d staged screenshot(s) to %s\n", verb, len(paths), screenshotsDir(dest))
	failures := newFileFailures("screenshots")
	for _, p := range paths {
		if stopRequested() {
			return errInterrupted
		}
		if _, err := ses.placeScreenshot(p, dest, dryRun); err != nil {
			failures.add(p, err)
		}
	}
	return failures.errOrNil()
}
