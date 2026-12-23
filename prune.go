package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// pruneMode controls whether convert removes mirror files that no longer
// correspond to anything in the source.
type pruneMode int

const (
	pruneOff pruneMode = iota
	pruneAsk           // list what would go, then ask
	pruneYes           // remove without asking (still asks for a suspiciously large prune)
)

// pruneAskAboveFraction: if more than this share of the mirror would be removed,
// always ask, even with --yes. A wrong or unmounted source path looks exactly
// like "everything is stale".
const pruneAskAboveFraction = 0.5

// mirrorExpectations records, while convert plans, which destination paths
// stand for a source file. Keys are lower-cased so a stale file is never
// mistaken for a live one on a case-insensitive filesystem (and vice versa a
// case-only difference is kept, which errs on the safe side).
type mirrorExpectations struct {
	expected map[string]bool // every mirror path that belongs to a source file
}

func newMirrorExpectations() *mirrorExpectations {
	return &mirrorExpectations{expected: map[string]bool{}}
}

func (m *mirrorExpectations) add(path string) {
	m.expected[strings.ToLower(filepath.Clean(path))] = true
}

func (m *mirrorExpectations) has(path string) bool {
	return m.expected[strings.ToLower(filepath.Clean(path))]
}

// findStaleMirrorFiles lists regular files under destPath that no source file
// accounts for. OS junk is ignored (`tidy` handles it).
func (ses *session) findStaleMirrorFiles(destPath string, exp *mirrorExpectations) (stale []string, size int64, total int, err error) {
	walked, err := ses.walkFiles(destPath, nil, func(path string, info os.FileInfo) error {
		if stopRequested() {
			return errInterrupted
		}
		if isJunkFile(info.Name()) {
			return nil
		}
		total++
		if !exp.has(path) {
			stale = append(stale, path)
			size += info.Size()
		}
		return nil
	})
	if err == nil {
		err = walked.unreadable.errOrNil()
	}
	sort.Strings(stale)
	return stale, size, total, err
}

// overlaps reports whether one path is the other or contains it.
func overlaps(a, b string) bool { return isWithin(a, b) || isWithin(b, a) }

// pruneMirror removes mirror files that no longer correspond to a source file,
// then removes directories left empty. It only ever deletes inside destPath.
func (ses *session) pruneMirror(sourcePath, destPath string, sourceFiles int, exp *mirrorExpectations, mode pruneMode, dryRun bool) error {
	if overlaps(sourcePath, destPath) {
		return fmt.Errorf("refusing to prune: source and destination overlap (%s, %s)", sourcePath, destPath)
	}
	if sourceFiles == 0 {
		return fmt.Errorf("refusing to prune: the source has no files (is %s mounted?)", sourcePath)
	}

	outf("\n✂️  Prune: looking for files in %s with no original…\n", destPath)
	stale, size, total, err := ses.findStaleMirrorFiles(destPath, exp)
	if err != nil {
		return fmt.Errorf("prune scan failed: %w", err)
	}
	if len(stale) == 0 {
		outln("✅ Nothing to prune: every file has an original.")
		return nil
	}

	outf("🗑️  %s of %s files (%s) have no original:\n", formatNumber(len(stale)), formatNumber(total), formatFileSize(size))
	const show = 20
	for i, p := range stale {
		if i == show {
			outf("   … and %s more\n", formatNumber(len(stale)-show))
			break
		}
		rel, _ := filepath.Rel(destPath, p)
		outf("   %s\n", rel)
	}
	if dryRun {
		outln("🔍 Preview: nothing removed.")
		return nil
	}

	large := float64(len(stale)) > pruneAskAboveFraction*float64(total)
	if large {
		outf("⚠️  That is more than half the mirror. Check the source path is right.\n")
	}
	if mode == pruneAsk || large {
		if !askYesNo(ses.stdin, fmt.Sprintf("Remove these %s files?", formatNumber(len(stale))), false) {
			outln("Prune cancelled; nothing removed.")
			return nil
		}
	}

	removed, failed := 0, 0
	var freed int64
	sizes := make([]int64, len(stale))
	for i, p := range stale {
		if info, err := os.Stat(p); err == nil {
			sizes[i] = info.Size()
		}
	}
	for i, err := range ses.discardFiles(destPath, stale) {
		if errors.Is(err, errInterrupted) {
			outf("\n⏹️  Prune interrupted after removing %d files (%s).\n", removed, ses.discardDestination(destPath))
			return errInterrupted
		}
		if err != nil {
			failed++
			outf("⚠️  Could not remove %s: %v\n", stale[i], err)
			continue
		}
		removeAppleDoubleOf(stale[i])
		removed++
		freed += sizes[i]
	}
	outf("✅ Pruned %s files (%s), %s\n", formatNumber(removed), formatFileSize(freed), ses.discardDestination(destPath))
	if err := ses.cleanupEmptyDirectories(destPath, false); err != nil {
		outf("⚠️  Warning: Could not clean up empty directories: %v\n", err)
	}
	if failed > 0 {
		return fmt.Errorf("prune: %d files could not be removed", failed)
	}
	return nil
}
