package main

import (
	"cmp"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
)

// errUsage means the command line was invalid; usage has already been printed.
var errUsage = errors.New("invalid usage")

// errCancelled means the user declined a confirmation prompt.
var errCancelled = errors.New("cancelled")

// command is one sub-command of the CLI.
type command struct {
	name    string
	args    string // positional arguments, for usage text
	summary string
	run     func(args []string) error
}

// commands returns the CLI's sub-commands in help order. It is a function, not
// a package-level slice, because the help command needs to refer back to it.
func (ses *session) commands() []*command {
	return []*command{
		{name: "sort", args: "<source> <library>", summary: "Sort photos & videos into a YEAR/COUNTRY/CITY library", run: ses.runSortCmd},
		{name: "scan", args: "<folder>", summary: "Read-only: show what's in a folder and what sort would do", run: ses.runScanCmd},
		{name: "dedupe", args: "<folder>", summary: "Find and remove duplicate files (and empty folders)", run: ses.runDedupeCmd},
		{name: "convert", args: "<source> <dest>", summary: "Mirror a folder, converting HEIC/HEIF photos to JPEG", run: ses.runConvertCmd},
		{name: "backup", args: "<source> <backup>", summary: "Keep a copy of a folder up to date (adds missing files)", run: ses.runBackupCmd},
		{name: "fix-dates", args: "<folder>", summary: "Fix photos stamped at exactly midnight (advanced)", run: ses.runFixDatesCmd},
		{name: "undo", args: "<library>", summary: "Put files back where they were before the last command", run: ses.runUndoCmd},
		{name: "tidy", args: "<folder>", summary: "Remove empty folders", run: ses.runTidyCmd},
	}
}

func (ses *session) findCommand(name string) *command {
	for _, c := range ses.commands() {
		if c.name == name {
			return c
		}
	}
	return nil
}

func main() {
	ses := newSession()
	installInterruptHandler()
	os.Exit(ses.run(os.Args[1:]))
}

// run executes the CLI and returns the process exit code.
func (ses *session) run(args []string) int {
	args = ses.extractGlobalFlags(args)
	ses.helpRequested = false
	for _, a := range args {
		switch a {
		case "help", "-h", "-help", "--help":
			ses.helpRequested = true
		}
	}

	if len(args) == 0 {
		if err := cmp.Or(ses.offlineSettingErr, requireExiftool()); err != nil {
			errln("❌", err)
			return 1
		}
		return exitCode(ses.runWizard())
	}

	switch args[0] {
	case "help", "-h", "-help", "--help":
		if len(args) > 1 {
			if c := ses.findCommand(args[1]); c != nil {
				_ = c.run([]string{"--help"})
				return 0
			}
			fmt.Fprintf(os.Stderr, "Unknown command: %q\n\n", args[1])
			ses.showUsage(os.Stderr)
			return 2
		}
		ses.showUsage(os.Stdout)
		return 0
	case "version", "-version", "--version", "-V":
		outf("%s %s\n", appName, programVersion())
		return 0
	}

	c := ses.findCommand(args[0])
	if c == nil {
		fmt.Fprintf(os.Stderr, "Unknown command: %q\n\n", args[0])
		ses.showUsage(os.Stderr)
		return 2
	}
	if ses.offlineSettingErr != nil && !ses.helpRequested {
		return exitCode(ses.offlineSettingErr)
	}
	if ses.offlineGeocoding {
		outln("📴 Offline mode: coordinates will not be sent to any online geocoder.")
	}

	return exitCode(c.run(args[1:]))
}

// exitCode reports err the way every command does and maps it to the process
// exit status: 0 done or cancelled, 1 error, 2 usage, 130 interrupted.
func exitCode(err error) int {
	switch {
	case err == nil:
		return 0
	case errors.Is(err, errUsage):
		return 2
	case errors.Is(err, errCancelled):
		outln("❌ Operation cancelled.")
		return 0
	case errors.Is(err, errInterrupted):
		errln("⏹️ ", err)
		return 130
	default:
		errln("❌", err)
		return 1
	}
}

