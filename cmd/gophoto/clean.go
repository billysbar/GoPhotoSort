package main

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// dupSuffixPattern matches a trailing duplicate counter such as "-1" or "-12".
// It is anchored to the end so the date/time digits in a well-formed name like
// "2026-05-25-0931-majorca" are not penalised — only names that actually end in
// "-<number>" (e.g. "photo-1") are treated as duplicates.
var dupSuffixPattern = regexp.MustCompile(`-\d+$`)

// DuplicateFile represents information about a potentially duplicate file
type DuplicateFile struct {
	Path    string
	Hash    string
	Size    int64
	ModTime time.Time
}

// checkUnchanged fails if the file is not as it was when it was compared.
func (f DuplicateFile) checkUnchanged(ses *session) error {
	info, err := ses.lstatPlanned(f.Path)
	if err != nil {
		return err
	}
	if info.Size() != f.Size || !info.ModTime().Equal(f.ModTime) {
		return errors.New("it changed after it was compared")
	}
	return nil
}

// DuplicateGroup represents a group of duplicate files with the same hash
type DuplicateGroup struct {
	Keep  int // index in Files of the copy to keep
	Hash  string
	Size  int64
	Files []DuplicateFile
}

// dedupeStepf prints a step of the duplicate check, unless the session is brief.
func (ses *session) dedupeStepf(format string, args ...any) {
	if !ses.brief {
		outf(format, args...)
	}
}

// processClean finds and removes duplicate files under targetPath, a folder made
// by convert. Edit files stay put there: the next convert would copy them again.
func (ses *session) processClean(targetPath string, dryRun bool, verbose bool, workers int, showProgress bool) error {
	return ses.processCleanWithConfirm(targetPath, dryRun, verbose, workers, showProgress, false, nil, nil)
}

// duplicateRemovalConfirmer is asked, after scanning and reporting, whether
// the reported duplicates should be removed. nil means remove without asking.
type duplicateRemovalConfirmer func(groups []DuplicateGroup) bool

// processCleanWithConfirm is processClean with an optional confirmation step
// between the scan and any deletion, so a user can review the results of a
// single hashing pass instead of running a separate preview first. With added
// (sort's last pass), only files it reports true for are ever removed.
// withEdits also moves the edit files of removed photos to the copies kept.
func (ses *session) processCleanWithConfirm(targetPath string, dryRun bool, verbose bool, workers int, showProgress, withEdits bool, added func(path string) bool, confirm duplicateRemovalConfirmer) error {
	ses.verbosef("🧹 Clean Mode - Duplicate Detection and Removal\n")
	ses.verbosef("📁 Target: %s\n", targetPath)
	workers = clampWorkers(workers)
	ses.verbosef("⚙️  Workers: %d\n", workers)
	if dryRun {
		outln("🔍 DRY RUN MODE - No files will be deleted")
	}
	if !ses.brief {
		outln()
	}

	// Find duplicate files with concurrent workers
	duplicateGroups, err := ses.findDuplicateFiles(targetPath, verbose, workers, showProgress, added)
	// Files and folders that couldn't be read don't affect the duplicates found
	// in the rest; they make the command fail at the end.
	scanErr := err
	var unreadable *fileFailures
	if err != nil && !errors.As(err, &unreadable) {
		return fmt.Errorf("failed to find duplicates: %w", err)
	}
	// Hashing was cut short: the groups are incomplete, so delete nothing.
	if stopRequested() {
		outln("🛑 Interrupted — no duplicates were removed.")
		return errInterrupted
	}

	if len(duplicateGroups) == 0 {
		if scanErr != nil {
			outln("⚠️  No duplicates found among the files that could be read.")
		} else {
			ses.dedupeStepf("✅ No duplicate files found!\n")
		}
		return scanErr
	}

	if ses.brief {
		verbose = true // name each removed file, in place of the report
	} else {
		reportDuplicates(duplicateGroups, verbose)
	}

	if !dryRun && confirm != nil && !confirm(duplicateGroups) {
		outln("❌ No files were removed.")
		return scanErr
	}

	// Remove duplicates using intelligent structure-based selection
	return joinFailures(scanErr, ses.removeDuplicateFiles(targetPath, duplicateGroups, dryRun, verbose, withEdits))
}

