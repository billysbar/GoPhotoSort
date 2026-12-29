package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// expandPath resolves a leading ~ and any $ENV references in a path typed at a
// guided-mode prompt, where no shell has done it. Not for command-line
// arguments: see argPath.
func expandPath(p string) string {
	return expandHome(os.ExpandEnv(strings.TrimSpace(p)))
}

// argPath prepares a folder given on the command line. The shell has already
// expanded it, so a $ or space still in it is part of the folder's name;
// expanding "Pics$old" again would name a different folder. Only a leading ~
// is resolved, for programs that start this one without a shell.
func argPath(p string) string {
	if _, err := os.Lstat(p); err != nil {
		p = expandHome(p)
	}
	return followFolderLink(p)
}

func expandHome(p string) string {
	if p != "~" && !strings.HasPrefix(p, "~/") {
		return p
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return p
	}
	return filepath.Join(home, p[1:])
}

// countMediaFiles returns the number of photo/video files under dir, excluding
// the NO-GPS staging area unless dir is the staging area itself. A missing
// directory counts as zero.
func (ses *session) countMediaFiles(dir string) int {
	count := 0
	if ses.sortPlan != nil {
		for _, path := range ses.sortPlan.under(dir, isStagingDir) {
			if ses.isMediaFile(path) {
				count++
			}
		}
	}
	if _, err := os.Stat(dir); err != nil {
		return count
	}
	// Unreadable folders are the passes' to report, not this count's.
	_ = filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return nil
		case entry.IsDir():
			if path != dir && (isOffLimitsDir(entry.Name()) || isStagingDir(path)) {
				return filepath.SkipDir
			}
		case entry.Type().IsRegular() && ses.isMediaFile(path) && (ses.sortPlan == nil || !ses.sortPlan.isGone(path)):
			count++
		}
		return nil
	})
	return count
}

// runSort is the one-command pipeline: it sorts a source folder into a
// YEAR/COUNTRY/CITY library, then progressively places whatever the GPS pass
// could not, and finally removes duplicates and empty directories.
//
// Pipeline ordering is load-bearing. Pass 1 moves GPS files into dest and
// everything else into dest/NO-GPS (see moveFileWithoutGPS). Passes 2-4 read
// from that staging directory, not from source, and each only moves the files
// it can place — leaving the rest for the next pass. The staging directory
// belongs to this library, so other libraries' leftovers are never consumed.
//
// A failure on an individual file does not stop the run: every pass collects
// per-file errors, the remaining passes and cleanup still run, and the combined
// failures are returned at the end.
func (ses *session) runSort(source, dest string, workers int, preview, noCleanup, verbose bool) error {
	source, dest = absPath(source), absPath(dest)
	if err := validateSourceDest(source, dest); err != nil {
		return err
	}
	if _, err := nominatimURL(); err != nil && !ses.offlineGeocoding {
		return err
	}
	ses.warnPlainHTTP()
	if !preview {
		if err := ses.makeFolder(dest); err != nil {
			return fmt.Errorf("couldn't create the library folder: %w", err)
		}
		release, err := lockFolders(source, dest)
		if err != nil {
			return err
		}
		defer release()
		stopLog, err := ses.startChangeLog(source, dest, "sort")
		if err != nil {
			return err
		}
		defer stopLog()
	} else {
		defer ses.startPreviewPlan()()
	}
	if isWithin(dest, source) {
		outf("ℹ️  Destination is inside the source; %s will be skipped while scanning.\n", dest)
	}

	// The whole pipeline honours Ctrl+C: finish the current file, then stop.
	interrupted.Store(false)
	defer enterGraceful()()

	run := &sortRun{
		ses: ses, source: source, dest: dest, staging: noGPSDir(dest),
		workers: workers, preview: preview, verbose: verbose,
		libraryBefore: ses.countMediaFiles(dest),
	}
	ses.takePlacedFiles() // start this run's record afresh
	ses.sidecarsMoved.Store(0)
	ses.lookupsFailed.Store(0)

	// Silence the individual passes' summary blocks so we can print one combined
	// summary. --verbose opts back into the full per-pass output.
	ses.sortLibrary = dest
	defer func() { ses.sortLibrary = "" }()
	if !verbose {
		ses.quietMode = true
		defer func() { ses.quietMode = false }()
	}

	outln("════════════════════════════════════════════")
	outf("📸 Sorting %s → %s\n", source, dest)
	if preview {
		outln("🔍 PREVIEW — no files will be moved or deleted")
	}
	outln("════════════════════════════════════════════")

	if err := run.placeByGPS(); err != nil {
		return err
	}
	if err := run.placeStaged(); err != nil {
		return err
	}
	if stopRequested() {
		return errInterrupted
	}
	if !noCleanup {
		if err := run.cleanUp(); err != nil {
			return err
		}
	}
	if err := run.printSummary(); err != nil {
		return err
	}
	return errors.Join(run.failed...)
}

