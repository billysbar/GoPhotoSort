package main

import (
	"encoding/csv"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// tree is every file under root with its contents, leaving out the logs.
func tree(t *testing.T, root string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == logDirName {
				return filepath.SkipDir
			}
			return nil
		}
		b, err := os.ReadFile(p)
		rel, _ := filepath.Rel(root, p)
		files[rel] = string(b)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func wantTree(t *testing.T, root string, want map[string]string) {
	t.Helper()
	got := tree(t, root)
	for p, content := range want {
		if c, ok := got[p]; !ok {
			t.Errorf("%s is missing from %s", p, root)
		} else if c != content {
			t.Errorf("%s has other contents than before", p)
		}
	}
	for p := range got {
		if _, ok := want[p]; !ok {
			t.Errorf("unexpected %s in %s", p, root)
		}
	}
}

func logsIn(t *testing.T, lib string) []string {
	t.Helper()
	logs, err := filepath.Glob(filepath.Join(lib, logDirName, "*"))
	if err != nil {
		t.Fatal(err)
	}
	return logs
}

// sortedPair sorts three photos, two of them identical, and returns the
// folders and what the source held before.
func (ses *session) sortedPair(t *testing.T) (src, lib string, before map[string]string) {
	t.Helper()
	requireExiftoolForTest(t)
	ses.hermetic(t)
	useTrashFolder(t)
	src, lib = t.TempDir(), t.TempDir()
	writeTestJPEG(t, filepath.Join(src, "trip", "a.jpg"), 10, 48.8584, 2.2945, "2024:06:01 10:00:00")
	writeTestJPEG(t, filepath.Join(src, "b.jpg"), 200, 51.5007, -0.1246, "2023:02:03 11:12:13")
	photo, err := os.ReadFile(filepath.Join(src, "b.jpg"))
	if err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(src, "copy", "b.jpg"), string(photo))
	before = tree(t, src)
	if err := ses.runSort(src, lib, 2, false, false, false); err != nil {
		t.Fatal(err)
	}
	if n := len(tree(t, src)); n != 0 {
		t.Fatalf("sort left %d files in the source", n)
	}
	return src, lib, before
}

func TestUndoSort(t *testing.T) {
	ses := newSession()
	src, lib, before := ses.sortedPair(t)
	sorted := tree(t, lib)

	if err := ses.undoLast(lib, true, true); err != nil {
		t.Fatalf("preview: %v", err)
	}
	wantTree(t, lib, sorted)

	if err := ses.undoLast(lib, false, true); err != nil {
		t.Fatal(err)
	}
	wantTree(t, src, before)
	wantTree(t, lib, nil)
	mustNotExist(t, filepath.Join(lib, "2024"))
	if err := ses.undoLast(lib, false, true); err == nil || !strings.Contains(err.Error(), "nothing to undo") {
		t.Errorf("second undo: %v", err)
	}
}

func TestUndoSortBetweenDrives(t *testing.T) {
	ses := newSession()
	otherDrive(t)
	src, lib, before := ses.sortedPair(t)
	if err := ses.undoLast(lib, false, true); err != nil {
		t.Fatal(err)
	}
	wantTree(t, src, before)
	wantTree(t, lib, nil)
}

func TestUndoLeavesChangedFilesAndNeverOverwrites(t *testing.T) {
	ses := newSession()
	src, lib, before := ses.sortedPair(t)
	var edited string
	for p := range tree(t, lib) {
		if strings.Contains(p, "paris") {
			edited = filepath.Join(lib, p)
		}
	}
	if edited == "" {
		t.Fatal("no photo sorted into paris")
	}
	mustWrite(t, edited, "edited since")
	taken := mustWrite(t, filepath.Join(src, "b.jpg"), "a new photo with an old name")
	if err := ses.undoLast(lib, false, true); err == nil {
		t.Error("no report of the files left where they are")
	}
	wantContent(t, edited, "edited since")
	wantContent(t, taken, "a new photo with an old name")
	mustNotExist(t, filepath.Join(src, "trip", "a.jpg"))
	// Every copy of b.jpg still exists somewhere.
	n := 0
	for _, root := range []string{src, lib} {
		for _, content := range tree(t, root) {
			if content == before["b.jpg"] {
				n++
			}
		}
	}
	if n != 2 {
		t.Errorf("%d copies of b.jpg left, want 2", n)
	}
}