// calculateFileHash computes SHA-256 hash of a file
func (ses *session) calculateFileHash(filePath string) (string, error) {
	file, err := os.Open(ses.realPath(filePath))
	if err != nil {
		return "", err
	}
	defer func() {
		if err := file.Close(); err != nil {
			outf("Warning: failed to close file %s: %v\n", filePath, err)
		}
	}()

	hasher := sha256.New()
	if _, err := io.Copy(hasher, file); err != nil {
		return "", err
	}

	return fmt.Sprintf("%x", hasher.Sum(nil)), nil
}

// FileInfo holds basic file metadata for pre-filtering
type FileInfo struct {
	Path    string
	Size    int64
	ModTime time.Time
	Name    string
}

// hashFilesConcurrently hashes files using a worker pool with progress tracking.
// Files that couldn't be read are returned as a *fileFailures with the rest.
func (ses *session) hashFilesConcurrently(files []FileInfo, workers int, showProgress bool, verbose bool) (map[string][]DuplicateFile, error) {
	// Create channels for work distribution
	jobs := make(chan FileInfo, workers*2)
	results := make(chan DuplicateFile, workers*2)
	type failure struct {
		path string
		err  error
	}
	failed := make(chan failure, workers)

	// Create progress tracker
	progress := NewProgressTracker(len(files))

	// Start workers
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			for file := range jobs {
				// After Ctrl+C, drain the remaining jobs without hashing.
				if stopRequested() {
					progress.Update(false)
					continue
				}
				hash, err := ses.calculateFileHash(file.Path)
				if err != nil {
					if verbose {
						outf("⚠️  Worker %d: Could not hash %s: %v\n", workerID, file.Name, err)
					}
					failed <- failure{file.Path, err}
					progress.Update(false)
					continue
				}

				duplicateFile := DuplicateFile{
					Path:    file.Path,
					Hash:    hash,
					Size:    file.Size,
					ModTime: file.ModTime,
				}

				results <- duplicateFile
				progress.Update(true)

				if verbose {
					outf("✓ Worker %d: Hashed %s\n", workerID, file.Name)
				}
			}
		}(i)
	}

	// Start progress reporter if enabled
	var progressWg sync.WaitGroup
	if showProgress && !verbose {
		progressWg.Add(1)
		go func() {
			defer progressWg.Done()
			ticker := time.NewTicker(500 * time.Millisecond)
			defer ticker.Stop()

			for !progress.IsComplete() {
				<-ticker.C
				outf("\r%s", progress.FormatProgressBar())
			}
			outf("\r%s\n", progress.FormatProgressBar())
		}()
	}

	// Send jobs to workers
	go func() {
		for _, file := range files {
			jobs <- file
		}
		close(jobs)
	}()

	// Collect results
	hashMap := make(map[string][]DuplicateFile)
	failures := newFileFailures("unreadable files")
	var resultWg sync.WaitGroup
	resultWg.Add(1)
	go func() {
		defer resultWg.Done()
		// Drain until both channels are closed. (Counting len(files) receives
		// lost results: once the workers finish, both channels are closed, and
		// a closed failure channel is always ready, so select could consume an
		// iteration there while buffered results were never read.)
		res, errs := results, failed
		for res != nil || errs != nil {
			select {
			case dupFile, ok := <-res:
				if !ok {
					res = nil
					continue
				}
				hashMap[dupFile.Hash] = append(hashMap[dupFile.Hash], dupFile)
			case f, ok := <-errs:
				if !ok {
					errs = nil
					continue
				}
				failures.errors[f.path] = f.err
			}
		}
	}()

	// Wait for workers to finish
	wg.Wait()
	close(results)
	close(failed)

	// Wait for result collection
	resultWg.Wait()

	// Wait for progress reporter to finish
	if showProgress && !verbose {
		progressWg.Wait()
	}

	return hashMap, failures.errOrNil()
}

