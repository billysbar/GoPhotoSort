package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func requireExiftoolForTest(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("exiftool"); err != nil {
		t.Skip("exiftool not installed")
	}
}

func (ses *session) hermetic(t *testing.T) {
	t.Helper()
	oldOffline, oldNonInteractive := ses.offlineGeocoding, ses.nonInteractive
	ses.offlineGeocoding, ses.nonInteractive = true, true
	t.Cleanup(func() { ses.offlineGeocoding, ses.nonInteractive = oldOffline, oldNonInteractive })
	t.Setenv("GOPHOTO_LOCATIONS_DB", filepath.Join(t.TempDir(), "locations.json"))
}

func exifValue(t *testing.T, path, tag string) string {
	t.Helper()
	out, err := exec.Command("exiftool", "-s3", "-"+tag, path).Output()
	if err != nil {
		t.Fatalf("exiftool read %s: %v", tag, err)
	}
	return strings.TrimSpace(string(out))
}

func TestDeferredFilesHandledDespitePoolFailure(t *testing.T) {
	ses := newSession()
	// Regression: any per-file failure in the GPS pass returned before the
	// deferred-prompt phase, stranding those files in the source.
	requireExiftoolForTest(t)
	ses.hermetic(t)

	src, dest := t.TempDir(), t.TempDir()
	// Fails in the pool: a file is in the way of its country folder.
	writeTestJPEG(t, filepath.Join(src, "blocked.jpg"), 10, 35.68, 139.69, "2024:06:01 09:00:00")
	mustWrite(t, filepath.Join(dest, "2024", "japan"), "in the way")
	// Deferred: coordinates outside the offline table where the lookup
	// found a country but no town.
	const lat, lon = 45.123, 7.456
	geocodeResultCache.put(lat, lon, place{Country: "nowhereland"})
	deferred := filepath.Join(src, "deferred.jpg")
	writeTestJPEG(t, deferred, 20, lat, lon, "2024:06:01 10:00:00")

	err := ses.processPhotosWithProgress(src, dest, 2, false, false)
	var ff *fileFailures
	if !errors.As(err, &ff) {
		t.Fatalf("want per-file failures, got %v", err)
	}
	mustNotExist(t, deferred)
	mustExist(t, filepath.Join(noGPSDir(dest), "deferred.jpg"))
}

func TestRepairBackupFollowsRename(t *testing.T) {
	ses := newSession()
	// Regression: repair wrote "<old>_original" then renamed the file, so
	// `exiftool -restore_original` on the renamed file found no backup.
	requireExiftoolForTest(t)

	dir := t.TempDir()
	path := filepath.Join(dir, "IMG_1.jpg")
	writeTestJPEG(t, path, 30, 0, 0, "2015:06:01 00:00:00")
	if out, err := exec.Command("exiftool", "-q", "-overwrite_original", "-ModifyDate=2015:06:01 14:30:00", path).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}

	if err := ses.fixDatesInFile(path, false); err != nil {
		t.Fatal(err)
	}
	renamed := filepath.Join(dir, "2015-06-01-1430-IMG_1.jpg")
	mustExist(t, renamed)
	mustExist(t, renamed+exiftoolBackupSuffix)
	if got := exifValue(t, renamed, "DateTimeOriginal"); got != "2015:06:01 14:30:00" {
		t.Errorf("fixed DateTimeOriginal = %q", got)
	}

	if out, err := exec.Command("exiftool", "-q", "-restore_original", renamed).CombinedOutput(); err != nil {
		t.Fatalf("restore: %v %s", err, out)
	}
	if got := exifValue(t, renamed, "DateTimeOriginal"); got != "2015:06:01 00:00:00" {
		t.Errorf("after restore DateTimeOriginal = %q, want the original midnight value", got)
	}
}

func TestInterruptDuringGPSPass(t *testing.T) {
	ses := newSession()
	// Regression: the pool had its own Ctrl+C handler and error, so sort
	// exited 1 instead of the documented 130.
	requireExiftoolForTest(t)
	ses.hermetic(t)

	dir := t.TempDir()
	base := filepath.Join(dir, "base.jpg")
	writeTestJPEG(t, base, 40, 35.68, 139.69, "2024:06:01 10:00:00")
	data, err := os.ReadFile(base)
	if err != nil {
		t.Fatal(err)
	}
	var jobs []WorkJob
	for i := 0; i < 60; i++ {
		p := filepath.Join(dir, "src", strings.Repeat("a", i%5+1)+string(rune('a'+i%26))+".jpg")
		if i >= 26 {
			p = filepath.Join(dir, "src", "f", strings.Repeat("b", i/26)+string(rune('a'+i%26))+".jpg")
		}
		mustWrite(t, p, string(data))
		jobs = append(jobs, WorkJob{PhotoPath: p, DestPath: filepath.Join(dir, "lib"), SourceBasePath: filepath.Join(dir, "src"), JobType: "process", DryRun: true})
	}

	t.Cleanup(func() { interrupted.Store(false) })
	time.AfterFunc(300*time.Millisecond, func() { interrupted.Store(true) }) // what the handler does
	err = ses.processJobsConcurrentlyWithProgress(jobs, 2, true)
	if !errors.Is(err, errInterrupted) || exitCode(err) != 130 {
		t.Fatalf("err = %v (exit %d), want an interrupt (130)", err, exitCode(err))
	}
}

