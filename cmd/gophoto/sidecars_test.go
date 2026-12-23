package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOwnsSidecar(t *testing.T) {
	ses := newSession()
	all := []string{"IMG_1.CR3", "IMG_1.HEIC", "IMG_1.JPG", "IMG_1.MOV", "IMG_10.JPG", "notes.txt"}
	for _, c := range []struct {
		sidecar string
		names   []string
		want    string
	}{
		{"IMG_1.xmp", all, "IMG_1.CR3"},
		{"IMG_1.XMP", all[1:], "IMG_1.HEIC"},
		{"IMG_1.AAE", all[2:], "IMG_1.JPG"},
		{"IMG_1.xmp", all[3:], "IMG_1.MOV"},
		{"IMG_1.THM", all, "IMG_1.MOV"},
		{"IMG_1.JPG.xmp", all, "IMG_1.JPG"},
		{"IMG_1.xmp", []string{"IMG_1.png", "IMG_1.jpg"}, "IMG_1.jpg"},
		{"IMG_2.xmp", all, ""},
		{"notes.xmp", all, ""},
	} {
		var owners []string
		for _, n := range c.names {
			if ses.isMediaFile(n) && ses.ownsSidecar(n, c.sidecar, c.names) {
				owners = append(owners, n)
			}
		}
		if strings.Join(owners, " ") != c.want {
			t.Errorf("%s among %v belongs to %v, want %q", c.sidecar, c.names, owners, c.want)
		}
	}
}

// writeRaw writes a photo with a RAW file's name. exiftool goes by content.
func writeRaw(t *testing.T, path string, shade uint8, lat, lon float64, date string) {
	t.Helper()
	jpg := path + ".jpg"
	writeTestJPEG(t, jpg, shade, lat, lon, date)
	if err := os.Rename(jpg, path); err != nil {
		t.Fatal(err)
	}
}

func TestSortMovesEditFiles(t *testing.T) {
	ses := newSession()
	requireExiftoolForTest(t)
	ses.hermetic(t)
	useTrashFolder(t)
	src, lib := t.TempDir(), t.TempDir()
	const day = "2024:06:01 10:00:00"
	writeRaw(t, filepath.Join(src, "IMG_1.CR3"), 10, 35.68, 139.69, day)
	writeTestJPEG(t, filepath.Join(src, "IMG_1.JPG"), 20, 35.68, 139.69, day)
	mustWrite(t, filepath.Join(src, "IMG_1.XMP"), "raw edits")
	mustWrite(t, filepath.Join(src, "IMG_1.JPG.xmp"), "jpg edits")
	// Placed by a later pass, by way of NO-GPS.
	writeTestJPEG(t, filepath.Join(src, "sub", "IMG_2.jpg"), 30, 1, 1, "2024:06:01 11:00:00")
	setTags(t, filepath.Join(src, "sub", "IMG_2.jpg"), "-GPS:all=")
	mustWrite(t, filepath.Join(src, "sub", "IMG_2.aae"), "phone edits")
	orphan := mustWrite(t, filepath.Join(src, "IMG_9.xmp"), "no photo")
	before := tree(t, src)

	if err := ses.runSort(src, lib, 4, false, false, false); err != nil {
		t.Fatal(err)
	}
	tokyo := filepath.Join(lib, "2024", "japan", "tokyo")
	wantContent(t, filepath.Join(tokyo, "2024-06-01-1000-tokyo.XMP"), "raw edits")
	wantContent(t, filepath.Join(tokyo, "2024-06-01-1000-tokyo.JPG.xmp"), "jpg edits")
	wantContent(t, filepath.Join(tokyo, "2024-06-01-1100-tokyo.aae"), "phone edits")
	mustExist(t, filepath.Join(tokyo, "2024-06-01-1000-tokyo.CR3"))
	wantTree(t, src, map[string]string{filepath.Base(orphan): "no photo"})

	if err := ses.undoLast(lib, false, true); err != nil {
		t.Fatal(err)
	}
	wantTree(t, src, before)
}

