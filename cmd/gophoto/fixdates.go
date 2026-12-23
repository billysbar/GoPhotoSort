package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// generateNewFilename patterns, compiled once.
var (
	leadingDateTimePattern = regexp.MustCompile(`^(\d{4}-\d{2}-\d{2})-\d{2}\d{2}`)
	leadingDatePattern     = regexp.MustCompile(`^(\d{4}-\d{2}-\d{2})`)
)

// processFixDates is the `fix-dates` command: it fixes midnight capture
// timestamps using a same-day EXIF ModifyDate and normalises filenames to match.
// It never moves files and never changes any other capture time.
func (ses *session) processFixDates(targetPath string, workers int, dryRun bool, showProgress bool) error {
	outf("🕐 Fix midnight capture times\n")
	outf("🔍 Target: %s\n", targetPath)

	if dryRun {
		outf("🔍 DRY RUN MODE - No files will be modified\n")
	}
	outf("⚙️ Workers: %d\n", workers)
	outln()

	// NO-GPS files are still waiting to be sorted, so they are left out.
	paths, walked, err := ses.mediaFilesUnder(targetPath, isStagingDir)
	if err != nil {
		return err
	}
	walked.print()
	// Videos keep their dates in other tags, which this doesn't write.
	var jobs []WorkJob
	for _, path := range paths {
		if ses.isVideoFile(path) {
			continue
		}
		jobs = append(jobs, WorkJob{
			PhotoPath:      path,
			DestPath:       targetPath,
			SourceBasePath: targetPath,
			JobType:        "fix-dates",
			DryRun:         dryRun,
		})
	}

	if len(jobs) == 0 {
		outln("📭 No photos found to check")
		return walked.unreadable.errOrNil()
	}
	outf("📝 Checking %d photos; only those that need it are changed\n", len(jobs))
	jobs = ses.jobsNeedingDates(jobs)
	if stopRequested() {
		return errInterrupted
	}
	if len(jobs) == 0 {
		outln("✅ No photo needs its capture time changed")
		return walked.unreadable.errOrNil()
	}

	return joinFailures(walked.unreadable.errOrNil(), ses.processJobsConcurrentlyWithProgress(jobs, workers, showProgress))
}

// jobsNeedingDates leaves out the photos whose dates are fine, reading many with
// one exiftool run. It keeps those it can't read, so that they are reported.
// fixDatesInFile reads the rest again just before changing them.
func (ses *session) jobsNeedingDates(jobs []WorkJob) []WorkJob {
	var needed []WorkJob
	for len(jobs) > 0 && !stopRequested() {
		batch := jobs[:min(200, len(jobs))]
		jobs = jobs[len(batch):]
		paths := make([]string, len(batch))
		for i, j := range batch {
			paths[i] = j.PhotoPath
		}
		records := ses.exiftoolRecords([]string{"-DateTimeOriginal", "-CreateDate", "-DateTime", "-ModifyDate"}, paths)
		for _, j := range batch {
			rec, ok := records[j.PhotoPath]
			if info, err := os.Lstat(j.PhotoPath); err != nil || info.Size() == 0 {
				ok = false
			}
			if ok {
				tag := func(name string) string { return fmt.Sprint(valueOr(rec[name], "")) }
				_, _, fix := needsTimestampFix(&DateTimeInfo{DateTimeOriginal: tag("DateTimeOriginal"),
					CreateDate: tag("CreateDate"), DateTime: tag("DateTime"), ModifyDate: tag("ModifyDate")})
				if !fix {
					continue
				}
			}
			needed = append(needed, j)
		}
	}
	return needed
}

// fixDatesInFile fixes the capture time of one photo if it is midnight and a
// same-day ModifyDate has the real time, and renames the photo to match. Any
// other photo is left exactly as it is, name included.
func (ses *session) fixDatesInFile(filePath string, dryRun bool) error {
	name := filepath.Base(filePath)
	dateInfo, err := extractAllDatetimeInfo(filePath)
	if err != nil {
		return fmt.Errorf("could not read the dates: %w", err)
	}
	_, correctTime, needsFix := needsTimestampFix(dateInfo)
	if !needsFix {
		return nil
	}

	newFilename := generateNewFilename(filePath, correctTime)
	when := correctTime.Format("2006-01-02 15:04:05")
	if dryRun {
		outf("🔧 [DRY RUN] %s: would set the capture time to %s and rename to %s\n", name, when, newFilename)
		return nil
	}
	// exiftool doesn't replace a backup left by an earlier edit, so that one isn't
	// what the photo was before this change.
	backup := filePath + exiftoolBackupSuffix
	if _, err := os.Lstat(backup); err == nil {
		backup = ""
	}
	if err := updateExifTimestamp(filePath, correctTime); err != nil {
		return fmt.Errorf("could not update the capture time: %w", err)
	}
	ses.logChange(logEdited, filePath, backup)
	newPath, err := ses.renameWithoutClobber(filePath, newFilename)
	if err != nil {
		return fmt.Errorf("capture time fixed, but could not rename to %s: %w", newFilename, err)
	}
	outf("🔧 %s: capture time set to %s → %s\n", name, when, filepath.Base(newPath))
	return nil
}