func TestSortPreviewReportsFailures(t *testing.T) {
	ses := newSession()
	// Regression: the preview branch dropped the GPS pass's per-file failures
	// and exited successfully.
	requireExiftoolForTest(t)
	ses.hermetic(t)

	src, dest := t.TempDir(), t.TempDir()
	// Fails in the pool: a file is in the way of its country folder.
	blocked := filepath.Join(src, "blocked.jpg")
	writeTestJPEG(t, blocked, 10, 35.68, 139.69, "2024:06:01 09:00:00")
	mustWrite(t, filepath.Join(dest, "2024", "japan"), "in the way")

	err := ses.runSort(src, dest, 2, true, true, false)
	var ff *fileFailures
	if !errors.As(err, &ff) {
		t.Fatalf("want per-file failures from preview, got %v", err)
	}
	mustExist(t, blocked)
}

func TestDateOnlyPassUsesCaptureDateWhenNameHasNone(t *testing.T) {
	ses := newSession()
	// Regression: files named like IMG_1234.HEIC have no date in their name,
	// so the date-only pass left them in NO-GPS even though the file records
	// when it was taken.
	requireExiftoolForTest(t)
	ses.hermetic(t)

	staging, lib := t.TempDir(), t.TempDir()
	dated := filepath.Join(staging, "Phone", "IMG_1234.jpg")
	writeTestJPEG(t, dated, 10, 0, 0, "2019:03:02 14:30:00")
	undated := filepath.Join(staging, "Phone", "IMG_5678.jpg")
	writeTestJPEG(t, undated, 20, 0, 0, "")
	// A camera whose clock was never set records 1980-01-01: not a real date.
	resetClock := filepath.Join(staging, "Phone", "IMG_9999.jpg")
	writeTestJPEG(t, resetClock, 30, 0, 0, "1980:01:01 00:00:08")

	if err := ses.processFallbackOrganization(staging, lib, false, false); err != nil {
		t.Fatal(err)
	}
	mustNotExist(t, dated)
	mustExist(t, filepath.Join(lib, "2019", "March", "2019-03-02-1430.jpg"))
	mustExist(t, undated)    // no date anywhere: left for the user
	mustExist(t, resetClock) // implausible date: left for the user
	mustNotExist(t, filepath.Join(lib, "1980"))
}

func TestDateMatchUsesCaptureDate(t *testing.T) {
	ses := newSession()
	// Regression: the date-match pass only read dates from filenames, so a
	// phone photo named IMG_0004.jpg (no GPS, EXIF date on the same day as a
	// Paris photo already in the library) fell through to YEAR/Month.
	requireExiftoolForTest(t)
	ses.quietMode = true
	t.Cleanup(func() { ses.quietMode = false })

	lib := t.TempDir()
	staging := noGPSDir(lib)
	writeTestJPEG(t, filepath.Join(lib, "2024", "france", "paris", "2024-06-01-1000-paris.jpg"), 10, 0, 0, "2024:06:01 10:00:00")
	writeTestJPEG(t, filepath.Join(staging, "IMG_0004.jpg"), 20, 0, 0, "2024:06:01 18:00:00")
	writeTestJPEG(t, filepath.Join(staging, "IMG_0005.jpg"), 30, 0, 0, "2019:03:05 08:00:00") // no library match

	if err := ses.processDateTimeMatching(staging, lib, false, false); err != nil {
		t.Fatal(err)
	}
	// Matched by capture date, and named with the capture time (not 0000).
	mustExist(t, filepath.Join(lib, "2024", "france", "paris", "2024-06-01-1800-paris.jpg"))
	mustExist(t, filepath.Join(staging, "IMG_0005.jpg"))
}

