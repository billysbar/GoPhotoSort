package main

import (
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// skipHeic skips a test that needs to read and write HEIC. CI sets
// GOPHOTO_TEST_HEIC=required, so there it fails instead of passing unnoticed.
func skipHeic(t *testing.T, format string, args ...any) {
	t.Helper()
	if getenv("TEST_HEIC") == "required" {
		t.Fatalf(format, args...)
	}
	t.Skipf(format, args...)
}

func (ses *session) requireHeicTools(t *testing.T) {
	t.Helper()
	requireExiftoolForTest(t)
	kind, err := findHeicConverter()
	if err != nil {
		skipHeic(t, "%v", err)
	}
	ses.activeHeicConverter = kind
}

// writePattern writes a w×h JPEG with a recognisable gradient; seed varies it.
func writePattern(t *testing.T, path string, w, h int, seed uint8) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			v := uint8((x*255/w + int(seed)) % 256)
			if y > h/2 {
				v = 255 - v
			}
			img.Set(x, y, color.RGBA{v, v, uint8(y * 255 / h), 255})
		}
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := jpeg.Encode(f, img, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatal(err)
	}
}

func (ses *session) toHEIC(t *testing.T, jpg, heic string) {
	t.Helper()
	cmd := exec.Command("sips", "-s", "format", "heic", jpg, "--out", heic)
	if ses.activeHeicConverter == "magick" {
		cmd = exec.Command("magick", jpg, "-quality", "90", heic)
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		skipHeic(t, "%s cannot write HEIC here: %v %s", ses.activeHeicConverter, err, out)
	}
}

// pairOf is the pair findHeicPairs would return for two files as they are now.
func pairOf(t *testing.T, heic, jpg string) heicPair {
	t.Helper()
	asIs := func(p string) DuplicateFile {
		info, err := os.Lstat(p)
		if err != nil {
			t.Fatal(err)
		}
		return DuplicateFile{Path: p, Size: info.Size(), ModTime: info.ModTime()}
	}
	return heicPair{HEIC: heic, JPG: jpg, heicFile: asIs(heic), jpgFile: asIs(jpg)}
}

func stampCapture(t *testing.T, path, when, subsec string) {
	t.Helper()
	if out, err := exec.Command("exiftool", "-q", "-overwrite_original",
		"-DateTimeOriginal="+when, "-SubSecTimeOriginal="+subsec, path).CombinedOutput(); err != nil {
		t.Fatalf("stamp %s: %v %s", path, err, out)
	}
}

