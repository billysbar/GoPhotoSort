package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
)

// noGPSDirName is the staging directory, inside the library, that holds files
// the GPS pass could not place. It lives inside dest (not beside it) so that two
// libraries sharing a parent directory never consume each other's leftovers, and
// so a destination at a volume root still has a writable staging area.
const noGPSDirName = "NO-GPS"

// partialPrefix/partialSuffix name in-flight copies. Data is written to a temp
// file with this shape in the destination directory and only renamed onto the
// final name once complete, so an interrupted copy can never leave a truncated
// file at a library path. Stale partials are treated as junk by cleanup.
const (
	partialPrefix = "." + appName + "-"
	partialSuffix = ".partial"
)

// screenshotsDirName is the top-level library folder screenshots are moved to
// instead of being organized by place and date.
const screenshotsDirName = "screenshots"

// screenshotsDir returns a library's screenshots folder.
func screenshotsDir(dest string) string {
	return filepath.Join(dest, screenshotsDirName)
}

// placeScreenshot moves a screenshot into the library's screenshots folder
// under its original name (or the next free -N name; an identical copy already
// there makes the source redundant). Returns where it went.
func (ses *session) placeScreenshot(srcPath, dest string, dryRun bool) (string, error) {
	dir := screenshotsDir(dest)
	var finalPath string
	err := WithBatchLocks([]string{dir}, func() error {
		p, _, err := ses.placeFile(srcPath, dir, filepath.Base(srcPath), dryRun)
		finalPath = p
		return err
	})
	if err != nil {
		return "", fmt.Errorf("failed to move screenshot %s: %v", filepath.Base(srcPath), err)
	}
	return finalPath, nil
}

// noGPSDir returns the staging directory for a library.
func noGPSDir(dest string) string {
	return filepath.Join(dest, noGPSDirName)
}

// absPath resolves p to an absolute, symlink-free path. For a path that does
// not exist yet, the longest existing ancestor is resolved and the remainder
// appended, so paths compare consistently (e.g. macOS /var -> /private/var).
func absPath(p string) string {
	abs, err := filepath.Abs(p)
	if err != nil {
		return filepath.Clean(p)
	}
	rest := ""
	for dir := abs; ; dir = filepath.Dir(dir) {
		if resolved, err := filepath.EvalSymlinks(dir); err == nil {
			return filepath.Join(resolved, rest)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return abs
		}
		rest = filepath.Join(filepath.Base(dir), rest)
	}
}

