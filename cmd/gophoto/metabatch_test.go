package main

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
)

func TestPrefetchedMetaMatchesSingleReads(t *testing.T) {
	ses := newSession()
	requireExiftoolForTest(t)
	dir := t.TempDir()
	var paths []string
	add := func(name string, lat, lon float64, date string) {
		p := filepath.Join(dir, name)
		writeTestJPEG(t, p, uint8(10*len(paths)), lat, lon, date)
		paths = append(paths, p)
	}
	add("gps.jpg", 35.68, 139.69, "2024:06:01 10:00:00")
	add("no gps, ünïcode & spaces.jpg", 0, 0, "2024:06:01 11:00:00")
	add("nothing.jpg", 0, 0, "")
	broken := mustWrite(t, filepath.Join(dir, "broken.jpg"), "not a photo")
	empty := mustWrite(t, filepath.Join(dir, "empty.jpg"), "")
	paths = append(paths, broken, empty, filepath.Join(dir, "missing.jpg"))

	want := make(map[string]string)
	for _, p := range paths {
		want[p] = fmt.Sprintf("%+v", ses.readMediaMeta(p))
	}
	for _, readers := range []int{1, 4, 16} {
		stop := ses.prefetchMeta(paths, readers)
		if _, ok := ses.prefetchedMeta(paths[0]); !ok {
			t.Errorf("readers=%d: a good photo wasn't served from its batch", readers)
		}
		var wg sync.WaitGroup
		for _, p := range paths {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if got := fmt.Sprintf("%+v", ses.readMediaMeta(p)); got != want[p] {
					t.Errorf("readers=%d %s:\n got %s\nwant %s", readers, filepath.Base(p), got, want[p])
				}
			}()
		}
		wg.Wait()
		stop()
		if _, ok := ses.prefetchedMeta(paths[0]); ok {
			t.Error("still served after stop")
		}
	}
}

func TestPrefetchedMetaNoticesChangedFile(t *testing.T) {
	ses := newSession()
	requireExiftoolForTest(t)
	p := filepath.Join(t.TempDir(), "a.jpg")
	writeTestJPEG(t, p, 10, 35.68, 139.69, "2024:06:01 10:00:00")
	defer ses.prefetchMeta([]string{p}, 2)()
	if m := ses.readMediaMeta(p); !m.HasGPS {
		t.Fatalf("first read: %+v", m)
	}
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	writeTestJPEG(t, p, 200, 0, 0, "2020:01:01 09:00:00")
	if m := ses.readMediaMeta(p); m.HasGPS || m.Date.Year() != 2020 {
		t.Errorf("stale metadata served after the file changed: %+v", m)
	}
}

func TestMediaFilesUnder(t *testing.T) {
	ses := newSession()
	dir := t.TempDir()
	want := []string{mustWrite(t, filepath.Join(dir, "a", "1.jpg"), "x"), mustWrite(t, filepath.Join(dir, "b.mov"), "y")}
	mustWrite(t, filepath.Join(dir, "notes.txt"), "z")
	if got, _, err := ses.mediaFilesUnder(dir, nil); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, %v; want %v", got, err, want)
	}
}
