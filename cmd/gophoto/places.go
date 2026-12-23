package main

import (
	"regexp"
	"sort"
	"strings"
	"sync"
)

// Place-name canonicalisation.
//
// Country and city names reach the library from several sources — the online
// geocoder, the offline table, the saved location mappings and interactive
// prompts — and they disagree: "usa" vs "united-states", "Viet Nam" split into
// country "nam", Greek islands saved as if they were countries, admin labels
// such as "Rethymno Municipality". canonicalPlace maps all of them onto one
// spelling so the same place always lands in the same YEAR/COUNTRY/CITY folder.

// countryAliases maps alternative spellings (already slugged: lower-case,
// hyphen-separated) to the canonical country folder name.
var countryAliases = map[string]string{
	"usa": "united-states", "us": "united-states", "america": "united-states",
	"united-states-of-america": "united-states", "united-states-of": "united-states",

	"viet-nam": "vietnam", "nam": "vietnam", "viet": "vietnam",

	"the-netherlands": "netherlands", "holland": "netherlands",
	"kingdom-of-the-netherlands": "netherlands", "netherlands-kingdom": "netherlands",
	"netherlands-kingdom-of": "netherlands", "netherlands-kingdom-of-the": "netherlands",

	"uk": "united-kingdom", "great-britain": "united-kingdom", "britain": "united-kingdom",
	"england": "united-kingdom", "scotland": "united-kingdom", "wales": "united-kingdom",
	"northern-ireland": "united-kingdom",
	"united-kingdom-of-great-britain-and-northern-ireland": "united-kingdom",

	"czechia": "czech-republic", "turkiye": "turkey", "macedonia": "north-macedonia",
	"deutschland": "germany", "espana": "spain", "italia": "italy", "osterreich": "austria",
	"nippon": "japan", "nihon": "japan",

	"democratic-republic-of-the-congo": "democratic-republic-congo",
	"sao-tome-and-principe":            "sao-tome-principe",
	"saint-vincent-and-the-grenadines": "saint-vincent-grenadines",
	"saint-kitts-and-nevis":            "saint-kitts-nevis",
	"antigua-and-barbuda":              "antigua-barbuda",
	"bosnia-and-herzegovina":           "bosnia-herzegovina",
	"trinidad-and-tobago":              "trinidad-tobago",
}

// islandCountries maps islands that are sometimes recorded as a country to
// their country. The island itself becomes the city.
var islandCountries = map[string]string{
	"kefalonia": "greece", "kefallonia": "greece", "cephalonia": "greece",
	"zante": "greece", "zakynthos": "greece",
	"lesbos": "greece", "lesvos": "greece",
	"corfu": "greece", "kerkyra": "greece", "crete": "greece", "rhodes": "greece",
	"kos": "greece", "santorini": "greece", "mykonos": "greece",

	"lanzarote": "spain", "tenerife": "spain", "gran-canaria": "spain",
	"fuerteventura": "spain", "majorca": "spain", "mallorca": "spain",
	"ibiza": "spain", "menorca": "spain",
}

// cityAliases maps alternative city spellings onto the one used in the library.
var cityAliases = map[string]string{
	"kefallonia": "kefalonia", "cephalonia": "kefalonia",
	"zakynthos": "zante", "lesvos": "lesbos",
	"marrakesh":         "marrakech",
	"frankfurt-am-main": "frankfurt",
	// "City of London" is a real place, so "city-of-" is not stripped generally.
	"city-of-edinburgh": "edinburgh",
}

// countryCityAliases are spelling fixes that only hold in one country
// (Conway in the US is not Conwy in Wales). Keyed "country/city".
var countryCityAliases = map[string]string{
	"united-kingdom/conway": "conwy",

	// Local names, as people type them and the online lookup sometimes gives them.
	"austria/wien": "vienna", "czech-republic/praha": "prague", "france/marseille": "marseilles",
	"germany/koln": "cologne", "germany/munchen": "munich", "greece/athina": "athens",
	"italy/firenze": "florence", "italy/napoli": "naples", "italy/roma": "rome", "italy/venezia": "venice",
	"poland/warszawa": "warsaw", "portugal/lisboa": "lisbon", "romania/bucuresti": "bucharest",
	"russia/moskva": "moscow", "russia/moskau": "moscow", "serbia/beograd": "belgrade",
	"spain/sevilla": "seville", "switzerland/geneve": "geneva",
	"vietnam/ha-ni": "hanoi", "vietnam/ha-noi": "hanoi", "vietnam/ho-chi-minh": "ho-chi-minh-city",
}

// adminAffixes are administrative labels that are never part of a place's
// own name. "-district" and "-county" are handled separately (see
// keepsDistrictCounty) because in some countries they are.
var (
	adminPrefixes = []string{
		"municipality-of-", "municipal-unit-of-",
		"metropolitan-borough-of-", "borough-of-",
		"dimos-", "opcina-", // "municipality" in Greek and Croatian
	}
	adminSuffixes = []string{"-municipality", "-municipal-unit", "-regional-unit"}
)

// keepsDistrictCounty lists countries where "-district"/"-county" are part of
// real place names ("Lake District", "Orange County").
var keepsDistrictCounty = map[string]bool{
	"united-kingdom": true, "ireland": true, "united-states": true,
}