// extractGlobalFlags removes flags that apply to every command (wherever they
// appear before a "--") and returns the remaining arguments.
func (ses *session) extractGlobalFlags(args []string) []string {
	out := make([]string, 0, len(args))
	for i, a := range args {
		if a == "--" {
			return append(out, args[i:]...)
		}
		if a == "--offline" || a == "-offline" {
			ses.offlineGeocoding = true
			continue
		}
		if a == "--permanent" || a == "-permanent" {
			ses.permanentDelete = true
			continue
		}
		out = append(out, a)
	}
	return out
}

// showUsage prints the top-level help.
func (ses *session) showUsage(w io.Writer) {
	fmt.Fprintf(w, "📸 %s %s — sort photos & videos into YEAR/COUNTRY/CITY folders\n\n", appName, programVersion())
	fmt.Fprintf(w, "Usage:\n  %-24s guided setup (asks two questions)\n", appName)
	fmt.Fprintf(w, "  %s <command> [flags]\n\nCommands:\n", appName)
	for _, c := range ses.commands() {
		fmt.Fprintf(w, "  %-10s %-19s %s\n", c.name, c.args, c.summary)
	}
	fmt.Fprintf(w, `
Examples:
  %[1]s sort ~/phone ~/Pictures/Library --preview   # see what would happen
  %[1]s sort ~/phone ~/Pictures/Library             # do it

Common flags (they can go before or after the folders):
  -n, --preview   show what would happen; change nothing
  -y, --yes       don't ask for confirmation
  --offline       never send photo coordinates to an online geocoder
  --permanent     delete removed files instead of moving them to the Trash

Run '%[1]s help <command>' for all of a command's flags.
Back up your photos first: sort MOVES files. Duplicates it removes go to the
Trash (on Linux, a .gophoto-trash folder) unless you add --permanent.
`, appName)
}

// newFlagSet returns a flag set whose usage text documents one command.
func (ses *session) newFlagSet(name, args, summary, details string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	if ses.helpRequested {
		fs.SetOutput(os.Stdout)
	} else {
		fs.SetOutput(os.Stderr)
	}
	fs.Usage = func() {
		out := fs.Output()
		fmt.Fprintf(out, "Usage: %s %s %s [flags]\n\n%s\n", appName, name, args, summary)
		if details != "" {
			fmt.Fprintf(out, "\n%s\n", strings.TrimSpace(details))
		}
		fmt.Fprintln(out, "\nFlags:")
		fs.PrintDefaults()
		fmt.Fprintln(out, "  -offline\n    \tnever send photo coordinates to an online geocoder")
		fmt.Fprintln(out, "  -permanent\n    \tdelete removed files instead of moving them to the Trash")
	}
	return fs
}

// parseArgs parses flags that may appear before, between or after the
// positional arguments, and requires exactly want positionals. A "--" ends flag
// parsing: everything after it is positional. Usage has been printed when it
// returns errUsage; flag.ErrHelp is returned for -h/--help.
func parseArgs(fs *flag.FlagSet, args []string, want int) ([]string, error) {
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil, err
			}
			return nil, errUsage // the flag package has printed the error and usage
		}
		rest := fs.Args()
		if consumed := len(args) - len(rest); consumed > 0 && args[consumed-1] == "--" {
			pos = append(pos, rest...)
			break
		}
		if len(rest) == 0 {
			break
		}
		pos = append(pos, rest[0])
		args = rest[1:]
	}
	if len(pos) != want {
		if len(pos) < want {
			fmt.Fprintf(fs.Output(), "Error: expected %d folder(s), got %d\n\n", want, len(pos))
		} else {
			fmt.Fprintf(fs.Output(), "Error: unexpected argument %q (quote folder names that contain spaces)\n\n", pos[want])
		}
		fs.Usage()
		return nil, errUsage
	}
	for i := range pos {
		pos[i] = argPath(pos[i])
	}
	return pos, nil
}

