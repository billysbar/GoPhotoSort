package main

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestMain(m *testing.M) {
	// Tests must never fill the developer's real Trash: every test uses the
	// in-folder trash unless it installs a fake trash command itself.
	macTrashCommand = ""
	locks, err := os.MkdirTemp("", "gophoto-test-locks-*")
	if err != nil {
		panic(err)
	}
	folderLockDir = func() (string, error) { return locks, nil }
	code := m.Run()
	os.RemoveAll(locks)
	os.Exit(code)
}

// useTrashCommand points discardFiles at a fake macOS trash tool that moves
// its arguments into bin and fails for any path containing "stuck".
func useTrashCommand(t *testing.T) (bin string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("needs a POSIX shell")
	}
	dir := t.TempDir()
	bin = filepath.Join(dir, "bin")
	if err := os.Mkdir(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(dir, "trash")
	body := `#!/bin/sh
rc=0
for f in "$@"; do
  case "$f" in
    *stuck*) echo "cannot trash $f" >&2; rc=5 ;;
    *) mv "$f" "` + bin + `/" || rc=5 ;;
  esac
done
exit $rc
`
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	old := macTrashCommand
	macTrashCommand = script
	t.Cleanup(func() { macTrashCommand = old })
	return bin
}

func (ses *session) usePermanent(t *testing.T) {
	t.Helper()
	old := ses.permanentDelete
	ses.permanentDelete = true
	t.Cleanup(func() { ses.permanentDelete = old })
}

func TestDiscardToTrashFolderKeepsRelativePath(t *testing.T) {
	ses := newSession()
	root := t.TempDir()
	a := mustWrite(t, filepath.Join(root, "2024", "spain", "a.jpg"), "a")
	b := mustWrite(t, filepath.Join(root, "b.jpg"), "b")

	for i, err := range ses.discardFiles(root, []string{a, b}) {
		if err != nil {
			t.Fatalf("path %d: %v", i, err)
		}
	}
	mustNotExist(t, a)
	mustNotExist(t, b)
	stamps, err := os.ReadDir(trashFolder(root))
	if err != nil || len(stamps) != 1 {
		t.Fatalf("want one timestamped folder in %s, got %v (err %v)", trashFolder(root), stamps, err)
	}
	got := filepath.Join(trashFolder(root), stamps[0].Name())
	mustExist(t, filepath.Join(got, "2024", "spain", "a.jpg"))
	mustExist(t, filepath.Join(got, "b.jpg"))
	if d := ses.discardDestination(root); !strings.Contains(d, trashDirName) {
		t.Errorf("discardDestination = %q, want the trash folder", d)
	}
}

func TestDiscardOutsideRootUsesBaseName(t *testing.T) {
	ses := newSession()
	root, other := t.TempDir(), t.TempDir()
	p := mustWrite(t, filepath.Join(other, "x.jpg"), "x")
	if err := ses.discardFiles(root, []string{p})[0]; err != nil {
		t.Fatal(err)
	}
	stamps, _ := os.ReadDir(trashFolder(root))
	if len(stamps) != 1 {
		t.Fatalf("want one timestamped folder, got %d", len(stamps))
	}
	mustExist(t, filepath.Join(trashFolder(root), stamps[0].Name(), "x.jpg"))
}

func TestDiscardPermanent(t *testing.T) {
	ses := newSession()
	ses.usePermanent(t)
	root := t.TempDir()
	p := mustWrite(t, filepath.Join(root, "a.jpg"), "a")
	if err := ses.discardFiles(root, []string{p})[0]; err != nil {
		t.Fatal(err)
	}
	mustNotExist(t, p)
	mustNotExist(t, trashFolder(root))
	if d := ses.discardDestination(root); d != "deleted permanently" {
		t.Errorf("discardDestination = %q", d)
	}
}

func TestDiscardWithTrashCommand(t *testing.T) {
	ses := newSession()
	bin := useTrashCommand(t)
	root := t.TempDir()
	ok := mustWrite(t, filepath.Join(root, "ok.jpg"), "a")
	stuck := mustWrite(t, filepath.Join(root, "stuck.jpg"), "b")
	missing := filepath.Join(root, "missing.jpg")

	errs := ses.discardFiles(root, []string{ok, stuck, missing})
	if errs[0] != nil {
		t.Errorf("ok.jpg: %v", errs[0])
	}
	if errs[1] == nil || !strings.Contains(errs[1].Error(), "Trash") {
		t.Errorf("stuck.jpg: err = %v, want a Trash error", errs[1])
	}
	if !errors.Is(errs[2], fs.ErrNotExist) {
		t.Errorf("missing.jpg: err = %v, want not-exist (never reported as trashed)", errs[2])
	}
	mustExist(t, filepath.Join(bin, "ok.jpg"))
	mustExist(t, stuck)
	mustNotExist(t, trashFolder(root))
	if d := ses.discardDestination(root); d != "moved to the Trash" {
		t.Errorf("discardDestination = %q", d)
	}
}