func TestHeicPairsRemovesOnlyPlainConversions(t *testing.T) {
	ses := newSession()
	ses.requireHeicTools(t)
	lib, mirror := t.TempDir(), t.TempDir()
	dir := filepath.Join(lib, "2024", "japan", "kyoto")
	scratch := t.TempDir()

	// 1. A HEIC and a JPG made from it, same instant: the JPG goes.
	src := filepath.Join(scratch, "a.jpg")
	writePattern(t, src, 960, 640, 0)
	heicA := filepath.Join(dir, "2024-04-06-1151-kyoto.HEIC")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	ses.toHEIC(t, src, heicA)
	jpgA := filepath.Join(dir, "2024-04-06-1151-kyoto.jpg")
	writePattern(t, jpgA, 960, 640, 0)
	stampCapture(t, heicA, "2024:04:06 11:51:00", "123")
	stampCapture(t, jpgA, "2024:04:06 11:51:00", "123")
	// convert's byte-identical copy of that JPG, plus the HEIC's conversion.
	mirrorJPG := filepath.Join(mirror, "2024", "japan", "kyoto", "2024-04-06-1151-kyoto.jpg")
	if err := os.MkdirAll(filepath.Dir(mirrorJPG), 0755); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(jpgA)
	if err := os.WriteFile(mirrorJPG, data, 0644); err != nil {
		t.Fatal(err)
	}
	mirrorConv := mustWrite(t, filepath.Join(mirror, "2024", "japan", "kyoto", "2024-04-06-1151-kyoto-1.jpg"), "conversion")

	// 2. Same instant, different picture (an edit): kept, reported.
	heicB := filepath.Join(dir, "2024-04-06-1200-kyoto.HEIC")
	srcB := filepath.Join(scratch, "b.jpg")
	writePattern(t, srcB, 960, 640, 0)
	ses.toHEIC(t, srcB, heicB)
	jpgB := filepath.Join(dir, "2024-04-06-1200-kyoto.jpg")
	writePattern(t, jpgB, 960, 640, 128) // visibly different
	stampCapture(t, heicB, "2024:04:06 12:00:00", "456")
	stampCapture(t, jpgB, "2024:04:06 12:00:00", "456")

	// 3. Same picture but a different sub-second: not the same shot, kept.
	heicC := filepath.Join(dir, "2024-04-06-1300-kyoto.HEIC")
	srcC := filepath.Join(scratch, "c.jpg")
	writePattern(t, srcC, 960, 640, 40)
	ses.toHEIC(t, srcC, heicC)
	jpgC := filepath.Join(dir, "2024-04-06-1300-kyoto.jpg")
	writePattern(t, jpgC, 960, 640, 40)
	stampCapture(t, heicC, "2024:04:06 13:00:00", "111")
	stampCapture(t, jpgC, "2024:04:06 13:00:00", "222")

	pairs, reviews, err := ses.findHeicPairs(lib, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(pairs) != 1 || pairs[0].JPG != jpgA || pairs[0].HEIC != heicA {
		t.Fatalf("pairs = %+v, want only %s", pairs, jpgA)
	}
	if len(reviews) != 1 || reviews[0].JPG != jpgB {
		t.Fatalf("reviews = %+v, want only %s", reviews, jpgB)
	}

	// Preview removes nothing.
	if err := ses.removeHeicPairJPGs(lib, mirror, pairs, true); err != nil {
		t.Fatal(err)
	}
	mustExist(t, jpgA)
	mustExist(t, mirrorJPG)

	if err := ses.removeHeicPairJPGs(lib, mirror, pairs, false); err != nil {
		t.Fatal(err)
	}
	mustNotExist(t, jpgA)
	mustNotExist(t, mirrorJPG)
	for _, keep := range []string{heicA, heicB, jpgB, heicC, jpgC, mirrorConv} {
		mustExist(t, keep)
	}
}

func TestHeicPairsKeepsJPGWhenHEICVanished(t *testing.T) {
	ses := newSession()
	dir := t.TempDir()
	jpg := mustWrite(t, filepath.Join(dir, "x.jpg"), "photo")
	heic := mustWrite(t, filepath.Join(dir, "x.HEIC"), "heic")
	pairs := []heicPair{pairOf(t, heic, jpg)}
	if err := os.Remove(heic); err != nil {
		t.Fatal(err)
	}
	if err := ses.removeHeicPairJPGs(dir, "", pairs, false); err == nil {
		t.Error("expected a failure report for the missing HEIC")
	}
	mustExist(t, jpg)
}

func TestHeicPairsMirrorCopyMustBeIdentical(t *testing.T) {
	ses := newSession()
	lib, mirror := t.TempDir(), t.TempDir()
	heic := mustWrite(t, filepath.Join(lib, "a.HEIC"), "heic")
	jpg := mustWrite(t, filepath.Join(lib, "a.jpg"), "original-jpg")
	other := mustWrite(t, filepath.Join(mirror, "a.jpg"), "something else")
	if err := ses.removeHeicPairJPGs(lib, mirror, []heicPair{pairOf(t, heic, jpg)}, false); err != nil {
		t.Fatal(err)
	}
	mustNotExist(t, jpg)
	mustExist(t, other) // not a copy of the removed JPG: left alone
}

func TestThumbnailDiffHandlesRotation(t *testing.T) {
	grey := func(rows ...[2]float64) (m [][]colour) {
		for _, r := range rows {
			m = append(m, []colour{{r[0], r[0], r[0]}, {r[1], r[1], r[1]}})
		}
		return m
	}
	a := grey([2]float64{0, 10}, [2]float64{20, 30})
	if mean, area := thumbnailDiff(a, rotate90(a)); mean != 0 || area != 0 {
		t.Errorf("rotated copy: diff %v/%v, want 0", mean, area)
	}
	b := grey([2]float64{255, 245}, [2]float64{235, 225})
	if mean, _ := thumbnailDiff(a, b); mean < 100 {
		t.Errorf("different image: diff %v, want large", mean)
	}
}

func TestSortKeepsEditedJPGsBesideTheirHEIC(t *testing.T) {
	ses := newSession()
	ses.requireHeicTools(t)
	useTrashFolder(t)
	src, lib := t.TempDir(), t.TempDir()

	const w, h = 480, 360
	base := func(x, y int) color.RGBA {
		return color.RGBA{uint8(120 + x/8), uint8(90 + y/6), uint8(70 + (x+y)/12), 255}
	}
	save := func(name string, pixel func(x, y int) color.RGBA) string {
		img := image.NewRGBA(image.Rect(0, 0, w, h))
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				img.Set(x, y, pixel(x, y))
			}
		}
		p := filepath.Join(src, name)
		f, err := os.Create(p)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := jpeg.Encode(f, img, &jpeg.Options{Quality: 92}); err != nil {
			t.Fatal(err)
		}
		return p
	}
	edits := map[string]func(x, y int) color.RGBA{
		"conversion": base,
		"black-and-white": func(x, y int) color.RGBA {
			c := base(x, y)
			l := uint8((299*int(c.R) + 587*int(c.G) + 114*int(c.B)) / 1000)
			return color.RGBA{l, l, l, 255}
		},
		"retouched": func(x, y int) color.RGBA {
			if x > 200 && x < 240 && y > 150 && y < 180 {
				return color.RGBA{128, 128, 128, 255}
			}
			return base(x, y)
		},
		"brighter":   func(x, y int) color.RGBA { c := base(x, y); return color.RGBA{c.R + 8, c.G + 8, c.B + 8, 255} },
		"edit-dated": base,
	}
	minute := 0
	want := map[string]bool{} // capture minute -> JPG kept
	for name, pixel := range edits {
		minute++
		when := fmt.Sprintf("2024:06:01 14:%02d:00", minute)
		jpg := save(name+".jpg", pixel)
		plain := save(name+"-plain.jpg", base)
		heic := filepath.Join(src, name+".HEIC")
		ses.toHEIC(t, plain, heic)
		os.Remove(plain)
		stampCapture(t, heic, when, "123")
		stampCapture(t, jpg, when, "123")
		if name == "edit-dated" {
			if out, err := exec.Command("exiftool", "-q", "-overwrite_original", "-ModifyDate=2024:07:09 10:00:00", jpg).CombinedOutput(); err != nil {
				t.Fatalf("%v %s", err, out)
			}
		}
		want[fmt.Sprintf("2024-06-01-14%02d.jpg", minute)] = name != "conversion"
	}
	if err := ses.runSort(src, lib, 4, false, false, false); err != nil {
		t.Fatal(err)
	}
	for name, kept := range want {
		p := filepath.Join(lib, "2024", "June", name)
		if _, err := os.Stat(p); (err == nil) != kept {
			t.Errorf("%s: kept = %v, want %v", name, err == nil, kept)
		}
	}
}