var (
	nonSlugChars = regexp.MustCompile(`[^\p{L}\p{N}]+`)
	spaceRuns    = regexp.MustCompile(`\s+`)
)

// placeKey is an aggressive slug used only to recognise aliases, so that
// "Netherlands, Kingdom of the" and "netherlands-kingdom-of-the" match.
func placeKey(s string) string {
	s = strings.ToLower(foldLatin(strings.TrimSpace(s)))
	s = strings.Trim(nonSlugChars.ReplaceAllString(s, "-"), "-")
	s = strings.TrimPrefix(s, "the-")
	return strings.TrimSuffix(s, "-the")
}

// slugPlace is the light normalisation the library already uses for folder
// names: lower-case, no accents, spaces as hyphens. Other punctuation is kept so existing
// folders such as "st.-davids" keep matching.
func slugPlace(s string) string {
	s = strings.ToLower(foldLatin(strings.TrimSpace(s)))
	s = spaceRuns.ReplaceAllString(s, "-")
	s = strings.TrimPrefix(s, "the-")
	return strings.TrimSuffix(s, "-the")
}

// canonicalCountry returns the canonical folder name for a country.
func canonicalCountry(country string) string {
	if canon, ok := countryAliases[placeKey(country)]; ok {
		return canon
	}
	return slugPlace(country)
}

// countrySpellings returns the alternative names of each country, longest
// first so the result doesn't depend on map order.
var countrySpellings = sync.OnceValue(func() map[string][]string {
	names := map[string][]string{}
	for alias, canon := range countryAliases {
		if alias != "nam" { // as a suffix it is part of the name: Quang Nam
			names[canon] = append(names[canon], alias)
		}
	}
	for _, list := range names {
		sort.Slice(list, func(i, j int) bool {
			if len(list[i]) != len(list[j]) {
				return len(list[i]) > len(list[j])
			}
			return list[i] < list[j]
		})
	}
	return names
})

// regionWords come before a country's name in the names of real regions
// (North Holland, South Wales).
var regionWords = map[string]bool{
	"north": true, "south": true, "east": true, "west": true, "mid": true,
	"central": true, "new": true, "north-east": true, "north-west": true,
	"south-east": true, "south-west": true,
}

// trimCountry removes a trailing "-country" from a city slug, unless that is
// part of the name.
func trimCountry(city, country string) string {
	if base := strings.TrimSuffix(city, "-"+country); base != "" && !regionWords[base] {
		return base
	}
	return city
}

// cityStates are countries whose name is also their city's.
var cityStates = map[string]bool{
	"singapore": true, "monaco": true, "vatican-city": true, "san-marino": true,
	"gibraltar": true, "hong-kong": true, "macau": true,
}

// place is a country and city as folder names. Either is "" if unknown.
type place struct{ Country, City string }

// newPlace makes a place from names as a person or map service writes them.
func newPlace(country, city string) place {
	c, ct := canonicalPlace(cleanPlaceName(country), cleanPlaceName(city))
	if ct == "" && cityStates[c] {
		ct = c
	}
	return place{c, ct}
}

// complete reports whether the place is enough to file a photo under.
func (p place) complete() bool { return p.Country != "" && p.City != "" }

func (p place) String() string {
	return strings.Trim(p.City+", "+p.Country, ", ")
}

// canonicalPlace normalises a (country, city) pair. It is idempotent, and
// leaves empty values empty.
func canonicalPlace(country, city string) (string, string) {
	c := canonicalCountry(country)
	ct := slugPlace(city)

	// An island recorded as the country: it becomes the city.
	if real, ok := islandCountries[c]; ok {
		if ct == "" || ct == c || islandCountries[placeKey(ct)] == real {
			ct = c
		}
		c = real
	}

	// Strip a trailing country name left by an earlier mis-split, e.g.
	// "delft-netherlands-kingdom", "hue-viet", "reno-united-states-of".
	if c != "" {
		for _, name := range countrySpellings()[c] {
			ct = trimCountry(ct, name)
		}
		ct = trimCountry(ct, c)
	}

	for _, p := range adminPrefixes {
		if strings.HasPrefix(ct, p) && len(ct) > len(p) {
			ct = strings.TrimPrefix(ct, p)
		}
	}
	for _, s := range adminSuffixes {
		if strings.HasSuffix(ct, s) && len(ct) > len(s) {
			ct = strings.TrimSuffix(ct, s)
		}
	}
	if !keepsDistrictCounty[c] {
		for _, s := range []string{"-district", "-county"} {
			if strings.HasSuffix(ct, s) && len(ct) > len(s) {
				ct = strings.TrimSuffix(ct, s)
			}
		}
	}

	// "Da Nang City" and "Da Nang" are one place; "Kuwait City" is a name.
	if base := strings.TrimSuffix(ct, "-city"); base != ct {
		if country, ok := offlineCountryForCity(base); ok && country == c {
			ct = base
		}
	}

	if canon, ok := cityAliases[placeKey(ct)]; ok {
		ct = canon
	}
	if canon, ok := countryCityAliases[c+"/"+placeKey(ct)]; ok {
		ct = canon
	}
	return c, ct
}
