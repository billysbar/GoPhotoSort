package main

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// captureStdout runs fn and returns what it printed to stdout.
func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdout
	os.Stdout = w
	done := make(chan string)
	go func() {
		b, _ := io.ReadAll(r)
		done <- string(b)
	}()
	defer func() { os.Stdout = old }()
	fn()
	w.Close()
	return <-done
}

func TestFilenameTimeOn(t *testing.T) {
	day := time.Date(2024, 6, 20, 0, 0, 0, 0, time.UTC)
	for name, want := range map[string]string{
		"20240620_101500.jpg":                   "1015",
		"IMG_20240620_101500.jpg":               "1015",
		"PXL_20240620_101500123.jpg":            "1015",
		"20240620101500.PNG":                    "1015",
		"2024-06-20 10.15.00.jpg":               "1015",
		"Screenshot 2024-06-20 at 10.15.00.png": "1015",
		"VID_20240620_235959.mp4":               "2359",
		"20240620.jpg":                          "", // no time
		"2024-06-20-1015-paris.jpg":             "", // HHMM names are kept elsewhere
		"20240621_101500.jpg":                   "", // different day
		"20240620_251500.jpg":                   "", // not a time
		"120240620_101500.jpg":                  "", // date not at a boundary
	} {
		got, ok := filenameTimeOn(name, day)
		if want == "" {
			if ok {
				t.Errorf("%s: want no time, got %s", name, got.Format("1504"))
			}
			continue
		}
		if !ok || got.Format("2006-01-02-1504") != "2024-06-20-"+want {
			t.Errorf("%s: got %v %v, want %s", name, got, ok, want)
		}
	}
}

func TestDateOnlyPassKeepsTimeFromFilename(t *testing.T) {
	ses := newSession()
	// Regression: 20240620_101500.jpg (no EXIF) was named 2024-06-20-0000.jpg.
	ses.hermetic(t)
	silence(t)
	staging, lib := t.TempDir(), t.TempDir()
	mustWrite(t, filepath.Join(staging, "20240620_101500.jpg"), "not really a jpeg")
	if err := ses.processFallbackOrganization(staging, lib, false, false); err != nil {
		t.Fatal(err)
	}
	mustExist(t, filepath.Join(lib, "2024", "June", "2024-06-20-1015.jpg"))
}

func TestQuietSortPrintsOneShortLinePerFile(t *testing.T) {
	ses := newSession()
	requireExiftoolForTest(t)
	ses.hermetic(t)
	src, lib := t.TempDir(), t.TempDir()
	writeTestJPEG(t, filepath.Join(src, "IMG_0001.jpg"), 10, 35.68, 139.69, "2024:04:03 18:30:00")

	out := captureStdout(t, func() {
		if err := ses.runSort(src, lib, 2, false, true, false); err != nil {
			t.Error(err)
		}
	})
	want := "📷 IMG_0001.jpg → " + filepath.Join("2024", "japan", "tokyo", "2024-04-03-1830-tokyo.jpg")
	if !strings.Contains(out, want) {
		t.Errorf("want %q in output:\n%s", want, out)
	}
	if strings.Contains(out, "📍") || strings.Contains(out, filepath.Join(absPath(src), "IMG_0001.jpg")) {
		t.Errorf("quiet output still has the detailed per-file lines:\n%s", out)
	}
}

func TestSortPreviewSaysWhereRemovedFilesGo(t *testing.T) {
	ses := newSession()
	requireExiftoolForTest(t)
	ses.hermetic(t)
	src, lib := t.TempDir(), t.TempDir()
	writeTestJPEG(t, filepath.Join(src, "IMG_0001.jpg"), 10, 35.68, 139.69, "2024:04:03 18:30:00")

	out := captureStdout(t, func() {
		if err := ses.runSort(src, lib, 2, true, false, false); err != nil {
			t.Error(err)
		}
	})
	if !strings.Contains(out, ses.discardDestination(absPath(lib))) {
		t.Errorf("preview should say where removed files go (%q):\n%s", ses.discardDestination(lib), out)
	}
	if strings.Contains(out, "no other files are ever deleted") {
		t.Errorf("preview still claims nothing is deleted:\n%s", out)
	}
}