func TestUndoDedupeThenSort(t *testing.T) {
	ses := newSession()
	src, lib, before := ses.sortedPair(t)
	var photo string
	for p := range tree(t, lib) {
		if strings.Contains(p, "paris") {
			photo = p
		}
	}
	sorted := tree(t, lib)
	mustWrite(t, filepath.Join(lib, "extra", "again.jpg"), sorted[photo])
	withExtra := tree(t, lib)
	time.Sleep(10 * time.Millisecond) // so that the logs' times differ
	if code := ses.run([]string{"dedupe", lib, "--yes"}); code != 0 {
		t.Fatalf("dedupe exit code %d", code)
	}
	if err := ses.undoLast(lib, false, true); err != nil {
		t.Fatal(err)
	}
	wantTree(t, lib, withExtra)
	if err := os.RemoveAll(filepath.Join(lib, "extra")); err != nil {
		t.Fatal(err)
	}
	if err := ses.undoLast(lib, false, true); err != nil {
		t.Fatal(err)
	}
	wantTree(t, src, before)
}

func TestUndoFixDates(t *testing.T) {
	ses := newSession()
	requireExiftoolForTest(t)
	ses.hermetic(t)
	useTrashFolder(t)
	lib := t.TempDir()
	photo := filepath.Join(lib, "2024-06-01-0000-paris.jpg")
	writeTestJPEG(t, photo, 10, 48.8584, 2.2945, "2024:06:01 00:00:00")
	if out, err := exec.Command("exiftool", "-overwrite_original", "-ModifyDate=2024:06:01 15:16:17", photo).CombinedOutput(); err != nil {
		t.Fatalf("exiftool: %v %s", err, out)
	}
	before := tree(t, lib)
	if code := ses.run([]string{"fix-dates", lib, "--yes"}); code != 0 {
		t.Fatalf("exit code %d", code)
	}
	if _, ok := tree(t, lib)[filepath.Base(photo)]; ok {
		t.Fatal("fix-dates did not rename the photo")
	}
	if err := ses.undoLast(lib, false, true); err != nil {
		t.Fatal(err)
	}
	got := tree(t, lib)
	if got[filepath.Base(photo)] != before[filepath.Base(photo)] {
		t.Error("the photo isn't what it was before fix-dates")
	}
	for p := range got {
		if p != filepath.Base(photo) && !strings.HasPrefix(p, trashDirName) {
			t.Errorf("unexpected %s", p)
		}
	}
}

func TestUndoListsWhatItCantPutBack(t *testing.T) {
	ses := newSession()
	lib := t.TempDir()
	plan := planUndo([]logLine{
		{action: logMoved, from: "/src/a.jpg", to: "/lib/a.jpg", size: 1},
		{action: logDeleted, from: "/lib/a.jpg", size: -1},
		{action: logTrashed, from: "/src/b.jpg", size: -1},
	})
	if len(plan) != 2 || plan[0].gone == "" || plan[0].origin != "/src/a.jpg" || plan[1].gone == "" {
		t.Errorf("plan = %+v", plan)
	}
	folder := filepath.Join(lib, "2024", "Porto")
	out := captureStdout(t, func() {
		if err := ses.runUndo(&runLog{path: mustWrite(t, filepath.Join(lib, "x.csv"), ""), root: lib, source: lib,
			lines: []logLine{{action: logTrashed, from: filepath.Join(folder, "a.jpg"), size: -1}}}, false, nil); err != nil {
			t.Error(err)
		}
	})
	if want := "a.jpg is in the Trash; it was in " + folder + "\n"; !strings.Contains(out, want) {
		t.Errorf("want %q in:\n%s", want, out)
	}
}

func TestPreviewWritesNoLog(t *testing.T) {
	ses := newSession()
	requireExiftoolForTest(t)
	ses.hermetic(t)
	src, lib := t.TempDir(), t.TempDir()
	writeTestJPEG(t, filepath.Join(src, "a.jpg"), 10, 48.8584, 2.2945, "2024:06:01 10:00:00")
	if err := ses.runSort(src, lib, 1, true, false, false); err != nil {
		t.Fatal(err)
	}
	if logs := logsIn(t, lib); len(logs) != 0 {
		t.Errorf("logs = %v", logs)
	}
}

// writeLog plants a log in lib as another person could in a shared library.
func writeLog(t *testing.T, lib string, lines ...[]string) {
	t.Helper()
	path := mustWrite(t, filepath.Join(lib, logDirName, "2024-01-01-000000-sort.csv"), "")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	w := csv.NewWriter(f)
	if err := w.WriteAll(append([][]string{logHeader}, lines...)); err != nil {
		t.Fatal(err)
	}
}

