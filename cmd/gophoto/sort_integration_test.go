package main

import (
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
)

// writeTestJPEG writes a tiny JPEG with distinct pixel content (so files do
// not dedupe against each other) and optional GPS/date tags set via exiftool.
func writeTestJPEG(t *testing.T, path string, shade uint8, lat, lon float64, date string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	for x := 0; x < 8; x++ {
		for y := 0; y < 8; y++ {
			img.Set(x, y, color.RGBA{shade, shade, shade, 255})
		}
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := jpeg.Encode(f, img, nil); err != nil {
		t.Fatal(err)
	}
	f.Close()

	args := []string{"-q", "-overwrite_original"}
	if date != "" {
		args = append(args, "-DateTimeOriginal="+date)
	}
	if lat != 0 || lon != 0 {
		args = append(args,
			"-GPSLatitude="+ftoa(lat), "-GPSLatitudeRef=N",
			"-GPSLongitude="+ftoa(lon), "-GPSLongitudeRef=E")
	}
	args = append(args, path)
	if out, err := exec.Command("exiftool", args...).CombinedOutput(); err != nil {
		t.Fatalf("exiftool: %v %s", err, out)
	}
}

func ftoa(f float64) string { return strconv.FormatFloat(f, 'f', 6, 64) }

func (ses *session) countFiles(t *testing.T, dir string) int {
	t.Helper()
	n := 0
	filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() && ses.isMediaFile(p) {
			n++
		}
		return nil
	})
	return n
}

func TestSortTwiceWithLibraryInsideSource(t *testing.T) {
	ses := newSession()
	if _, err := exec.LookPath("exiftool"); err != nil {
		t.Skip("exiftool not installed")
	}
	// Hermetic: no network, no prompts.
	oldOffline, oldNonInteractive := ses.offlineGeocoding, ses.nonInteractive
	ses.offlineGeocoding, ses.nonInteractive = true, true
	t.Cleanup(func() { ses.offlineGeocoding, ses.nonInteractive = oldOffline, oldNonInteractive })
	t.Setenv("GOPHOTO_LOCATIONS_DB", filepath.Join(t.TempDir(), "locations.json"))

	root := t.TempDir()
	dest := filepath.Join(root, "Sorted") // library INSIDE the source tree

	// Tokyo is in the offline table, so no network is needed.
	writeTestJPEG(t, filepath.Join(root, "import", "IMG_0001.jpg"), 10, 35.68, 139.69, "2024:06:01 10:00:00")
	writeTestJPEG(t, filepath.Join(root, "import", "IMG_0002.jpg"), 20, 35.68, 139.69, "2024:06:01 11:00:00")
	// No GPS, date only in the filename -> date-match pass (same day as Tokyo).
	writeTestJPEG(t, filepath.Join(root, "import", "2024-06-01-1200.jpg"), 30, 0, 0, "")
	// Non-media files that must survive cleanup of the source tree.
	sidecar := mustWrite(t, filepath.Join(root, "import", "IMG_0001.xmp"), "lightroom edits")
	doc := mustWrite(t, filepath.Join(root, "docs", "notes.pdf"), "pdf")

	if err := os.MkdirAll(dest, 0755); err != nil {
		t.Fatal(err)
	}
	if err := ses.runSort(root, dest, 2, false, false, false); err != nil {
		t.Fatalf("first sort: %v", err)
	}

	tokyo := filepath.Join(dest, "2024", "japan", "tokyo")
	mustExist(t, filepath.Join(tokyo, "2024-06-01-1000-tokyo.jpg"))
	mustExist(t, filepath.Join(tokyo, "2024-06-01-1100-tokyo.jpg"))
	mustExist(t, filepath.Join(tokyo, "2024-06-01-1200-tokyo.jpg"))
	mustExist(t, filepath.Join(tokyo, "2024-06-01-1000-tokyo.xmp"))
	mustNotExist(t, sidecar)
	mustExist(t, doc)
	afterFirst := ses.countFiles(t, dest)
	if afterFirst != 3 {
		t.Fatalf("library has %d files after first sort, want 3", afterFirst)
	}

	// Second run over the same source (which now contains the library) must
	// not delete or duplicate anything. Previously every GPS library file was
	// judged "already present" against itself and removed.
	writeTestJPEG(t, filepath.Join(root, "import", "IMG_0003.jpg"), 40, 35.68, 139.69, "2024:06:02 09:00:00")
	if err := ses.runSort(root, dest, 2, false, false, false); err != nil {
		t.Fatalf("second sort: %v", err)
	}
	if got := ses.countFiles(t, dest); got != afterFirst+1 {
		t.Errorf("library has %d files after second sort, want %d", got, afterFirst+1)
	}
	mustExist(t, filepath.Join(tokyo, "2024-06-01-1000-tokyo.jpg"))
	mustExist(t, filepath.Join(tokyo, "2024-06-02-0900-tokyo.jpg"))
	mustExist(t, filepath.Join(tokyo, "2024-06-01-1000-tokyo.xmp"))
	mustNotExist(t, sidecar)
	mustExist(t, doc)

	// Source == destination is refused outright.
	if err := ses.runSort(dest, dest, 1, false, false, false); err == nil {
		t.Error("sorting a library into itself must be rejected")
	}
}

