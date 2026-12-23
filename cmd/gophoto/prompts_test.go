package main

import (
	"bufio"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func (ses *session) answer(t *testing.T, input string) {
	t.Helper()
	old := ses.stdin
	ses.stdin = bufio.NewReader(strings.NewReader(input))
	t.Cleanup(func() { ses.stdin = old })
}

func TestYesNoPrompts(t *testing.T) {
	ses := newSession()
	silence(t)
	for input, want := range map[string]bool{"": false, "\n": false, "n\n": false, "yep\n": false, "y\n": true, " YES \n": true} {
		ses.answer(t, input)
		if got := ses.confirmOperation("sort", "/a", "/b", false); got != want {
			t.Errorf("confirmOperation(%q) = %v, want %v", input, got, want)
		}
		if got := askYesNo(bufio.NewReader(strings.NewReader(input)), "Go on?", false); got != want {
			t.Errorf("askYesNo(%q) = %v, want %v", input, got, want)
		}
	}
	if !askYesNo(bufio.NewReader(strings.NewReader("\n")), "Go on?", true) {
		t.Error("a blank line didn't give the default")
	}
}

func TestPreviewsDontAskFirst(t *testing.T) {
	ses := newSession()
	for name, run := range map[string]func([]string) error{"fix-dates": ses.runFixDatesCmd, "tidy": ses.runTidyCmd} {
		dir := t.TempDir()
		empty := filepath.Join(dir, "empty")
		if err := os.Mkdir(empty, 0o755); err != nil {
			t.Fatal(err)
		}
		ses.answer(t, "")
		captureStdout(t, func() {
			if err := run([]string{dir, "--preview"}); err != nil {
				t.Errorf("%s --preview: %v", name, err)
			}
			if err := run([]string{dir}); err == nil {
				t.Errorf("%s went ahead without an answer", name)
			}
		})
		if _, err := os.Stat(empty); err != nil {
			t.Errorf("%s changed the folder: %v", name, err)
		}
	}
}

// A sort preview goes straight ahead, except right after the notice about online
// lookups: that says "cancel", so there must be a chance to.
func TestSortPreviewOnlyAsksAfterTheNotice(t *testing.T) {
	if _, err := exec.LookPath("exiftool"); err != nil {
		t.Skip("exiftool not installed")
	}
	ses := newSession()
	tempConfigDir(t)
	src, lib := t.TempDir(), filepath.Join(t.TempDir(), "lib")
	ses.answer(t, "")
	for i, want := range []error{errCancelled, nil} {
		out := captureStdout(t, func() {
			if err := ses.runSortCmd([]string{src, lib, "--preview"}); !errors.Is(err, want) {
				t.Errorf("preview %d: error %v, want %v", i+1, err, want)
			}
		})
		if asked := strings.Contains(out, "Continue?"); asked != (want != nil) {
			t.Errorf("preview %d: asked = %v", i+1, asked)
		}
	}
	captureStdout(t, func() {
		if err := ses.runSortCmd([]string{src, lib}); !errors.Is(err, errCancelled) {
			t.Errorf("a real sort without an answer: error %v, want %v", err, errCancelled)
		}
	})
}

func TestLocationPrompt(t *testing.T) {
	ses := newSession()
	silence(t)
	old := ses.nonInteractive
	ses.nonInteractive = false
	t.Cleanup(func() { ses.nonInteractive = old })
	for _, c := range []struct{ country, input, wantCountry, wantCity string }{
		{"greece", "y\n", "greece", "athens"},
		{"greece", "Corfu\n", "greece", "Corfu"},
		{"greece", "\n", "skip", ""},
		{"greece", "skip all\n", promptSkipAll, ""},
		{"unknown-country", "Japan\n\n", "Japan", "athens"},
		{"unknown-country", "Japan\nKyoto\n", "Japan", "Kyoto"},
		{"unknown-country", "../..\n\n", "skip", ""},
		{"unknown-country", "skip\n", "skip", ""},
	} {
		ses.answer(t, c.input)
		country, city, err := ses.promptUserForLocation(c.country, "athens", "a.jpg")
		if err != nil || country != c.wantCountry || city != c.wantCity {
			t.Errorf("%s, answer %q: got %q/%q, %v; want %q/%q", c.country, c.input, country, city, err, c.wantCountry, c.wantCity)
		}
	}
}

func TestDedupeHeicPairsCommand(t *testing.T) {
	ses := newSession()
	ses.requireHeicTools(t)
	silence(t)
	lib, mirror := t.TempDir(), t.TempDir()
	heic, jpg, edit := filepath.Join(lib, "a.HEIC"), filepath.Join(lib, "a.jpg"), filepath.Join(lib, "a-edit.jpg")
	writePattern(t, jpg, 960, 640, 0)
	writePattern(t, edit, 960, 640, 128)
	ses.toHEIC(t, jpg, heic)
	for _, p := range []string{heic, jpg, edit} {
		stampCapture(t, p, "2024:04:06 11:51:00", "123")
	}
	data, err := os.ReadFile(jpg)
	if err != nil {
		t.Fatal(err)
	}
	copied := mustWrite(t, filepath.Join(mirror, "a.jpg"), string(data))

	command := []string{"dedupe", lib, "--heic-pairs", "--mirror", mirror}
	for _, c := range []struct {
		flag, input string
	}{{"--preview", "y\n"}, {"", ""}, {"", "n\n"}} {
		ses.answer(t, c.input)
		args := command
		if c.flag != "" {
			args = append(args[:len(args):len(args)], c.flag)
		}
		if code := ses.run(args); code != 0 {
			t.Errorf("%q, answer %q: exit %d", c.flag, c.input, code)
		}
		for _, p := range []string{heic, jpg, edit, copied} {
			mustExist(t, p)
		}
	}
	ses.answer(t, "y\n")
	if code := ses.run(command); code != 0 {
		t.Errorf("exit %d", code)
	}
	mustNotExist(t, jpg)
	mustNotExist(t, copied)
	mustExist(t, heic)
	mustExist(t, edit)
}

// TestInterruptHandler runs itself again as a separate program, which gets the
// signals.
func TestInterruptHandler(t *testing.T) {
	const key = "GOPHOTO_TEST_INTERRUPT"
	if mode := os.Getenv(key); mode != "" {
		self, err := os.FindProcess(os.Getpid())
		if err != nil {
			t.Fatal(err)
		}
		installInterruptHandler()
		if mode == "working" {
			defer enterGraceful()()
			self.Signal(syscall.SIGINT)
			for !stopRequested() {
				time.Sleep(time.Millisecond)
			}
			os.Stdout.WriteString("still running\n")
		}
		self.Signal(syscall.SIGINT)
		time.Sleep(10 * time.Second)
		os.Exit(0) // the signal should have ended it
	}
	for mode, finishes := range map[string]bool{"idle": false, "working": true} {
		cmd := exec.Command(os.Args[0], "-test.run=^TestInterruptHandler$")
		cmd.Env = append(os.Environ(), key+"="+mode)
		out, _ := cmd.CombinedOutput()
		if code := cmd.ProcessState.ExitCode(); code != 130 {
			t.Errorf("%s: exit %d, want 130\n%s", mode, code, out)
		}
		if got := strings.Contains(string(out), "still running"); got != finishes {
			t.Errorf("%s: carried on after the first Ctrl+C = %v, want %v", mode, got, finishes)
		}
	}
}