func TestUndoRefusesLogsThatReachOutside(t *testing.T) {
	ses := newSession()
	ses.hermetic(t)
	base := absPath(t.TempDir())
	lib, home, other := filepath.Join(base, "lib"), filepath.Join(base, "home"), filepath.Join(base, "other")
	for _, d := range []string{home, other} {
		if err := os.MkdirAll(d, 0755); err != nil {
			t.Fatal(err)
		}
	}
	payload := mustWrite(t, filepath.Join(lib, "payload.jpg"), "x")
	start := []string{"", logStarted, home, lib, "", ""}
	for name, line := range map[string][]string{
		"settings file":        {"", logMoved, filepath.Join(home, ".zshrc"), payload, "", ""},
		"backup-like settings": {"", logMoved, filepath.Join(home, ".zshrc_original"), payload, "", ""},
		"third folder":         {"", logMoved, filepath.Join(other, "a.jpg"), payload, "", ""},
		"dot-dot":              {"", logMoved, home + "/../other/a.jpg", payload, "", ""},
		"relative":             {"", logMoved, "a.jpg", payload, "", ""},
	} {
		t.Run(name, func(t *testing.T) {
			writeLog(t, lib, start, line)
			if err := ses.undoLast(lib, false, true); err == nil {
				t.Error("the log was accepted")
			}
			mustExist(t, payload)
			wantTree(t, home, nil)
			wantTree(t, other, nil)
		})
	}
}

func TestUndoRefusesToFetchFilesIntoTheLibrary(t *testing.T) {
	ses := newSession()
	// Regression: a planted log could move photos from any folder into the library.
	ses.hermetic(t)
	base := absPath(t.TempDir())
	lib, home := filepath.Join(base, "lib"), filepath.Join(base, "home")
	photo := mustWrite(t, filepath.Join(home, "private.jpg"), "x")
	mustWrite(t, filepath.Join(lib, "a.jpg"), "y")
	writeLog(t, lib, []string{"", logStarted, "/", lib, "", ""},
		[]string{"", logMoved, filepath.Join(lib, "taken.jpg"), photo, "", ""})
	if err := ses.undoLast(lib, false, true); err == nil {
		t.Error("the log was accepted")
	}
	mustExist(t, photo)
	mustNotExist(t, filepath.Join(lib, "taken.jpg"))
}

func TestUndoRefusesMovesBetweenOutsideFolders(t *testing.T) {
	// Regression: with "/" as its source, a planted log could move photos between
	// any two folders, such as into a shared one.
	try := func(ses *session, from, to string, edited bool) (string, error) {
		ses.hermetic(t)
		base := absPath(t.TempDir())
		lib := filepath.Join(base, "lib")
		photo := mustWrite(t, filepath.Join(base, to), "x")
		mustWrite(t, filepath.Join(lib, "a.jpg"), "y")
		info, err := os.Stat(photo)
		if err != nil {
			t.Fatal(err)
		}
		action := logMoved
		if edited {
			action = logEdited
		}
		writeLog(t, lib, []string{"", logStarted, "/", lib, "", ""}, []string{"", action, filepath.Join(base, from), photo,
			strconv.FormatInt(info.Size(), 10), info.ModTime().Format(time.RFC3339Nano)})
		return photo, ses.undoLast(lib, false, true)
	}
	for _, edited := range []bool{false, true} {
		if photo, err := try(newSession(), "shared/a.jpg", "home/private.jpg", edited); err == nil {
			t.Errorf("edited %v: the log was accepted", edited)
		} else {
			mustExist(t, photo)
		}
	}
	if _, err := try(newSession(), "a.jpg", trashDirName+"/x/a.jpg", false); err == nil {
		t.Error("a trash folder that isn't the source's was accepted")
	}
}

func TestUndoRestoresTheMirrorsTrash(t *testing.T) {
	ses := newSession()
	ses.hermetic(t)
	base := absPath(t.TempDir())
	lib, mirror := filepath.Join(base, "lib"), filepath.Join(base, "mirror")
	mustWrite(t, filepath.Join(lib, "a.HEIC"), "y")
	copied := mustWrite(t, filepath.Join(mirror, trashDirName, "stamp", "a.jpg"), "x")
	info, err := os.Stat(copied)
	if err != nil {
		t.Fatal(err)
	}
	writeLog(t, lib, []string{"", logStarted, mirror, lib, "", ""}, []string{"", logTrashed, filepath.Join(mirror, "a.jpg"), copied,
		strconv.FormatInt(info.Size(), 10), info.ModTime().Format(time.RFC3339Nano)})
	if err := ses.undoLast(lib, false, true); err != nil {
		t.Fatal(err)
	}
	mustExist(t, filepath.Join(mirror, "a.jpg"))
}

