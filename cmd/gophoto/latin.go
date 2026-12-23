package main

import (
	"strings"
	"unicode"
)

// latinLetters lists the accented and special Latin letters (Unicode's Latin-1,
// Extended-A, Extended-B and Extended Additional blocks, the last of which has
// the Vietnamese ones) by the plain letters they are written as in folder names.
var latinLetters = []struct{ plain, letters string }{
	{"A", "ÀÁÂÃÄÅĀĂĄǍǞǠǺȀȂȦḀẠẢẤẦẨẪẬẮẰẲẴẶ"},
	{"a", "àáâãäåāăąǎǟǡǻȁȃȧḁạảấầẩẫậắằẳẵặ"},
	{"AE", "ÆǼǢ"},
	{"ae", "æǽǣ"},
	{"B", "ḂḄḆƁ"},
	{"b", "ḃḅḇɓ"},
	{"C", "ÇĆĈĊČḈ"},
	{"c", "çćĉċčḉ"},
	{"D", "ĎḊḌḎḐḒĐÐƊ"},
	{"d", "ďḋḍḏḑḓđðɗ"},
	{"DZ", "ǄǱ"},
	{"Dz", "ǅǲ"},
	{"dz", "ǆǳ"},
	{"E", "ÈÉÊËĒĔĖĘĚȄȆȨḔḖḘḚḜẸẺẼẾỀỂỄỆƏƐ"},
	{"e", "èéêëēĕėęěȅȇȩḕḗḙḛḝẹẻẽếềểễệəɛ"},
	{"F", "Ḟ"},
	{"f", "ḟƒ"},
	{"G", "ĜĞĠĢǦǴḠƔ"},
	{"g", "ĝğġģǧǵḡɣ"},
	{"H", "ĤȞḢḤḦḨḪĦ"},
	{"h", "ĥȟḣḥḧḩḫẖħ"},
	{"I", "ÌÍÎÏĨĪĬĮİǏȈȊḬḮỈỊ"},
	{"i", "ìíîïĩīĭįǐȉȋḭḯỉịı"},
	{"IJ", "Ĳ"},
	{"ij", "ĳ"},
	{"J", "Ĵ"},
	{"j", "ĵǰ"},
	{"K", "ĶǨḰḲḴƘ"},
	{"k", "ķǩḱḳḵĸƙ"},
	{"L", "ĹĻĽḶḸḺḼŁĿ"},
	{"l", "ĺļľḷḹḻḽłŀ"},
	{"LJ", "Ǉ"},
	{"Lj", "ǈ"},
	{"lj", "ǉ"},
	{"M", "ḾṀṂ"},
	{"m", "ḿṁṃ"},
	{"N", "ÑŃŅŇǸṄṆṈṊ"},
	{"n", "ñńņňǹṅṇṉṋŉ"},
	{"NG", "Ŋ"},
	{"ng", "ŋ"},
	{"NJ", "Ǌ"},
	{"Nj", "ǋ"},
	{"nj", "ǌ"},
	{"O", "ÒÓÔÕÖŌŎŐƠǑǪǬȌȎȪȬȮȰṌṎṐṒỌỎỐỒỔỖỘỚỜỞỠỢØǾƆ"},
	{"o", "òóôõöōŏőơǒǫǭȍȏȫȭȯȱṍṏṑṓọỏốồổỗộớờởỡợøǿɔ"},
	{"OE", "Œ"},
	{"oe", "œ"},
	{"P", "ṔṖ"},
	{"p", "ṕṗ"},
	{"R", "ŔŖŘȐȒṘṚṜṞ"},
	{"r", "ŕŗřȑȓṙṛṝṟ"},
	{"S", "ŚŜŞŠȘṠṢṤṦṨ"},
	{"s", "śŝşšșṡṣṥṧṩſ"},
	{"SS", "ẞ"},
	{"ss", "ß"},
	{"T", "ŢŤȚṪṬṮṰŦ"},
	{"t", "ţťțṫṭṯṱẗŧ"},
	{"TH", "Þ"},
	{"th", "þ"},
	{"U", "ÙÚÛÜŨŪŬŮŰŲƯǓǕǗǙǛȔȖṲṴṶṸṺỤỦỨỪỬỮỰ"},
	{"u", "ùúûüũūŭůűųưǔǖǘǚǜȕȗṳṵṷṹṻụủứừửữự"},
	{"V", "ṼṾ"},
	{"v", "ṽṿ"},
	{"W", "ŴẀẂẄẆẈ"},
	{"w", "ŵẁẃẅẇẉẘ"},
	{"X", "ẊẌ"},
	{"x", "ẋẍ"},
	{"Y", "ÝŶŸȲẎỲỴỶỸƳ"},
	{"y", "ýÿŷȳẏẙỳỵỷỹƴ"},
	{"Z", "ŹŻŽẐẒẔ"},
	{"z", "źżžẑẓẕ"},
}

var latinPlain = func() map[rune]string {
	m := make(map[rune]string)
	for _, row := range latinLetters {
		for _, r := range row.letters {
			m[r] = row.plain
		}
	}
	return m
}()

// isAccentMark reports whether r is a combining accent. macOS stores "ö" in
// filenames as "o" followed by one.
func isAccentMark(r rune) bool { return r >= 0x300 && r <= 0x36F }

// foldLatin replaces accented Latin letters with plain ones (Tromsø becomes
// Tromso) and leaves everything else, other scripts included, unchanged.
func foldLatin(s string) string {
	var b strings.Builder
	for _, r := range s {
		if plain, ok := latinPlain[r]; ok {
			b.WriteString(plain)
		} else if !isAccentMark(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// cleanPlaceName is foldLatin, also dropping punctuation other than hyphens and
// full stops. Names in other scripts are kept as they are: a folder named
// 白川村 is right, and an empty name is not.
func cleanPlaceName(s string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		switch {
		case r == ' ' || r == '-' || r == '.':
			return r
		case unicode.IsSpace(r):
			return ' '
		case unicode.Is(unicode.Pd, r): // other dashes
			return '-'
		case r >= 0x2B0 && r <= 0x2FF: // modifier letters, as in Hawaiʻi
			return -1
		case unicode.IsLetter(r) || unicode.IsMark(r) || unicode.IsDigit(r):
			return r
		}
		return -1
	}, foldLatin(s)))
}