// isWithin reports whether path is dir itself or lies underneath it.
func isWithin(path, dir string) bool {
	rel, err := filepath.Rel(absPath(dir), absPath(path))
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

// validateSourceDest rejects a source and destination sort must not work on:
// the same folder twice, or anything inside a folder managed by another app.
// A destination inside the source is allowed: the source walk skips it.
func validateSourceDest(source, dest string) error {
	if absPath(source) == absPath(dest) {
		return fmt.Errorf("source and destination are the same directory (%s); choose a separate destination", source)
	}
	if err := refuseManagedFolder(source); err != nil {
		return err
	}
	return refuseManagedFolder(dest)
}

// libraryDir returns the library directory for a placed file:
// [VIDEO-FILES/]YEAR/COUNTRY/CITY. The year level is always present, even
// when dest is itself named after a year: leaving it out there filed that
// year's photos as COUNTRY/CITY but other years' as YEAR/COUNTRY/CITY.
func libraryDir(dest, year, country, city string, isVideo bool) string {
	parts := []string{dest}
	if isVideo {
		parts = append(parts, "VIDEO-FILES")
	}
	parts = append(parts, safePathComponent(year))
	// Canonicalise here too, so no caller can create a second folder for the
	// same place (callers also canonicalise before naming the file).
	country, city = canonicalPlace(country, city)
	parts = append(parts, safePathComponent(country), safePathComponent(city))
	return filepath.Join(parts...)
}

// safePathComponent makes a single directory name safe to join under the
// library. Country/city names come from user prompts, the saved locations
// database and the online geocoder; none of them may introduce a path
// separator or a "."/".." component that would escape the library.
func safePathComponent(name string) string {
	name = strings.TrimSpace(name)
	name = strings.Map(func(r rune) rune {
		if r == '/' || r == '\\' || r == 0 {
			return '-'
		}
		return r
	}, name)
	name = strings.Trim(name, ".")
	if name == "" {
		return "unknown"
	}
	return name
}

// placeOutcome describes what placeFile did.
type placeOutcome int

const (
	placeMoved          placeOutcome = iota // file moved (or would be, in dry run)
	placeAlreadyPresent                     // identical copy already at target; source removed (or would be)
	placeInPlace                            // source already IS the target file; nothing to do
)

// resolveTarget decides where srcPath should go inside dir under baseName.
//
//   - sameFile: srcPath itself occupies a candidate name (re-sorting a library
//     in place). The caller must leave it alone — deleting the "redundant"
//     source here would delete the only copy.
//   - alreadyPresent: a different file with identical content occupies a
//     candidate name; the source is redundant.
//   - otherwise finalPath is the first free name (baseName, baseName-1, ...).
func (ses *session) resolveTarget(srcPath, dir, baseName string) (finalPath string, alreadyPresent, sameFile bool, err error) {
	return ses.resolveTargetReserved(srcPath, dir, baseName, nil)
}

// resolveTargetReserved is resolveTarget with an extra check: a free candidate
// name for which reserved(candidate) reports true is skipped as if taken. Used
// when a file must move together with companion files whose names derive from
// its own (e.g. exiftool's "<name>_original" backup).
func (ses *session) resolveTargetReserved(srcPath, dir, baseName string, reserved func(candidate string) (bool, error)) (finalPath string, alreadyPresent, sameFile bool, err error) {
	ext := filepath.Ext(baseName)
	stem := strings.TrimSuffix(baseName, ext)
	candidate := filepath.Join(dir, baseName)

	srcInfo, err := os.Stat(ses.realPath(srcPath))
	if err != nil {
		return "", false, false, err
	}
	srcHash := ""

	for counter := 1; counter <= 1000; counter++ {
		// Lstat: a link that has the name is not a copy of the photo.
		info, statErr := ses.lstatPlanned(candidate)
		if errors.Is(statErr, fs.ErrNotExist) {
			if reserved == nil {
				return candidate, false, false, nil
			}
			taken, rErr := reserved(candidate)
			if rErr != nil {
				return "", false, false, rErr
			}
			if !taken {
				return candidate, false, false, nil
			}
			candidate = filepath.Join(dir, fmt.Sprintf("%s-%d%s", stem, counter, ext))
			continue
		}
		if statErr != nil {
			return "", false, false, statErr
		}
		if os.SameFile(srcInfo, info) {
			return candidate, false, true, nil
		}
		if info.Mode().IsRegular() && info.Size() == srcInfo.Size() {
			if srcHash == "" {
				if srcHash, err = ses.calculateFileHash(srcPath); err != nil {
					return "", false, false, err
				}
			}
			if existing, hErr := ses.calculateFileHash(candidate); hErr == nil && existing == srcHash {
				return candidate, true, false, nil
			}
		}
		candidate = filepath.Join(dir, fmt.Sprintf("%s-%d%s", stem, counter, ext))
	}
	return "", false, false, fmt.Errorf("too many duplicate filenames for %s", baseName)
}

// resolveTargetPath is resolveTarget for callers that only need "skip or
// place": a same-file match is reported as alreadyPresent, which those callers
// treat as "skip" (never as "delete the source").
func (ses *session) resolveTargetPath(srcPath, dir, baseName string) (finalPath string, alreadyPresent bool, err error) {
	finalPath, present, same, err := ses.resolveTarget(srcPath, dir, baseName)
	return finalPath, present || same, err
}

// placeFile moves srcPath into dir as baseName (or the next free -N name). It
// only removes srcPath (to the Trash, see discardFiles) when a *different* file
// with identical content is already at the target, and never overwrites an
// existing file. Its edit files go with it (sidecars.go); if one can't, that
// is an error although srcPath has moved. In dry-run mode it reports what would happen without touching the filesystem.
func (ses *session) placeFile(srcPath, dir, baseName string, dryRun bool) (string, placeOutcome, error) {
	for {
		finalPath, outcome, err := ses.tryPlaceFile(srcPath, dir, baseName, dryRun)
		if !errors.Is(err, fs.ErrExist) {
			return finalPath, outcome, err
		}
		// Another program took the name in the meantime: pick the next one.
	}
}

func (ses *session) tryPlaceFile(srcPath, dir, baseName string, dryRun bool) (string, placeOutcome, error) {
	edits, err := ses.claimSidecars(srcPath)
	if err != nil {
		return "", placeMoved, err
	}
	finalPath, present, same, err := ses.resolveTargetReserved(srcPath, dir, baseName, func(name string) (bool, error) { return edits.nameTaken(ses, name) })
	if err != nil {
		edits.release(ses)
		return "", placeMoved, err
	}
	if same {
		edits.release(ses)
		return finalPath, placeInPlace, nil
	}
	if present {
		if !dryRun {
			// The copy in the library stays; the redundant source goes to the
			// Trash like every other duplicate.
			if err := ses.discardFiles(ses.discardRoot(srcPath), []string{srcPath})[0]; err != nil {
				edits.release(ses)
				return "", placeAlreadyPresent, fmt.Errorf("failed to remove already-organized source %s: %v", srcPath, err)
			}
		} else {
			ses.planRemoval(srcPath)
		}
		return finalPath, placeAlreadyPresent, edits.settle(ses, finalPath, dryRun)
	}
	if dryRun {
		ses.planMove(srcPath, finalPath)
		ses.recordPlaced(finalPath)
		return finalPath, placeMoved, edits.follow(ses, finalPath, true)
	}
	if err := ses.makeFolder(dir); err != nil {
		edits.release(ses)
		return "", placeMoved, fmt.Errorf("failed to create directory %s: %v", dir, err)
	}
	if err := ses.safeFileMove(srcPath, finalPath); err != nil {
		edits.release(ses)
		return "", placeMoved, err
	}
	ses.logChange(logMoved, srcPath, finalPath)
	ses.recordPlaced(finalPath)
	return finalPath, placeMoved, edits.follow(ses, finalPath, false)
}

// placedKey ignores case: a folder may exist as "Spain" and be recorded as
// "spain" on a disk that treats the two as one.
func placedKey(path string) string { return strings.ToLower(path) }

func (ses *session) recordPlaced(path string) {
	ses.placedFiles.Lock()
	ses.placedFiles.m[placedKey(path)] = true
	ses.placedFiles.Unlock()
}

// takePlacedFiles returns a check for whether this run put a file at a path,
// and clears the record.
func (ses *session) takePlacedFiles() (placed func(path string) bool) {
	ses.placedFiles.Lock()
	defer ses.placedFiles.Unlock()
	m := ses.placedFiles.m
	ses.placedFiles.m = map[string]bool{}
	return func(path string) bool { return m[placedKey(path)] }
}

// osRename is os.Rename. A variable so tests can act as if src and dst were on
// different drives.
var osRename = os.Rename

// renameNoReplace renames src to dst, failing with fs.ErrExist if dst exists.
// os.Rename replaces an existing file, so the name is first taken with an empty
// file, which only one program can create, and that is what gets replaced.
func renameNoReplace(src, dst string) error {
	f, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("refusing to overwrite existing file %s: %w", dst, fs.ErrExist)
	}
	if err != nil {
		return err
	}
	f.Close()
	if err := osRename(src, dst); err != nil {
		os.Remove(dst)
		return err
	}
	return nil
}