// followFolderLink resolves p if it is itself a symbolic link: walks don't
// follow links, so they would find such a folder empty.
func followFolderLink(p string) string {
	if info, err := os.Lstat(p); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return absPath(p)
	}
	return p
}

// parseOrHelp wraps parseArgs, turning a help request into a clean exit.
func parseOrHelp(fs *flag.FlagSet, args []string, want int) ([]string, bool, error) {
	pos, err := parseArgs(fs, args, want)
	if errors.Is(err, flag.ErrHelp) {
		return nil, true, nil
	}
	return pos, false, err
}

func addPreview(fs *flag.FlagSet, p *bool, what string) {
	fs.BoolVar(p, "preview", false, "show what would happen; "+what)
	fs.BoolVar(p, "n", false, "shorthand for --preview")
}

func addYes(fs *flag.FlagSet, p *bool, what string) {
	fs.BoolVar(p, "yes", false, what)
	fs.BoolVar(p, "y", false, "shorthand for --yes")
}

func addVerbose(fs *flag.FlagSet, p *bool) {
	fs.BoolVar(p, "verbose", false, "show detailed per-file output")
	fs.BoolVar(p, "v", false, "shorthand for --verbose")
}

const maxWorkers = 16

func checkWorkers(n int) error {
	if n < 1 || n > maxWorkers {
		return fmt.Errorf("--workers must be between 1 and %d (got %d)", maxWorkers, n)
	}
	return nil
}

// requireDir fails unless path exists and is a directory.
func requireDir(label, path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("%s does not exist: %s", label, path)
	}
	if !info.IsDir() {
		return fmt.Errorf("%s is not a folder: %s", label, path)
	}
	return nil
}

// confirmOperation shows what is about to happen and asks the user to go on.
func (ses *session) confirmOperation(command, source, target string, preview bool) bool {
	outln()
	outln("═══════════════════════════════════════════")
	outf("Command: %s\n", command)
	if source != "" {
		outf("Source:  %s\n", source)
	}
	if target != "" {
		outf("Target:  %s\n", target)
	}
	if preview {
		outln("Mode:    🔍 PREVIEW (no files will be changed)")
	} else {
		outln("Mode:    ⚠️  LIVE RUN (files will be moved/modified/deleted)")
	}
	outln("═══════════════════════════════════════════")
	return askYesNo(ses.stdin, "Continue?", false)
}

func (ses *session) runSortCmd(args []string) error {
	fs := ses.newFlagSet("sort", "<source> <library>",
		"Sort photos & videos into a YEAR/COUNTRY/CITY library.",
		`Files are MOVED out of <source>. Placement order: GPS location, then a place
name in the filename, then the date of nearby photos in the library, then date
only (YEAR/Month). Anything left goes to <library>/NO-GPS/ for review.
Afterwards duplicates, HEIC-derived JPGs and empty folders are removed.
Re-running is safe: files already in the library are detected and skipped.

Examples:
  gophoto sort ~/phone ~/Pictures/Library --preview
  gophoto sort "/Volumes/My Drive/DCIM" ~/Pictures/Library -y`)
	var preview, yes, noCleanup, verbose bool
	var workers int
	addPreview(fs, &preview, "move nothing")
	addYes(fs, &yes, "don't ask; files whose place can't be read go to NO-GPS/ instead of prompting")
	addVerbose(fs, &verbose)
	fs.BoolVar(&noCleanup, "no-cleanup", false, "skip the duplicate and empty-folder cleanup at the end")
	fs.IntVar(&workers, "workers", 4, "files processed in parallel (1-16)")
	pos, help, err := parseOrHelp(fs, args, 2)
	if help || err != nil {
		return err
	}
	if err := checkWorkers(workers); err != nil {
		return err
	}
	source, dest := pos[0], pos[1]
	if err := requireExiftool(); err != nil {
		return err
	}
	if err := requireDir("Source", source); err != nil {
		return err
	}
	if err := validateSourceDest(source, dest); err != nil {
		return err
	}
	// A preview changes nothing, so it only asks when the notice has just told
	// the user that they can cancel before coordinates are sent.
	ask := ses.showGeocodingNotice() || !preview
	if yes {
		ses.nonInteractive = true
	} else if ask && !ses.confirmOperation("sort", source, dest, preview) {
		return errCancelled
	}
	return ses.runSort(source, dest, workers, preview, noCleanup, verbose)
}

