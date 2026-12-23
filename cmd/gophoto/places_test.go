package main

import (
	"path/filepath"
	"testing"
)

// (country, city) pairs as map services and older versions write them, and the
// folders they belong in. One for each kind of fix.
var libraryPlaceFixes = []struct{ country, city, wantCountry, wantCity string }{
	{"america", "chicago-united-states-of", "united-states", "chicago"},
	{"usa", "texas", "united-states", "texas"},
	{"usa", "new-york", "united-states", "new-york"},
	{"crete", "crete", "greece", "crete"},
	{"rhodes", "rhodes", "greece", "rhodes"},
	{"corfu", "corfu", "greece", "corfu"},
	{"tenerife", "tenerife", "spain", "tenerife"},
	{"nam", "da-nang-viet", "vietnam", "da-nang"},
	{"thailand", "bang-rak-district", "thailand", "bang-rak"},
	{"croatia", "municipality-of-zadar", "croatia", "zadar"},
	{"greece", "rethymno-municipality", "greece", "rethymno"},
	{"greece", "municipality-of-volos", "greece", "volos"},
	{"greece", "larissa-regional-unit", "greece", "larissa"},
	{"greece", "zakynthos-regional-unit", "greece", "zante"},
	{"netherlands", "delft-netherlands-kingdom", "netherlands", "delft"},
	{"sweden", "skane-county", "sweden", "skane"},
	{"united-kingdom", "conway", "united-kingdom", "conwy"},
	{"morocco", "marrakesh", "morocco", "marrakech"},
	{"germany", "frankfurt-am-main", "germany", "frankfurt"},
	{"united-kingdom", "city-of-edinburgh", "united-kingdom", "edinburgh"},
	{"united-kingdom", "borough-of-swindon", "united-kingdom", "swindon"},
	{"united-kingdom", "metropolitan-borough-of-dudley", "united-kingdom", "dudley"},
	{"greece", "dimos-patras", "greece", "patras"},
	{"greece", "kalamata-municipal-unit", "greece", "kalamata"},
	{"croatia", "opcina-bol", "croatia", "bol"},
}

func TestCanonicalPlaceFixesLibraryFolders(t *testing.T) {
	for _, c := range libraryPlaceFixes {
		gc, gct := canonicalPlace(c.country, c.city)
		if gc != c.wantCountry || gct != c.wantCity {
			t.Errorf("%s/%s -> %s/%s, want %s/%s", c.country, c.city, gc, gct, c.wantCountry, c.wantCity)
		}
		// Idempotent: canonical names stay as they are.
		if ac, act := canonicalPlace(gc, gct); ac != gc || act != gct {
			t.Errorf("not idempotent: %s/%s -> %s/%s", gc, gct, ac, act)
		}
	}
}

func TestCanonicalPlaceKeepsRealNames(t *testing.T) {
	for _, c := range []struct{ country, city string }{
		{"united-kingdom", "st.-davids"},    // punctuation kept
		{"united-kingdom", "lake-district"}, // real name
		{"united-states", "orange-county"},  // real name
		{"ireland", "county-durham"},
		{"united-kingdom", "manchester"},
		{"greece", "patras"},
		{"spain", "palma"},
		{"united-states", "conway"},          // Conway, South Carolina
		{"united-kingdom", "old-conway"},     // only whole names are aliased
		{"united-kingdom", "city-of-london"}, // a real place name
	} {
		if gc, gct := canonicalPlace(c.country, c.city); gc != c.country || gct != c.city {
			t.Errorf("%s/%s changed to %s/%s", c.country, c.city, gc, gct)
		}
	}
}

func TestCanonicalPlaceIslandWithTownKeepsTown(t *testing.T) {
	// A town recorded under an island-as-country moves under the real country
	// but keeps the town as the city.
	if c, ct := canonicalPlace("crete", "heraklion"); c != "greece" || ct != "heraklion" {
		t.Errorf("got %s/%s, want greece/heraklion", c, ct)
	}
	// Alternative island spellings collapse onto the library's spelling.
	if c, ct := canonicalPlace("zakynthos", "zakynthos"); c != "greece" || ct != "zante" {
		t.Errorf("got %s/%s, want greece/zante", c, ct)
	}
}

func TestLookupNamesBecomeCanonicalFolders(t *testing.T) {
	// Country names as the online geocoder returns them.
	cases := []struct{ city, country, wantCountry, wantCity string }{
		{"Hanoi", "Viet Nam", "vietnam", "hanoi"},
		{"Chicago", "United States of America", "united-states", "chicago"},
		{"Delft", "Netherlands, Kingdom of the", "netherlands", "delft"},
		{"Rethymno Municipality", "Greece", "greece", "rethymno"},
		{"Bang Rak District", "Thailand", "thailand", "bang-rak"},
	}
	for _, c := range cases {
		if got := newPlace(c.country, c.city); got != (place{c.wantCountry, c.wantCity}) {
			t.Errorf("%s, %s -> %+v, want %s/%s", c.city, c.country, got, c.wantCountry, c.wantCity)
		}
	}
}

func TestLibraryDirCanonicalisesPlace(t *testing.T) {
	got := libraryDir("/lib", "2020", "crete", "crete", false)
	if want := filepath.Join("/lib", "2020", "greece", "crete"); got != want {
		t.Errorf("got %s, want %s", got, want)
	}
	got = libraryDir("/lib", "2021", "usa", "texas", true)
	if want := filepath.Join("/lib", "VIDEO-FILES", "2021", "united-states", "texas"); got != want {
		t.Errorf("got %s, want %s", got, want)
	}
}
