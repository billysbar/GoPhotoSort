package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestReserveTarget(t *testing.T) {
	dir := t.TempDir()
	claimed := make(map[string]bool)

	first := filepath.Join(dir, "IMG.jpg")

	// Free name: returned as-is and recorded.
	if got, _ := reserveTarget(claimed, first); got != first {
		t.Fatalf("first reserve = %q, want %q", got, first)
	}
	// Same desired name again this run: must bump to -1, not collide.
	if got, _ := reserveTarget(claimed, first); got != filepath.Join(dir, "IMG-1.jpg") {
		t.Fatalf("second reserve = %q, want IMG-1.jpg", got)
	}
	// A name already on disk is also skipped even if not yet claimed.
	onDisk := filepath.Join(dir, "ON.jpg")
	if err := os.WriteFile(onDisk, []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	if got, _ := reserveTarget(claimed, onDisk); got != filepath.Join(dir, "ON-1.jpg") {
		t.Fatalf("on-disk reserve = %q, want ON-1.jpg", got)
	}

	// Case-insensitive guard: a differently-cased claim still collides.
	mixed := make(map[string]bool)
	lower := filepath.Join(dir, "photo.jpg")
	upper := filepath.Join(dir, "PHOTO.jpg")
	reserveTarget(mixed, lower)
	if got, _ := reserveTarget(mixed, upper); got != filepath.Join(dir, "PHOTO-1.jpg") {
		t.Fatalf("case-insensitive reserve = %q, want PHOTO-1.jpg", got)
	}
}

func TestConvertSkipsOSJunk(t *testing.T) {
	ses := newSession()
	// Regression: convert mirrored every regular file, so .DS_Store and exFAT
	// "._name" AppleDouble stubs were copied, and "._IMG.HEIC" stubs were sent
	// to the converter and failed.
	if _, err := findHeicConverter(); err != nil {
		t.Skip(err)
	}
	src, dst := t.TempDir(), t.TempDir()
	mustWrite(t, filepath.Join(src, "2024", "real.jpg"), "photo")
	mustWrite(t, filepath.Join(src, "2024", "notes.txt"), "kept: not junk")
	for _, junk := range []string{".DS_Store", "._real.jpg", "._IMG_1.HEIC"} {
		mustWrite(t, filepath.Join(src, "2024", junk), "junk")
	}

	if err := ses.processConvert(src, dst, 2, false, false, false, false, pruneOff); err != nil {
		t.Fatalf("convert: %v", err)
	}
	entries, err := os.ReadDir(filepath.Join(dst, "2024"))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range entries {
		got = append(got, e.Name())
	}
	if len(got) != 2 || got[0] != "notes.txt" || got[1] != "real.jpg" {
		t.Errorf("mirrored %v, want [notes.txt real.jpg]", got)
	}
}

// convert keeps the source's folders, so it mustn't say videos went elsewhere.
func TestConvertDoesntMentionVideoFiles(t *testing.T) {
	ses := newSession()
	src, dest := t.TempDir(), filepath.Join(t.TempDir(), "out")
	if err := os.WriteFile(filepath.Join(src, "clip.mov"), []byte("video"), 0o644); err != nil {
		t.Fatal(err)
	}
	out := captureStdout(t, func() {
		if err := ses.runConvertCmd([]string{src, dest, "--no-progress"}); err != nil {
			t.Errorf("convert: %v", err)
		}
	})
	if _, err := os.Stat(filepath.Join(dest, "clip.mov")); err != nil {
		t.Errorf("the video wasn't copied: %v", err)
	}
	if strings.Contains(out, "VIDEO-FILES") {
		t.Errorf("convert mentioned VIDEO-FILES:\n%s", out)
	}
}

// convert says what it did in a few lines, and names any copy it takes away.
func TestConvertOutputIsBrief(t *testing.T) {
	useTrashFolder(t)
	ses := newSession()
	src, dest := t.TempDir(), filepath.Join(t.TempDir(), "out")
	mustWrite(t, filepath.Join(src, "a.jpg"), "one photo")
	run := func() string {
		return captureStdout(t, func() {
			if err := ses.runConvertCmd([]string{src, dest, "--no-progress"}); err != nil {
				t.Errorf("convert: %v", err)
			}
		})
	}
	first := run()
	if !strings.Contains(first, "✅ 1 of 1 files done") {
		t.Errorf("no result in:\n%s", first)
	}
	again := run()
	// Moved in the source, so its copy is new but dest has it elsewhere.
	if err := os.Rename(filepath.Join(src, "a.jpg"), filepath.Join(src, "b.jpg")); err != nil {
		t.Fatal(err)
	}
	moved := run()
	if !strings.Contains(moved, "Removed: ") || !strings.Contains(moved, "Removed 1 of 1 duplicate files") {
		t.Errorf("didn't say which duplicate it removed:\n%s", moved)
	}
	for _, out := range []string{first, again, moved} {
		if n := strings.Count(out, "\n"); n > 8 {
			t.Errorf("%d lines of output, want at most 8:\n%s", n, out)
		}
		for _, noise := range []string{"Phase", "Clean Mode", "Processing Summary"} {
			if strings.Contains(out, noise) {
				t.Errorf("output has %q:\n%s", noise, out)
			}
		}
	}
}

// Files deleted with --permanent can't come back, so undo isn't offered.
func TestUndoOnlyOfferedWhenItCanHelp(t *testing.T) {
	useTrashFolder(t)
	for _, permanent := range []bool{false, true} {
		ses := newSession()
		ses.permanentDelete = permanent
		dir := t.TempDir()
		mustWrite(t, filepath.Join(dir, "a.jpg"), "same")
		mustWrite(t, filepath.Join(dir, "b.jpg"), "same")
		out := captureStdout(t, func() {
			if err := ses.runDedupeCmd([]string{dir, "--yes"}); err != nil {
				t.Errorf("dedupe: %v", err)
			}
		})
		if offered := strings.Contains(out, "gophoto undo"); offered == permanent {
			t.Errorf("permanent = %v: undo offered = %v", permanent, offered)
		}
	}
}

func TestIsHeicFile(t *testing.T) {
	heic := []string{"/a/IMG_1.heic", "photo.HEIC", "clip.heif", "X.HEIF"}
	for _, p := range heic {
		if !isHeicFile(p) {
			t.Errorf("%q should be detected as HEIC/HEIF", p)
		}
	}
	notHeic := []string{"photo.jpg", "photo.jpeg", "movie.mov", "doc.txt", "noext"}
	for _, p := range notHeic {
		if isHeicFile(p) {
			t.Errorf("%q should NOT be detected as HEIC/HEIF", p)
		}
	}
}

func TestMediaDetection(t *testing.T) {
	ses := newSession()
	photos := []string{"a.jpg", "b.JPEG", "c.heic", "d.png", "e.dng", "f.cr2"}
	for _, p := range photos {
		if !ses.isPhotoFile(p) {
			t.Errorf("%q should be a photo", p)
		}
		if ses.isVideoFile(p) {
			t.Errorf("%q should not be a video", p)
		}
		if !ses.isMediaFile(p) {
			t.Errorf("%q should be media", p)
		}
	}

	videos := []string{"a.mp4", "b.MOV", "c.mkv", "d.m4v"}
	for _, v := range videos {
		if !ses.isVideoFile(v) {
			t.Errorf("%q should be a video", v)
		}
		if ses.isPhotoFile(v) {
			t.Errorf("%q should not be a photo", v)
		}
		if !ses.isMediaFile(v) {
			t.Errorf("%q should be media", v)
		}
	}

	for _, o := range []string{"notes.txt", "archive.zip", "noext"} {
		if ses.isMediaFile(o) {
			t.Errorf("%q should not be media", o)
		}
	}
}

func TestSameSizeAndMtime(t *testing.T) {
	dir := t.TempDir()
	src := mustWrite(t, filepath.Join(dir, "src.jpg"), "12345")
	srcInfo, err := os.Stat(src)
	if err != nil {
		t.Fatal(err)
	}
	base := srcInfo.ModTime()
	write := func(name, content string, mtime time.Time) string {
		p := mustWrite(t, filepath.Join(dir, name), content)
		if err := os.Chtimes(p, mtime, mtime); err != nil {
			t.Fatal(err)
		}
		return p
	}
	cases := []struct {
		name, content string
		mtime         time.Time
		want          bool
	}{
		{"same.jpg", "abcde", base, true},
		{"within-tolerance.jpg", "abcde", base.Add(1500 * time.Millisecond), true},
		{"outside-tolerance.jpg", "abcde", base.Add(3 * time.Second), false},
		{"other-size.jpg", "abc", base, false},
	}
	for _, c := range cases {
		if got := sameSizeAndMtime(srcInfo, write(c.name, c.content, c.mtime)); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
	if sameSizeAndMtime(srcInfo, filepath.Join(dir, "missing.jpg")) {
		t.Error("missing file must not match")
	}
}

func TestConvertRerunSkipsUnchangedCopiesWithoutHashing(t *testing.T) {
	ses := newSession()
	if _, err := findHeicConverter(); err != nil {
		t.Skip(err)
	}
	src, dst := t.TempDir(), t.TempDir()
	orig := mustWrite(t, filepath.Join(src, "2024", "a.jpg"), "original")
	info, err := os.Stat(orig)
	if err != nil {
		t.Fatal(err)
	}
	// A mirror copy with the same size and mtime but different bytes: only the
	// size+mtime shortcut would treat it as unchanged.
	mirror := mustWrite(t, filepath.Join(dst, "2024", "a.jpg"), "ORIGINAL")
	if err := os.Chtimes(mirror, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}

	if err := ses.processConvert(src, dst, 2, false, false, false, false, pruneOff); err != nil {
		t.Fatal(err)
	}
	mustNotExist(t, filepath.Join(dst, "2024", "a-1.jpg"))

	// --verify hashes instead, sees different content and copies it alongside.
	if err := ses.processConvert(src, dst, 2, false, false, false, true, pruneOff); err != nil {
		t.Fatal(err)
	}
	mustExist(t, filepath.Join(dst, "2024", "a-1.jpg"))
}

func TestConvertRerunFallsBackToHashWhenMtimeDiffers(t *testing.T) {
	ses := newSession()
	if _, err := findHeicConverter(); err != nil {
		t.Skip(err)
	}
	src, dst := t.TempDir(), t.TempDir()
	mustWrite(t, filepath.Join(src, "2024", "a.jpg"), "same-bytes")
	mirror := mustWrite(t, filepath.Join(dst, "2024", "a.jpg"), "same-bytes")
	old := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(mirror, old, old); err != nil {
		t.Fatal(err)
	}

	if err := ses.processConvert(src, dst, 2, false, false, false, false, pruneOff); err != nil {
		t.Fatal(err)
	}
	// Identical content is still recognised by hash: no duplicate copy.
	mustNotExist(t, filepath.Join(dst, "2024", "a-1.jpg"))

	// ...and the copy now carries the original's mtime, so the next run takes
	// the fast path instead of hashing again.
	srcInfo, err := os.Stat(filepath.Join(src, "2024", "a.jpg"))
	if err != nil {
		t.Fatal(err)
	}
	if !sameSizeAndMtime(srcInfo, mirror) {
		t.Error("hash-confirmed copy should adopt the original's mtime")
	}
	if b, _ := os.ReadFile(mirror); string(b) != "same-bytes" {
		t.Error("copy content must not change")
	}
}

func TestConvertSettlesWithDuplicatesInSource(t *testing.T) {
	ses := newSession()
	// Regression: every run copied the duplicates again and trashed them again.
	ses.requireHeicTools(t)
	useTrashFolder(t)
	src, dst := t.TempDir(), t.TempDir()
	first := filepath.Join(src, "A", "x.jpg")
	writePattern(t, first, 320, 240, 10)
	data, err := os.ReadFile(first)
	if err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(src, "B", "x.jpg"), string(data))
	mustWrite(t, filepath.Join(src, "B", "notes.txt"), "same notes")
	mustWrite(t, filepath.Join(src, "C", "notes.txt"), "same notes")
	heic := filepath.Join(src, "A", "y.HEIC")
	ses.toHEIC(t, first, heic)
	if data, err = os.ReadFile(heic); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(src, "B", "y.HEIC"), string(data))

	list := func() (files []string) {
		filepath.Walk(dst, func(p string, info os.FileInfo, err error) error {
			if err == nil && !info.IsDir() {
				files = append(files, p)
			}
			return nil
		})
		return files
	}
	var before []string
	for i := 0; i < 3; i++ {
		if err := ses.processConvert(src, dst, 2, false, false, true, false, pruneYes); err != nil {
			t.Fatal(err)
		}
		got := list()
		if i == 0 {
			before = got
		}
		if strings.Join(got, "\n") != strings.Join(before, "\n") {
			t.Errorf("run %d changed the mirror: %v, was %v", i+1, got, before)
		}
	}
	if n := ses.countMediaFiles(dst); n != 2 {
		t.Errorf("mirror has %d photos, want 2: %v", n, before)
	}
	mustNotExist(t, filepath.Join(dst, trashDirName))
	mustExist(t, filepath.Join(dst, "B", "notes.txt"))
	mustExist(t, filepath.Join(dst, "C", "notes.txt"))

	// When the mirrored copy's original goes, the other one takes its place.
	if err := os.RemoveAll(filepath.Join(src, "A")); err != nil {
		t.Fatal(err)
	}
	if err := ses.processConvert(src, dst, 2, false, false, true, false, pruneYes); err != nil {
		t.Fatal(err)
	}
	mustExist(t, filepath.Join(dst, "B", "x.jpg"))
	mustExist(t, filepath.Join(dst, "B", "y.jpg"))
	mustNotExist(t, filepath.Join(dst, "A"))
}