func (ses *session) runScanCmd(args []string) error {
	fs := ses.newFlagSet("scan", "<folder>",
		"Read-only: count photos and videos, check GPS and dates, and suggest next steps.", "")
	pos, help, err := parseOrHelp(fs, args, 1)
	if help || err != nil {
		return err
	}
	if err := requireExiftool(); err != nil {
		return err
	}
	if err := requireDir("Folder", pos[0]); err != nil {
		return err
	}
	return ses.processSummary(pos[0])
}

func (ses *session) runDedupeCmd(args []string) error {
	fs := ses.newFlagSet("dedupe", "<folder>",
		"Find and remove duplicate files, then remove empty folders.",
		`Identical files (same content) are found by hash; the copy in the best place
in the library is kept. You are shown what will be removed and asked first.

With --heic-pairs it instead looks for JPGs that are conversions of a HEIC
beside them (e.g. IMG_1234.HEIC + IMG_1234.JPG) and keeps only the HEIC.
--mirror also removes the matching copies that 'convert' made in another folder.

Examples:
  gophoto dedupe ~/Pictures/Library --preview
  gophoto dedupe ~/Pictures/Library --heic-pairs --mirror ~/Pictures/JPEG`)
	var preview, yes, verbose, heicPairs bool
	var workers int
	var mirror string
	addPreview(fs, &preview, "delete nothing")
	addYes(fs, &yes, "delete without asking")
	addVerbose(fs, &verbose)
	fs.IntVar(&workers, "workers", 4, "files processed in parallel (1-16)")
	fs.BoolVar(&heicPairs, "heic-pairs", false, "remove JPGs that duplicate a HEIC beside them, instead of exact duplicates")
	fs.StringVar(&mirror, "mirror", "", "with --heic-pairs: also remove the copies 'convert' made in this `folder`")
	pos, help, err := parseOrHelp(fs, args, 1)
	if help || err != nil {
		return err
	}
	if err := checkWorkers(workers); err != nil {
		return err
	}
	target := pos[0]
	if err := requireDir("Folder", target); err != nil {
		return err
	}

	if mirror != "" && !heicPairs {
		return fmt.Errorf("--mirror only applies with --heic-pairs")
	}
	if err := refuseManagedFolder(target); err != nil {
		return err
	}
	if heicPairs {
		if err := requireExiftool(); err != nil {
			return err
		}
		lib := absPath(target)
		if mirror != "" {
			mirror = absPath(argPath(mirror))
			if err := requireDir("Mirror folder", mirror); err != nil {
				return err
			}
			if err := refuseManagedFolder(mirror); err != nil {
				return err
			}
		}
		folders := []string{lib}
		if mirror != "" {
			folders = append(folders, mirror)
		}
		if !preview {
			release, err := lockFolders(folders...)
			if err != nil {
				return err
			}
			defer release()
			stopLog, err := ses.startChangeLog(cmp.Or(mirror, lib), lib, "dedupe")
			if err != nil {
				return err
			}
			defer stopLog()
		}
		return ses.processHeicPairs(lib, mirror, workers, preview, yes)
	}

	if !preview {
		release, err := lockFolders(target)
		if err != nil {
			return err
		}
		defer release()
		stopLog, err := ses.startChangeLog(target, target, "dedupe")
		if err != nil {
			return err
		}
		defer stopLog()
	}

	// One hashing pass: scan and report first, then ask before deleting
	// (a preview never deletes, so it needs no confirmation).
	declined := false
	var confirm duplicateRemovalConfirmer
	if !preview && !yes {
		confirm = func(groups []DuplicateGroup) bool {
			ok := ses.promptDuplicateRemoval(target, groups)
			declined = !ok
			return ok
		}
	}
	err = ses.processCleanWithConfirm(target, preview, verbose, workers, !verbose, true, nil, confirm)
	var ff *fileFailures
	if declined || (err != nil && !errors.As(err, &ff)) || stopRequested() {
		return err
	}
	outln()
	return errors.Join(err, ses.cleanupEmptyDirectories(target, preview))
}