// DateTimeInfo holds all relevant datetime fields from EXIF
type DateTimeInfo struct {
	DateTimeOriginal string
	CreateDate       string
	DateTime         string
	ModifyDate       string
}

// extractAllDatetimeInfo extracts all datetime fields from EXIF
func extractAllDatetimeInfo(filePath string) (*DateTimeInfo, error) {
	output, err := toolOutput(toolLimit, "exiftool", // stdout only: warnings must not shift the columns
		"-DateTimeOriginal",
		"-CreateDate",
		"-DateTime",
		"-ModifyDate",
		"-T", // Tab-separated output
		cliPathArg(filePath))
	if err != nil {
		return nil, fmt.Errorf("exiftool failed: %w", err)
	}

	outputStr := strings.TrimSpace(string(output))
	if outputStr == "" {
		return nil, fmt.Errorf("no datetime metadata found")
	}

	// Parse tab-separated output
	parts := strings.Split(outputStr, "\t")
	if len(parts) < 4 {
		return nil, fmt.Errorf("insufficient datetime fields in EXIF")
	}

	info := &DateTimeInfo{
		DateTimeOriginal: strings.TrimSpace(parts[0]),
		CreateDate:       strings.TrimSpace(parts[1]),
		DateTime:         strings.TrimSpace(parts[2]),
		ModifyDate:       strings.TrimSpace(parts[3]),
	}

	return info, nil
}

// needsTimestampFix decides the file's correct capture time.
//
// The capture time is DateTimeOriginal (falling back to CreateDate, then
// DateTime). It is replaced by ModifyDate ONLY when the capture time is exactly
// midnight — the signature of a date-only timestamp — and ModifyDate falls on
// the same calendar day with a real time. ModifyDate is otherwise the time of
// the last edit, so using it in general (as earlier versions did) rewrote the
// capture dates of edited photos to their edit date.
//
// processable is false when there is no usable capture time at all.
func needsTimestampFix(info *DateTimeInfo) (processable bool, correct time.Time, exifFix bool) {
	var original time.Time
	found := false
	for _, v := range []string{info.DateTimeOriginal, info.CreateDate, info.DateTime} {
		if t, ok := parseExifTimestamp(v); ok {
			original, found = t, true
			break
		}
	}
	if !found {
		return false, time.Time{}, false
	}

	isMidnight := original.Hour() == 0 && original.Minute() == 0 && original.Second() == 0
	if modify, ok := parseExifTimestamp(info.ModifyDate); ok && isMidnight {
		sameDay := modify.Year() == original.Year() && modify.YearDay() == original.YearDay()
		modifyIsMidnight := modify.Hour() == 0 && modify.Minute() == 0 && modify.Second() == 0
		if sameDay && !modifyIsMidnight {
			return true, modify, true
		}
	}
	return true, original, false
}