func TestUndoNeedsToKnowWhatAFileLookedLike(t *testing.T) {
	// Regression: without a size, any file at that path was taken for the logged one.
	ses := newSession()
	ses.hermetic(t)
	base := absPath(t.TempDir())
	lib, src := filepath.Join(base, "lib"), filepath.Join(base, "src")
	photo := mustWrite(t, filepath.Join(lib, "a.jpg"), "another photo")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	writeLog(t, lib, []string{"", logStarted, src, lib, "", ""}, []string{"", logMoved, filepath.Join(src, "a.jpg"), photo, "", ""})
	if err := ses.undoLast(lib, false, true); err == nil {
		t.Error("undo reported success")
	}
	mustExist(t, photo)
}

func TestNewestLogGoesByWhenItStarted(t *testing.T) {
	// Copying a library can give its logs new modification times.
	lib := t.TempDir()
	log := func(name, started string, age time.Duration) string {
		path := mustWrite(t, filepath.Join(lib, logDirName, name), strings.Join(logHeader, ",")+"\n"+started+",started,"+lib+","+lib+",,\n")
		when := time.Now().Add(-age)
		if err := os.Chtimes(path, when, when); err != nil {
			t.Fatal(err)
		}
		return path
	}
	log("2024-06-01-100000-sort.csv", "2024-06-01T10:00:00Z", 0)
	want := log("2024-06-02-100000-dedupe.csv", "2024-06-02T10:00:00Z", time.Hour)
	if got, err := newestLog(lib); err != nil || got != want {
		t.Errorf("newestLog = %s, %v; want %s", got, err, want)
	}
}

func TestUndoUsesTheGoodPartOfADamagedLog(t *testing.T) {
	ses := newSession()
	src, lib, before := ses.sortedPair(t)
	logs := logsIn(t, lib)
	if len(logs) != 1 {
		t.Fatalf("logs = %v", logs)
	}
	f, err := os.OpenFile(logs[0], os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("2024-01-01T00:00:00Z,moved,/half/a/li"); err != nil {
		t.Fatal(err)
	}
	f.Close()
	if err := ses.undoLast(lib, false, true); err != nil {
		t.Fatal(err)
	}
	wantTree(t, src, before)
}

func TestUndoCanBeRetriedAfterADriveError(t *testing.T) {
	ses := newSession()
	src, lib, before := ses.sortedPair(t)
	old := osRename
	t.Cleanup(func() { osRename = old })
	osRename = func(from, to string) error {
		if strings.Contains(from, "paris") {
			return os.ErrPermission
		}
		return old(from, to)
	}
	if err := ses.undoLast(lib, false, true); err == nil {
		t.Error("no report of the file that couldn't be moved")
	}
	osRename = old
	if err := ses.undoLast(lib, false, true); err != nil {
		t.Fatalf("second try: %v", err)
	}
	wantTree(t, src, before)
	if err := ses.undoLast(lib, false, true); err == nil {
		t.Error("the log was still in use after everything was put back")
	}
}

func TestUndoCanBeRetriedAfterAPermissionError(t *testing.T) {
	ses := newSession()
	// Regression: a folder that couldn't be read counted as "it changed since
	// then", and the log was retired.
	if os.Getuid() == 0 {
		t.Skip("root can read every folder")
	}
	src, lib, before := ses.sortedPair(t)
	paris := filepath.Join(lib, "2024", "france", "paris")
	if err := os.Chmod(paris, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(paris, 0o755) })
	if err := ses.undoLast(lib, false, true); err == nil {
		t.Error("undo didn't report the photo it couldn't read")
	}
	if logs := logsIn(t, lib); len(logs) != 1 || strings.HasSuffix(logs[0], undoneSuffix) {
		t.Fatalf("logs = %v, want the log still in use", logs)
	}
	if err := os.Chmod(paris, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := ses.undoLast(lib, false, true); err != nil {
		t.Fatal(err)
	}
	mustExist(t, filepath.Join(src, "trip", "a.jpg"))
	if got := tree(t, src); len(got) < len(before)-1 {
		t.Errorf("%d files are back, want at least %d", len(got), len(before)-1)
	}
}