func (ses *session) runConvertCmd(args []string) error {
	fs := ses.newFlagSet("convert", "<source> <dest>",
		"Mirror a folder into <dest>, converting HEIC/HEIF photos to JPEG.",
		`Other files are copied as they are; <source> is never changed. New files
that <dest> already has elsewhere are removed again (--no-dedupe to keep them).
Uses 'sips' on macOS, otherwise ImageMagick with HEIC support. <source> and <dest> must not overlap.

Examples:
  gophoto convert ~/Pictures/iPhone ~/Pictures/JPEG --preview
  gophoto convert ~/Pictures/iPhone ~/Pictures/JPEG --prune`)
	var preview, noProgress, noDedupe, verify, prune, yes bool
	var workers int
	addPreview(fs, &preview, "write nothing")
	addYes(fs, &yes, "with --prune, delete without asking")
	fs.IntVar(&workers, "workers", 4, "files processed in parallel (1-16)")
	fs.BoolVar(&noProgress, "no-progress", false, "don't show the progress bar")
	fs.BoolVar(&noDedupe, "no-dedupe", false, "keep new files that <dest> already has elsewhere")
	fs.BoolVar(&verify, "verify", false, "check existing copies by content hash instead of size+time (slower)")
	fs.BoolVar(&prune, "prune", false, "delete files in <dest> whose original is gone from <source>")
	pos, help, err := parseOrHelp(fs, args, 2)
	if help || err != nil {
		return err
	}
	if err := checkWorkers(workers); err != nil {
		return err
	}
	source, dest := pos[0], pos[1]
	if err := requireDir("Source", source); err != nil {
		return err
	}
	if err := validateMirrorPaths(source, dest); err != nil {
		return err
	}
	pruneMode := pruneOff
	if prune {
		pruneMode = pruneAsk
		if yes {
			pruneMode = pruneYes
		}
	}
	return ses.processConvert(source, dest, workers, preview, !noProgress, !noDedupe, verify, pruneMode)
}

func (ses *session) runBackupCmd(args []string) error {
	fs := ses.newFlagSet("backup", "<source> <backup>",
		"Keep <backup> up to date with <source> by copying only the files it is missing.",
		`Run it again after adding photos and only the new files are copied. Nothing in
<source> is changed, and nothing in <backup> is replaced or removed. A file that
differs from its copy in <backup> is listed, for you to sort out. One that was moved
or renamed in <source> is copied again.

Without folders or flags it asks for both folders, and again before it copies.

Hidden folders, symbolic links and folders that belong to other apps, such as
Apple Photos libraries, are not backed up. <backup> must exist already.

Examples:
  gophoto backup /Volumes/Photos /Volumes/Backup --preview
  gophoto backup /Volumes/Photos /Volumes/Backup`)
	var preview, yes, noProgress, verify bool
	var workers int
	addPreview(fs, &preview, "write nothing")
	addYes(fs, &yes, "accepted for scripts; backup never asks")
	fs.IntVar(&workers, "workers", 4, "files copied in parallel (1-16)")
	fs.BoolVar(&noProgress, "no-progress", false, "don't show the progress bar")
	fs.BoolVar(&verify, "verify", false, "compare the contents of every file instead of size+time (slower)")
	guided := len(args) == 0
	var pos []string
	var err error
	if guided {
		pos, err = ses.askBackupFolders()
	} else {
		var help bool
		if pos, help, err = parseOrHelp(fs, args, 2); help {
			return nil
		}
	}
	if err != nil {
		return err
	}
	if err := checkWorkers(workers); err != nil {
		return err
	}
	source, backup := pos[0], pos[1]
	if err := requireDir("Source", source); err != nil {
		return err
	}
	// Not created: if its drive isn't connected, that would fill this one.
	if err := requireDir("Backup folder", backup); err != nil {
		return fmt.Errorf("%w (connect its drive, or create the folder first)", err)
	}
	if err := validateMirrorPaths(source, backup); err != nil {
		return err
	}
	return ses.processBackup(source, backup, workers, preview, guided, !noProgress, verify)
}