// renameWithoutClobber renames filePath to newName in the same directory,
// taking the next free -N name instead of overwriting an existing file. If a
// byte-identical file already has the name, the file is left as is (dedupe
// will collapse the pair). Returns the file's resulting path.
//
// exiftool's "<name>_original" backup (written by updateExifTimestamp) is
// renamed along with the file; otherwise `exiftool -restore_original` on the
// renamed file finds no backup and the documented undo does not work.
//
// The photo and its backup names are resolved together: a name whose
// "<name>_original" slot is already occupied (e.g. an orphaned backup left
// after dedupe removed its photo) is skipped, because `exiftool
// -restore_original` on the renamed photo would otherwise restore an unrelated
// image over it. If the backup cannot be moved, the photo rename is rolled back
// so the pair is never split.
func (ses *session) renameWithoutClobber(filePath, newName string) (string, error) {
	dir := filepath.Dir(filePath)
	var result string
	err := WithBatchLocks([]string{dir}, func() error {
		edits, err := ses.claimSidecars(filePath)
		if err != nil {
			return err
		}
		defer edits.release(ses)
		backupTaken := func(candidate string) (bool, error) {
			if taken, err := edits.nameTaken(ses, candidate); taken || err != nil {
				return taken, err
			}
			_, err := os.Lstat(candidate + exiftoolBackupSuffix)
			if err == nil {
				return true, nil
			}
			if os.IsNotExist(err) {
				return false, nil
			}
			return false, err
		}
		target, present, same, err := ses.resolveTargetReserved(filePath, dir, newName, backupTaken)
		if err != nil {
			return err
		}
		if same || present {
			result = filePath
			return nil
		}

		oldBackup, newBackup := filePath+exiftoolBackupSuffix, target+exiftoolBackupSuffix
		_, statErr := os.Lstat(oldBackup)
		hasBackup := statErr == nil
		if statErr != nil && !os.IsNotExist(statErr) {
			return statErr
		}

		if err := renameNoReplace(filePath, target); err != nil {
			return err
		}
		if hasBackup {
			if err := renameNoReplace(oldBackup, newBackup); err != nil {
				if rbErr := renameNoReplace(target, filePath); rbErr != nil {
					return fmt.Errorf("moved %s to %s but could not move its backup (%v) or roll back (%v)",
						filepath.Base(filePath), filepath.Base(target), err, rbErr)
				}
				return fmt.Errorf("could not move backup %s, rename rolled back: %v", filepath.Base(oldBackup), err)
			}
		}
		ses.logChange(logRenamed, filePath, target)
		if hasBackup {
			ses.logChange(logRenamed, oldBackup, newBackup)
		}
		result = target
		return edits.follow(ses, target, false)
	})
	return result, err
}

// exiftoolBackupSuffix is what exiftool appends to the untouched original
// when it edits a file without -overwrite_original.
const exiftoolBackupSuffix = "_original"

// updateExifTimestamp updates the EXIF timestamp fields
func updateExifTimestamp(filePath string, correctTime time.Time) error {
	timeStr := correctTime.Format("2006:01:02 15:04:05")

	// No -overwrite_original: exiftool keeps the untouched file as
	// "<name>_original" so a wrong fix can be reverted
	// (exiftool -restore_original), or the backups removed once checked
	// (exiftool -delete_original).
	output, err := toolCombinedOutput(toolLimit, "exiftool",
		fmt.Sprintf("-DateTimeOriginal=%s", timeStr),
		fmt.Sprintf("-CreateDate=%s", timeStr),
		fmt.Sprintf("-DateTime=%s", timeStr),
		cliPathArg(filePath))
	if err != nil {
		return fmt.Errorf("exiftool update failed: %v, output: %s", err, output)
	}

	return nil
}

// generateNewFilename generates a new filename with the corrected date and time
func generateNewFilename(filePath string, correctTime time.Time) string {
	currentFilename := filepath.Base(filePath)
	ext := filepath.Ext(currentFilename)

	// Check for existing time patterns (YYYY-MM-DD-HHMM or YYYY-MM-DD-HH-MM-SS)
	timePattern := leadingDateTimePattern
	dateOnlyPattern := leadingDatePattern

	// Generate new date portion - include time if it's not midnight
	var newDatePortion string
	if correctTime.Hour() == 0 && correctTime.Minute() == 0 && correctTime.Second() == 0 {
		// Time is midnight, use date only
		newDatePortion = correctTime.Format("2006-01-02")
	} else {
		// Time is not midnight, include time in filename as HHMM format
		newDatePortion = correctTime.Format("2006-01-02-1504")
	}

	// If filename already has time pattern, replace it
	if timePattern.MatchString(currentFilename) {
		return timePattern.ReplaceAllString(currentFilename, newDatePortion)
	}

	// If filename has date-only pattern, replace it
	if dateOnlyPattern.MatchString(currentFilename) {
		return dateOnlyPattern.ReplaceAllString(currentFilename, newDatePortion)
	}

	// If no date pattern found, prepend the new date (and time if applicable)
	nameWithoutExt := strings.TrimSuffix(currentFilename, ext)
	return fmt.Sprintf("%s-%s%s", newDatePortion, nameWithoutExt, ext)
}
