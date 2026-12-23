package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

func TestLockFolders(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no folder locks on Windows")
	}
	root := t.TempDir()
	lib, other := filepath.Join(root, "lib"), filepath.Join(root, "other")
	release, err := lockFolders(filepath.Join(lib, "in"), lib) // one inside the other is fine
	if err != nil {
		t.Fatal(err)
	}
	for _, busy := range []string{lib, filepath.Join(lib, "2024"), root} {
		if _, err := lockFolders(busy); err == nil {
			t.Errorf("%s could be taken while %s was in use", busy, lib)
		}
	}
	free, err := lockFolders(other)
	if err != nil {
		t.Errorf("an unrelated folder was refused: %v", err)
	} else {
		free()
	}
	release()
	if again, err := lockFolders(lib); err != nil {
		t.Errorf("still locked after release: %v", err)
	} else {
		again()
	}
}

func TestSortRefusesALibraryInUse(t *testing.T) {
	ses := newSession()
	requireExiftoolForTest(t)
	ses.hermetic(t)
	silence(t)
	src, lib := t.TempDir(), t.TempDir()
	photo := mustWrite(t, filepath.Join(src, "2024-06-01.jpg"), "x")
	release, err := lockFolders(lib)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if err := ses.runSort(src, lib, 1, false, true, false); err == nil {
		t.Error("sorted into a library another command was using")
	}
	mustExist(t, photo)
	if err := ses.runSort(src, lib, 1, true, true, false); err != nil {
		t.Errorf("a preview changes nothing, so it must still work: %v", err)
	}
}

func TestPlacingNeverOverwritesWithoutLocks(t *testing.T) {
	ses := newSession()
	// Another process isn't held back by this one's directory locks. Regression:
	// checking for a free name and then renaming lost photos.
	src, lib := t.TempDir(), t.TempDir()
	const workers, each = 8, 40
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		for i := 0; i < each; i++ {
			mustWrite(t, filepath.Join(src, fmt.Sprint(w), fmt.Sprintf("%d.jpg", i)), fmt.Sprintf("photo %d of %d", i, w))
		}
	}
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < each; i++ {
				p := filepath.Join(src, fmt.Sprint(w), fmt.Sprintf("%d.jpg", i))
				if _, _, err := ses.placeFile(p, lib, "2024-06-01-1405.jpg", false); err != nil {
					t.Error(err)
				}
			}
		}()
	}
	wg.Wait()
	contents := map[string]bool{}
	entries, err := os.ReadDir(lib)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		b, err := os.ReadFile(filepath.Join(lib, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		contents[string(b)] = true
	}
	if len(contents) != workers*each {
		t.Errorf("%d of %d photos survived", len(contents), workers*each)
	}
}

func TestLockFoldersWarnsWhenItCannotLock(t *testing.T) {
	old := folderLockDir
	t.Cleanup(func() { folderLockDir = old })
	blocked := filepath.Join(mustWrite(t, filepath.Join(t.TempDir(), "file"), "x"), "locks")
	folderLockDir = func() (string, error) { return blocked, nil }
	out := captureStdout(t, func() {
		release, err := lockFolders(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		release()
	})
	if !strings.Contains(out, "Don't run two at once") {
		t.Errorf("no warning: %q", out)
	}
}
