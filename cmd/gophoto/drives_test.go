package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// otherDrive makes every move act as if the library were on another drive, as
// with an SD card. Renames within the library still work.
func otherDrive(t *testing.T) {
	t.Helper()
	old := osRename
	osRename = func(src, dst string) error {
		if strings.HasPrefix(filepath.Base(src), partialPrefix) {
			return old(src, dst)
		}
		return &os.LinkError{Op: "rename", Old: src, New: dst, Err: syscall.EXDEV}
	}
	t.Cleanup(func() { osRename = old })
}

func wantOnly(t *testing.T, dir string, names ...string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range entries {
		got = append(got, e.Name())
	}
	if strings.Join(got, " ") != strings.Join(names, " ") {
		t.Errorf("%s has %v, want %v", dir, got, names)
	}
}

func wantContent(t *testing.T, path, want string) {
	t.Helper()
	if got, err := os.ReadFile(path); err != nil || string(got) != want {
		t.Errorf("%s = %q, %v; want %q", path, got, err, want)
	}
}

func TestMoveBetweenDrives(t *testing.T) {
	ses := newSession()
	otherDrive(t)
	card, lib := t.TempDir(), t.TempDir()
	src, dst := mustWrite(t, filepath.Join(card, "a.jpg"), "photo"), filepath.Join(lib, "b.jpg")
	before, err := os.Stat(src)
	if err != nil {
		t.Fatal(err)
	}
	if err := ses.safeFileMove(src, dst); err != nil {
		t.Fatal(err)
	}
	wantContent(t, dst, "photo")
	wantOnly(t, card)
	wantOnly(t, lib, "b.jpg")
	if after, err := os.Stat(dst); err != nil || !after.ModTime().Equal(before.ModTime()) {
		t.Errorf("the file's time wasn't kept: %v", err)
	}
}

func TestMoveBetweenDrivesNeverOverwrites(t *testing.T) {
	ses := newSession()
	otherDrive(t)
	card, lib := t.TempDir(), t.TempDir()
	src := mustWrite(t, filepath.Join(card, "a.jpg"), "new")
	dst := mustWrite(t, filepath.Join(lib, "a.jpg"), "old")
	if err := ses.safeFileMove(src, dst); err == nil {
		t.Error("moved over an existing file")
	}
	wantContent(t, src, "new")
	wantContent(t, dst, "old")
	wantOnly(t, lib, "a.jpg")
}

func TestFailedCopyBetweenDrivesKeepsTheOriginal(t *testing.T) {
	ses := newSession()
	card, lib := t.TempDir(), t.TempDir()
	src := mustWrite(t, filepath.Join(card, "a.jpg"), "photo")
	old := osRename
	t.Cleanup(func() { osRename = old })
	osRename = func(string, string) error { return errors.New("the drive went away") }
	if err := ses.safeFileMove(src, filepath.Join(lib, "a.jpg")); err == nil {
		t.Error("no error for a copy that failed")
	}
	wantContent(t, src, "photo")
	wantOnly(t, lib) // no half-written or empty file
}

func TestMoveFromReadOnlyDriveKeepsBoth(t *testing.T) {
	ses := newSession()
	if os.Getuid() == 0 {
		t.Skip("root can remove anything")
	}
	otherDrive(t)
	card, lib := t.TempDir(), t.TempDir()
	src, dst := mustWrite(t, filepath.Join(card, "a.jpg"), "photo"), filepath.Join(lib, "a.jpg")
	if err := os.Chmod(card, 0555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(card, 0755) })
	if err := ses.safeFileMove(src, dst); err == nil {
		t.Error("no error although the original is still there")
	}
	wantContent(t, src, "photo")
	wantContent(t, dst, "photo")
}

func TestSortFromAnotherDrive(t *testing.T) {
	ses := newSession()
	requireExiftoolForTest(t)
	ses.hermetic(t)
	silence(t)
	otherDrive(t)
	card, lib := t.TempDir(), t.TempDir()
	writeTestJPEG(t, filepath.Join(card, "a.jpg"), 10, 35.68, 139.69, "2024:06:01 10:00:00")
	writeTestJPEG(t, filepath.Join(card, "b.jpg"), 90, 0, 0, "2020:02:02 10:00:00")
	if err := ses.runSort(card, lib, 2, false, false, false); err != nil {
		t.Fatal(err)
	}
	if in, out := ses.countMediaFiles(card), ses.countMediaFiles(lib); in != 0 || out != 2 {
		t.Errorf("%d photos left on the card and %d in the library, want 0 and 2", in, out)
	}
}

func TestMoveBetweenDrivesFlushesBeforeRemovingTheOriginal(t *testing.T) {
	ses := newSession()
	otherDrive(t)
	card, lib := t.TempDir(), t.TempDir()
	src := mustWrite(t, filepath.Join(card, "a.jpg"), "photo")
	var synced []string
	old := syncDir
	t.Cleanup(func() { syncDir = old })
	syncDir = func(dir string) error {
		mustExist(t, src)
		synced = append(synced, dir)
		return old(dir)
	}
	japan := filepath.Join(lib, "2024", "japan")
	if _, _, err := ses.placeFile(src, japan, "a.jpg", false); err != nil {
		t.Fatal(err)
	}
	mustNotExist(t, src)
	// The photo's folder, then the ones holding the two new folders.
	want := []string{japan, filepath.Join(lib, "2024"), lib}
	if strings.Join(synced, " ") != strings.Join(want, " ") {
		t.Errorf("flushed %v, want %v", synced, want)
	}

	// The next photo there needs only the photo's own folder.
	src, synced = mustWrite(t, filepath.Join(card, "b.jpg"), "another"), nil
	if _, _, err := ses.placeFile(src, japan, "b.jpg", false); err != nil {
		t.Fatal(err)
	}
	if len(synced) != 1 || synced[0] != japan {
		t.Errorf("flushed %v, want only %s", synced, japan)
	}
}

func TestMoveBetweenDrivesKeepsTheOriginalIfFlushingFails(t *testing.T) {
	ses := newSession()
	otherDrive(t)
	card, lib := t.TempDir(), t.TempDir()
	src, dst := mustWrite(t, filepath.Join(card, "a.jpg"), "photo"), filepath.Join(lib, "a.jpg")
	old := syncDir
	t.Cleanup(func() { syncDir = old })
	syncDir = func(string) error { return syscall.EIO }
	if err := ses.safeFileMove(src, dst); !errors.Is(err, syscall.EIO) {
		t.Errorf("err = %v, want the drive's error", err)
	}
	wantContent(t, src, "photo")
	wantContent(t, dst, "photo")
}