func TestConvertHEICAddedBesideMirroredJPG(t *testing.T) {
	ses := newSession()
	// Regression: IMG.jpg in the mirror was taken for the HEIC's conversion,
	// so a HEIC added after its JPG was never converted.
	ses.requireHeicTools(t)
	useTrashFolder(t)
	src, dst := t.TempDir(), t.TempDir()
	writePattern(t, filepath.Join(src, "IMG.JPG"), 320, 240, 10)
	convert := func() {
		t.Helper()
		if err := ses.processConvert(src, dst, 2, false, false, true, false, pruneYes); err != nil {
			t.Fatal(err)
		}
	}
	convert()

	tmp := filepath.Join(t.TempDir(), "h.jpg")
	writePattern(t, tmp, 320, 240, 120)
	ses.toHEIC(t, tmp, filepath.Join(src, "IMG.HEIC"))
	for i := 0; i < 3; i++ { // later runs must neither repeat nor prune it
		convert()
		mustExist(t, filepath.Join(dst, "IMG.JPG"))
		mustExist(t, filepath.Join(dst, "IMG-1.jpg"))
		if n := ses.countMediaFiles(dst); n != 2 {
			t.Fatalf("run %d: mirror has %d files, want 2", i+1, n)
		}
	}
}

func TestReserveTargetGivesUpWhenItCannotLook(t *testing.T) {
	// Regression: any error but "not found" was taken for a used name, so it
	// tried the next one for ever. Here a file is where a folder should be.
	file := mustWrite(t, filepath.Join(t.TempDir(), "trip"), "x")
	if got, err := reserveTarget(map[string]bool{}, filepath.Join(file, "IMG.jpg")); err == nil {
		t.Errorf("got %s, want an error", got)
	}
}

