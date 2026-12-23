package main

import (
	"strings"
	"sync"
)

// filenameRegionNames contains the English CLDR display names for the 249
// assigned ISO 3166-1 countries and territories, plus available English short
// variants, from Unicode CLDR 48.0.0:
// https://github.com/unicode-org/cldr-json/blob/48.0.0/cldr-json/cldr-localenames-full/main/en/territories.json
// Copyright © 2015-2024 Unicode, Inc.; see licenses/Unicode-3.0.txt.
// These names are used only as explicit filename suffixes, not as known cities.
const filenameRegionNames = `Afghanistan
Albania
Algeria
American Samoa
Andorra
Angola
Anguilla
Antarctica
Antigua & Barbuda
Argentina
Armenia
Aruba
Australia
Austria
Azerbaijan
Bahamas
Bahrain
Bangladesh
Barbados
Belarus
Belgium
Belize
Benin
Bermuda
Bhutan
Bolivia
Bosnia & Herzegovina
Botswana
Bouvet Island
Brazil
British Indian Ocean Territory
British Virgin Islands
Brunei
Bulgaria
Burkina Faso
Burundi
Cambodia
Cameroon
Canada
Cape Verde
Caribbean Netherlands
Cayman Islands
Central African Republic
Chad
Chile
China
Christmas Island
Cocos (Keeling) Islands
Colombia
Comoros
Congo - Brazzaville
Congo - Kinshasa
Cook Islands
Costa Rica
Croatia
Cuba
Curaçao
Cyprus
Czechia
Côte d’Ivoire
Denmark
Djibouti
Dominica
Dominican Republic
Ecuador
Egypt
El Salvador
Equatorial Guinea
Eritrea
Estonia
Eswatini
Ethiopia
Falkland Islands
Faroe Islands
Fiji
Finland
France
French Guiana
French Polynesia
French Southern Territories
Gabon
Gambia
Georgia
Germany
Ghana
Gibraltar
Greece
Greenland
Grenada
Guadeloupe
Guam
Guatemala
Guernsey
Guinea
Guinea-Bissau
Guyana
Haiti
Heard & McDonald Islands
Honduras
Hong Kong SAR China
Hungary
Iceland
India
Indonesia
Iran
Iraq
Ireland
Isle of Man
Israel
Italy
Jamaica
Japan
Jersey
Jordan
Kazakhstan
Kenya
Kiribati
Kuwait
Kyrgyzstan
Laos
Latvia
Lebanon
Lesotho
Liberia
Libya
Liechtenstein
Lithuania
Luxembourg
Macao SAR China
Madagascar
Malawi
Malaysia
Maldives
Mali
Malta
Marshall Islands
Martinique
Mauritania
Mauritius
Mayotte
Mexico
Micronesia
Moldova
Monaco
Mongolia
Montenegro
Montserrat
Morocco
Mozambique
Myanmar (Burma)
Namibia
Nauru
Nepal
Netherlands
New Caledonia
New Zealand
Nicaragua
Niger
Nigeria
Niue
Norfolk Island
North Korea
North Macedonia
Northern Mariana Islands
Norway
Oman
Pakistan
Palau
Palestinian Territories
Panama
Papua New Guinea
Paraguay
Peru
Philippines
Pitcairn Islands
Poland
Portugal
Puerto Rico
Qatar
Romania
Russia
Rwanda
Réunion
Samoa
San Marino
Saudi Arabia
Senegal
Serbia
Seychelles
Sierra Leone
Singapore
Sint Maarten
Slovakia
Slovenia
Solomon Islands
Somalia
South Africa
South Georgia & South Sandwich Islands
South Korea
South Sudan
Spain
Sri Lanka
St. Barthélemy
St. Helena
St. Kitts & Nevis
St. Lucia
St. Martin
St. Pierre & Miquelon
St. Vincent & Grenadines
Sudan
Suriname
Svalbard & Jan Mayen
Sweden
Switzerland
Syria
São Tomé & Príncipe
Taiwan
Tajikistan
Tanzania
Thailand
Timor-Leste
Togo
Tokelau
Tonga
Trinidad & Tobago
Tunisia
Turkmenistan
Turks & Caicos Islands
Tuvalu
Türkiye
U.S. Outlying Islands
U.S. Virgin Islands
Uganda
Ukraine
United Arab Emirates
United Kingdom
United States
Uruguay
Uzbekistan
Vanuatu
Vatican City
Venezuela
Vietnam
Wallis & Futuna
Western Sahara
Yemen
Zambia
Zimbabwe
Åland Islands
Bosnia
Cocos Islands
Hong Kong
Macao
Myanmar
Palestine
Pitcairn
UK
US`

type filenameCountryIndex struct {
	names    map[string]bool
	maxWords int
}

var filenameCountries = sync.OnceValue(func() filenameCountryIndex {
	index := filenameCountryIndex{names: make(map[string]bool)}
	add := func(name string) {
		key := placeKey(name)
		index.names[key] = true
		index.maxWords = max(index.maxWords, 1+strings.Count(key, "-"))
	}
	for name := range strings.SplitSeq(filenameRegionNames, "\n") {
		add(name)
		if strings.Contains(name, " & ") {
			add(strings.ReplaceAll(name, " & ", " and "))
		}
	}
	for alias, canonical := range countryAliases {
		add(alias)
		add(canonical)
	}
	return index
})

func isLikelyCountryName(name string) bool {
	return filenameCountries().names[placeKey(name)]
}

// filenameCountrySuffix returns the longest country suffix and the preceding
// place words. Match against the unfiltered fields so "of" in "Isle of Man"
// and aliases such as "US" are not discarded. Camera counters and photo terms
// after the suffix are ignored, as with the usual place heuristic.
func filenameCountrySuffix(fields []string) (string, []string) {
	index := filenameCountries()
	end := len(fields)
	for end > 0 && !isLikelyCountryName(fields[end-1]) && !isPlaceWord(fields[end-1]) {
		end--
	}
	for start := max(0, end-index.maxWords); start < end; start++ {
		country := placeKey(strings.Join(fields[start:end], "-"))
		if !index.names[country] {
			continue
		}
		if before := locationCandidateWords(fields[:start], true); len(before) != 0 {
			return country, before
		}
		break
	}
	return "", nil
}

// These suffixes can be a person's name, an ordinary word, or a region
// instead of the country. Do not auto-file an unverified city with one:
// New Jersey, a school reunion and a Montserrat hike are not explicit
// city/country pairs.
func isAmbiguousFilenameCountry(country string) bool {
	switch country {
	case "chad", "georgia", "guernsey", "jersey", "jordan", "montserrat",
		"nam", "reunion", "turkey", "us", "viet":
		return true
	}
	return false
}
