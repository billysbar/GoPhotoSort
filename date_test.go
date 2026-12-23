package main

import (
	"testing"
	"time"
)

func TestExtractDateFromFilename(t *testing.T) {
	cases := []struct {
		name     string
		filename string
		want     string
		wantErr  bool
	}{
		{"YYYYMMDDHHMMSS", "20250903175904.PNG", "2025-09-03", false},
		{"ISO date in name", "2025-09-15-palma.HEIC", "2025-09-15", false},
		{"YYYYMMDD prefix", "20180310-IMG.jpg", "2018-03-10", false},
		{"DD-MM-YYYY", "10-10-2018-DSC_0996.JPG", "2018-10-10", false},
		{"IMG_ underscore", "IMG_20220430_140228.jpg", "2022-04-30", false},
		{"IMG- hyphen WhatsApp", "IMG-20220413-WA0007.jpg", "2022-04-13", false},
		{"no date", "holiday-snap.jpg", "", true},
		{"invalid year 0894", "08941020123456.jpg", "", true},
		{"invalid month", "2025-13-01-x.jpg", "", true},
		{"invalid day", "2025-01-32-x.jpg", "", true},
		{"day not in month", "2025-02-30-x.jpg", "", true},
		{"MM-DD-YYYY when only that fits", "12-25-2022-tree.jpg", "2022-12-25", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := extractDateFromFilename(tc.filename)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error for %q, got %q", tc.filename, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error for %q: %v", tc.filename, err)
			}
			if got != tc.want {
				t.Fatalf("extractDateFromFilename(%q) = %q, want %q", tc.filename, got, tc.want)
			}
		})
	}
}

func TestDateValidators(t *testing.T) {
	futureValid := time.Now().Year() + 5
	futureInvalid := time.Now().Year() + 6

	if !isValidYear("2018") {
		t.Error("2018 should be valid")
	}
	if isValidYear("1899") {
		t.Error("1899 should be invalid (below 1900)")
	}
	if isValidYear("0894") {
		t.Error("0894 should be invalid")
	}
	if !isValidYear(itoa(futureValid)) {
		t.Errorf("current+5 (%d) should be valid", futureValid)
	}
	if isValidYear(itoa(futureInvalid)) {
		t.Errorf("current+6 (%d) should be invalid", futureInvalid)
	}
}

func TestGenerateFilenameWithTime(t *testing.T) {
	dateOnly := time.Date(2025, 9, 3, 0, 0, 0, 0, time.UTC)
	withTime := time.Date(2025, 9, 3, 14, 30, 0, 0, time.UTC)

	cases := []struct {
		name string
		path string
		date time.Time
		city string
		want string
	}{
		{"date-only with city -> 0000 slot", "/src/IMG_1.jpg", dateOnly, "palma", "2025-09-03-0000-palma.jpg"},
		{"real EXIF time -> HHMM slot", "/src/IMG_1.jpg", withTime, "palma", "2025-09-03-1430-palma.jpg"},
		{"preserves existing HHMM in name", "/src/2025-09-03-1830-foo.jpg", dateOnly, "palma", "2025-09-03-1830-palma.jpg"},
		{"0000 in the name gives way to a known time", "/src/2025-09-03-0000-palma-4.jpg", time.Date(2025, 9, 3, 15, 31, 0, 0, time.UTC), "palma", "2025-09-03-1531-palma.jpg"},
		{"no city -> no trailing dash", "/src/IMG_1.jpg", dateOnly, "", "2025-09-03-0000.jpg"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := generateFilenameWithTime(tc.path, tc.date, tc.city); got != tc.want {
				t.Fatalf("generateFilenameWithTime(%q, %v, %q) = %q, want %q", tc.path, tc.date, tc.city, got, tc.want)
			}
		})
	}
}

func TestGetMonthName(t *testing.T) {
	if getMonthName("01") != "January" {
		t.Error("01 should map to January")
	}
	if getMonthName("09") != "September" {
		t.Error("09 should map to September")
	}
	if getMonthName("12") != "December" {
		t.Error("12 should map to December")
	}
	if getMonthName("13") != "Unknown" {
		t.Error("13 should map to Unknown")
	}
}

// itoa is a tiny helper to avoid importing strconv just for the year tests.
func itoa(n int) string {
	return time.Date(n, 1, 1, 0, 0, 0, 0, time.UTC).Format("2006")
}

func TestVideoTimeIsWhereItWasFilmed(t *testing.T) {
	// Filmed in Tokyo on 1 January, sorted on a computer in Los Angeles.
	got, err := parseExifDate(map[string]interface{}{
		"CreateDate":   "2023:12:31 12:30:00-08:00",
		"CreationDate": "2024:01:01 05:30:00+09:00",
	})
	if err != nil || got.Format("2006-01-02 15:04") != "2024-01-01 05:30" {
		t.Errorf("got %v, %v; want the local time in Tokyo", got, err)
	}
}