func TestDiscardStopsAfterInterrupt(t *testing.T) {
	ses := newSession()
	root := t.TempDir()
	p := mustWrite(t, filepath.Join(root, "a.jpg"), "a")
	withInterrupt(t)
	if err := ses.discardFiles(root, []string{p})[0]; !errors.Is(err, errInterrupted) {
		t.Fatalf("err = %v, want errInterrupted", err)
	}
	mustExist(t, p)
}

func TestDedupeGoesToTrashAndIsNotRescanned(t *testing.T) {
	ses := newSession()
	// Regression guard: the in-folder trash must be invisible to later runs,
	// or the next dedupe would find the trashed copy again.
	root := t.TempDir()
	a := mustWrite(t, filepath.Join(root, "2024", "spain", "palma", "a.jpg"), "same-bytes")
	b := mustWrite(t, filepath.Join(root, "import", "b.jpg"), "same-bytes")
	silence(t)

	if err := ses.processClean(root, false, false, 2, false); err != nil {
		t.Fatal(err)
	}
	mustExist(t, a) // the copy in the library layout is kept
	mustNotExist(t, b)
	groups, err := ses.findDuplicateFiles(root, false, 2, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(groups) != 0 {
		t.Errorf("second scan found %d duplicate groups; the trash folder was not skipped", len(groups))
	}
	if n := ses.countMediaFiles(root); n != 1 {
		t.Errorf("countMediaFiles = %d, want 1 (trash skipped)", n)
	}
}

func TestExtractGlobalPermanentFlag(t *testing.T) {
	ses := newSession()
	old := ses.permanentDelete
	t.Cleanup(func() { ses.permanentDelete = old })
	ses.permanentDelete = false
	rest := ses.extractGlobalFlags([]string{"dedupe", "--permanent", "x"})
	if !ses.permanentDelete || len(rest) != 2 || rest[0] != "dedupe" || rest[1] != "x" {
		t.Errorf("extractGlobalFlags: permanent=%v rest=%q", ses.permanentDelete, rest)
	}
}

// silence discards stdout for the rest of the test.
func silence(t *testing.T) {
	t.Helper()
	devnull, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdout
	os.Stdout = devnull
	t.Cleanup(func() { os.Stdout = old; devnull.Close() })
}

func TestSortDuplicateSourceGoesToTrash(t *testing.T) {
	ses := newSession()
	// Regression: a source file identical to one already in the library was
	// deleted outright instead of going to the Trash.
	lib, src := t.TempDir(), t.TempDir()
	old := ses.sortLibrary
	ses.sortLibrary = lib
	t.Cleanup(func() { ses.sortLibrary = old })

	dir := filepath.Join(lib, "2024", "japan", "tokyo")
	mustWrite(t, filepath.Join(dir, "2024-04-03-1830-tokyo.jpg"), "same bytes")
	dup := mustWrite(t, filepath.Join(src, "IMG_0001.jpg"), "same bytes")

	_, outcome, err := ses.placeFile(dup, dir, "2024-04-03-1830-tokyo.jpg", false)
	if err != nil || outcome != placeAlreadyPresent {
		t.Fatalf("placeFile: outcome=%v err=%v", outcome, err)
	}
	mustNotExist(t, dup)
	trashed, _ := filepath.Glob(filepath.Join(trashFolder(lib), "*", "IMG_0001.jpg"))
	if len(trashed) != 1 {
		t.Fatalf("want the source in the library's trash folder, found %v", trashed)
	}
}

func TestTrashFolderKeepsFilesWithTheSameName(t *testing.T) {
	ses := newSession()
	root := t.TempDir()
	a := mustWrite(t, filepath.Join(t.TempDir(), "IMG_0001.jpg"), "a")
	b := mustWrite(t, filepath.Join(t.TempDir(), "IMG_0001.jpg"), "b")
	for _, err := range ses.discardFiles(root, []string{a, b}) {
		if err != nil {
			t.Fatal(err)
		}
	}
	got, _ := filepath.Glob(filepath.Join(trashFolder(root), "*", "IMG_0001*.jpg"))
	if len(got) != 2 {
		t.Fatalf("want both files kept in the trash folder, got %v", got)
	}
}
