package main

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// plannedTree is tree as the running preview's plan leaves it.
func (ses *session) plannedTree(t *testing.T, root string) map[string]string {
	t.Helper()
	files := map[string]string{}
	add := func(p string) {
		b, err := os.ReadFile(ses.realPath(p))
		if err != nil {
			t.Fatal(err)
		}
		rel, _ := filepath.Rel(root, p)
		files[rel] = string(b)
	}
	for _, p := range ses.sortPlan.under(root, nil) {
		add(p)
	}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && !ses.sortPlan.isGone(p) {
			add(p)
		}
		return nil // root may not exist yet
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

// foldersIn lists every folder under root except the tool's own.
func foldersIn(t *testing.T, root string) map[string]bool {
	t.Helper()
	dirs := map[string]bool{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if p != root && strings.HasPrefix(d.Name(), ".") {
				return filepath.SkipDir
			}
			rel, _ := filepath.Rel(root, p)
			dirs[rel] = true
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return dirs
}

func setTags(t *testing.T, path string, tags ...string) {
	t.Helper()
	args := append([]string{"-q", "-overwrite_original"}, tags...)
	if out, err := exec.Command("exiftool", append(args, path)...).CombinedOutput(); err != nil {
		t.Fatalf("exiftool: %v %s", err, out)
	}
}

func copyOf(t *testing.T, src, dst string) {
	t.Helper()
	b, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	mustWrite(t, dst, string(b))
}

func withoutTrash(files map[string]string) map[string]string {
	for p := range files {
		if strings.HasPrefix(p, trashDirName) {
			delete(files, p)
		}
	}
	return files
}

// The preview must show what the real sort then does, for every pass.
func TestSortPreviewMatchesTheRealSort(t *testing.T) {
	ses := newSession()
	ses.requireHeicTools(t)
	ses.hermetic(t)
	useTrashFolder(t)
	base := absPath(t.TempDir())
	src, lib := filepath.Join(base, "src"), filepath.Join(base, "lib")
	in := func(parts ...string) string { return filepath.Join(append([]string{src}, parts...)...) }
	const noGPS = "-GPS:all="

	// Pass 1: by GPS, with a byte-identical copy.
	writeTestJPEG(t, in("trip", "paris.jpg"), 10, 48.8584, 2.2945, "2024:06:01 10:00:00")
	copyOf(t, in("trip", "paris.jpg"), in("trip", "deep", "er", "again.jpg"))
	// Two photos that want the same name.
	writeTestJPEG(t, in("a", "one.jpg"), 40, 51.5007, -0.1246, "2023:02:03 11:12:13")
	writeTestJPEG(t, in("b", "two.jpg"), 60, 51.5007, -0.1246, "2023:02:03 11:12:14")
	// Pass 2: by the place in the name.
	writeTestJPEG(t, in("2022-03-04 tokyo.jpg"), 80, 1, 1, "2022:03:04 09:00:00")
	setTags(t, in("2022-03-04 tokyo.jpg"), noGPS)
	// Pass 3: by the date of a photo that this very run places.
	writeTestJPEG(t, in("camera", "DSC1.jpg"), 100, 1, 1, "2024:06:01 12:00:00")
	setTags(t, in("camera", "DSC1.jpg"), noGPS)
	// Pass 4: by date only.
	writeTestJPEG(t, in("camera", "DSC2.jpg"), 120, 1, 1, "2019:09:09 12:00:00")
	setTags(t, in("camera", "DSC2.jpg"), noGPS)
	// Nothing to go by: stays in NO-GPS.
	writeTestJPEG(t, in("mystery", "x.jpg"), 140, 1, 1, "2024:06:01 12:00:00")
	setTags(t, in("mystery", "x.jpg"), "-all=")
	// A screenshot, and one left over from an earlier run.
	writeTestJPEG(t, in("shot.jpg"), 160, 1, 1, "2024:06:01 12:00:00")
	setTags(t, in("shot.jpg"), noGPS, "-UserComment=Screenshot")
	writeTestJPEG(t, filepath.Join(lib, noGPSDirName, "old", "shot.jpg"), 170, 1, 1, "2024:06:01 12:00:00")
	setTags(t, filepath.Join(lib, noGPSDirName, "old", "shot.jpg"), noGPS, "-UserComment=Screenshot")
	// Pass 5: a photo the library has elsewhere, and a JPG made from a HEIC.
	writeTestJPEG(t, in("dup.jpg"), 180, 41.9022, 12.4539, "2021:05:05 08:00:00")
	copyOf(t, in("dup.jpg"), filepath.Join(lib, "2021", "italy", "rome", "2021-05-05-0800-rome.jpg"))
	writeTestJPEG(t, in("dup2.jpg"), 190, 41.9022, 12.4539, "2021:05:06 08:00:00")
	copyOf(t, in("dup2.jpg"), filepath.Join(lib, "favourites", "best.jpg"))
	writePattern(t, in("phone", "IMG_1.jpg"), 320, 240, 0)
	ses.toHEIC(t, in("phone", "IMG_1.jpg"), in("phone", "IMG_1.HEIC"))
	for _, p := range []string{in("phone", "IMG_1.jpg"), in("phone", "IMG_1.HEIC")} {
		stampCapture(t, p, "2020:07:07 10:00:00", "123")
		stampGPS(t, p, 35.68, 139.69)
	}
	// Edit files: beside a GPS photo, a staged one, and duplicates.
	mustWrite(t, in("trip", "paris.xmp"), "paris edits")
	mustWrite(t, in("camera", "DSC1.jpg.xmp"), "dsc1 edits")
	mustWrite(t, in("mystery", "x.AAE"), "x edits")
	mustWrite(t, in("dup.xmp"), "adopted by the library's copy")
	mustWrite(t, in("dup2.xmp"), "differs")
	mustWrite(t, filepath.Join(lib, "favourites", "best.xmp"), "the library's own edits")
	// Not photos: they, and the folders holding them, stay.
	mustWrite(t, in("trip", "deep", "notes.txt"), "keep")
	mustWrite(t, in("camera", ".DS_Store"), "junk")
	if err := os.MkdirAll(in("already", "empty"), 0755); err != nil {
		t.Fatal(err)
	}

	srcBefore, libBefore, dirsBefore := tree(t, src), tree(t, lib), foldersIn(t, base)
	var srcPlan, libPlan map[string]string
	ses.onPreviewEnd = func() { srcPlan, libPlan = ses.plannedTree(t, src), ses.plannedTree(t, lib) }
	t.Cleanup(func() { ses.onPreviewEnd = func() {} })
	var err error
	out := captureStdout(t, func() { err = ses.runSort(src, lib, 1, true, false, false) })
	if err != nil {
		t.Fatal(err)
	}
	wantTree(t, src, srcBefore)
	wantTree(t, lib, libBefore)
	if len(foldersIn(t, base)) != len(dirsBefore) {
		t.Error("the preview changed folders")
	}
	mustNotExist(t, os.Getenv("GOPHOTO_LOCATIONS_DB"))

	if err := ses.runSort(src, lib, 1, false, false, false); err != nil {
		t.Fatal(err)
	}
	// Junk goes with its folder, which the plan leaves to the folder list.
	delete(srcPlan, filepath.Join("camera", ".DS_Store"))
	wantTree(t, src, srcPlan)
	real := withoutTrash(tree(t, lib))
	for p, content := range real {
		if libPlan[p] != content {
			t.Errorf("the preview did not put this photo at %s", p)
		}
	}
	for p := range libPlan {
		if _, ok := real[p]; !ok {
			t.Errorf("the preview showed %s, which the sort did not make", p)
		}
	}

	// Check that the fixture really used every pass.
	for _, want := range []string{
		"2024/france/paris/2024-06-01-1000-paris.jpg", "2023/united-kingdom/london/2023-02-03-1112-london-1.jpg",
		"2022/japan/tokyo/2022-03-04-0900-tokyo.jpg", "2024/france/paris/2024-06-01-1200-paris.jpg",
		"2019/September/2019-09-09-1200.jpg", "NO-GPS/mystery/x.jpg", "screenshots/shot.jpg", "screenshots/shot-1.jpg",
		"favourites/best.jpg",
	} {
		if _, ok := real[filepath.FromSlash(want)]; !ok {
			t.Errorf("the sort did not make %s; it made %v", want, sortedNames(real))
		}
		if !strings.Contains(out, want) && want != "favourites/best.jpg" && !strings.HasPrefix(want, "screenshots/shot") {
			t.Errorf("the preview's text doesn't mention %s", want)
		}
	}
	for p := range real {
		if strings.HasPrefix(p, filepath.Join("2020", "japan")) && isJPEGFile(p) {
			t.Errorf("the JPG made from a HEIC is still there: %s", p)
		}
	}

	// The folders it said it would remove are those that went.
	after := foldersIn(t, base)
	for dir := range dirsBefore {
		listed := strings.Contains(out, "Would remove empty folder "+filepath.Join(base, dir)+"\n") ||
			strings.HasPrefix(dir, "lib") && strings.Contains(out, "Would remove empty folder "+strings.TrimPrefix(dir, "lib"+string(filepath.Separator))+"\n")
		if listed == after[dir] {
			t.Errorf("folder %s: listed for removal %v, still there %v", dir, listed, after[dir])
		}
	}
}

func sortedNames(files map[string]string) []string {
	counts := map[string]int{}
	for p := range files {
		counts[p] = 1
	}
	return sortedKeys(counts)
}

func TestSortPreviewIntoANewLibrary(t *testing.T) {
	ses := newSession()
	requireExiftoolForTest(t)
	ses.hermetic(t)
	src, lib := t.TempDir(), filepath.Join(t.TempDir(), "new")
	writeTestJPEG(t, filepath.Join(src, "a.jpg"), 10, 48.8584, 2.2945, "2024:06:01 10:00:00")
	writeTestJPEG(t, filepath.Join(src, "b.jpg"), 90, 1, 1, "2024:06:01 11:00:00")
	setTags(t, filepath.Join(src, "b.jpg"), "-GPS:all=")
	var err error
	out := captureStdout(t, func() { err = ses.runSort(src, lib, 4, true, false, false) })
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "2024/france/paris/2024-06-01-1100-paris.jpg") {
		t.Errorf("no place shown for the photo without GPS:\n%s", out)
	}
	if !strings.Contains(out, "2 media files (+2)") {
		t.Errorf("wrong totals:\n%s", out)
	}
	mustNotExist(t, lib)
}