// Photos taken in the same minute compete for names. Each edit file must still
// belong to its own photo afterwards, whichever worker is first.
func TestSortNeverMixesUpEditFiles(t *testing.T) {
	ses := newSession()
	requireExiftoolForTest(t)
	ses.hermetic(t)
	useTrashFolder(t)
	src, lib := t.TempDir(), t.TempDir()
	photoOf := map[string]string{} // edits -> the photo they are for
	shade := uint8(0)
	add := func(name string, editNames ...string) {
		shade += 5
		p := filepath.Join(src, name)
		writeRaw(t, p, shade, 35.68, 139.69, "2024:06:01 10:00:00")
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range editNames {
			mustWrite(t, filepath.Join(src, e), "edits "+e)
			photoOf["edits "+e] = string(b)
		}
	}
	for i := range 5 {
		add(fmt.Sprintf("A%d.jpg", i), fmt.Sprintf("A%d.xmp", i))
		add(fmt.Sprintf("B%d.CR3", i))
		add(fmt.Sprintf("C%d.CR3", i), fmt.Sprintf("C%d.xmp", i))
		add(fmt.Sprintf("C%d.jpg", i), fmt.Sprintf("C%d.jpg.xmp", i))
		add(fmt.Sprintf("D%d.png", i), fmt.Sprintf("D%d.aae", i))
		add(fmt.Sprintf("E%d.jpg", i))
	}
	// An edit file in the library whose photo has gone must not be taken over.
	orphan := filepath.Join("2024", "japan", "tokyo", "2024-06-01-1000-tokyo.xmp")
	mustWrite(t, filepath.Join(lib, orphan), "old")

	if err := ses.runSort(src, lib, 8, false, false, false); err != nil {
		t.Fatal(err)
	}
	wantTree(t, src, nil)
	dir := filepath.Join(lib, "2024", "japan", "tokyo")
	files := tree(t, dir)
	names := sortedNames(files)
	found := 0
	for _, e := range names {
		if !isSidecarFile(e) {
			continue
		}
		owner := ""
		for _, n := range names {
			if ses.isMediaFile(n) && ses.ownsSidecar(n, e, names) {
				owner = n
			}
		}
		if files[e] == "old" {
			if owner != "" {
				t.Errorf("%s took over the orphaned %s", owner, e)
			}
			continue
		}
		found++
		if files[owner] != photoOf[files[e]] {
			t.Errorf("%s (%s) now belongs to %q, another photo", e, files[e], owner)
		}
	}
	if found != len(photoOf) {
		t.Errorf("%d edit files in the library, want %d", found, len(photoOf))
	}
}

func TestDedupeKeepsEdits(t *testing.T) {
	ses := newSession()
	requireExiftoolForTest(t)
	useTrashFolder(t)
	for _, c := range []struct {
		name, kept, removed   string // the edits each copy has
		wantKept, wantRemoved string // the edits beside each path afterwards
	}{
		{"moves to the kept copy", "", "edits", "edits", ""},
		{"same edits", "edits", "edits", "edits", ""},
		{"other edits", "mine", "theirs", "mine", "theirs"},
	} {
		t.Run(c.name, func(t *testing.T) {
			lib := t.TempDir()
			keep := filepath.Join(lib, "2024", "japan", "tokyo", "2024-06-01-1000-tokyo")
			extra := filepath.Join(lib, "misc", "photo copy")
			mustWrite(t, keep+".jpg", "same photo")
			mustWrite(t, extra+".jpg", "same photo")
			if c.kept != "" {
				mustWrite(t, keep+".xmp", c.kept)
			}
			mustWrite(t, extra+".xmp", c.removed)
			before := tree(t, lib)
			if code := ses.run([]string{"dedupe", lib, "--preview"}); code != 0 {
				t.Fatalf("preview: exit %d", code)
			}
			wantTree(t, lib, before)
			if code := ses.run([]string{"dedupe", lib, "--yes"}); code != 0 {
				t.Fatalf("exit %d", code)
			}
			mustExist(t, keep+".jpg")
			mustNotExist(t, extra+".jpg")
			wantContent(t, keep+".xmp", c.wantKept)
			if c.wantRemoved == "" {
				mustNotExist(t, extra+".xmp")
			} else {
				wantContent(t, extra+".xmp", c.wantRemoved)
			}
			if err := ses.undoLast(lib, false, true); err != nil {
				t.Fatal(err)
			}
			wantTree(t, lib, before)
		})
	}
}

