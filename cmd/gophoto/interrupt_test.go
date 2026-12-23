package main

import (
	"bufio"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// withInterrupt simulates a Ctrl+C received inside a graceful section.
func withInterrupt(t *testing.T) {
	t.Helper()
	interrupted.Store(true)
	t.Cleanup(func() { interrupted.Store(false) })
}

func TestRemoveDuplicatesStopsAfterInterrupt(t *testing.T) {
	ses := newSession()
	// Regression: the first Ctrl+C used to be swallowed and dedupe carried on
	// deleting files.
	dir := t.TempDir()
	a := mustWrite(t, filepath.Join(dir, "a.jpg"), "same")
	b := mustWrite(t, filepath.Join(dir, "b.jpg"), "same")
	groups, err := ses.findDuplicateFiles(dir, false, 2, false, nil)
	if err != nil || len(groups) != 1 {
		t.Fatalf("groups = %v, %v", groups, err)
	}

	withInterrupt(t)
	if err := ses.removeDuplicateFiles(dir, groups, false, false, true); !errors.Is(err, errInterrupted) {
		t.Fatalf("err = %v, want errInterrupted", err)
	}
	mustExist(t, a)
	mustExist(t, b)
}

func TestProcessCleanDeletesNothingAfterInterrupt(t *testing.T) {
	ses := newSession()
	dir := t.TempDir()
	a := mustWrite(t, filepath.Join(dir, "x", "a.jpg"), "same-bytes")
	b := mustWrite(t, filepath.Join(dir, "y", "b.jpg"), "same-bytes")

	withInterrupt(t)
	if err := ses.processClean(dir, false, false, 2, false); !errors.Is(err, errInterrupted) {
		t.Fatalf("err = %v, want errInterrupted", err)
	}
	mustExist(t, a)
	mustExist(t, b)
}

func TestCleanupStopsAfterInterrupt(t *testing.T) {
	ses := newSession()
	base := t.TempDir()
	empty := filepath.Join(base, "empty")
	if err := os.MkdirAll(empty, 0755); err != nil {
		t.Fatal(err)
	}
	withInterrupt(t)
	if err := ses.cleanupEmptyDirectories(base, false); err == nil {
		t.Error("cleanup should report the interruption")
	}
	mustExist(t, empty)
}

func TestGracefulSectionsNest(t *testing.T) {
	if gracefulDepth.Load() != 0 {
		t.Fatalf("depth = %d at start", gracefulDepth.Load())
	}
	outer := enterGraceful()
	inner := enterGraceful()
	if gracefulDepth.Load() != 2 {
		t.Errorf("depth = %d, want 2", gracefulDepth.Load())
	}
	inner()
	outer()
	if gracefulDepth.Load() != 0 {
		t.Errorf("depth = %d after exit, want 0", gracefulDepth.Load())
	}
}

func TestDeferredJobsAreStagedWhenNonInteractive(t *testing.T) {
	ses := newSession()
	// Regression: in --yes runs, files needing a location prompt were skipped
	// and silently left in the source.
	old := ses.nonInteractive
	ses.nonInteractive = true
	t.Cleanup(func() { ses.nonInteractive = old; ses.deferredPromptJobs = nil })

	src := t.TempDir()
	dest := t.TempDir()
	file := mustWrite(t, filepath.Join(src, "trip", "IMG_1.jpg"), "x")
	ses.deferredPromptJobs = []DeferredPromptJob{{
		MediaPath: file, SourceBasePath: src, DestPath: dest, Place: place{Country: "japan"},
	}}

	if err := ses.processDeferredPromptJobs(); err != nil {
		t.Fatal(err)
	}
	mustNotExist(t, file)
	mustExist(t, filepath.Join(noGPSDir(dest), "trip", "IMG_1.jpg"))
}

func TestCorruptLocationDBDoesNotAbortOrGetOverwritten(t *testing.T) {
	ses := newSession()
	dbPath := filepath.Join(t.TempDir(), "locations.json")
	mustWrite(t, dbPath, "{not json")
	t.Setenv("GOPHOTO_LOCATIONS_DB", dbPath)

	if err := ses.processOrganizeByLocation(t.TempDir(), t.TempDir(), false, false); err != nil {
		t.Fatalf("a damaged DB must not abort the pass: %v", err)
	}
	if b, _ := os.ReadFile(dbPath); string(b) != "{not json" {
		t.Errorf("damaged DB was overwritten: %q", b)
	}
}

func TestDedupeIgnoresSymlinks(t *testing.T) {
	ses := newSession()
	// A symlink's Lstat size is the length of its target path. When that
	// equals the target file's size, the size pre-filter lets both through,
	// hashing follows the link, and link + target form a "duplicate" group in
	// which the real file could be deleted in favour of the link.
	dir := t.TempDir()
	real1 := filepath.Join(dir, "Downloads", "IMG_1.jpg")
	mustWrite(t, real1, strings.Repeat("x", len(real1))) // size == len(target path)
	link := filepath.Join(dir, "2024", "spain", "palma", "2024-06-01-1000-palma.jpg")
	os.MkdirAll(filepath.Dir(link), 0755)
	if err := os.Symlink(real1, link); err != nil {
		t.Skip("symlinks unsupported:", err)
	}
	if li, _ := os.Lstat(link); li.Size() != int64(len(real1)) {
		t.Fatalf("test setup: link size %d != file size %d", li.Size(), len(real1))
	}

	groups, err := ses.findDuplicateFiles(dir, false, 1, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(groups) != 0 {
		t.Errorf("symlink and its target were grouped as duplicates: %+v", groups)
	}
}

func TestPoolHonoursInterruptBeforeStart(t *testing.T) {
	ses := newSession()
	// Regression: a Ctrl+C during the scan only set `interrupted`; the pool's
	// fresh cancellation manager ignored it and processed every job.
	dir := t.TempDir()
	src := mustWrite(t, filepath.Join(dir, "src", "a.jpg"), "photo")
	jobs := []WorkJob{{PhotoPath: src, DestPath: filepath.Join(dir, "lib"), SourceBasePath: filepath.Join(dir, "src"), JobType: "process"}}

	withInterrupt(t)
	if err := ses.processJobsConcurrentlyWithProgress(jobs, 2, false); !errors.Is(err, errInterrupted) {
		t.Fatalf("err = %v, want errInterrupted", err)
	}
	mustExist(t, src)
	mustNotExist(t, filepath.Join(dir, "lib"))
}

func TestGPSScanStopsAfterInterrupt(t *testing.T) {
	ses := newSession()
	dir := t.TempDir()
	src := mustWrite(t, filepath.Join(dir, "src", "a.jpg"), "photo")

	withInterrupt(t)
	if err := ses.processPhotosConcurrently(filepath.Join(dir, "src"), filepath.Join(dir, "lib"), 2, false, false); !errors.Is(err, errInterrupted) {
		t.Fatalf("err = %v, want errInterrupted", err)
	}
	mustExist(t, src)
}

func TestRemoveEmptyDirectoryStopsAfterInterrupt(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "d")
	junk := mustWrite(t, filepath.Join(dir, ".DS_Store"), "junk")

	withInterrupt(t)
	if err := removeEmptyDirectory(dir); !errors.Is(err, errInterrupted) {
		t.Fatalf("err = %v, want errInterrupted", err)
	}
	mustExist(t, junk)
	mustExist(t, dir)
}

func TestDedupeAsksAfterScanBeforeRemoving(t *testing.T) {
	ses := newSession()
	dir := t.TempDir()
	a := mustWrite(t, filepath.Join(dir, "x", "a.jpg"), "same-bytes")
	b := mustWrite(t, filepath.Join(dir, "y", "b.jpg"), "same-bytes")

	var asked []DuplicateGroup
	decline := func(groups []DuplicateGroup) bool { asked = groups; return false }
	if err := ses.processCleanWithConfirm(dir, false, false, 2, false, true, nil, decline); err != nil {
		t.Fatal(err)
	}
	if len(asked) != 1 || len(asked[0].Files) != 2 {
		t.Fatalf("confirmer saw %v, want one group of two files", asked)
	}
	mustExist(t, a)
	mustExist(t, b)

	accept := func([]DuplicateGroup) bool { return true }
	if err := ses.processCleanWithConfirm(dir, false, false, 2, false, true, nil, accept); err != nil {
		t.Fatal(err)
	}
	_, errA := os.Stat(a)
	_, errB := os.Stat(b)
	if (errA == nil) == (errB == nil) {
		t.Errorf("want exactly one copy kept, got a=%v b=%v", errA, errB)
	}
}

func TestDedupeConfirmPromptDefaultsToNo(t *testing.T) {
	ses := newSession()
	old := ses.stdin
	t.Cleanup(func() { ses.stdin = old })
	groups := []DuplicateGroup{{Size: 10, Files: []DuplicateFile{{Path: "a"}, {Path: "b"}}}}
	for input, want := range map[string]bool{"": false, "\n": false, "n\n": false, "y\n": true, "YES\n": true} {
		ses.stdin = bufio.NewReader(strings.NewReader(input))
		if got := ses.promptDuplicateRemoval(t.TempDir(), groups); got != want {
			t.Errorf("input %q: got %v, want %v", input, got, want)
		}
	}
}

func TestDeferredJobsSkippedAtPromptAreStaged(t *testing.T) {
	ses := newSession()
	// Regression: "skip" or Enter filed the photo under a fake
	// unknown-country/unknown-city place, and a stdin read error left it in
	// the source uncounted. All of them now stage the file in NO-GPS.
	cases := []struct {
		name, input string
	}{
		{"skip", "skip\n"},
		{"enter", "\n"},
		{"eof", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			oldNI, oldStdin := ses.nonInteractive, ses.stdin
			ses.nonInteractive = false
			ses.stdin = bufio.NewReader(strings.NewReader(c.input))
			t.Cleanup(func() { ses.nonInteractive, ses.stdin = oldNI, oldStdin; ses.deferredPromptJobs = nil })

			src, dest := t.TempDir(), t.TempDir()
			a := mustWrite(t, filepath.Join(src, "trip", "IMG_1.jpg"), "one")
			b := mustWrite(t, filepath.Join(src, "trip", "IMG_2.jpg"), "two")
			// Same unparseable place twice: one answer must cover both, since
			// the input holds only one.
			ses.deferredPromptJobs = []DeferredPromptJob{
				{MediaPath: a, SourceBasePath: src, DestPath: dest, Place: place{Country: "japan"}},
				{MediaPath: b, SourceBasePath: src, DestPath: dest, Place: place{Country: "japan"}},
			}

			if err := ses.processDeferredPromptJobs(); err != nil {
				t.Fatal(err)
			}
			mustNotExist(t, a)
			mustNotExist(t, b)
			mustExist(t, filepath.Join(noGPSDir(dest), "trip", "IMG_1.jpg"))
			mustExist(t, filepath.Join(noGPSDir(dest), "trip", "IMG_2.jpg"))
			for _, year := range []string{"0001", "1970"} {
				mustNotExist(t, filepath.Join(dest, year))
			}
		})
	}
}

func TestToolsAreShieldedFromCtrlC(t *testing.T) {
	// The terminal signals the whole foreground group, so a helper must not
	// be in this program's group.
	cmd := toolCommand(context.Background(), "sleep", "5")
	if err := cmd.Start(); err != nil {
		t.Skip(err)
	}
	defer func() { cmd.Process.Kill(); cmd.Wait() }()
	pgid, err := syscall.Getpgid(cmd.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	if pgid == syscall.Getpgrp() {
		t.Error("the helper is in this program's process group")
	}
}
