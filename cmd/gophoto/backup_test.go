package main

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// backUp runs the backup command and returns its output and exit code.
func (ses *session) backUp(t *testing.T, args ...string) (out string, code int) {
	t.Helper()
	out = captureStdout(t, func() {
		code = ses.run(append([]string{"backup", "--no-progress"}, args...))
	})
	return out, code
}

func setTime(t *testing.T, path string, when time.Time) {
	t.Helper()
	if err := os.Chtimes(path, when, when); err != nil {
		t.Fatal(err)
	}
}

var photoTime = time.Date(2020, 5, 15, 10, 30, 0, 0, time.UTC)

func TestBackupCopiesOnlyWhatIsMissing(t *testing.T) {
	ses := newSession()
	src, dst := t.TempDir(), t.TempDir()
	// The HEIC must stay a HEIC, and the duplicate and the document are kept.
	for name, content := range map[string]string{
		"2020/peru/cusco/a.HEIC": "heic", "2020/peru/cusco/a.jpg": "photo",
		"2020/copy of a.jpg": "photo", "notes.txt": "notes", ".DS_Store": "junk",
	} {
		setTime(t, mustWrite(t, filepath.Join(src, name), content), photoTime)
	}
	mustWrite(t, filepath.Join(dst, "old/only-in-backup.jpg"), "old")
	before := tree(t, src)

	out, code := ses.backUp(t, src, dst)
	if code != 0 || !strings.Contains(out, "4 to copy") {
		t.Fatalf("exit code %d:\n%s", code, out)
	}
	wantContent(t, filepath.Join(dst, "2020/peru/cusco/a.HEIC"), "heic")
	wantContent(t, filepath.Join(dst, "2020/peru/cusco/a.jpg"), "photo")
	wantContent(t, filepath.Join(dst, "2020/copy of a.jpg"), "photo")
	wantContent(t, filepath.Join(dst, "notes.txt"), "notes")
	wantContent(t, filepath.Join(dst, "old/only-in-backup.jpg"), "old")
	mustNotExist(t, filepath.Join(dst, ".DS_Store"))
	if info, err := os.Stat(filepath.Join(dst, "notes.txt")); err != nil || !info.ModTime().Equal(photoTime) {
		t.Errorf("the file's time wasn't kept: %v", err)
	}
	wantTree(t, src, before)

	mustWrite(t, filepath.Join(src, "2021/new.jpg"), "new")
	if out, code := ses.backUp(t, src, dst); code != 0 || !strings.Contains(out, "1 to copy") || !strings.Contains(out, "4 already") {
		t.Errorf("exit code %d:\n%s", code, out)
	}
	wantContent(t, filepath.Join(dst, "2021/new.jpg"), "new")
	if out, code := ses.backUp(t, src, dst); code != 0 || !strings.Contains(out, "Nothing to copy") {
		t.Errorf("exit code %d:\n%s", code, out)
	}
}

func TestBackupListsButKeepsFilesThatDiffer(t *testing.T) {
	ses := newSession()
	src, dst := t.TempDir(), t.TempDir()
	for name, content := range map[string][2]string{
		"longer.jpg": {"edited photo", "photo"}, "same-size.jpg": {"photo2", "photo1"},
	} {
		setTime(t, mustWrite(t, filepath.Join(src, name), content[0]), photoTime.Add(time.Hour))
		setTime(t, mustWrite(t, filepath.Join(dst, name), content[1]), photoTime)
	}
	out, code := ses.backUp(t, src, dst)
	if code != 0 || !strings.Contains(out, "2 differ") || !strings.Contains(out, "   longer.jpg\n") || !strings.Contains(out, "   same-size.jpg\n") {
		t.Errorf("exit code %d:\n%s", code, out)
	}
	wantContent(t, filepath.Join(dst, "longer.jpg"), "photo")
	wantContent(t, filepath.Join(dst, "same-size.jpg"), "photo1")
	wantOnly(t, dst, "longer.jpg", "same-size.jpg")
}