// findDuplicateFiles scans for duplicate image and video files in the given
// directory. With added, only duplicates of files it reports true for count; see
// keepExisting.
func (ses *session) findDuplicateFiles(baseDir string, verbose bool, workers int, showProgress bool, added func(path string) bool) ([]DuplicateGroup, error) {
	ses.dedupeStepf("🔍 Phase 1: Scanning files and collecting metadata...\n")

	// Phase 1: Collect all files with size metadata (fast)
	var allFiles []FileInfo
	sizeMap := make(map[int64]int) // size -> count
	addedSizes := make(map[int64]bool)

	// walkFiles leaves out links: hashing follows them, so a link and its
	// target would otherwise form a "duplicate" group and the real file could
	// be deleted in favour of the link. Staged (unplaced) files are left out so
	// dedupe never picks a staged copy over the organized one.
	walked, err := ses.walkFiles(baseDir, isStagingDir, func(path string, info os.FileInfo) error {
		if !ses.isMediaFile(path) {
			return nil
		}

		fileInfo := FileInfo{
			Path:    path,
			Size:    info.Size(),
			ModTime: info.ModTime(),
			Name:    info.Name(),
		}
		allFiles = append(allFiles, fileInfo)
		sizeMap[info.Size()]++
		if added == nil || added(path) {
			addedSizes[info.Size()] = true
		}

		return nil
	})

	if err != nil {
		return nil, err
	}
	walked.print()

	if len(allFiles) == 0 {
		ses.dedupeStepf("📊 No media files found.\n")
		return nil, walked.unreadable.errOrNil()
	}

	ses.dedupeStepf("📊 Found %d media files.\n", len(allFiles))

	// Phase 2: only files of the same size can be identical, so hash only those.
	var filesToHash []FileInfo
	for _, file := range allFiles {
		if sizeMap[file.Size] > 1 && addedSizes[file.Size] {
			filesToHash = append(filesToHash, file)
		}
	}
	if skippedFiles := len(allFiles) - len(filesToHash); skippedFiles > 0 {
		ses.dedupeStepf("⚡ Skipping %d files that can't be duplicates, going by their size.\n", skippedFiles)
	}
	if len(filesToHash) == 0 {
		ses.dedupeStepf("✅ No files of the same size, so no duplicates.\n")
		return nil, walked.unreadable.errOrNil()
	}

	ses.dedupeStepf("🔍 Phase 2: Hashing %d files with %d workers...\n", len(filesToHash), workers)

	// Phase 3: Hash files concurrently using worker pool
	hashMap, hashErr := ses.hashFilesConcurrently(filesToHash, workers, showProgress, verbose)

	hashed := 0
	for _, same := range hashMap {
		hashed += len(same)
	}
	ses.dedupeStepf("📊 Hashed %d files.\n", hashed)

	// Find groups with more than one file (duplicates)
	var duplicateGroups []DuplicateGroup
	duplicateCount := 0

	for hash, files := range hashMap {
		if len(files) > 1 {
			// Sort files by modification time (newest first)
			sort.Slice(files, func(i, j int) bool {
				return files[i].ModTime.After(files[j].ModTime)
			})

			group := DuplicateGroup{
				Hash:  hash,
				Size:  files[0].Size,
				Files: files,
				Keep:  findBestStructuredFile(files),
			}
			if added != nil && !group.keepExisting(added) {
				continue
			}
			duplicateGroups = append(duplicateGroups, group)
			duplicateCount += len(group.Files)
		}
	}

	// Sort groups by file size (largest first)
	sort.Slice(duplicateGroups, func(i, j int) bool {
		return duplicateGroups[i].Size > duplicateGroups[j].Size
	})

	if len(duplicateGroups) > 0 {
		ses.dedupeStepf("⚠️  Found %d duplicate groups containing %d files.\n",
			len(duplicateGroups), duplicateCount)
	}

	return duplicateGroups, errors.Join(walked.unreadable.errOrNil(), hashErr)
}

