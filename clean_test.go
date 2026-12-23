package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

func TestDupSuffixPattern(t *testing.T) {
	matches := []string{"photo-1", "image-12", "2025-09-03-1430-palma-2"}
	for _, s := range matches {
		if !dupSuffixPattern.MatchString(s) {
			t.Errorf("%q should match the duplicate-counter pattern", s)
		}
	}
	// A well-formed processed name ends with the city, not -digits, so it must
	// NOT be flagged even though it contains date digits.
	nonMatches := []string{"2026-05-25-0931-majorca", "vacation", "palma"}
	for _, s := range nonMatches {
		if dupSuffixPattern.MatchString(s) {
			t.Errorf("%q should NOT match the duplicate-counter pattern", s)
		}
	}
}

func TestCalculateStructureScorePrefersBetterFile(t *testing.T) {
	base := "/lib/2025/spain/palma/2025-09-03-1430-palma.jpg"
	copyFile := "/lib/2025/spain/palma/2025-09-03-1430-palma copy.jpg"
	suffixed := "/lib/2025/spain/palma/2025-09-03-1430-palma-1.jpg"
	looseCopy := "/downloads/IMG copy.jpg"

	baseScore := calculateStructureScore(base)

	if calculateStructureScore(copyFile) >= baseScore {
		t.Error("a 'copy' file should score lower than the clean original")
	}
	if calculateStructureScore(suffixed) >= baseScore {
		t.Error("a '-1' suffixed file should score lower than the clean original")
	}
	if calculateStructureScore(looseCopy) >= baseScore {
		t.Error("an unstructured copy should score lower than a well-placed file")
	}
}

func TestIsReasonableYear(t *testing.T) {
	// Scanned film photos from before 2000 must score like any other year.
	valid := []string{"1900", "1975", "1999", "2000", "2025"}
	for _, y := range valid {
		if !isReasonableYear(y) {
			t.Errorf("%q should be a reasonable year", y)
		}
	}
	farFuture := strconv.Itoa(time.Now().Year() + 6)
	invalid := []string{"1899", farFuture, "0894", "abcd", "25", "20255"}
	for _, y := range invalid {
		if isReasonableYear(y) {
			t.Errorf("%q should NOT be a reasonable year", y)
		}
	}
}

func TestHashFilesConcurrentlyKeepsEveryResult(t *testing.T) {
	ses := newSession()
	// Regression: the collector counted len(files) receives across two
	// channels that were closed when the workers finished; receiving from the
	// closed errors channel consumed iterations, silently dropping results, so
	// dedupe could report "no duplicates" while missing some.
	dir := t.TempDir()
	var files []FileInfo
	for i := 0; i < 60; i++ {
		for _, side := range []string{"a", "b"} {
			p := filepath.Join(dir, side, fmt.Sprintf("f%02d.jpg", i))
			if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(fmt.Sprintf("content-%d", i)), 0644); err != nil {
				t.Fatal(err)
			}
			files = append(files, FileInfo{Path: p, Name: filepath.Base(p), Size: 10})
		}
	}
	for run := 0; run < 20; run++ {
		hashes, err := ses.hashFilesConcurrently(files, 8, false, false)
		if err != nil {
			t.Fatal(err)
		}
		got := 0
		for h, group := range hashes {
			got += len(group)
			if len(group) != 2 {
				t.Fatalf("run %d: hash %s has %d files, want 2", run, h[:8], len(group))
			}
		}
		if got != len(files) {
			t.Fatalf("run %d: %d of %d hashed files returned", run, got, len(files))
		}
	}
}

func TestInLibraryLayout(t *testing.T) {
	cases := map[string]bool{
		"/lib/2025/spain/palma":             true,
		"/lib/VIDEO-FILES/2025/japan/kyoto": true,
		"/lib/2025/united-states/boise":     true,
		"/lib/2018/October":                 false, // date-only fallback
		"/lib/2018/October/extra":           false,
		"/home/me/Winter Decor/Bernadette":  false, // old substring match hit "dec" and "bern"
		"/lib/NO-GPS/2024":                  false,
		"palma":                             false,
	}
	for dir, want := range cases {
		if got := inLibraryLayout(dir); got != want {
			t.Errorf("inLibraryLayout(%q) = %v, want %v", dir, got, want)
		}
	}
}

func TestDedupeReportsWhatItCouldNotDo(t *testing.T) {
	ses := newSession()
	if os.Getuid() == 0 {
		t.Skip("root can read and remove everything")
	}
	silence(t)
	dir := t.TempDir()
	mustWrite(t, filepath.Join(dir, "a.jpg"), "same")
	b := mustWrite(t, filepath.Join(dir, "b.jpg"), "same")
	if err := os.Chmod(b, 0); err != nil {
		t.Fatal(err)
	}
	if code := ses.run([]string{"dedupe", dir, "-y"}); code != 1 {
		t.Errorf("unreadable file: exit %d, want 1", code)
	}

	dir = t.TempDir()
	mustWrite(t, filepath.Join(dir, "a.jpg"), "same")
	kept := mustWrite(t, filepath.Join(dir, "ro", "a copy.jpg"), "same")
	if err := os.Chmod(filepath.Dir(kept), 0555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(filepath.Dir(kept), 0755) })
	if code := ses.run([]string{"dedupe", dir, "-y"}); code != 1 {
		t.Errorf("file that can't be removed: exit %d, want 1", code)
	}
	mustExist(t, kept)
}

func TestDedupeKeepsFilesChangedSinceTheScan(t *testing.T) {
	ses := newSession()
	silence(t)
	for _, change := range []string{"the copy to remove", "the copy to keep"} {
		dir := t.TempDir()
		mustWrite(t, filepath.Join(dir, "a.jpg"), "same")
		mustWrite(t, filepath.Join(dir, "b.jpg"), "same")
		groups, err := ses.findDuplicateFiles(dir, false, 2, false, nil)
		if err != nil || len(groups) != 1 {
			t.Fatalf("groups = %v, %v", groups, err)
		}
		i := groups[0].Keep
		if change == "the copy to remove" {
			i = 1 - i
		}
		mustWrite(t, groups[0].Files[i].Path, "edited since")
		if err := ses.removeDuplicateFiles(dir, groups, false, false, true); err == nil {
			t.Errorf("%s changed, but nothing was reported", change)
		}
		mustExist(t, filepath.Join(dir, "a.jpg"))
		mustExist(t, filepath.Join(dir, "b.jpg"))
	}
}