// Copies made by other programs may not have their original's time.
func TestBackupCorrectsTheTimeOfAnIdenticalCopy(t *testing.T) {
	ses := newSession()
	src, dst := t.TempDir(), t.TempDir()
	setTime(t, mustWrite(t, filepath.Join(src, "a.jpg"), "photo"), photoTime)
	copied := mustWrite(t, filepath.Join(dst, "a.jpg"), "photo")
	wrong := photoTime.Add(48 * time.Hour)
	setTime(t, copied, wrong)

	for _, step := range []struct {
		args []string
		want time.Time
	}{{[]string{src, dst, "--preview"}, wrong}, {[]string{src, dst}, photoTime}} {
		if out, code := ses.backUp(t, step.args...); code != 0 || !strings.Contains(out, "1 already in the backup") {
			t.Errorf("exit code %d:\n%s", code, out)
		}
		if info, err := os.Stat(copied); err != nil || !info.ModTime().Equal(step.want) {
			t.Errorf("%v: time is %v, want %v (%v)", step.args, info.ModTime(), step.want, err)
		}
	}
}

func TestBackupVerifyFindsADamagedCopy(t *testing.T) {
	ses := newSession()
	src, dst := t.TempDir(), t.TempDir()
	setTime(t, mustWrite(t, filepath.Join(src, "a.jpg"), "photo"), photoTime)
	setTime(t, mustWrite(t, filepath.Join(dst, "a.jpg"), "phXto"), photoTime)
	if out, _ := ses.backUp(t, src, dst); strings.Contains(out, "differ") {
		t.Errorf("read a file with the same size and time:\n%s", out)
	}
	if out, _ := ses.backUp(t, src, dst, "--verify"); !strings.Contains(out, "1 differ") {
		t.Errorf("--verify missed the damaged copy:\n%s", out)
	}
	wantContent(t, filepath.Join(dst, "a.jpg"), "phXto")
}

func TestBackupPreviewWritesNothing(t *testing.T) {
	ses := newSession()
	src, dst := t.TempDir(), t.TempDir()
	mustWrite(t, filepath.Join(src, "2020/a.jpg"), "photo")
	out, code := ses.backUp(t, src, dst, "--preview")
	if code != 0 || !strings.Contains(out, filepath.Join("2020", "a.jpg")) || !strings.Contains(out, "nothing was written") {
		t.Errorf("exit code %d:\n%s", code, out)
	}
	wantOnly(t, dst)
}

func TestBackupRefusals(t *testing.T) {
	ses := newSession()
	root := t.TempDir()
	src, dst, empty := filepath.Join(root, "src"), filepath.Join(root, "dst"), filepath.Join(root, "empty")
	mustWrite(t, filepath.Join(src, "sub", "a.jpg"), "photo")
	for _, dir := range []string{dst, empty} {
		if err := os.Mkdir(dir, 0755); err != nil {
			t.Fatal(err)
		}
	}
	missing := filepath.Join(root, "not-connected")
	for _, args := range [][]string{
		{src, missing}, {missing, dst}, {empty, dst},
		{src, src}, {src, filepath.Join(src, "sub")}, {filepath.Join(src, "sub"), src},
	} {
		if out, code := ses.backUp(t, args...); code != 1 {
			t.Errorf("backup %v: exit code %d, want 1\n%s", args, code, out)
		}
	}
	mustNotExist(t, missing)
	wantOnly(t, dst)
	wantOnly(t, filepath.Join(src, "sub"), "a.jpg")
}

func TestBackupChecksForSpaceFirst(t *testing.T) {
	ses := newSession()
	src, dst := t.TempDir(), t.TempDir()
	if _, ok := freeSpace(dst); !ok && (runtime.GOOS == "darwin" || runtime.GOOS == "linux") {
		t.Error("the free space of a local drive should be known")
	}
	old := freeSpace
	freeSpace = func(string) (uint64, bool) { return 7, true }
	t.Cleanup(func() { freeSpace = old })
	mustWrite(t, filepath.Join(src, "a.jpg"), "1234")
	mustWrite(t, filepath.Join(src, "b.jpg"), "5678")
	if out, code := ses.backUp(t, src, dst); code != 1 {
		t.Errorf("exit code %d, want 1:\n%s", code, out)
	}
	wantOnly(t, dst)
}