// keepExisting narrows a group to one file to keep and the added files that
// duplicate it, so that files already in the library are never removed. It
// reports false if that leaves nothing to remove.
func (g *DuplicateGroup) keepExisting(added func(path string) bool) bool {
	var existing, news []DuplicateFile
	for _, f := range g.Files {
		if added(f.Path) {
			news = append(news, f)
		} else {
			existing = append(existing, f)
		}
	}
	if len(existing) == 0 {
		return true // all new: keep the best one as usual
	}
	best := existing[findBestStructuredFile(existing)]
	g.Files, g.Keep = append([]DuplicateFile{best}, news...), 0
	return len(news) > 0
}

// reportDuplicates displays information about duplicate files
func reportDuplicates(duplicateGroups []DuplicateGroup, verbose bool) {
	if len(duplicateGroups) == 0 {
		outln("No duplicates to report.")
		return
	}

	totalWastedSpace := int64(0)

	outln("\n📋 === Duplicate Files Report ===")

	for i, group := range duplicateGroups {
		outf("\nGroup %d: %d files (%s each)\n",
			i+1, len(group.Files), formatFileSize(group.Size))
		outf("Hash: %s...\n", shortHash(group.Hash))

		// Calculate wasted space (all files except the first one)
		wastedSpace := group.Size * int64(len(group.Files)-1)
		totalWastedSpace += wastedSpace

		outf("Wasted space: %s\n", formatFileSize(wastedSpace))

		for j, file := range group.Files {
			status := ""
			if j == group.Keep {
				status = " ✅ (KEEP)"
			} else {
				status = " ❌ (REMOVE)"
			}

			if verbose {
				outf("  %d. %s%s (structure score: %d)\n", j+1, file.Path, status, calculateStructureScore(file.Path))
			} else {
				outf("  %d. %s%s\n", j+1, file.Path, status)
			}
			outf("     Modified: %s\n", file.ModTime.Format("2006-01-02 15:04:05"))
		}
	}

	outf("\n📊 === Summary ===\n")
	outf("Total duplicate groups: %d\n", len(duplicateGroups))
	outf("Total wasted space: %s\n", formatFileSize(totalWastedSpace))
	outf("Strategy: Intelligent structure-based selection\n")
}