func TestHeicPairsFindsMirrorCopyUnderOtherName(t *testing.T) {
	ses := newSession()
	// Older convert runs named the JPG's copy "-1" when the HEIC's conversion
	// already had the plain name.
	lib, mirror := t.TempDir(), t.TempDir()
	heic := mustWrite(t, filepath.Join(lib, "2026", "x.HEIC"), "heic")
	jpg := mustWrite(t, filepath.Join(lib, "2026", "x.jpg"), "the-jpg-bytes")
	conversion := mustWrite(t, filepath.Join(mirror, "2026", "x.jpg"), "heic-conversion")
	copyOfJPG := mustWrite(t, filepath.Join(mirror, "2026", "x-1.jpg"), "the-jpg-bytes")
	if err := ses.removeHeicPairJPGs(lib, mirror, []heicPair{pairOf(t, heic, jpg)}, false); err != nil {
		t.Fatal(err)
	}
	mustNotExist(t, jpg)
	mustNotExist(t, copyOfJPG)
	mustExist(t, conversion)
	mustExist(t, heic)
}

func stampGPS(t *testing.T, path string, lat, lon float64) {
	t.Helper()
	if out, err := exec.Command("exiftool", "-q", "-overwrite_original",
		"-GPSLatitude="+ftoa(lat), "-GPSLatitudeRef=N",
		"-GPSLongitude="+ftoa(lon), "-GPSLongitudeRef=E", path).CombinedOutput(); err != nil {
		t.Fatalf("gps %s: %v %s", path, err, out)
	}
}

