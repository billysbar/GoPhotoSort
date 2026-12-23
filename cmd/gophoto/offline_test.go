package main

import (
	"testing"
)

func TestParseOffline(t *testing.T) {
	for value, want := range map[string]bool{
		"": false, "0": false, "false": false, "No": false, "off": false,
		"1": true, "true": true, "TRUE": true, "yes": true, "on": true,
	} {
		if got, err := parseOffline(value); got != want || err != nil {
			t.Errorf("parseOffline(%q) = %v, %v; want %v", value, got, err, want)
		}
	}
	if got, err := parseOffline("maybe"); !got || err == nil {
		t.Errorf("parseOffline(maybe) = %v, %v; want offline and an error", got, err)
	}
}

func TestUnknownOfflineValueStopsCommands(t *testing.T) {
	ses := newSession()
	oldErr, oldOffline := ses.offlineSettingErr, ses.offlineGeocoding
	t.Cleanup(func() { ses.offlineSettingErr, ses.offlineGeocoding = oldErr, oldOffline })
	ses.offlineGeocoding, ses.offlineSettingErr = parseOffline("maybe")
	if got := ses.run([]string{"scan", t.TempDir()}); got != 1 {
		t.Errorf("scan exited with %d, want 1", got)
	}
	if got := ses.run([]string{"scan", "--help"}); got != 0 {
		t.Errorf("scan --help exited with %d, want 0", got)
	}
}
