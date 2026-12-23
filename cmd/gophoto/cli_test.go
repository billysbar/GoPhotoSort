package main

import (
	"errors"
	"flag"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func (ses *session) testFlagSet(preview *bool, workers *int, mirror *string) *flag.FlagSet {
	fs := ses.newFlagSet("test", "<a> <b>", "test command", "")
	fs.SetOutput(io.Discard)
	addPreview(fs, preview, "change nothing")
	fs.IntVar(workers, "workers", 4, "")
	fs.StringVar(mirror, "mirror", "", "")
	return fs
}

func TestParseArgsFlagsAnywhere(t *testing.T) {
	ses := newSession()
	cases := []struct {
		name    string
		args    []string
		pos     []string
		preview bool
		workers int
		mirror  string
	}{
		{"flags after", []string{"src", "dst", "--preview", "--workers", "8"}, []string{"src", "dst"}, true, 8, ""},
		{"flags before", []string{"-n", "--workers=2", "src", "dst"}, []string{"src", "dst"}, true, 2, ""},
		{"flags between", []string{"src", "--preview", "dst"}, []string{"src", "dst"}, true, 4, ""},
		{"value flag between", []string{"src", "--mirror", "m", "dst"}, []string{"src", "dst"}, false, 4, "m"},
		{"double dash", []string{"--preview", "--", "-odd", "--name"}, []string{"-odd", "--name"}, true, 4, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var preview bool
			var workers int
			var mirror string
			fs := ses.testFlagSet(&preview, &workers, &mirror)
			pos, err := parseArgs(fs, c.args, len(c.pos))
			if err != nil {
				t.Fatalf("parseArgs: %v", err)
			}
			if !reflect.DeepEqual(pos, c.pos) {
				t.Errorf("positionals = %q, want %q", pos, c.pos)
			}
			if preview != c.preview || workers != c.workers || mirror != c.mirror {
				t.Errorf("flags = (%v, %d, %q), want (%v, %d, %q)", preview, workers, mirror, c.preview, c.workers, c.mirror)
			}
		})
	}
}

func TestParseArgsErrors(t *testing.T) {
	ses := newSession()
	var preview bool
	var workers int
	var mirror string

	// A flag mistaken for a path used to become the source/destination folder.
	for _, args := range [][]string{
		{"src"},                  // too few
		{"src", "dst", "extra"},  // too many (e.g. an unquoted path with a space)
		{"src", "dst", "--nope"}, // unknown flag
	} {
		fs := ses.testFlagSet(&preview, &workers, &mirror)
		if _, err := parseArgs(fs, args, 2); !errors.Is(err, errUsage) {
			t.Errorf("parseArgs(%q) error = %v, want errUsage", args, err)
		}
	}

	fs := ses.testFlagSet(&preview, &workers, &mirror)
	if _, err := parseArgs(fs, []string{"--help"}, 2); !errors.Is(err, flag.ErrHelp) {
		t.Errorf("--help error = %v, want flag.ErrHelp", err)
	}
}

func TestParseArgsExpandsHome(t *testing.T) {
	ses := newSession()
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip("no home directory")
	}
	var preview bool
	var workers int
	var mirror string
	fs := ses.testFlagSet(&preview, &workers, &mirror)
	pos, err := parseArgs(fs, []string{"~/photos"}, 1)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(home, "photos"); pos[0] != want {
		t.Errorf("got %q, want %q", pos[0], want)
	}
}

func TestValidateMirrorPaths(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "heic")
	other := filepath.Join(root, "jpeg")
	for _, d := range []string{src, other} {
		if err := os.MkdirAll(d, 0755); err != nil {
			t.Fatal(err)
		}
	}
	if err := validateMirrorPaths(src, other); err != nil {
		t.Errorf("separate folders rejected: %v", err)
	}
	for _, c := range []struct{ name, src, dst string }{
		{"same", src, src},
		{"dest inside source", src, filepath.Join(src, "jpeg")},
		{"source inside dest", src, root},
	} {
		if err := validateMirrorPaths(c.src, c.dst); err == nil {
			t.Errorf("%s: expected an error", c.name)
		}
	}
}

func TestRunExitCodes(t *testing.T) {
	ses := newSession()
	// Silence the help/usage output.
	stdout, stderr := os.Stdout, os.Stderr
	devnull, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer devnull.Close()
	os.Stdout, os.Stderr = devnull, devnull
	defer func() { os.Stdout, os.Stderr = stdout, stderr }()

	cases := []struct {
		args []string
		want int
	}{
		{[]string{"version"}, 0},
		{[]string{"--version"}, 0},
		{[]string{"help"}, 0},
		{[]string{"help", "sort"}, 0},
		{[]string{"sort", "--help"}, 0},
		{[]string{"help", "nope"}, 2},
		{[]string{"nope"}, 2},
		{[]string{"process", "a", "b"}, 2}, // legacy verbs are gone
		{[]string{"tidy"}, 2},              // missing folder
		{[]string{"dedupe", t.TempDir(), "--mirror", "x"}, 1},
		{[]string{"convert", t.TempDir(), "x", "--workers", "0"}, 1},
	}
	for _, c := range cases {
		if got := ses.run(c.args); got != c.want {
			t.Errorf("run(%q) = %d, want %d", c.args, got, c.want)
		}
	}
}