func TestSortRemovesJPGConversionsOfNewHEICs(t *testing.T) {
	ses := newSession()
	ses.requireHeicTools(t)
	ses.hermetic(t)

	src, dest, scratch := t.TempDir(), t.TempDir(), t.TempDir()
	add := func(name string, seed uint8, heic bool, when, sub string) string {
		jpg := filepath.Join(scratch, name+".jpg")
		writePattern(t, jpg, 960, 640, seed)
		out := filepath.Join(src, name+".jpg")
		if heic {
			out = filepath.Join(src, name+".HEIC")
			ses.toHEIC(t, jpg, out)
		} else {
			data, _ := os.ReadFile(jpg)
			if err := os.WriteFile(out, data, 0644); err != nil {
				t.Fatal(err)
			}
		}
		stampCapture(t, out, when, sub)
		stampGPS(t, out, 35.68, 139.69) // Tokyo, resolved offline
		return out
	}
	add("IMG_0001", 0, true, "2024:06:01 10:00:00", "123")         // original
	add("IMG_0001_export", 0, false, "2024:06:01 10:00:00", "123") // iPhone JPG of it
	add("IMG_0002", 0, true, "2024:06:01 11:00:00", "456")
	add("IMG_0002_edit", 99, false, "2024:06:01 11:00:00", "456") // edited: keep
	add("IMG_0003", 50, false, "2024:06:01 12:00:00", "789")      // lone JPG: keep

	if err := ses.runSort(src, dest, 2, false, false, false); err != nil {
		t.Fatal(err)
	}
	tokyo := filepath.Join(dest, "2024", "japan", "tokyo")
	var heics, jpgs int
	entries, err := os.ReadDir(tokyo)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		switch {
		case isHeicFile(e.Name()):
			heics++
		case isJPEGFile(e.Name()):
			jpgs++
		}
	}
	if heics != 2 || jpgs != 2 {
		t.Errorf("tokyo has %d HEIC and %d JPG, want 2 HEIC (kept) and 2 JPG (edit + lone photo)", heics, jpgs)
	}
}

func TestSortKeepsJPGsThatWereInTheLibrary(t *testing.T) {
	// A JPG that was there first may have been edited too lightly to notice.
	ses := newSession()
	ses.requireHeicTools(t)
	ses.hermetic(t)
	lib := t.TempDir()
	add := func(name string, seed uint8, when string) (heic, jpg string) {
		jpg, heic = filepath.Join(lib, name+".jpg"), filepath.Join(lib, name+".HEIC")
		writePattern(t, jpg, 960, 640, seed)
		ses.toHEIC(t, jpg, heic)
		for _, f := range []string{heic, jpg} {
			stampCapture(t, f, when, "123")
		}
		return heic, jpg
	}
	newHEIC, oldJPG := add("a", 0, "2024:06:01 10:00:00")
	oldHEIC, newJPG := add("b", 50, "2024:06:01 11:00:00")
	placed := func(p string) bool { return p == newHEIC || p == newJPG }

	out := captureStdout(t, func() {
		if err := ses.removeHeicPairsInPlaced(lib, placed, 2, false); err != nil {
			t.Error(err)
		}
	})
	for _, f := range []string{newHEIC, oldJPG, oldHEIC} {
		mustExist(t, f)
	}
	mustNotExist(t, newJPG)
	if !strings.Contains(out, "Kept 1 JPG") {
		t.Errorf("the kept JPG isn't mentioned:\n%s", out)
	}
}

func TestSortHeicPairCheckSkipsScreenshots(t *testing.T) {
	ses := newSession()
	lib := t.TempDir()
	mustWrite(t, filepath.Join(screenshotsDir(lib), "IMG_1.HEIC"), "not an image")
	all := func(string) bool { return true }
	if err := ses.removeHeicPairsInPlaced(lib, all, 2, false); err != nil {
		t.Fatal(err)
	}
}