// safeFileMove moves sourcePath to destPath without ever overwriting an
// existing file. Same-volume moves are a rename; cross-volume moves fall back to
// an atomic copy (temp file + fsync + rename) followed by deleting the source,
// once the copy is sure to survive a power cut or the drive being unplugged.
func (ses *session) safeFileMove(sourcePath, destPath string) error {
	err := renameNoReplace(sourcePath, destPath)
	if err == nil || errors.Is(err, fs.ErrExist) {
		return err
	}
	// Fall back to copy+delete for cross-device moves (EXDEV) and for the
	// other errnos some network/FUSE filesystems return for cross-share
	// renames. Errors that a copy cannot fix are reported as-is.
	if isPermissionError(err) {
		return &PermissionError{Path: sourcePath, Operation: "move", Err: err}
	}
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("failed to move %s to %s: %v", sourcePath, destPath, err)
	}
	if err := copyFileAtomic(sourcePath, destPath); err != nil {
		return err
	}
	if err := ses.flushFolders(filepath.Dir(destPath)); err != nil {
		return fmt.Errorf("copied to %s, but kept the original because the copy may not be safely on the drive yet: %w", destPath, err)
	}
	if err := os.Remove(sourcePath); err != nil {
		if isPermissionError(err) {
			return &PermissionError{Path: sourcePath, Operation: "delete", Err: err}
		}
		return fmt.Errorf("copied to %s but failed to remove source: %v", destPath, err)
	}
	return nil
}