func TestReadMediaMetaRealFile(t *testing.T) {
	ses := newSession()
	if _, err := exec.LookPath("exiftool"); err != nil {
		t.Skip("exiftool not installed")
	}
	p := filepath.Join(t.TempDir(), "-leading-dash.jpg")
	writeTestJPEG(t, p, 50, 35.68, 139.69, "2024:06:01 10:00:00")

	// Relative path starting with '-' must not be parsed as an exiftool option.
	wd, _ := os.Getwd()
	if err := os.Chdir(filepath.Dir(p)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chdir(wd) })
	m := ses.readMediaMeta(filepath.Base(p))
	if !m.HasGPS || m.DateErr != nil {
		t.Fatalf("meta = %+v", m)
	}
	if m.Date.Format("2006-01-02 15:04") != "2024-06-01 10:00" {
		t.Errorf("date = %v", m.Date)
	}
}

func TestSortOnlyRemovesDuplicatesItAdded(t *testing.T) {
	ses := newSession()
	requireExiftoolForTest(t)
	ses.hermetic(t)
	silence(t)
	src, lib := t.TempDir(), filepath.Join(t.TempDir(), "lib")
	const gps = "2024:06:01 10:00:00"
	// The same photo in two albums, kept that way on purpose.
	album, misc := filepath.Join(lib, "album", "one.jpg"), filepath.Join(lib, "misc", "one.jpg")
	writeTestJPEG(t, album, 10, 35.68, 139.69, gps)
	photo, err := os.ReadFile(album)
	if err != nil {
		t.Fatal(err)
	}
	mustWrite(t, misc, string(photo))
	// The new photos: one the albums have, one twice, one on its own.
	mustWrite(t, filepath.Join(src, "again.jpg"), string(photo))
	writeTestJPEG(t, filepath.Join(src, "a.jpg"), 90, 0, 0, "2020:02:02 10:00:00")
	twice, err := os.ReadFile(filepath.Join(src, "a.jpg"))
	if err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(src, "2020-02-03 a.jpg"), string(twice))
	writeTestJPEG(t, filepath.Join(src, "b.jpg"), 200, 0, 0, "2021:02:02 10:00:00")

	if err := ses.runSort(src, lib, 2, true, false, false); err != nil {
		t.Fatal(err)
	}
	if n := ses.countFiles(t, src); n != 4 {
		t.Fatalf("preview left %d files in the source, want 4", n)
	}
	if err := ses.runSort(src, lib, 2, false, false, false); err != nil {
		t.Fatal(err)
	}
	mustExist(t, album)
	mustExist(t, misc)
	if n := ses.countMediaFiles(lib); n != 4 { // two albums, one of a, b
		t.Errorf("library has %d photos, want 4", n)
	}
	if n := ses.countMediaFiles(src); n != 0 {
		t.Errorf("%d files left in the source", n)
	}
}

func TestSortPreviewDoesNotCreateTheLibrary(t *testing.T) {
	ses := newSession()
	requireExiftoolForTest(t)
	ses.hermetic(t)
	silence(t)
	src, lib := t.TempDir(), filepath.Join(t.TempDir(), "new")
	writeTestJPEG(t, filepath.Join(src, "a.jpg"), 90, 0, 0, "2020:02:02 10:00:00")
	if code := ses.run([]string{"sort", src, lib, "-n", "-y", "--offline"}); code != 0 {
		t.Fatalf("exit %d", code)
	}
	mustNotExist(t, lib)
}

func TestSortUsesCountrySuffixesInFilenames(t *testing.T) {
	ses := newSession()
	requireExiftoolForTest(t)
	ses.hermetic(t)
	silence(t)
	src, lib := t.TempDir(), filepath.Join(t.TempDir(), "sorted")
	for i, name := range []string{
		"2020-02-15-1200-salta-argentina.jpg",
		"2020-05-15-1200-cusco-peru.jpg",
		"2020-06-15-1200-whanganui-new-zealand.jpg",
		"2020-08-15-1200-da-nang-viet-nam.jpg",
		"2020-07-15-1200-roast-turkey.jpg",
		"2020-03-15-1200-basketball-jersey.jpg",
		"2020-04-15-1200-school-reunion.jpg",
	} {
		writeTestJPEG(t, filepath.Join(src, name), uint8(i+1)*30, 0, 0, "")
	}
	if code := ses.run([]string{"sort", src, lib, "-y", "--offline"}); code != 0 {
		t.Fatalf("sort exit code %d", code)
	}
	for _, want := range []string{
		"2020/argentina/salta/2020-02-15-1200-salta.jpg",
		"2020/peru/cusco/2020-05-15-1200-cusco.jpg",
		"2020/new-zealand/whanganui/2020-06-15-1200-whanganui.jpg",
		"2020/vietnam/da-nang/2020-08-15-1200-da-nang.jpg",
		"2020/July/2020-07-15-1200.jpg",
		"2020/March/2020-03-15-1200.jpg",
		"2020/April/2020-04-15-1200.jpg",
	} {
		mustExist(t, filepath.Join(lib, filepath.FromSlash(want)))
	}
	if got := ses.countFiles(t, lib); got != 7 {
		t.Errorf("library has %d photos, want exactly 7", got)
	}
}