// sortRun is one run of the sort pipeline.
type sortRun struct {
	ses           *session
	source, dest  string
	staging       string // the library's NO-GPS folder
	workers       int
	preview       bool
	verbose       bool
	libraryBefore int     // photos and videos in the library at the start
	failed        []error // what went wrong with single files
}

// pass runs one pass. It records per-file failures and keeps going; anything
// else (including an interrupt) stops the pipeline.
func (r *sortRun) pass(name string, fn func() error) error {
	err := fn()
	var ff *fileFailures
	if err != nil && !errors.As(err, &ff) {
		return fmt.Errorf("%s: %w", name, err)
	}
	if err != nil {
		r.failed = append(r.failed, err)
	}
	if interrupted.Load() {
		return errInterrupted
	}
	return nil
}

// placeByGPS is pass 1. It also routes files without GPS to NO-GPS/.
func (r *sortRun) placeByGPS() error {
	outln("\n── Pass 1/5 · GPS location ──")
	if err := r.pass("GPS pass", func() error {
		return r.ses.processPhotosWithProgress(r.source, r.dest, r.workers, r.preview, r.verbose)
	}); err != nil {
		return err
	}

	// Screenshots staged by earlier runs never pass through Pass 1 again; take
	// them out of staging before the date passes would file them as photos.
	if r.ses.countMediaFiles(r.staging) == 0 {
		return nil
	}
	return r.pass("screenshot sweep", func() error {
		return r.ses.moveStagedScreenshots(r.staging, r.dest, r.preview)
	})
}

// placeStaged runs passes 2-4. They operate on the NO-GPS remainder, placing
// files into the same library. Each is skipped when nothing is left for it to do.
func (r *sortRun) placeStaged() error {
	waiting := r.ses.countMediaFiles(r.staging)
	if waiting == 0 {
		return nil
	}
	outf("\nℹ️  %d file(s) without a usable GPS place are waiting in %s/.\n", waiting, noGPSDirName)
	outln("    The next passes try to place them by filename, then by date.")
	staged, _, err := r.ses.mediaFilesUnder(r.staging, nil)
	if err != nil {
		return err
	}
	defer r.ses.prefetchMeta(staged, r.workers)()

	for _, pass := range []struct {
		title, name string
		fn          func(source, dest string, dryRun, showProgress bool) error
	}{
		{"Pass 2/5 · place by filename location", "filename-location pass", r.ses.processOrganizeByLocation},
		{"Pass 3/5 · match by date to library", "date-match pass", r.ses.processDateTimeMatching},
		{"Pass 4/5 · organize by date only", "date-only pass", r.ses.processFallbackOrganization},
	} {
		if r.ses.countMediaFiles(r.staging) == 0 {
			break
		}
		outf("\n── %s ──\n", pass.title)
		if err := r.pass(pass.name, func() error { return pass.fn(r.staging, r.dest, r.preview, r.verbose) }); err != nil {
			return err
		}
	}
	return nil
}

