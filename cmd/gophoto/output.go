package main

import (
	"fmt"
	"os"
	"strings"
	"unicode"
)

// Names and metadata of photos can hold terminal control sequences, which could
// change or hide what the terminal shows. So everything that may include them is
// printed with these functions instead of fmt's.

// printable replaces control characters, except line breaks and tabs, and the
// marks that reverse the direction of text.
func printable(s string) string {
	return strings.Map(func(r rune) rune {
		if r != '\n' && r != '\t' && (unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r)) {
			return unicode.ReplacementChar
		}
		return r
	}, s)
}

func printableArgs(args []any) []any {
	clean := make([]any, len(args))
	for i, a := range args {
		switch v := a.(type) {
		case string:
			clean[i] = printable(v)
		case error:
			clean[i] = printable(v.Error())
		case []string:
			list := make([]string, len(v))
			for j, s := range v {
				list[j] = printable(s)
			}
			clean[i] = list
		default:
			clean[i] = a
		}
	}
	return clean
}

func outf(format string, args ...any) { fmt.Printf(format, printableArgs(args)...) }

func outln(args ...any) { fmt.Println(printableArgs(args)...) }

func errln(args ...any) { fmt.Fprintln(os.Stderr, printableArgs(args)...) }
