package main

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// junkFileNames are OS-generated files that carry no user data. A directory
// whose only contents are these is treated as empty, and they are removed with
// it. Nothing else is ever deleted by directory cleanup: an "empty" directory
// means one with no entries left after ignoring junk — NOT one without
// recognised media. (The earlier definition deleted RAW files, sidecars, GIFs
// and documents from user source trees.)
var junkFileNames = map[string]bool{
	".DS_Store":   true,
	"Thumbs.db":   true,
	"desktop.ini": true,
	".localized":  true,
	"Icon\r":      true,
}

// isJunkFile reports whether a file name is OS junk or a stale in-flight copy
// left by an interrupted run.
func isJunkFile(name string) bool {
	if junkFileNames[name] {
		return true
	}
	// AppleDouble resource-fork files ("._name") written on non-HFS volumes.
	if strings.HasPrefix(name, "._") {
		return true
	}
	if strings.HasPrefix(name, partialPrefix) &&
		strings.Contains(name, partialSuffix) {
		return true
	}
	return false
}

// cleanupEmptyDirectories removes empty directories under basePath (never
// basePath itself), repeating until nested empties are gone.
func (ses *session) cleanupEmptyDirectories(basePath string, dryRun bool) error {
	if dryRun {
		outf("🧹 [DRY RUN] Would clean up empty directories in: %s\n", basePath)
		return previewEmptyDirectoryCleanup(basePath)
	}

	ses.verbosef("🧹 Cleaning up empty directories in: %s\n", basePath)

	removedCount, failedCount := 0, 0
	const maxPasses = 10
	for pass := 0; pass < maxPasses; pass++ {
		removed, failed, err := ses.removeEmptyDirectoriesPass(basePath)
		if err != nil {
			return fmt.Errorf("error during cleanup pass %d: %v", pass+1, err)
		}
		removedCount += removed
		failedCount = failed
		if removed == 0 {
			break
		}
	}

	if removedCount > 0 {
		outf("🧹 Removed %d empty folder(s) from %s\n", removedCount, basePath)
	} else {
		ses.verbosef("✅ Cleanup complete: No empty directories found\n")
	}
	if failedCount > 0 {
		return fmt.Errorf("%d empty directories could not be removed", failedCount)
	}
	return nil
}

// collectEmptyDirectories returns empty directories under basePath, deepest
// first.
func collectEmptyDirectories(basePath string) ([]string, error) {
	var dirs []string
	err := filepath.WalkDir(basePath, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			if path == basePath {
				return err
			}
			return nil // can't be read, so it isn't known to be empty
		}
		if !entry.IsDir() || path == basePath {
			return nil
		}
		// Apps keep empty folders on purpose inside their libraries.
		if isOffLimitsDir(entry.Name()) {
			return filepath.SkipDir
		}
		if empty, err := isDirectoryEmpty(path); err == nil && empty {
			dirs = append(dirs, path)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(dirs, func(i, j int) bool {
		di := strings.Count(dirs[i], string(filepath.Separator))
		dj := strings.Count(dirs[j], string(filepath.Separator))
		if di != dj {
			return di > dj
		}
		return dirs[i] < dirs[j]
	})
	return dirs, nil
}

// previewEmptyDirectoryCleanup lists the directories a real run would remove.
// Directories that only become empty once their empty children are removed
// are not shown (they are removed in later passes of a real run).
func previewEmptyDirectoryCleanup(basePath string) error {
	dirs, err := collectEmptyDirectories(basePath)
	if err != nil {
		return err
	}
	if len(dirs) == 0 {
		outf("🧹 [DRY RUN] No empty directories found\n")
		return nil
	}
	outf("🧹 [DRY RUN] Found %d empty directories that would be removed:\n", len(dirs))
	for _, dir := range dirs {
		relPath, _ := filepath.Rel(basePath, dir)
		outf("  - %s\n", relPath)
	}
	return nil
}

// removeEmptyDirectoriesPass removes the currently-empty directories under
// basePath. It returns how many were removed and how many could not be.
func (ses *session) removeEmptyDirectoriesPass(basePath string) (removed, failed int, err error) {
	dirs, err := collectEmptyDirectories(basePath)
	if err != nil {
		return 0, 0, err
	}
	for _, dir := range dirs {
		if stopRequested() {
			return removed, failed, errInterrupted
		}
		if err := removeEmptyDirectory(dir); err != nil {
			outf("⚠️  Could not remove empty directory %s: %v\n", dir, err)
			failed++
			continue
		}
		removed++
		relPath, _ := filepath.Rel(basePath, dir)
		ses.verbosef("🗑️  Removed empty directory: %s\n", relPath)
	}
	return removed, failed, nil
}

// removeEmptyDirectory deletes the junk files in dir and then dir itself. It
// re-checks emptiness first so it never deletes anything but junk.
func removeEmptyDirectory(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.IsDir() || !isJunkFile(e.Name()) {
			return fmt.Errorf("directory is not empty (contains %s)", e.Name())
		}
	}
	for _, e := range entries {
		if stopRequested() {
			return errInterrupted
		}
		if err := os.Remove(filepath.Join(dir, e.Name())); err != nil {
			return err
		}
	}
	if stopRequested() {
		return errInterrupted
	}
	return os.Remove(dir)
}

// isDirectoryEmpty reports whether dir has no entries other than junk files.
// Any subdirectory or any non-junk file (media or not) makes it non-empty.
func isDirectoryEmpty(dirPath string) (bool, error) {
	entries, err := os.ReadDir(dirPath)
	if err != nil {
		return false, err
	}
	for _, entry := range entries {
		if entry.IsDir() || !isJunkFile(entry.Name()) {
			return false, nil
		}
	}
	return true, nil
}