// removeDuplicateFiles keeps the best-placed file of each group and removes
// the rest. Removed files go to the Trash unless --permanent (discardFiles);
// root is the folder being deduplicated.
func (ses *session) removeDuplicateFiles(root string, duplicateGroups []DuplicateGroup, dryRun, verbose, withEdits bool) error {
	if len(duplicateGroups) == 0 {
		outln("No duplicates to remove.")
		return nil
	}

	if !dryRun && !ses.brief {
		outf("\n🗑️  Removing duplicate files (keeping the best-placed copy)...\n")
	}

	var victims []DuplicateFile
	keptFor := map[string]string{} // removed path -> the copy that stays
	for _, group := range duplicateGroups {
		for i, file := range group.Files {
			if i != group.Keep {
				victims = append(victims, file)
				keptFor[file.Path] = group.Files[group.Keep].Path
			}
		}
	}
	// Whose an edit file is can only be told while all the photos are there.
	failures := newFileFailures("duplicate removal")
	claimEdits := func() map[string]*sidecarSet {
		edits := map[string]*sidecarSet{}
		for _, file := range victims {
			if !withEdits {
				break
			}
			set, err := ses.claimSidecars(file.Path)
			if err != nil {
				failures.add(file.Path, err)
				continue
			}
			edits[file.Path] = set
		}
		return edits
	}
	settle := func(edits map[string]*sidecarSet, path string) {
		if set := edits[path]; set != nil {
			if err := set.settle(ses, keptFor[path], dryRun); err != nil {
				failures.add(path, err)
			}
		}
	}

	totalRemoved := 0
	totalSpace := int64(0)
	if dryRun {
		edits := claimEdits()
		for _, file := range victims {
			outf("[DRY RUN] Would remove: %s\n", file.Path)
			ses.planRemoval(file.Path)
			settle(edits, file.Path)
			totalRemoved++
			totalSpace += file.Size
		}
		outf("\n📊 [DRY RUN] Would remove %d duplicate files (%s)\n",
			totalRemoved, formatFileSize(totalSpace))
		return failures.errOrNil()
	}

	// Hashing a big library and answering the prompt take a while. Files that
	// changed since then may no longer be duplicates.
	victims = victims[:0]
	for _, group := range duplicateGroups {
		if err := group.Files[group.Keep].checkUnchanged(ses); err != nil {
			failures.add(group.Files[group.Keep].Path, fmt.Errorf("its duplicates were kept: %w", err))
			continue
		}
		for i, file := range group.Files {
			if i == group.Keep {
				continue
			}
			if err := file.checkUnchanged(ses); err != nil {
				failures.add(file.Path, fmt.Errorf("kept: %w", err))
				continue
			}
			victims = append(victims, file)
		}
	}
	paths := make([]string, len(victims))
	for i, file := range victims {
		paths[i] = file.Path
	}
	interrupted := false
	edits := claimEdits()
	for i, err := range ses.discardFiles(root, paths) {
		if errors.Is(err, errInterrupted) {
			interrupted = true
			break
		}
		if err != nil {
			failures.add(paths[i], err)
			continue
		}
		if verbose {
			outf("Removed: %s\n", paths[i])
		}
		totalRemoved++
		totalSpace += victims[i].Size
		settle(edits, paths[i])
	}
	for _, set := range edits {
		set.release(ses)
	}

	if !ses.brief {
		outln()
	}
	if interrupted {
		outf("🛑 Interrupted — stopped after removing %d duplicate files (%s).\n",
			totalRemoved, ses.discardDestination(root))
		return errInterrupted
	}
	icon := "✅"
	if len(failures.errors) > 0 {
		icon = "⚠️ "
	}
	outf("%s Removed %d of %d duplicate files (%s), %s\n",
		icon, totalRemoved, len(victims), formatFileSize(totalSpace), ses.discardDestination(root))
	return failures.errOrNil()
}

// findBestStructuredFile returns the index of the file with the best folder and
// filename structure. files are sorted newest first, so the newest wins a tie.
func findBestStructuredFile(files []DuplicateFile) int {
	best, bestScore := 0, 0
	for i, file := range files {
		if score := calculateStructureScore(file.Path); i == 0 || score > bestScore {
			best, bestScore = i, score
		}
	}
	return best
}

