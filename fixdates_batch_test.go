package main

import (
	"path/filepath"
	"testing"
)

func TestJobsNeedingDates(t *testing.T) {
	ses := newSession()
	requireExiftoolForTest(t)
	dir := t.TempDir()
	fine, midnight := filepath.Join(dir, "fine.jpg"), filepath.Join(dir, "midnight.jpg")
	writeTestJPEG(t, fine, 10, 0, 0, "2024:06:01 10:00:00")
	writeTestJPEG(t, midnight, 20, 0, 0, "2024:06:01 00:00:00")
	if out, err := toolCombinedOutput(toolLimit, "exiftool", "-q", "-overwrite_original", "-ModifyDate=2024:06:01 15:16:17", midnight); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	empty := mustWrite(t, filepath.Join(dir, "empty.jpg"), "") // kept, so that it is reported
	got := ses.jobsNeedingDates([]WorkJob{{PhotoPath: fine}, {PhotoPath: midnight}, {PhotoPath: empty}})
	if len(got) != 2 || got[0].PhotoPath != midnight || got[1].PhotoPath != empty {
		t.Errorf("got %v, want midnight.jpg and empty.jpg", got)
	}
}
