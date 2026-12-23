package main

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestCommandsStopIfTheLogCannotBeWritten(t *testing.T) {
	ses := newSession()
	requireExiftoolForTest(t)
	ses.hermetic(t)
	src, lib := t.TempDir(), t.TempDir()
	photo := mustWrite(t, filepath.Join(src, "2024-06-01.jpg"), "x")
	mustWrite(t, filepath.Join(lib, logDirName), "a file is in the way")
	if err := ses.runSort(src, lib, 2, false, false, false); err == nil || !strings.Contains(err.Error(), "nothing was changed") {
		t.Errorf("sort = %v, want it to stop", err)
	}
	mustExist(t, photo)
}

func TestLogCheckLeavesNothingBehind(t *testing.T) {
	ses := newSession()
	lib := t.TempDir()
	stop, err := ses.startChangeLog(lib, lib, "dedupe")
	if err != nil {
		t.Fatal(err)
	}
	stop()
	mustNotExist(t, filepath.Join(lib, logDirName))
}
