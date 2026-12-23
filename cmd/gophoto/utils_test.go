package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestResolveTargetPath(t *testing.T) {
	ses := newSession()
	t.Run("free slot", func(t *testing.T) {
		dir := t.TempDir()
		src := writeFile(t, filepath.Join(dir, "src.jpg"), "content-A")
		got, present, err := ses.resolveTargetPath(src, dir, "photo.jpg")
		if err != nil {
			t.Fatal(err)
		}
		if present {
			t.Error("empty destination should not report alreadyPresent")
		}
		if want := filepath.Join(dir, "photo.jpg"); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	})

	t.Run("identical content is idempotent (skip, no -N)", func(t *testing.T) {
		dir := t.TempDir()
		dest := t.TempDir()
		writeFile(t, filepath.Join(dest, "photo.jpg"), "same-bytes")
		src := writeFile(t, filepath.Join(dir, "src.jpg"), "same-bytes")

		got, present, err := ses.resolveTargetPath(src, dest, "photo.jpg")
		if err != nil {
			t.Fatal(err)
		}
		if !present {
			t.Error("identical existing file should report alreadyPresent=true")
		}
		if want := filepath.Join(dest, "photo.jpg"); got != want {
			t.Errorf("got %q, want existing %q", got, want)
		}
	})

	t.Run("different content gets next -N slot", func(t *testing.T) {
		dir := t.TempDir()
		dest := t.TempDir()
		writeFile(t, filepath.Join(dest, "photo.jpg"), "existing-bytes")
		src := writeFile(t, filepath.Join(dir, "src.jpg"), "different-bytes")

		got, present, err := ses.resolveTargetPath(src, dest, "photo.jpg")
		if err != nil {
			t.Fatal(err)
		}
		if present {
			t.Error("different content should not report alreadyPresent")
		}
		if want := filepath.Join(dest, "photo-1.jpg"); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	})
}

func TestExpandPath(t *testing.T) {
	if got := expandPath("  /tmp/photos  "); got != "/tmp/photos" {
		t.Errorf("expandPath trims surrounding whitespace: got %q", got)
	}
	home, err := os.UserHomeDir()
	if err == nil {
		if got := expandPath("~/Pictures"); got != filepath.Join(home, "Pictures") {
			t.Errorf("expandPath(~/Pictures) = %q, want %q", got, filepath.Join(home, "Pictures"))
		}
		if got := expandPath("~"); got != home {
			t.Errorf("expandPath(~) = %q, want %q", got, home)
		}
	}
}

func writeFile(t *testing.T, path, content string) string {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatalf("writeFile %s: %v", path, err)
	}
	return path
}
