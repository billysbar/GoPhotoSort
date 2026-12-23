package main

import (
	"bufio"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

func (ses *session) withStdin(t *testing.T, input string) {
	t.Helper()
	old := ses.stdin
	ses.stdin = bufio.NewReader(strings.NewReader(input))
	t.Cleanup(func() { ses.stdin = old })
}

func TestConvertPruneRemovesFilesWhoseOriginalMoved(t *testing.T) {
	ses := newSession()
	if _, err := findHeicConverter(); err != nil {
		t.Skip(err)
	}
	src, dst := t.TempDir(), t.TempDir()
	for _, n := range []string{"a.jpg", "b.jpg", "c.jpg", "d.jpg"} {
		mustWrite(t, filepath.Join(src, "2026", "August", n), "photo "+n)
	}
	mustWrite(t, filepath.Join(src, "2026", "other", "keep.mp4"), "video")
	if err := ses.processConvert(src, dst, 2, false, false, false, false, pruneOff); err != nil {
		t.Fatal(err)
	}

	// The originals are moved and renamed, as when a folder is re-placed.
	if err := os.Rename(filepath.Join(src, "2026", "August"), filepath.Join(src, "2026", "manchester")); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(src, "2026", "manchester", "a.jpg"), filepath.Join(src, "2026", "manchester", "a-manchester.jpg")); err != nil {
		t.Fatal(err)
	}
	if err := ses.processConvert(src, dst, 2, false, false, false, false, pruneYes); err != nil {
		t.Fatal(err)
	}

	for _, want := range []string{"2026/manchester/a-manchester.jpg", "2026/manchester/b.jpg", "2026/manchester/d.jpg", "2026/other/keep.mp4"} {
		if !exists(filepath.Join(dst, want)) {
			t.Errorf("%s missing after prune", want)
		}
	}
	if exists(filepath.Join(dst, "2026", "August")) {
		t.Error("stale 2026/August was not pruned (or its empty folder not removed)")
	}
}

func TestConvertPruneKeepsHEICConversionBesideSameNameJPG(t *testing.T) {
	ses := newSession()
	// IMG.JPG owns IMG.jpg in the mirror, so IMG.HEIC was converted to IMG-1.jpg.
	// On re-runs convert skips IMG.HEIC because IMG.jpg exists; prune must still
	// recognise IMG-1.jpg as the HEIC's conversion and keep it.
	ses.requireHeicTools(t)
	src, dst := t.TempDir(), t.TempDir()
	dir := filepath.Join(src, "2025", "paradise")
	writePattern(t, filepath.Join(dir, "IMG.JPG"), 64, 48, 1)
	tmp := filepath.Join(t.TempDir(), "h.jpg")
	writePattern(t, tmp, 64, 48, 90)
	ses.toHEIC(t, tmp, filepath.Join(dir, "IMG.HEIC"))

	if err := ses.processConvert(src, dst, 2, false, false, false, false, pruneOff); err != nil {
		t.Fatal(err)
	}
	conv := filepath.Join(dst, "2025", "paradise", "IMG-1.jpg")
	if !exists(conv) {
		t.Fatal("setup: expected the HEIC conversion at IMG-1.jpg")
	}
	stale := filepath.Join(dst, "2025", "paradise", "IMG-2.jpg")
	mustWrite(t, stale, "left over from an older run")

	if err := ses.processConvert(src, dst, 2, false, false, false, false, pruneYes); err != nil {
		t.Fatal(err)
	}
	if !exists(conv) || !exists(filepath.Join(dst, "2025", "paradise", "IMG.JPG")) {
		t.Error("prune removed a live file")
	}
	if exists(stale) {
		t.Error("stale IMG-2.jpg was kept")
	}
}

func TestConvertPrunePreviewRemovesNothing(t *testing.T) {
	ses := newSession()
	if _, err := findHeicConverter(); err != nil {
		t.Skip(err)
	}
	src, dst := t.TempDir(), t.TempDir()
	mustWrite(t, filepath.Join(src, "a.jpg"), "a")
	mustWrite(t, filepath.Join(src, "b.jpg"), "b")
	stale := mustWrite(t, filepath.Join(dst, "old.jpg"), "old")
	if err := ses.processConvert(src, dst, 2, true, false, false, false, pruneYes); err != nil {
		t.Fatal(err)
	}
	if !exists(stale) {
		t.Error("preview removed a file")
	}
}

func TestConvertPruneAsksAndRespectsNo(t *testing.T) {
	ses := newSession()
	if _, err := findHeicConverter(); err != nil {
		t.Skip(err)
	}
	src, dst := t.TempDir(), t.TempDir()
	mustWrite(t, filepath.Join(src, "a.jpg"), "a")
	mustWrite(t, filepath.Join(src, "b.jpg"), "b")
	stale := mustWrite(t, filepath.Join(dst, "old.jpg"), "old")
	ses.withStdin(t, "n\n")
	if err := ses.processConvert(src, dst, 2, false, false, false, false, pruneAsk); err != nil {
		t.Fatal(err)
	}
	if !exists(stale) {
		t.Error("answering no still removed the file")
	}
}

func TestConvertPruneLargeRemovalAsksEvenWithYes(t *testing.T) {
	ses := newSession()
	// A wrong source path makes most of the mirror look stale.
	if _, err := findHeicConverter(); err != nil {
		t.Skip(err)
	}
	src, dst := t.TempDir(), t.TempDir()
	mustWrite(t, filepath.Join(src, "a.jpg"), "a")
	var stale []string
	for _, n := range []string{"x.jpg", "y.jpg", "z.jpg"} {
		stale = append(stale, mustWrite(t, filepath.Join(dst, "lib", n), n))
	}
	ses.withStdin(t, "") // non-interactive: no answer means no
	if err := ses.processConvert(src, dst, 2, false, false, false, false, pruneYes); err != nil {
		t.Fatal(err)
	}
	for _, p := range stale {
		if !exists(p) {
			t.Errorf("%s removed without confirmation", p)
		}
	}
}

func TestPruneRefusesEmptySourceAndOverlap(t *testing.T) {
	ses := newSession()
	src, dst := t.TempDir(), t.TempDir()
	if err := ses.pruneMirror(src, dst, 0, newMirrorExpectations(), pruneYes, false); err == nil {
		t.Error("prune with an empty source should refuse")
	}
	if err := ses.pruneMirror(src, filepath.Join(src, "mirror"), 5, newMirrorExpectations(), pruneYes, false); err == nil {
		t.Error("prune into a folder inside the source should refuse")
	}
	if err := ses.pruneMirror(filepath.Join(dst, "sub"), dst, 5, newMirrorExpectations(), pruneYes, false); err == nil {
		t.Error("prune of a folder containing the source should refuse")
	}
	if !overlaps(src, src+string(filepath.Separator)) || overlaps(src, dst) {
		t.Error("overlaps misjudged")
	}
	// A sibling sharing a name prefix is not inside.
	if overlaps(filepath.Join(dst, "lib"), filepath.Join(dst, "lib-mirror")) {
		t.Error("prefix-sharing siblings reported as overlapping")
	}
}