// validateMirrorPaths rejects overlapping source/destination folders for
// convert and backup. Unlike sort, convert walks its whole destination (dedupe, prune), so
// a destination inside the source would be re-mirrored into itself on the next
// run, and a source inside the destination would have its originals
// deduplicated or pruned away.
func validateMirrorPaths(source, dest string) error {
	s, d := absPath(source), absPath(dest)
	switch {
	case s == d:
		return fmt.Errorf("source and destination are the same folder (%s)", source)
	case isWithin(d, s):
		return fmt.Errorf("destination %s is inside the source %s; choose a folder outside it", dest, source)
	case isWithin(s, d):
		return fmt.Errorf("source %s is inside the destination %s; choose a folder outside it", source, dest)
	}
	return refuseManagedFolder(dest)
}

func (ses *session) runFixDatesCmd(args []string) error {
	fs := ses.newFlagSet("fix-dates", "<folder>",
		"Fix photos whose capture time is exactly midnight (00:00:00).",
		`Some cameras and scanners record only the date. When a photo's EXIF ModifyDate
has the real time, the capture time and the date in the filename are updated
from it. Files are modified in place.`)
	var preview, yes bool
	var workers int
	addPreview(fs, &preview, "modify nothing")
	addYes(fs, &yes, "don't ask for confirmation")
	fs.IntVar(&workers, "workers", 1, "files processed in parallel (1-16; 1 is safest)")
	pos, help, err := parseOrHelp(fs, args, 1)
	if help || err != nil {
		return err
	}
	if err := checkWorkers(workers); err != nil {
		return err
	}
	target := pos[0]
	if err := requireExiftool(); err != nil {
		return err
	}
	if err := requireDir("Folder", target); err != nil {
		return err
	}
	if err := refuseManagedFolder(target); err != nil {
		return err
	}
	if !yes && !preview && !ses.confirmOperation("fix-dates", "", target, preview) {
		return errCancelled
	}
	if !preview {
		release, err := lockFolders(target)
		if err != nil {
			return err
		}
		defer release()
		stopLog, err := ses.startChangeLog(target, target, "fix-dates")
		if err != nil {
			return err
		}
		defer stopLog()
	}
	return ses.processFixDates(target, workers, preview, false)
}

func (ses *session) runTidyCmd(args []string) error {
	fs := ses.newFlagSet("tidy", "<folder>",
		"Remove empty folders (folders holding only .DS_Store-style junk count as empty).", "")
	var preview, yes bool
	addPreview(fs, &preview, "remove nothing")
	addYes(fs, &yes, "don't ask for confirmation")
	pos, help, err := parseOrHelp(fs, args, 1)
	if help || err != nil {
		return err
	}
	target := pos[0]
	if err := requireDir("Folder", target); err != nil {
		return err
	}
	if err := refuseManagedFolder(target); err != nil {
		return err
	}
	if !yes && !preview && !ses.confirmOperation("tidy", "", target, preview) {
		return errCancelled
	}
	if !preview {
		release, err := lockFolders(target)
		if err != nil {
			return err
		}
		defer release()
	}
	return ses.cleanupEmptyDirectories(target, preview)
}