func TestBackupFailedCopyIsReportedAndRetried(t *testing.T) {
	ses := newSession()
	src, dst := t.TempDir(), t.TempDir()
	mustWrite(t, filepath.Join(src, "a.jpg"), "photo a")
	mustWrite(t, filepath.Join(src, "b.jpg"), "photo b")
	old := osRename
	osRename = func(from, to string) error {
		if filepath.Base(to) == "a.jpg" {
			return errors.New("drive error")
		}
		return old(from, to)
	}
	t.Cleanup(func() { osRename = old })
	if out, code := ses.backUp(t, src, dst); code != 1 || !strings.Contains(out, "1 failed") {
		t.Errorf("exit code %d, want 1:\n%s", code, out)
	}
	wantOnly(t, dst, "b.jpg") // no partial or empty a.jpg
	osRename = old
	if out, code := ses.backUp(t, src, dst); code != 0 {
		t.Errorf("exit code %d:\n%s", code, out)
	}
	wantContent(t, filepath.Join(dst, "a.jpg"), "photo a")
}

func TestBackupStopsAndCarriesOn(t *testing.T) {
	ses := newSession()
	src, dst := t.TempDir(), t.TempDir()
	mustWrite(t, filepath.Join(src, "a.jpg"), "photo a")
	mustWrite(t, filepath.Join(src, "b.jpg"), "photo b")
	old := osRename
	osRename = func(from, to string) error {
		interrupted.Store(true) // Ctrl+C during the first copy
		return old(from, to)
	}
	t.Cleanup(func() { osRename = old; interrupted.Store(false) })
	if out, code := ses.backUp(t, src, dst, "--workers", "1"); code != 130 {
		t.Errorf("exit code %d, want 130:\n%s", code, out)
	}
	wantOnly(t, dst, "a.jpg")
	osRename = old
	interrupted.Store(false)
	if out, code := ses.backUp(t, src, dst); code != 0 || !strings.Contains(out, "1 to copy") {
		t.Errorf("exit code %d:\n%s", code, out)
	}
	wantOnly(t, dst, "a.jpg", "b.jpg")
}

func TestBackupSaysWhichAppFoldersItSkips(t *testing.T) {
	ses := newSession()
	src, dst := t.TempDir(), t.TempDir()
	mustWrite(t, filepath.Join(src, "a.jpg"), "photo")
	mustWrite(t, filepath.Join(src, "My.photoslibrary/originals/b.jpg"), "photo")
	if out, code := ses.backUp(t, src, dst); code != 0 || !strings.Contains(out, "My.photoslibrary") {
		t.Errorf("exit code %d:\n%s", code, out)
	}
	wantOnly(t, dst, "a.jpg")
}

func TestBackupAsksForTheFolders(t *testing.T) {
	src, dst := filepath.Join(t.TempDir(), "My Photos"), t.TempDir()
	mustWrite(t, filepath.Join(src, "a.jpg"), "photo")
	dragged := strings.ReplaceAll(src, " ", `\ `) + " "
	for _, tc := range []struct {
		name, input string
		code        int
		copied      bool
	}{
		{"blank source", "\n", 0, false},
		{"blank backup", dragged + "\n\n", 0, false},
		{"nobody to ask", "", 2, false},
		{"nobody to ask for the backup", dragged + "\n", 2, false},
		{"missing source", src + "-gone\n", 1, false},
		{"missing backup", dragged + "\n" + dst + "-gone\n", 1, false},
		{"declined", dragged + "\n" + dst + "\nn\n", 0, false},
		{"default is no", dragged + "\n" + dst + "\n\n", 0, false},
		{"accepted", dragged + "\n" + dst + "\ny\n", 0, true},
		{"up to date, so no question", dragged + "\n" + dst + "\n", 0, true},
	} {
		ses := newSession()
		ses.withStdin(t, tc.input)
		var code int
		out := captureStdout(t, func() { code = ses.run([]string{"backup"}) })
		if code != tc.code || exists(filepath.Join(dst, "a.jpg")) != tc.copied {
			t.Errorf("%s: exit code %d, want %d; copied should be %v\n%s", tc.name, code, tc.code, tc.copied, out)
		}
		mustNotExist(t, dst+"-gone")
	}
}

// With a flag, the folders were probably forgotten.
func TestBackupWithFlagsButNoFoldersIsAnError(t *testing.T) {
	ses := newSession()
	if out, code := ses.backUp(t); code != 2 || strings.Contains(out, "SOURCE") {
		t.Errorf("exit code %d, want 2:\n%s", code, out)
	}
}