func TestHeicPairsKeepsFilesChangedAfterComparing(t *testing.T) {
	ses := newSession()
	for _, changed := range []string{"a.jpg", "a.HEIC"} {
		t.Run(changed, func(t *testing.T) {
			lib, mirror := t.TempDir(), t.TempDir()
			heic := mustWrite(t, filepath.Join(lib, "a.HEIC"), "heic")
			jpg := mustWrite(t, filepath.Join(lib, "a.jpg"), "jpg")
			pair := pairOf(t, heic, jpg)
			mustWrite(t, filepath.Join(lib, changed), "edited in another app")
			now, err := os.ReadFile(jpg)
			if err != nil {
				t.Fatal(err)
			}
			mirrorCopy := mustWrite(t, filepath.Join(mirror, "a.jpg"), string(now))
			if err := ses.removeHeicPairJPGs(lib, mirror, []heicPair{pair}, false); err == nil {
				t.Error("no report of the file that changed")
			}
			mustExist(t, heic)
			mustExist(t, jpg)
			mustExist(t, mirrorCopy)
		})
	}
}

// On macOS this tests sips, elsewhere ImageMagick.
func TestConvertKeepsPictureDateAndLocation(t *testing.T) {
	ses := newSession()
	ses.requireHeicTools(t)
	src, dst := t.TempDir(), t.TempDir()
	plain := filepath.Join(t.TempDir(), "a.jpg")
	writePattern(t, plain, 320, 240, 0)
	heic := filepath.Join(src, "a.HEIC")
	ses.toHEIC(t, plain, heic)
	stampCapture(t, heic, "2024:06:01 10:00:00", "123")
	stampGPS(t, heic, 35.68, 139.69)
	if err := ses.processConvert(src, dst, 1, false, false, false, false, pruneOff); err != nil {
		t.Fatal(err)
	}
	jpg := filepath.Join(dst, "a.jpg")
	f, err := os.Open(jpg)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	img, err := jpeg.Decode(f)
	if err != nil {
		t.Fatalf("not a JPEG: %v", err)
	}
	if size := img.Bounds().Size(); size != image.Pt(320, 240) {
		t.Errorf("size = %v, want 320x240", size)
	}
	m := ses.readMediaMeta(jpg)
	if got := m.Date.Format("2006-01-02 15:04"); got != "2024-06-01 10:00" {
		t.Errorf("date = %s, %v", got, m.DateErr)
	}
	if !m.HasGPS || math.Abs(m.Lat-35.68) > 0.001 || math.Abs(m.Lon-139.69) > 0.001 {
		t.Errorf("location = %v, %v, %v", m.Lat, m.Lon, m.GPSErr)
	}
}

// ImageMagick reads "ephemeral:x.heic" as "x.heic, deleted after use" and "msl:"
// as a script, unless a file has exactly that name. A source of "." passes such
// names on without a folder in front.
func TestConvertTakesNamesWithAPrefixLiterally(t *testing.T) {
	ses := newSession()
	ses.requireHeicTools(t)
	src, dst := t.TempDir(), t.TempDir()
	plain := filepath.Join(t.TempDir(), "a.jpg")
	writePattern(t, plain, 320, 240, 0)
	heic := filepath.Join(t.TempDir(), "a.HEIC")
	ses.toHEIC(t, plain, heic)
	photo, err := os.ReadFile(heic)
	if err != nil {
		t.Fatal(err)
	}
	// x.heic is what ImageMagick would delete if it took the prefix as one.
	names := []string{"ephemeral:x.heic", "msl:y.heic", "x.heic"}
	for _, name := range names {
		mustWrite(t, filepath.Join(src, name), string(photo))
	}
	t.Chdir(src)
	if err := ses.processConvert(".", dst, 1, false, false, false, false, pruneOff); err != nil {
		t.Error(err)
	}
	for _, name := range names {
		wantContent(t, filepath.Join(src, name), string(photo))
		mustExist(t, filepath.Join(dst, strings.TrimSuffix(name, ".heic")+".jpg"))
	}
}