// makeFolder is os.MkdirAll for folders that photos are moved into. It
// remembers the ones it creates for flushFolders.
func (ses *session) makeFolder(dir string) error {
	// Held throughout, so that no other worker can find a folder that exists
	// but isn't recorded yet.
	ses.newFolders.Lock()
	defer ses.newFolders.Unlock()
	for p := filepath.Clean(dir); ; p = filepath.Dir(p) {
		if _, err := os.Lstat(p); !errors.Is(err, fs.ErrNotExist) || p == filepath.Dir(p) {
			break
		}
		ses.newFolders.m[p] = true
	}
	return os.MkdirAll(dir, 0755)
}

// flushFolders makes sure the names in dir, and dir itself if this run created
// it, are on the drive. Syncing a file saves its contents but not its name.
func (ses *session) flushFolders(dir string) error {
	if err := syncDir(dir); err != nil {
		return err
	}
	for p := filepath.Clean(dir); p != filepath.Dir(p); p = filepath.Dir(p) {
		ses.newFolders.Lock()
		isNew := ses.newFolders.m[p]
		ses.newFolders.Unlock()
		if !isNew {
			continue
		}
		if err := syncDir(filepath.Dir(p)); err != nil {
			return err
		}
		ses.newFolders.Lock()
		delete(ses.newFolders.m, p)
		ses.newFolders.Unlock()
	}
	return nil
}