// cleanUp is pass 5: collapse duplicates and prune empty directories. It only
// removes directories that are truly empty (apart from OS junk files).
func (r *sortRun) cleanUp() error {
	outln("\n── Pass 5/5 · remove duplicates, HEIC-derived JPGs & empty dirs ──")
	if r.preview && r.ses.countMediaFiles(r.dest)+r.ses.countMediaFiles(r.staging) == 0 {
		// Nothing to compare, and a new library's folder doesn't exist to scan.
		r.ses.previewFolderCleanup([]string{r.dest, r.staging, r.source})
		return nil
	}
	placed := r.ses.takePlacedFiles()
	if err := r.ses.processCleanWithConfirm(r.dest, r.preview, r.verbose, r.workers, r.verbose, true, placed, nil); err != nil {
		if errors.Is(err, errInterrupted) {
			return err
		}
		r.failed = append(r.failed, err)
	}
	// iPhone imports often bring IMG.HEIC plus a JPG made from it; keep
	// only the HEIC. Only folders this run placed files into are checked.
	if err := r.ses.removeHeicPairsInPlaced(r.dest, placed, r.workers, r.preview); err != nil {
		if errors.Is(err, errInterrupted) {
			return err
		}
		var ff *fileFailures
		if errors.As(err, &ff) {
			r.failed = append(r.failed, err)
		} else {
			outf("⚠️  HEIC/JPG pair check: %v\n", err)
		}
	}
	folders := []string{r.dest, r.staging, r.source}
	if r.preview {
		r.ses.previewFolderCleanup(folders)
		return nil
	}
	for _, dir := range folders {
		if stopRequested() {
			return errInterrupted
		}
		if _, err := os.Stat(dir); err != nil {
			continue
		}
		if err := r.ses.cleanupEmptyDirectories(dir, false); err != nil {
			outf("⚠️  empty-directory cleanup in %s: %v\n", dir, err)
		}
	}
	return nil
}

// printSummary prints one summary of all passes, derived from the filesystem
// (reliable without plumbing counts through the concurrent worker pool).
func (r *sortRun) printSummary() error {
	after := r.ses.countMediaFiles(r.dest)
	remaining := r.ses.countMediaFiles(r.staging)
	if r.preview && remaining > 0 {
		staged, _, err := r.ses.mediaFilesUnder(r.staging, nil)
		if err != nil {
			return err
		}
		outf("\n📋 No GPS place, place name or date found for these; they would wait in %s/:\n", noGPSDirName)
		for _, path := range staged {
			outf("  %s\n", r.ses.displayPath(path))
		}
	}
	outln("\n════════════════════════════════════════════")
	switch {
	case r.preview && len(r.failed) > 0:
		outln("⚠️  Preview finished with errors; nothing was changed")
	case r.preview:
		outln("🔍 Preview complete; nothing was changed")
	case len(r.failed) > 0:
		outln("⚠️  Sort finished with errors")
	default:
		outln("✅ Sort complete")
	}
	if r.preview {
		outf("   Library would have: %d media files (%+d)\n", after, after-r.libraryBefore)
		outf("   Photos the library already has would be %s\n", r.ses.discardDestination(r.dest))
	} else {
		outf("   Library: %d media files (%+d this run)\n", after, after-r.libraryBefore)
	}
	if n := r.ses.sidecarsMoved.Load(); n > 0 {
		outf("   Edit files (.xmp, .aae, .thm) kept with their photos: %d\n", n)
	}
	if n := r.ses.lookupsFailed.Load(); n > 0 {
		outf("   Not sorted because the place lookup failed: %d, still in %s\n", n, r.source)
		outln("   Run the same command later, or add --offline to sort them by filename or date")
	}
	if remaining > 0 {
		outf("   Unsorted (no GPS, date or location): %d → %s\n", remaining, r.staging)
	}
	outln("════════════════════════════════════════════")
	return nil
}
