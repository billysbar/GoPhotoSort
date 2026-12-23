package main

import (
	"path/filepath"
	"testing"
)

func TestCopyKeepsCommentsAndTags(t *testing.T) {
	dir := t.TempDir()
	src := mustWrite(t, filepath.Join(dir, "a.jpg"), "photo")
	want := map[string]string{"user.gophoto.comment": "at the beach", "user.gophoto.empty": ""}
	for name, value := range want {
		if err := setXattr(src, name, []byte(value)); err != nil {
			t.Skipf("no extended attributes here: %v", err)
		}
	}
	dst := filepath.Join(dir, "b.jpg")
	if err := copyFileAtomic(src, dst); err != nil {
		t.Fatal(err)
	}
	for name, value := range want {
		buf := make([]byte, 100)
		n, err := getXattr(dst, name, buf)
		if err != nil || string(buf[:n]) != value {
			t.Errorf("%s = %q, %v; want %q", name, buf[:n], err, value)
		}
	}
}
