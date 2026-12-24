package main

import (
	"bufio"
	"fmt"
	"os"
	"strings"
)

// runWizard is the no-arguments guided front-end. It collects a source and
// destination, optionally previews, and then drives the same runSort pipeline
// the `sort` command uses. Built for occasional users who won't remember flags.
// It returns nil when the user finishes or cancels, and otherwise the error
// for run to report and turn into an exit code.
func (ses *session) runWizard() error {
	reader := ses.stdin // shared with every later prompt; a second reader would steal buffered input

	outf("📸 %s — let's sort your photos\n", appName)
	outln("Organizes photos & videos into YEAR/COUNTRY/CITY.")
	outf("(press Enter on a blank path to cancel; '%s help' for commands)\n", appName)
	outln()
	ses.showGeocodingNotice()

	outln("Step 1 of 2")
	source := promptPath(reader, "📂 SOURCE — folder that has your photos now: ")
	if source == "" {
		outln("Cancelled.")
		return nil
	}
	if err := requireDir("Source", source); err != nil {
		return err
	}

	outln("Step 2 of 2")
	dest := promptPath(reader, "📁 DESTINATION — where the sorted library goes: ")
	if dest == "" {
		outln("Cancelled.")
		return nil
	}

	if err := validateSourceDest(source, dest); err != nil {
		return err
	}

	preview := askYesNo(reader, "Preview first, without moving anything?", true)

	// Keep the guided path hands-off: never block on per-file location prompts.
	// Files we can't place by GPS, filename or date are left in NO-GPS for review.
	ses.nonInteractive = true

	if err := ses.runSort(source, dest, 4, preview, false, false); err != nil {
		return err
	}

	if preview {
		if !askYesNo(reader, "\nRun it for real now?", false) {
			outf("👍 Nothing changed. Re-run any time with: %s sort <source> <library>\n", appName)
			return nil
		}
		return ses.runSort(source, dest, 4, false, false, false)
	}
	return nil
}

// promptPath reads a path from stdin. Returns "" on a blank line or read error
// (EOF when stdin isn't a terminal), signalling cancel.
func promptPath(r *bufio.Reader, prompt string) string {
	path, _ := readPath(r, prompt)
	return path
}

// readPath is promptPath for callers that need to tell a blank line from
// nobody being there to answer, which is an error.
func readPath(r *bufio.Reader, prompt string) (string, error) {
	fmt.Print(prompt)
	os.Stdout.Sync()
	line, err := r.ReadString('\n')
	if err != nil && strings.TrimSpace(line) == "" {
		return "", err
	}
	return cleanPromptedPath(line), nil
}

// cleanPromptedPath turns a typed or pasted path into a real one. People type
// paths into the wizard the way a shell would want them: dragging a folder
// from Finder into Terminal types it with backslash escapes (My\ Photos), and
// the docs tell them to quote paths with spaces. No shell removes that quoting
// here, so it is undone before ~ and $VAR are expanded. A path that exists
// exactly as typed is always taken literally.
func cleanPromptedPath(line string) string {
	p := strings.TrimLeft(strings.TrimRight(line, "\r\n"), " \t")
	// Drop trailing blanks (Terminal adds one after a dragged path), but keep
	// an escaped trailing space.
	for strings.HasSuffix(p, " ") || strings.HasSuffix(p, "\t") {
		if strings.HasSuffix(p, "\\ ") && !strings.HasSuffix(p, "\\\\ ") {
			break
		}
		p = p[:len(p)-1]
	}
	if p == "" {
		return ""
	}
	if _, err := os.Stat(p); err == nil {
		return p
	}
	if len(p) >= 2 && (p[0] == '\'' || p[0] == '"') && p[len(p)-1] == p[0] {
		p = p[1 : len(p)-1]
	} else if strings.Contains(p, `\`) {
		p = unescapeShell(p)
	}
	if _, err := os.Stat(p); err == nil {
		return p
	}
	return expandPath(p)
}

// unescapeShell removes shell backslash escapes: \x becomes x. A lone
// trailing backslash is kept.
func unescapeShell(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			i++
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// askYesNo reads a yes/no answer, returning def on a blank line.
func askYesNo(r *bufio.Reader, prompt string, def bool) bool {
	hint := "[Y/n]"
	if !def {
		hint = "[y/N]"
	}
	outf("%s %s: ", prompt, hint)
	os.Stdout.Sync()
	line, _ := r.ReadString('\n')
	line = strings.TrimSpace(strings.ToLower(line))
	if line == "" {
		return def
	}
	return line == "y" || line == "yes"
}