// calculateStructureScore assigns a score to a file based on its structure quality
func calculateStructureScore(filePath string) int {
	score := 0
	filename := filepath.Base(filePath)
	filenameNoExt := strings.TrimSuffix(filename, filepath.Ext(filename))
	filenameLower := strings.ToLower(filename)
	dirPath := filepath.Dir(filePath)

	// PENALTY SCORES (negative points for undesirable files)

	// Penalty -5: Files with 'copy' in the name (should be removed first)
	if strings.Contains(filenameLower, "copy") {
		score -= 5
	}

	// Penalty -3: Files ending with a hyphenated counter (e.g., -1, -2, -10).
	// Uses an anchored match so the date digits in a well-formed name like
	// "2026-05-25-0931-majorca" are not penalised — only "photo-1"-style names.
	if dupSuffixPattern.MatchString(filenameNoExt) {
		score -= 3
	}

	// Penalty -2: Files with " copy" or "(copy)" variations
	if strings.Contains(filenameLower, " copy") || strings.Contains(filenameLower, "(copy)") {
		score -= 2
	}

	// Penalty -2: Files with duplicate indicators like " (1)", " (2)", etc.
	if matched, _ := filepath.Match("* ([0-9])*", filenameNoExt); matched {
		score -= 2
	}

	// POSITIVE SCORES (for good file organization)

	// Score 3: Perfect processed filename format (YYYY-MM-DD-*)
	if matched, _ := filepath.Match("????-??-??-*", filename); matched {
		score += 3
	}

	// Score 2: Good date format in filename (YYYYMMDD*)
	if matched, _ := filepath.Match("????????*", filename); matched {
		// Check if it starts with what looks like a date
		if len(filename) >= 8 {
			possibleDate := filename[:8]
			if isNumeric(possibleDate) && isReasonableYear(possibleDate[:4]) {
				score += 2
			}
		}
	}

	// Score 2: File is in a proper year directory structure (*/YYYY/* or */YYYY/COUNTRY/CITY/*)
	pathParts := strings.Split(dirPath, string(filepath.Separator))
	for _, part := range pathParts {
		if len(part) == 4 && isNumeric(part) && isReasonableYear(part) {
			score += 2
			break
		}
	}

	// Score 1: File is in the library layout sort produces (YEAR/COUNTRY/CITY)
	if inLibraryLayout(dirPath) {
		score += 1
	}

	return score
}

// isReasonableYear checks if a year string is in a reasonable range
func isReasonableYear(yearStr string) bool {
	return len(yearStr) == 4 && isValidYear(yearStr)
}

// shortHash returns a display prefix of a hash without panicking on short input.
func shortHash(h string) string {
	if len(h) > 16 {
		return h[:16]
	}
	return h
}

// inLibraryLayout reports whether dirPath ends in YEAR/COUNTRY/CITY, the
// layout sort produces, rather than a date-only YEAR/Month folder or an ad-hoc
// folder. It checks structure, not place names, so it works for any country.
func inLibraryLayout(dirPath string) bool {
	parts := strings.Split(filepath.ToSlash(filepath.Clean(dirPath)), "/")
	n := len(parts)
	if n < 3 {
		return false
	}
	year, country, city := parts[n-3], parts[n-2], parts[n-1]
	return isReasonableYear(year) && country != "" && city != "" &&
		!isMonthName(country) && !isMonthName(city)
}

// formatFileSize formats file size in human-readable format
func formatFileSize(bytes int64) string {
	const unit = 1024
	if bytes < unit {
		return fmt.Sprintf("%d B", bytes)
	}

	div, exp := int64(unit), 0
	for n := bytes / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}

	return fmt.Sprintf("%.1f %cB", float64(bytes)/float64(div), "KMGTPE"[exp])
}

// isNumeric checks if a string contains only digits
func isNumeric(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// summarizeDuplicates returns the number of files in duplicate groups, how
// many would be removed (all but one per group) and the space that frees.
func summarizeDuplicates(groups []DuplicateGroup) (files, remove int, space int64) {
	for _, g := range groups {
		files += len(g.Files)
		remove += len(g.Files) - 1
		space += g.Size * int64(len(g.Files)-1)
	}
	return files, remove, space
}

// promptDuplicateRemoval asks on stdin whether to remove the reported
// duplicates under root. Anything but "y"/"yes" (including EOF) declines.
func (ses *session) promptDuplicateRemoval(root string, groups []DuplicateGroup) bool {
	_, remove, space := summarizeDuplicates(groups)
	return askYesNo(ses.stdin, fmt.Sprintf("\nRemove %d duplicate files (%s) in %d groups? They will be %s; one copy of each is kept.",
		remove, formatFileSize(space), len(groups), ses.discardDestination(root)), false)
}