func TestMetadataCopyFromPathWithPercent(t *testing.T) {
	// Regression: exiftool expands %f and %d in the name it copies from.
	requireExiftoolForTest(t)
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "100%fun%d", "a.jpg"), filepath.Join(dir, "b.jpg")
	writeTestJPEG(t, src, 10, 35.68, 139.69, "2024:06:01 14:05:00")
	writeTestJPEG(t, dst, 20, 0, 0, "")
	if err := preserveMetadata(src, dst); err != nil {
		t.Fatal(err)
	}
	if got := exifValue(t, dst, "DateTimeOriginal"); got != "2024:06:01 14:05:00" {
		t.Errorf("date = %q, want the original's", got)
	}
}

func TestConvertSaysWhenMetadataIsLost(t *testing.T) {
	ses := newSession()
	out := captureStdout(t, func() {
		results := []WorkResult{{Job: WorkJob{PhotoPath: "a.heic"}, Success: true, Warning: "no date"}}
		progress := NewProgressTracker(1)
		progress.Update(true)
		ses.printPoolSummary(results, progress, false)
	})
	if !strings.Contains(out, "a.heic: no date") {
		t.Errorf("the summary doesn't mention the warning:\n%s", out)
	}
}

func TestConvertOnlyRemovesDuplicatesItWrote(t *testing.T) {
	ses := newSession()
	// Regression: convert removed duplicates that were in the destination already.
	ses.requireHeicTools(t)
	useTrashFolder(t)
	src, dst := t.TempDir(), t.TempDir()
	mustWrite(t, filepath.Join(src, "new.jpg"), "new")
	mustWrite(t, filepath.Join(src, "again.jpg"), "same bytes")
	one := mustWrite(t, filepath.Join(dst, "album1", "p.jpg"), "same bytes")
	two := mustWrite(t, filepath.Join(dst, "album2", "p.jpg"), "same bytes")
	if err := ses.processConvert(src, dst, 2, false, false, true, false, pruneOff); err != nil {
		t.Fatal(err)
	}
	mustExist(t, one)
	mustExist(t, two)
	mustExist(t, filepath.Join(dst, "new.jpg"))
	mustNotExist(t, filepath.Join(dst, "again.jpg"))
}