func TestFixDatesChangesOnlyBrokenPhotos(t *testing.T) {
	ses := newSession()
	// Regression: every dated photo was renamed after its capture time, whether
	// or not that time needed fixing, and failures still exited 0.
	requireExiftoolForTest(t)
	dir := t.TempDir()
	fine := filepath.Join(dir, "Grandma's birthday.jpg")
	writeTestJPEG(t, fine, 30, 0, 0, "2015:06:01 10:20:30")
	video := mustWrite(t, filepath.Join(dir, "clip.mov"), "not really a video")
	midnight := filepath.Join(dir, "IMG_2.jpg")
	writeTestJPEG(t, midnight, 60, 0, 0, "2015:06:01 00:00:00")
	if out, err := exec.Command("exiftool", "-q", "-overwrite_original", "-ModifyDate=2015:06:01 14:30:00", midnight).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	if code := ses.run([]string{"fix-dates", dir, "-y"}); code != 0 {
		t.Errorf("exit %d, want 0", code)
	}
	mustExist(t, fine)
	mustExist(t, video)
	mustExist(t, filepath.Join(dir, "2015-06-01-1430-IMG_2.jpg"))

	if os.Getuid() == 0 {
		return // root can write everywhere
	}
	locked := t.TempDir()
	stuck := filepath.Join(locked, "2015-06-01-1430-IMG_3.jpg")
	data, err := os.ReadFile(filepath.Join(dir, "2015-06-01-1430-IMG_2.jpg"+exiftoolBackupSuffix))
	if err != nil {
		t.Fatal(err)
	}
	mustWrite(t, stuck, string(data))
	if err := os.Chmod(locked, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(locked, 0o755) })
	if code := ses.run([]string{"fix-dates", locked, "-y"}); code != 1 {
		t.Errorf("exit %d when a photo couldn't be fixed, want 1", code)
	}
}

func TestWhichDateAPhotoIsFiledUnder(t *testing.T) {
	ses := newSession()
	// Regression: a date in the folder's name, or a filename date with the day
	// and month swapped, replaced the capture date stored in the photo.
	requireExiftoolForTest(t)
	ses.hermetic(t)
	src, lib := t.TempDir(), t.TempDir()
	cases := []struct{ path, stored, want string }{
		// A trip folder named after its first day.
		{"2019-06-28 - Summer trip/IMG_1.jpg", "2019:07:03 10:20:00", "2019/July/2019-07-03-1020.jpg"},
		// Month first, as in the US.
		{"03-04-2023-cake.jpg", "2023:03:04 11:00:00", "2023/March/2023-03-04-1100.jpg"},
		{"12-25-2022-tree.jpg", "", "2022/December/2022-12-25-0000.jpg"},
		// A print scanned long after it was taken, and a clock never set.
		{"1998-08-01 - Wedding/scan1.jpg", "2021:02:02 09:00:00", "1998/August/1998-08-01-0000.jpg"},
		{"2015-05-05 - Walk/DSC_1.jpg", "2005:01:01 00:00:00", "2015/May/2015-05-05-0000.jpg"},
		// A full date in the filename always wins.
		{"2020-02-03-1200-x.jpg", "2020:09:09 10:00:00", "2020/February/2020-02-03-1200.jpg"},
	}
	for i, c := range cases {
		p := filepath.Join(src, filepath.FromSlash(c.path))
		mkParent(t, p)
		writeTestJPEG(t, p, uint8(20+30*i), 0, 0, c.stored)
	}
	if err := ses.runSort(src, lib, 1, false, false, false); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		if _, err := os.Stat(filepath.Join(lib, filepath.FromSlash(c.want))); err != nil {
			t.Errorf("%s (stored %q): not at %s", c.path, c.stored, c.want)
		}
	}
	if t.Failed() {
		filepath.Walk(lib, func(p string, _ os.FileInfo, _ error) error { t.Log(p); return nil })
	}
}

func TestGPSPhotosWithoutAStoredDate(t *testing.T) {
	ses := newSession()
	// Regression: these failed on every run and stayed in the source.
	requireExiftoolForTest(t)
	ses.hermetic(t)
	useTrashFolder(t)
	src, lib := t.TempDir(), t.TempDir()
	writeTestJPEG(t, filepath.Join(src, "20240601_101500.jpg"), 10, 35.68, 139.69, "")
	writeTestJPEG(t, filepath.Join(src, "2023-05-02 - Trip", "a.jpg"), 60, 35.68, 139.69, "")
	writeTestJPEG(t, filepath.Join(src, "b.jpg"), 120, 35.68, 139.69, "")
	if err := ses.runSort(src, lib, 2, false, false, false); err != nil {
		t.Fatal(err)
	}
	mustExist(t, filepath.Join(lib, "2024", "japan", "tokyo", "2024-06-01-1015-tokyo.jpg"))
	mustExist(t, filepath.Join(lib, "2023", "japan", "tokyo", "2023-05-02-0000-tokyo.jpg"))
	mustExist(t, filepath.Join(noGPSDir(lib), "b.jpg"))
	if n := ses.countMediaFiles(src); n != 0 {
		t.Errorf("%d photos left in the source", n)
	}
}