func TestFixDatesRenamesEditFiles(t *testing.T) {
	ses := newSession()
	requireExiftoolForTest(t)
	lib := t.TempDir()
	photo := filepath.Join(lib, "2024-06-01-0000-paris.jpg")
	writeTestJPEG(t, photo, 10, 48.8584, 2.2945, "2024:06:01 00:00:00")
	setTags(t, photo, "-ModifyDate=2024:06:01 15:16:17")
	mustWrite(t, filepath.Join(lib, "2024-06-01-0000-paris.xmp"), "edits")
	if code := ses.run([]string{"fix-dates", lib, "--yes"}); code != 0 {
		t.Fatalf("exit code %d", code)
	}
	mustExist(t, filepath.Join(lib, "2024-06-01-1516-paris.jpg"))
	wantContent(t, filepath.Join(lib, "2024-06-01-1516-paris.xmp"), "edits")
}

func TestHeicPairsKeepsJPGsWithEdits(t *testing.T) {
	ses := newSession()
	ses.requireHeicTools(t)
	dir := t.TempDir()
	jpg, heic := filepath.Join(dir, "IMG_1.jpg"), filepath.Join(dir, "IMG_1.HEIC")
	writePattern(t, jpg, 320, 240, 0)
	ses.toHEIC(t, jpg, heic)
	stampCapture(t, jpg, "2024:06:01 10:00:00", "123")
	stampCapture(t, heic, "2024:06:01 10:00:00", "123")
	count := func() (int, int) {
		pairs, reviews, err := ses.findHeicPairs(dir, 1)
		if err != nil {
			t.Fatal(err)
		}
		return len(pairs), len(reviews)
	}
	mustWrite(t, filepath.Join(dir, "IMG_1.aae"), "the HEIC's")
	if p, r := count(); p != 1 || r != 0 {
		t.Fatalf("%d pairs, %d reviews; want the plain conversion found", p, r)
	}
	mustWrite(t, filepath.Join(dir, "IMG_1.jpg.xmp"), "the JPG's")
	if p, r := count(); p != 0 || r != 1 {
		t.Errorf("%d pairs, %d reviews; want the edited JPG kept for review", p, r)
	}
}

func TestEditFileLeftBehindIsReported(t *testing.T) {
	ses := newSession()
	src, lib := t.TempDir(), t.TempDir()
	photo := mustWrite(t, filepath.Join(src, "a.jpg"), "photo")
	edits := mustWrite(t, filepath.Join(src, "a.xmp"), "edits")
	old := osRename
	t.Cleanup(func() { osRename = old })
	osRename = func(from, to string) error {
		if filepath.Ext(from) == ".xmp" {
			return os.ErrPermission
		}
		return old(from, to)
	}
	_, _, err := ses.placeFile(photo, lib, "b.jpg", false)
	if err == nil || !strings.Contains(err.Error(), "a.xmp") {
		t.Errorf("err = %v, want one naming the edit file", err)
	}
	wantContent(t, filepath.Join(lib, "b.jpg"), "photo")
	wantContent(t, edits, "edits")
	ses.sidecarClaims.Lock()
	ses.sidecarClaims.m = map[string]bool{}
	ses.sidecarClaims.Unlock()
}