func TestGetenv(t *testing.T) {
	t.Setenv("GOPHOTO_TESTKEY", " value ")
	if got := getenv("TESTKEY"); got != "value" {
		t.Errorf("getenv = %q, want %q", got, "value")
	}
}

func TestPartialIsJunk(t *testing.T) {
	if name := partialPrefix + "123" + partialSuffix; !isJunkFile(name) {
		t.Errorf("isJunkFile(%q) = false, want true", name)
	}
}

func TestLocationDBPath(t *testing.T) {
	cfg := tempConfigDir(t)
	t.Setenv("GOPHOTO_LOCATIONS_DB", "")
	if got, want := locationDBPath(), filepath.Join(cfg, appName, "photo-locations.json"); got != want {
		t.Errorf("default path = %q, want %q", got, want)
	}
	t.Setenv("GOPHOTO_LOCATIONS_DB", "/elsewhere/x.json")
	if got := locationDBPath(); got != "/elsewhere/x.json" {
		t.Errorf("path from the environment = %q", got)
	}
}

func TestScanUsesStoredDates(t *testing.T) {
	ses := newSession()
	// Regression: only filenames were checked, so ordinary camera files
	// (IMG_1234.jpg) were reported as having no date.
	requireExiftoolForTest(t)
	dir := t.TempDir()
	writeTestJPEG(t, filepath.Join(dir, "IMG_1234.jpg"), 10, 0, 0, "2024:06:01 10:00:00")
	writeTestJPEG(t, filepath.Join(dir, "2023-05-01.jpg"), 20, 0, 0, "")
	writeTestJPEG(t, filepath.Join(dir, "scan.jpg"), 30, 0, 0, "")

	f, err := os.Create(filepath.Join(t.TempDir(), "out"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	old := os.Stdout
	os.Stdout = f
	err = ses.processSummary(dir)
	os.Stdout = old
	if err != nil {
		t.Fatal(err)
	}
	out, err := os.ReadFile(f.Name())
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"with extractable dates: 2", "without extractable dates: 1", "2024-06: 1 files", "2023-05: 1 files"} {
		if !strings.Contains(string(out), want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

func TestArgumentsAreNotExpandedTwice(t *testing.T) {
	ses := newSession()
	// Regression: 'Pics$old' became "Pics", so sort moved another folder's files.
	useTrashFolder(t)
	t.Setenv("old", "")
	root := t.TempDir()
	other := filepath.Join(root, "Pics")
	named := filepath.Join(root, "Pics$old")
	spaced := filepath.Join(root, "Pics ")
	for _, d := range []string{other, named, spaced} {
		mustWrite(t, filepath.Join(d, "a.jpg"), "same")
		mustWrite(t, filepath.Join(d, "a copy.jpg"), "same")
	}
	for _, d := range []string{named, spaced} {
		if code := ses.run([]string{"dedupe", d, "-y"}); code != 0 {
			t.Errorf("dedupe %q exited %d", d, code)
		}
		if n := ses.countMediaFiles(d); n != 1 {
			t.Errorf("%q has %d files, want 1", d, n)
		}
	}
	if n := ses.countMediaFiles(other); n != 2 {
		t.Errorf("%q was changed: %d files, want 2", other, n)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip(err)
	}
	if got, want := argPath("~/no such folder"), filepath.Join(home, "no such folder"); got != want {
		t.Errorf("argPath(~) = %q, want %q", got, want)
	}
}

func TestProgramVersion(t *testing.T) {
	old := version
	t.Cleanup(func() { version = old })
	for set, want := range map[string]string{"1.2.3": "1.2.3", "v1.2.3": "1.2.3"} {
		if version = set; programVersion() != want {
			t.Errorf("%s: got %s, want %s", set, programVersion(), want)
		}
	}
}

func TestGlobalFlagsEndAtDoubleDash(t *testing.T) {
	ses := newSession()
	oldOffline, oldPermanent := ses.offlineGeocoding, ses.permanentDelete
	t.Cleanup(func() { ses.offlineGeocoding, ses.permanentDelete = oldOffline, oldPermanent })
	ses.offlineGeocoding, ses.permanentDelete = false, false
	got := ses.extractGlobalFlags([]string{"dedupe", "--offline", "--", "--permanent"})
	if want := []string{"dedupe", "--", "--permanent"}; !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
	if !ses.offlineGeocoding || ses.permanentDelete {
		t.Errorf("offline = %v, permanent = %v; want true, false", ses.offlineGeocoding, ses.permanentDelete)
	}
}
