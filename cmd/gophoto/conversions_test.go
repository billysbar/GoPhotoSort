package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestConvertKeepsPhotosWithTheSameName(t *testing.T) {
	ses := newSession()
	// Regression: any IMG_0001.jpg in the mirror was taken for the conversion of
	// every IMG_0001.HEIC, so another folder's photo was never converted.
	ses.requireHeicTools(t)
	useTrashFolder(t)
	for _, dated := range []bool{true, false} {
		dst, tmp := t.TempDir(), filepath.Join(t.TempDir(), "x.jpg")
		var sources []string
		for i, when := range []string{"2023:06:01 10:00:00", "2024:06:01 10:00:00"} {
			src := t.TempDir()
			heic := filepath.Join(src, "IMG_0001.HEIC")
			writePattern(t, tmp, 320, 240, uint8(10+i*110))
			ses.toHEIC(t, tmp, heic)
			if dated {
				stampCapture(t, heic, when, "123")
			}
			mtime := time.Date(2023+i, 6, 1, 10, 0, 0, 0, time.UTC)
			if err := os.Chtimes(heic, mtime, mtime); err != nil {
				t.Fatal(err)
			}
			sources = append(sources, src)
		}
		convert := func(src string) {
			t.Helper()
			if err := ses.processConvert(src, dst, 2, false, false, true, false, pruneOff); err != nil {
				t.Fatal(err)
			}
		}
		for run := 1; run <= 2; run++ {
			for _, src := range sources {
				convert(src)
			}
			if n := ses.countMediaFiles(dst); n != 2 {
				t.Fatalf("dated %v, run %d: mirror has %d photos, want 2", dated, run, n)
			}
		}
		// Conversions made by older versions have the time they were made.
		for _, name := range []string{"IMG_0001.jpg", "IMG_0001-1.jpg"} {
			if err := os.Chtimes(filepath.Join(dst, name), time.Now(), time.Now()); err != nil {
				t.Fatal(err)
			}
		}
		for _, src := range sources {
			convert(src)
		}
		if n := ses.countMediaFiles(dst); n != 2 {
			t.Errorf("dated %v: older conversions weren't recognised; mirror has %d photos, want 2", dated, n)
		}
	}
}

func TestConvertSaysWhenItCannotCompare(t *testing.T) {
	newSession().requireHeicTools(t)
	src, dst := t.TempDir(), t.TempDir()
	mustWrite(t, filepath.Join(src, "IMG_0001.HEIC"), "not a photo")
	jpg := mustWrite(t, filepath.Join(dst, "IMG_0001.jpg"), "not a photo either")
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(jpg, old, old); err != nil {
		t.Fatal(err)
	}
	for run := 1; run <= 2; run++ {
		out := captureStdout(t, func() {
			if err := newSession().processConvert(src, dst, 1, false, false, true, false, pruneOff); err != nil {
				t.Error(err)
			}
		})
		if n := strings.Count(out, "IMG_0001.HEIC wasn't converted"); n != 1 {
			t.Errorf("run %d: told %d times, want once:\n%s", run, n, out)
		}
	}
}
