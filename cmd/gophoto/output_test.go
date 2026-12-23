package main

import (
	"errors"
	"testing"
)

func TestOutputHasNoControlSequencesFromFiles(t *testing.T) {
	for in, want := range map[string]string{
		"2024-06-01-malmö 📷.jpg": "2024-06-01-malmö 📷.jpg",
		"two\nlines\tand a tab":  "two\nlines\tand a tab",
		"\x1b[2Jcleared":         "\ufffd[2Jcleared",
		"back\rover":             "back\ufffdover",
		"c1 \u009b31m":           "c1 \ufffd31m",
		"bad utf-8 \x9b":         "bad utf-8 \ufffd",
		"gpj.\u202eexe":          "gpj.\ufffdexe",
	} {
		if got := printable(in); got != want {
			t.Errorf("printable(%q) = %q, want %q", in, got, want)
		}
	}
	got := captureStdout(t, func() {
		outf("\r%s %v %v %d\n", "a\x1b", errors.New("b\x1b"), []string{"c\x1b"}, 4)
		outln("d\x1b")
	})
	if want := "\ra\ufffd b\ufffd [c\ufffd] 4\nd\ufffd\n"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}
