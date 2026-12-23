package main

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
)

// packets is n MPEG-TS packets of size bytes, starting skip bytes into the first.
func packets(n, size, skip int) string {
	p := append([]byte{0x47}, bytes.Repeat([]byte{1}, size-1)...)
	return string(bytes.Repeat(p, n)[skip:])
}

func TestAmbiguousExtensionsNeedMediaContent(t *testing.T) {
	ses := newSession()
	dir := t.TempDir()
	for _, c := range []struct {
		name, content string
		want          bool
	}{
		{"video.ts", packets(30, 188, 0), true},
		{"midway.TS", packets(30, 188, 100), true},
		{"timestamped.ts", packets(30, 192, 188), true},
		{"camcorder.MOD", "\x00\x00\x01\xba rest", true},
		{"photo.raw", "IIU\x00 rest", true},
		{"app.ts", "export const x = 1\n", false},
		{"index.d.ts", strings.Repeat("declare module 'G';\n", 300), false},
		{"empty.ts", "", false},
		{"go.mod", "module example.com/x\n", false},
		{"disk.raw", strings.Repeat("\x00", 5000), false},
		{"other.mts", "not checked", true},
	} {
		if got := ses.isMediaFile(mustWrite(t, filepath.Join(dir, c.name), c.content)); got != c.want {
			t.Errorf("isMediaFile(%s) = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestSortAndDedupeLeaveSourceCodeAlone(t *testing.T) {
	ses := newSession()
	requireExiftoolForTest(t)
	ses.hermetic(t)
	useTrashFolder(t)
	src, lib := t.TempDir(), t.TempDir()
	mustWrite(t, filepath.Join(src, "app", "go.mod"), "module example.com/x\n")
	mustWrite(t, filepath.Join(src, "app", "a.d.ts"), "export {}\n")
	mustWrite(t, filepath.Join(src, "app", "b.d.ts"), "export {}\n")
	writeTestJPEG(t, filepath.Join(src, "a.jpg"), 10, 48.8584, 2.2945, "2024:06:01 10:00:00")
	want := tree(t, src)
	delete(want, "a.jpg")
	if err := ses.runSort(src, lib, 2, false, false, false); err != nil {
		t.Fatal(err)
	}
	if err := ses.processClean(src, false, false, 2, false); err != nil {
		t.Fatal(err)
	}
	wantTree(t, src, want)
}
