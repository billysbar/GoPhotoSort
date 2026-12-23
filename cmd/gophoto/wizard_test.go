package main

import (
	"bufio"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCleanPromptedPath(t *testing.T) {
	dir := t.TempDir()
	spaced := filepath.Join(dir, "My Photos (2024) & more")
	dollar := filepath.Join(dir, "a$b")
	backslash := filepath.Join(dir, `odd\name`)
	for _, d := range []string{spaced, dollar, backslash} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	// What Terminal types when the folder is dragged in from Finder.
	dragged := strings.NewReplacer(" ", `\ `, "(", `\(`, ")", `\)`, "&", `\&`).Replace(spaced)

	cases := []struct{ name, in, want string }{
		{"dragged, with trailing space", dragged + " \n", spaced},
		{"single-quoted", "'" + spaced + "'\n", spaced},
		{"double-quoted", `"` + spaced + `"` + "\n", spaced},
		{"plain", "  " + spaced + "\r\n", spaced},
		{"literal dollar kept", dollar + "\n", dollar},
		{"literal backslash kept", backslash + "\n", backslash},
		{"escaped dollar", strings.Replace(dollar, "$", `\$`, 1) + "\n", dollar},
		{"tilde", "~/Pictures/Library\n", filepath.Join(home, "Pictures/Library")},
		{"quoted tilde, new folder", "'~/Pictures/New Library'\n", filepath.Join(home, "Pictures/New Library")},
		{"escaped tilde, new folder", `~/Pictures/New\ Library` + "\n", filepath.Join(home, "Pictures/New Library")},
		{"blank", "   \n", ""},
	}
	for _, c := range cases {
		if got := cleanPromptedPath(c.in); got != c.want {
			t.Errorf("%s: cleanPromptedPath(%q) = %q, want %q", c.name, c.in, got, c.want)
		}
	}
}

func TestUnescapeShell(t *testing.T) {
	for in, want := range map[string]string{
		`My\ Photos`:  "My Photos",
		`a\\b`:        `a\b`,
		`it\'s`:       "it's",
		`trailing\`:   `trailing\`,
		`no escapes`:  "no escapes",
		`\(x\)\ \&\;`: "(x) &;",
	} {
		if got := unescapeShell(in); got != want {
			t.Errorf("unescapeShell(%q) = %q, want %q", in, got, want)
		}
	}
}

// withWizardInput feeds input to the wizard's prompts and silences its output.
func (ses *session) withWizardInput(t *testing.T, input string) {
	t.Helper()
	tempConfigDir(t) // the wizard records there that it showed the geocoding notice
	oldStdin, oldNI := ses.stdin, ses.nonInteractive
	ses.stdin = bufio.NewReader(strings.NewReader(input))
	stdout, stderr := os.Stdout, os.Stderr
	devnull, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout, os.Stderr = devnull, devnull
	t.Cleanup(func() {
		ses.stdin, ses.nonInteractive = oldStdin, oldNI
		os.Stdout, os.Stderr = stdout, stderr
		devnull.Close()
	})
}

func TestWizardRejectsBadSource(t *testing.T) {
	ses := newSession()
	dir := t.TempDir()
	file := filepath.Join(dir, "photo.jpg")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	for name, source := range map[string]string{
		"missing": filepath.Join(dir, "nope"),
		"a file":  file,
	} {
		ses.withWizardInput(t, source+"\n")
		if err := ses.runWizard(); err == nil {
			t.Errorf("%s source: runWizard() = nil, want an error", name)
		}
	}
}

func TestWizardCancelIsNotAnError(t *testing.T) {
	ses := newSession()
	for name, input := range map[string]string{
		"blank source": "\n",
		"EOF":          "",
		"blank dest":   t.TempDir() + "\n\n",
	} {
		ses.withWizardInput(t, input)
		if err := ses.runWizard(); err != nil {
			t.Errorf("%s: runWizard() = %v, want nil", name, err)
		}
	}
}

func TestWizardExitCodes(t *testing.T) {
	ses := newSession()
	if requireExiftool() != nil {
		t.Skip("exiftool not installed; run() checks for it before the wizard")
	}
	ses.withWizardInput(t, filepath.Join(t.TempDir(), "nope")+"\n")
	if got := ses.run(nil); got != 1 {
		t.Errorf("wizard with a missing source: exit %d, want 1", got)
	}
	ses.withWizardInput(t, "\n")
	if got := ses.run(nil); got != 0 {
		t.Errorf("wizard cancelled: exit %d, want 0", got)
	}
}
