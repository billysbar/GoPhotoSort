package main

import (
	"os/exec"
	"path/filepath"
	"testing"
)

func markScreenshot(t *testing.T, path string) {
	t.Helper()
	if out, err := exec.Command("exiftool", "-q", "-overwrite_original", "-UserComment=Screenshot", path).CombinedOutput(); err != nil {
		t.Fatalf("tag screenshot: %v %s", err, out)
	}
}

func TestIsScreenshotComment(t *testing.T) {
	for v, want := range map[interface{}]bool{
		"Screenshot": true, " screenshot ": true, "Screenshots": false,
		"": false, 42.0: false,
	} {
		if got := isScreenshotComment(v); got != want {
			t.Errorf("%#v: got %v, want %v", v, got, want)
		}
	}
	if isScreenshotComment(nil) {
		t.Error("nil must not be a screenshot")
	}
}

func TestSortRoutesScreenshotsToScreenshotsDir(t *testing.T) {
	ses := newSession()
	requireExiftoolForTest(t)
	ses.hermetic(t)

	src, dest := t.TempDir(), t.TempDir()
	// Screenshot with GPS: must not be filed under japan/tokyo.
	withGPS := filepath.Join(src, "IMG_0001.jpg")
	writeTestJPEG(t, withGPS, 10, 35.68, 139.69, "2024:06:01 10:00:00")
	markScreenshot(t, withGPS)
	// Screenshot without GPS: must not be staged or filed by date.
	noGPS := filepath.Join(src, "IMG_0002.jpg")
	writeTestJPEG(t, noGPS, 20, 0, 0, "2024:06:02 10:00:00")
	markScreenshot(t, noGPS)
	// Screenshot staged in NO-GPS by an earlier run (folder name with spaces).
	staged := filepath.Join(noGPSDir(dest), "Old Phone", "IMG_0003.jpg")
	writeTestJPEG(t, staged, 30, 0, 0, "2024:06:03 10:00:00")
	markScreenshot(t, staged)
	// An ordinary photo is still organised by place.
	writeTestJPEG(t, filepath.Join(src, "IMG_0004.jpg"), 40, 35.68, 139.69, "2024:06:01 11:00:00")

	if err := ses.runSort(src, dest, 2, false, true, false); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"IMG_0001.jpg", "IMG_0002.jpg", "IMG_0003.jpg"} {
		mustExist(t, filepath.Join(screenshotsDir(dest), name))
	}
	mustNotExist(t, withGPS)
	mustNotExist(t, noGPS)
	mustNotExist(t, staged)
	if n := ses.countMediaFiles(filepath.Join(dest, "2024", "japan", "tokyo")); n != 1 {
		t.Errorf("tokyo has %d files, want only the ordinary photo", n)
	}
}

func TestSortPreviewLeavesScreenshotsInPlace(t *testing.T) {
	ses := newSession()
	requireExiftoolForTest(t)
	ses.hermetic(t)

	src, dest := t.TempDir(), t.TempDir()
	shot := filepath.Join(src, "IMG_0001.jpg")
	writeTestJPEG(t, shot, 10, 35.68, 139.69, "2024:06:01 10:00:00")
	markScreenshot(t, shot)
	staged := filepath.Join(noGPSDir(dest), "IMG_0003.jpg")
	writeTestJPEG(t, staged, 30, 0, 0, "2024:06:03 10:00:00")
	markScreenshot(t, staged)

	if err := ses.runSort(src, dest, 2, true, true, false); err != nil {
		t.Fatal(err)
	}
	mustExist(t, shot)
	mustExist(t, staged)
	mustNotExist(t, screenshotsDir(dest))
}

func TestFindScreenshots(t *testing.T) {
	ses := newSession()
	requireExiftoolForTest(t)
	dir := t.TempDir()
	writeTestJPEG(t, filepath.Join(dir, "photo.jpg"), 10, 0, 0, "2024:06:01 10:00:00")
	got, err := ses.findScreenshots(dir)
	if err != nil || len(got) != 0 {
		t.Fatalf("untagged: got %v err %v, want none", got, err)
	}
	shot := filepath.Join(dir, "with space", "shot.jpg")
	writeTestJPEG(t, shot, 20, 0, 0, "2024:06:01 10:00:00")
	markScreenshot(t, shot)
	got, err = ses.findScreenshots(dir)
	if err != nil || len(got) != 1 || got[0] != shot {
		t.Fatalf("tagged: got %v err %v, want [%s]", got, err, shot)
	}
	if _, err := ses.findScreenshots(filepath.Join(dir, "missing")); err == nil {
		t.Error("a missing folder must be reported")
	}
}

func TestScreenshotSweepStaysInTheLibrary(t *testing.T) {
	ses := newSession()
	// Regression: exiftool's output was split into lines, so a folder name with
	// a line break in it made a second "path" to a file anywhere on the disk.
	requireExiftoolForTest(t)
	ses.hermetic(t)
	silence(t)
	lib, outside := t.TempDir(), t.TempDir()
	private := filepath.Join(outside, "private.jpg")
	writeTestJPEG(t, private, 10, 0, 0, "2024:06:01 10:00:00")
	staged := filepath.Join(noGPSDir(lib), "a\n"+outside, "private.jpg")
	writeTestJPEG(t, staged, 20, 0, 0, "2024:06:01 10:00:00")
	markScreenshot(t, staged)

	if err := ses.moveStagedScreenshots(noGPSDir(lib), lib, false); err != nil {
		t.Fatal(err)
	}
	mustExist(t, private)
	mustNotExist(t, staged)
	mustExist(t, filepath.Join(screenshotsDir(lib), "private.jpg"))
}
