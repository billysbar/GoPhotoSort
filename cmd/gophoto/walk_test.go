package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// awkwardFolder builds a folder holding everything a walk must stay out of,
// plus one ordinary photo, and returns the photos that must not be touched.
func awkwardFolder(t *testing.T, root string) (offLimits []string) {
	t.Helper()
	for i, rel := range []string{
		"Photos Library.photoslibrary/originals/A/A1.jpeg",
		"Old.PhotosLibrary/originals/B1.jpeg",
		"Catalog Previews.lrdata/c.jpg",
		"Photo Booth Library/Pictures/d.jpg",
		".Trashes/501/deleted.jpg",
		".hidden/e.jpg",
		"$RECYCLE.BIN/f.jpg",
	} {
		p := filepath.Join(root, filepath.FromSlash(rel))
		mkParent(t, p)
		writeTestJPEG(t, p, uint8(10+i*20), 48.85, 2.35, "2024:06:01 14:00:00")
		offLimits = append(offLimits, p)
	}
	if err := os.MkdirAll(filepath.Join(root, "Photos Library.photoslibrary", "scopes", "empty"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeTestJPEG(t, filepath.Join(root, "IMG_1.jpg"), 200, 48.85, 2.35, "2024:06:01 15:00:00")
	return offLimits
}

func mkParent(t *testing.T, p string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
}

// useTrashFolder makes removed files go to the .gophoto-trash folder, so tests
// never use the real Trash.
func useTrashFolder(t *testing.T) {
	t.Helper()
	old := macTrashCommand
	macTrashCommand = ""
	t.Cleanup(func() { macTrashCommand = old })
}

func TestSortLeavesManagedAndHiddenFoldersAlone(t *testing.T) {
	ses := newSession()
	requireExiftoolForTest(t)
	useTrashFolder(t)
	src, lib := t.TempDir(), t.TempDir()
	offLimits := awkwardFolder(t, src)

	if err := ses.runSort(src, lib, 2, false, false, false); err != nil {
		t.Fatal(err)
	}
	for _, p := range offLimits {
		mustExist(t, p)
	}
	mustExist(t, filepath.Join(src, "Photos Library.photoslibrary", "scopes", "empty"))
	if n := ses.countMediaFiles(lib); n != 1 {
		t.Errorf("library has %d photos, want only the ordinary one", n)
	}
}

func TestOtherCommandsStayOutOfManagedFolders(t *testing.T) {
	ses := newSession()
	requireExiftoolForTest(t)
	useTrashFolder(t)
	src := t.TempDir()
	offLimits := awkwardFolder(t, src)
	// A copy of a library's photo must not make dedupe look inside it.
	data, err := os.ReadFile(offLimits[0])
	if err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(src, "2024-06-01-1400-paris.jpg"), string(data))

	for _, args := range [][]string{{"dedupe", src, "-y"}, {"tidy", src, "-y"}, {"fix-dates", src, "-y"}} {
		if code := ses.run(args); code != 0 {
			t.Errorf("%s exited %d", args[0], code)
		}
		for _, p := range offLimits {
			mustExist(t, p)
		}
		mustExist(t, filepath.Join(src, "Photos Library.photoslibrary", "scopes", "empty"))
	}
}

func TestManagedFoldersRefusedAsTargets(t *testing.T) {
	ses := newSession()
	requireExiftoolForTest(t)
	root := t.TempDir()
	inside := filepath.Join(root, "Photos Library.photoslibrary", "originals")
	other := filepath.Join(root, "other")
	for _, d := range []string{inside, other} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{
		{"sort", inside, other, "-y"}, {"sort", other, inside, "-y"},
		{"dedupe", inside, "-y"}, {"tidy", inside, "-y"}, {"fix-dates", inside, "-y"},
		{"convert", other, inside},
	} {
		if code := ses.run(args); code != 1 {
			t.Errorf("%v exited %d, want 1", args, code)
		}
	}
	mustExist(t, inside)
}

func TestSortNeverActsOnLinkTargets(t *testing.T) {
	ses := newSession()
	requireExiftoolForTest(t)
	useTrashFolder(t)
	root := t.TempDir()
	src, lib, elsewhere := filepath.Join(root, "src"), filepath.Join(root, "lib"), filepath.Join(root, "elsewhere")
	original := filepath.Join(elsewhere, "original.jpg")
	mkParent(t, original)
	writeTestJPEG(t, original, 50, 48.85, 2.35, "2024:06:01 14:00:00")
	data, _ := os.ReadFile(original)
	mustWrite(t, filepath.Join(src, "a.jpg"), string(data))
	link := filepath.Join(src, "link.jpg")
	if err := os.Symlink(original, link); err != nil {
		t.Skip(err)
	}
	if err := ses.runSort(src, lib, 1, false, false, false); err != nil {
		t.Fatal(err)
	}
	mustExist(t, original)
	if _, err := os.Lstat(link); err != nil {
		t.Errorf("the link should be left where it was: %v", err)
	}
}

func TestDiscardRemovesTheLinkNotItsTarget(t *testing.T) {
	ses := newSession()
	root := t.TempDir()
	target := mustWrite(t, filepath.Join(root, "elsewhere", "real.jpg"), "photo")
	link := filepath.Join(root, "work", "link.jpg")
	mkParent(t, link)

	fakeTrash := mustWrite(t, filepath.Join(root, "trash"), "#!/bin/sh\nrm \"$@\"\n")
	if err := os.Chmod(fakeTrash, 0o755); err != nil {
		t.Fatal(err)
	}
	old := macTrashCommand
	t.Cleanup(func() { macTrashCommand = old })
	for _, cmd := range []string{"", fakeTrash} {
		if err := os.Symlink(target, link); err != nil {
			t.Skip(err)
		}
		macTrashCommand = cmd
		if err := ses.discardFiles(filepath.Dir(link), []string{link})[0]; err != nil {
			t.Errorf("trash command %q: %v", cmd, err)
		}
		mustExist(t, target)
		if _, err := os.Lstat(link); !os.IsNotExist(err) {
			t.Errorf("trash command %q: the link is still there (%v)", cmd, err)
		}
	}
}

func TestUnreadableFolderDoesNotStopTheRun(t *testing.T) {
	ses := newSession()
	requireExiftoolForTest(t)
	if os.Getuid() == 0 {
		t.Skip("root can read everything")
	}
	useTrashFolder(t)
	src, lib := t.TempDir(), t.TempDir()
	writeTestJPEG(t, filepath.Join(src, "IMG_1.jpg"), 90, 48.85, 2.35, "2024:06:01 14:00:00")
	locked := filepath.Join(src, "locked")
	trashes := filepath.Join(src, ".Trashes") // unreadable on Mac drives; not worth an error
	for _, d := range []string{locked, trashes} {
		if err := os.Mkdir(d, 0o333); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.Chmod(d, 0o755) })
	}

	err := ses.runSort(src, lib, 1, false, false, false)
	var ff *fileFailures
	if !errors.As(err, &ff) || !strings.Contains(err.Error(), "locked") {
		t.Errorf("err = %v, want the locked folder reported", err)
	}
	if err != nil && strings.Contains(err.Error(), ".Trashes") {
		t.Errorf("system folder reported: %v", err)
	}
	if n := ses.countMediaFiles(lib); n != 1 {
		t.Errorf("library has %d photos, want 1", n)
	}
	if code := ses.run([]string{"dedupe", src, "-y"}); code != 1 {
		t.Errorf("dedupe exited %d, want 1 when a folder can't be read", code)
	}
	os.Remove(locked)
	if code := ses.run([]string{"scan", src}); code != 0 {
		t.Errorf("scan exited %d with only a system folder unreadable", code)
	}
}

func TestCommandsFollowALinkedFolderArgument(t *testing.T) {
	ses := newSession()
	requireExiftoolForTest(t)
	useTrashFolder(t)
	root := t.TempDir()
	mustWrite(t, filepath.Join(root, "real", "a.jpg"), "same")
	copied := mustWrite(t, filepath.Join(root, "real", "a copy.jpg"), "same")
	link := filepath.Join(root, "link")
	if err := os.Symlink(filepath.Join(root, "real"), link); err != nil {
		t.Skip(err)
	}
	if code := ses.run([]string{"dedupe", link, "-y"}); code != 0 {
		t.Fatalf("exit %d", code)
	}
	mustNotExist(t, copied)
}

func TestWalkSkipsNestedLibrary(t *testing.T) {
	ses := newSession()
	src := t.TempDir()
	lib := filepath.Join(src, "Sorted")
	mustWrite(t, filepath.Join(lib, "2024", "a.jpg"), "a")
	want := mustWrite(t, filepath.Join(src, "import", "b.jpg"), "b")
	files, _, err := ses.mediaFilesUnder(src, func(p string) bool { return p == lib })
	if err != nil || len(files) != 1 || files[0] != want {
		t.Errorf("got %v (%v), want only %s", files, err, want)
	}
}