// syncDir writes a folder's entries to the drive. Some network and other drives
// can't do that for a folder, which is not an error. A variable so tests can
// make it fail.
var syncDir = func(dir string) error {
	if runtime.GOOS == "windows" {
		return nil // folders can't be synced there
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	err = d.Sync()
	if errors.Is(err, errors.ErrUnsupported) || errors.Is(err, syscall.EINVAL) || errors.Is(err, syscall.ENOTTY) {
		return nil
	}
	return err
}

// copyFileAtomic copies src to dst via a temp file in dst's directory, fsyncs
// it, preserves mode, mtime and extended attributes, and renames it into
// place. dst is never left partially written and an existing dst is never
// overwritten.
func copyFileAtomic(src, dst string) (err error) {
	in, err := os.Open(src)
	if err != nil {
		if isPermissionError(err) {
			return &PermissionError{Path: src, Operation: "read", Err: err}
		}
		return fmt.Errorf("failed to open source file: %v", err)
	}
	defer in.Close()

	srcInfo, err := in.Stat()
	if err != nil {
		return fmt.Errorf("failed to stat source file: %v", err)
	}

	tmp, err := os.CreateTemp(filepath.Dir(dst), partialPrefix+"*"+partialSuffix)
	if err != nil {
		if isPermissionError(err) {
			return &PermissionError{Path: filepath.Dir(dst), Operation: "create", Err: err}
		}
		return fmt.Errorf("failed to create temp file: %v", err)
	}
	tmpPath := tmp.Name()
	defer func() {
		if err != nil {
			tmp.Close()
			os.Remove(tmpPath)
		}
	}()

	if _, err = io.Copy(tmp, in); err != nil {
		return fmt.Errorf("failed to copy file data: %v", err)
	}
	if err = tmp.Sync(); err != nil {
		return fmt.Errorf("failed to sync %s: %v", dst, err)
	}
	if err = tmp.Close(); err != nil {
		return fmt.Errorf("failed to close %s: %v", dst, err)
	}
	if lost := copyXattrs(src, tmpPath); len(lost) > 0 {
		outf("⚠️  %s: some file details, such as Finder comments or tags, couldn't be copied (%s)\n", filepath.Base(src), strings.Join(lost, ", "))
	}
	if err = os.Chmod(tmpPath, srcInfo.Mode().Perm()); err != nil {
		return fmt.Errorf("failed to set permissions on %s: %v", dst, err)
	}
	_ = os.Chtimes(tmpPath, srcInfo.ModTime(), srcInfo.ModTime())

	if err = renameNoReplace(tmpPath, dst); err != nil {
		return fmt.Errorf("failed to finalize %s: %w", dst, err)
	}
	return nil
}

// fileFailures aggregates per-file errors from a pass so one bad file does not
// abort the rest of the run. Passes return it (as an error) after processing
// everything they can.
type fileFailures struct {
	pass   string
	errors map[string]error
}

func newFileFailures(pass string) *fileFailures {
	return &fileFailures{pass: pass, errors: make(map[string]error)}
}

func (f *fileFailures) add(path string, err error) {
	f.errors[path] = err
	outf("❌ %s: %v\n", filepath.Base(path), err)
}

// errOrNil returns f as an error if anything failed, else nil.
func (f *fileFailures) errOrNil() error {
	if f == nil || len(f.errors) == 0 {
		return nil
	}
	return f
}

func (f *fileFailures) Error() string {
	paths := make([]string, 0, len(f.errors))
	for p := range f.errors {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	var b strings.Builder
	fmt.Fprintf(&b, "%s: %d file(s) failed", f.pass, len(f.errors))
	for _, p := range paths {
		fmt.Fprintf(&b, "\n  - %s: %v", p, f.errors[p])
	}
	return b.String()
}

// interrupted is set by the process-wide signal handler on the first Ctrl+C
// while a graceful section is active (see enterGraceful). Code inside such a
// section checks it between files and stops cleanly; destructive phases
// (dedupe deletion, directory cleanup) check it before every deletion.
var interrupted atomic.Bool

// gracefulDepth counts active graceful sections. Outside them, Ctrl+C
// terminates immediately (the normal CLI behaviour), so commands that do not
// poll `interrupted` can never keep running after the user asked them to stop.
var gracefulDepth atomic.Int32

// errInterrupted is returned by passes that stopped because of Ctrl+C.
var errInterrupted = errors.New("interrupted by user")

// enterGraceful marks the start of code that honours `interrupted`; the
// returned func ends the section. Sections may nest.
func enterGraceful() (exit func()) {
	gracefulDepth.Add(1)
	return func() { gracefulDepth.Add(-1) }
}

// stopRequested reports whether the user pressed Ctrl+C.
func stopRequested() bool { return interrupted.Load() }

// sleepUnlessStopped waits for d, or less if the user presses Ctrl+C, and
// reports whether it waited in full.
func sleepUnlessStopped(d time.Duration) bool {
	for end := time.Now().Add(d); time.Now().Before(end); time.Sleep(min(100*time.Millisecond, time.Until(end))) {
		if stopRequested() {
			return false
		}
	}
	return !stopRequested()
}

func installInterruptHandler() {
	ch := make(chan os.Signal, 2)
	signal.Notify(ch, os.Interrupt, syscall.SIGTERM)
	go func() {
		for range ch {
			if gracefulDepth.Load() == 0 {
				outln("\n🛑 Aborted.")
				os.Exit(130)
			}
			if !interrupted.Swap(true) {
				outln("\n🛑 Interrupt received — finishing the current file, then stopping (nothing further will be deleted). Press Ctrl+C again to abort immediately.")
				continue
			}
			outln("\n🛑 Aborted.")
			os.Exit(130)
		}
	}()
}

// clampWorkers bounds a user-supplied worker count to 1..maxWorkers.
func clampWorkers(n int) int {
	if n < 1 {
		return 1
	}
	if n > maxWorkers {
		return maxWorkers
	}
	return n
}

// requireExiftool fails fast when exiftool is missing or doesn't run. Without it
// no photo's GPS or date can be read.
func requireExiftool() error {
	if _, err := exec.LookPath("exiftool"); err != nil {
		return fmt.Errorf("exiftool is required but was not found on PATH (macOS: `brew install exiftool`)")
	}
	if out, err := toolCombinedOutput(toolLimit, "exiftool", "-ver"); err != nil {
		return fmt.Errorf("exiftool is installed but doesn't run (%v): %s", err, firstLine(out))
	}
	return nil
}

// cliPathArg makes a file path safe to pass as a positional argument to an
// external tool: a leading '-' would otherwise be parsed as an option.
func cliPathArg(p string) string {
	if strings.HasPrefix(p, "-") {
		return "." + string(filepath.Separator) + p
	}
	return p
}
