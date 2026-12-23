package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// useExiftoolScript puts a shell script on PATH in place of exiftool.
func useExiftoolScript(t *testing.T, script string) {
	t.Helper()
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "exiftool"), []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestBrokenExiftoolStopsCommands(t *testing.T) {
	ses := newSession()
	ses.hermetic(t)
	useExiftoolScript(t, "echo cannot load a library >&2; exit 2")
	src, lib := t.TempDir(), t.TempDir()
	photo := mustWrite(t, filepath.Join(src, "2024-06-01-paris.jpg"), "x")
	if err := requireExiftool(); err == nil || !strings.Contains(err.Error(), "cannot load a library") {
		t.Errorf("requireExiftool = %v, want exiftool's own message", err)
	}
	if got := ses.run([]string{"sort", src, lib, "--yes"}); got != 1 {
		t.Errorf("sort exited with %d, want 1", got)
	}
	mustExist(t, photo)
}

func TestSortLeavesPhotosExiftoolCannotRead(t *testing.T) {
	ses := newSession()
	// Regression: when exiftool failed, photos were staged as having no GPS and
	// the sort reported success.
	ses.hermetic(t)
	useExiftoolScript(t, "exit 2")
	src, lib := t.TempDir(), t.TempDir()
	photo := mustWrite(t, filepath.Join(src, "2024-06-01-paris.jpg"), "x")
	if err := ses.runSort(src, lib, 2, false, false, false); err == nil {
		t.Error("sort reported success")
	}
	mustExist(t, photo)
}

func TestSortStagesAnEmptyPhoto(t *testing.T) {
	ses := newSession()
	// exiftool fails for an empty file too, but that says nothing about exiftool.
	requireExiftoolForTest(t)
	if m := ses.readMediaMeta(mustWrite(t, filepath.Join(t.TempDir(), "a.jpg"), "")); m.ReadErr != nil || m.GPSErr == nil {
		t.Errorf("ReadErr = %v, GPSErr = %v", m.ReadErr, m.GPSErr)
	}
}
