package main

import (
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// undo puts files back using the log that every command keeps (runlog.go). It
// first works out, for each file, where it is now and where it started, and
// then moves it there in one step. It never overwrites a file, and leaves alone
// any that changed since the log was written.

// undoneSuffix ends the name of a log that has been undone, so that the next
// undo takes the one before it.
const undoneSuffix = ".undone"

// runLog is a log read back from its file.
type runLog struct {
	path         string
	command      string
	when         string
	source, root string
	lines        []logLine
}

type logLine struct {
	action, from, to string
	size             int64 // -1 if unknown
	modified         time.Time
}

// undoItem is one file to put back.
type undoItem struct {
	now, origin string
	size        int64 // -1 if unknown
	modified    time.Time
	isBackup    bool      // exiftool's copy of the original; its size isn't logged
	gone        string    // why it can't be put back, or ""
	replaces    *undoItem // the edited photo that this original takes the place of
	replaced    bool      // it is the edited photo, handled with its original
}

// newestLog returns the latest log in a library that hasn't been undone.
func newestLog(library string) (string, error) {
	dir := filepath.Join(library, logDirName)
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	newest, newestTime, newestModified := "", time.Time{}, time.Time{}
	for _, e := range entries {
		info, err := e.Info()
		if err != nil || !info.Mode().IsRegular() || filepath.Ext(e.Name()) != ".csv" {
			continue
		}
		path := filepath.Join(dir, e.Name())
		started := logStart(path)
		if started.IsZero() {
			started = info.ModTime()
		}
		// Two commands can start in the same second.
		if c := started.Compare(newestTime); newest == "" || c > 0 || c == 0 && info.ModTime().After(newestModified) {
			newest, newestTime, newestModified = path, started, info.ModTime()
		}
	}
	if newest == "" {
		return "", fmt.Errorf("nothing to undo in %s", library)
	}
	return newest, nil
}

// logStart returns when the command that wrote a log started, or zero if the log
// doesn't say. The file's own time can change when a library is copied.
func logStart(path string) time.Time {
	f, err := os.Open(path)
	if err != nil {
		return time.Time{}
	}
	defer f.Close()
	r := csv.NewReader(f)
	for range 2 { // the column names, then the first line
		rec, err := r.Read()
		if err != nil {
			break
		}
		if len(rec) > 1 && rec[1] == logStarted {
			started, _ := time.Parse(time.RFC3339, rec[0])
			return started
		}
	}
	return time.Time{}
}

// readRunLog reads a log kept in library. Libraries get shared and copied, so
// the log isn't trusted: every path must be inside the library or the one
// source folder it names, which the user is shown. Only photos, videos
// and their edit files may be in that other folder, so that a planted log can't
// put settings or scripts in someone's home folder.
func (ses *session) readRunLog(path, library string) (*runLog, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	r := csv.NewReader(f)
	r.FieldsPerRecord = len(logHeader)
	log := &runLog{path: path, command: strings.TrimSuffix(filepath.Base(path), ".csv")}
	if stamp := len("2006-01-02-150405-"); len(log.command) > stamp {
		log.command = log.command[stamp:]
	}
	for n := 0; ; n++ {
		rec, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			// A power cut can damage the end. What the missing lines did is
			// noticed later, because those files aren't where the log says.
			outf("⚠️  The log is damaged (%v); using the part before that\n", err)
			break
		}
		if n == 0 {
			continue // column names
		}
		line := logLine{action: rec[1], from: rec[2], to: rec[3], size: -1}
		if size, err := strconv.ParseInt(rec[4], 10, 64); err == nil {
			line.size = size
			line.modified, _ = time.Parse(time.RFC3339Nano, rec[5])
		}
		if n == 1 {
			if line.action != logStarted || !filepath.IsAbs(line.from) || !filepath.IsAbs(line.to) {
				return nil, fmt.Errorf("%s is not a log of changes", path)
			}
			if absPath(line.to) != absPath(library) {
				return nil, fmt.Errorf("the library was at %s when this was logged; move it back there to undo", line.to)
			}
			log.when, log.source, log.root = rec[0], line.from, line.to
			continue
		}
		for _, p := range []string{line.from, line.to} {
			if p != "" && (!filepath.IsAbs(p) || !log.covers(ses, p)) {
				return nil, fmt.Errorf("the log names a file outside the folders it is for: %q", p)
			}
		}
		if !log.plausible(line) {
			return nil, fmt.Errorf("the log has a change that no command makes: %s %q to %q", line.action, line.from, line.to)
		}
		if line.from == "" {
			return nil, fmt.Errorf("%s is not a log of changes", path)
		}
		log.lines = append(log.lines, line)
	}
	if log.root == "" {
		return nil, fmt.Errorf("%s is empty", path)
	}
	return log, nil
}

// covers reports whether p is inside the log's folders. A link in p's last
// part isn't followed: it is the link that would be moved.
func (l *runLog) covers(ses *session, p string) bool {
	dir := filepath.Dir(p)
	return isWithin(dir, l.root) ||
		isWithin(dir, l.source) && (ses.isMediaFile(strings.TrimSuffix(p, exiftoolBackupSuffix)) || isSidecarFile(p))
}

// plausible reports whether a command could have made this change. Commands put
// files in the library or, for a mirror's copies, in the mirror's trash folder.
// Undoing anything else would let a planted log move someone's photos about, for
// example into a shared folder.
func (l *runLog) plausible(line logLine) bool {
	inLibrary := func(p string) bool { return isWithin(filepath.Dir(p), l.root) }
	switch {
	case line.action == logEdited:
		return inLibrary(line.from) && (line.to == "" || inLibrary(line.to))
	case line.to == "" || inLibrary(line.to):
		return true
	default:
		return line.action == logTrashed && !inLibrary(line.from) && isWithin(filepath.Dir(line.to), trashFolder(l.source))
	}
}

// planUndo follows the log backwards from where each file ended up to where it
// started. A file that moved several times becomes one item.
func planUndo(lines []logLine) []*undoItem {
	var items []*undoItem
	at := map[string]*undoItem{} // where each file was at this point in the log
	take := func(p string, l logLine) *undoItem {
		if it, ok := at[p]; ok {
			delete(at, p)
			return it
		}
		it := &undoItem{now: p, size: l.size, modified: l.modified}
		items = append(items, it)
		return it
	}
	put := func(p string, it *undoItem) {
		it.origin = p
		at[p] = it
	}
	for i := len(lines) - 1; i >= 0; i-- {
		l := lines[i]
		switch {
		case l.action == logDeleted:
			items = append(items, &undoItem{now: l.from, gone: "was deleted permanently"})
			put(l.from, items[len(items)-1])
		case l.action == logTrashed && l.to == "":
			items = append(items, &undoItem{now: l.from, gone: "is in the Trash"})
			put(l.from, items[len(items)-1])
		case l.action == logEdited && l.to == "":
			it := take(l.from, l)
			it.gone = "had its dates changed, and there is no copy from before that"
			put(l.from, it)
		case l.action == logEdited:
			photo := take(l.from, l)
			photo.replaced = true
			original := take(l.to, logLine{size: -1})
			original.isBackup = original.size < 0
			original.replaces = photo
			put(l.from, original)
		case l.to != "":
			put(l.from, take(l.to, l))
		}
	}
	var plan []*undoItem
	for i := len(items) - 1; i >= 0; i-- { // back to the order of the log
		if it := items[i]; !it.replaced && (it.gone != "" || it.now != it.origin) {
			plan = append(plan, it)
		}
	}
	return plan
}

// errChangedSince means a file is not as the log left it, so undo leaves it.
var errChangedSince = errors.New("it changed since then")

// check returns whether the file still is as the log left it. done means it is
// already back, from an undo that was interrupted. An error other than
// errChangedSince and fs.ErrNotExist means that it couldn't look.
func (it *undoItem) check() (done bool, err error) {
	matches := func(p string) (exists, same bool, err error) {
		info, err := os.Lstat(p)
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
			return false, false, nil
		}
		if err != nil {
			return false, false, err
		}
		return true, info.Mode().IsRegular() && (it.isBackup ||
			info.Size() == it.size && info.ModTime().Sub(it.modified).Abs() < mtimeTolerance), nil
	}
	photoThere := false
	if it.replaces != nil {
		_, err := it.replaces.check()
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return false, err
		}
		photoThere = err == nil
	}
	switch exists, same, err := matches(it.now); {
	case err != nil:
		return false, err
	case same:
		return false, nil
	case exists:
		return false, errChangedSince
	}
	if it.origin != "" && !photoThere {
		_, same, err := matches(it.origin)
		if err != nil {
			return false, err
		}
		if same {
			return true, nil
		}
	}
	return false, fmt.Errorf("it is no longer there: %w", fs.ErrNotExist)
}

// putBack moves the file to where it started.
func (it *undoItem) putBack(ses *session, root string) error {
	if err := ses.makeFolder(filepath.Dir(it.origin)); err != nil {
		return err
	}
	if p := it.replaces; p != nil {
		if _, err := os.Lstat(p.now); err == nil {
			if err := ses.discardFiles(root, []string{p.now})[0]; err != nil {
				return err
			}
		}
	}
	return ses.safeFileMove(it.now, it.origin)
}

// removeEmptiedFolders removes the folders that undoing left empty, up to but
// not including root.
func removeEmptiedFolders(root string, dirs map[string]bool) {
	for dir := range dirs {
		for d := dir; d != root && isWithin(d, root); d = filepath.Dir(d) {
			if empty, err := isDirectoryEmpty(d); err != nil && !errors.Is(err, fs.ErrNotExist) || err == nil && (!empty || removeEmptyDirectory(d) != nil) {
				break
			}
		}
	}
}

// runUndo undoes a log. confirm is asked first, unless nil.
func (ses *session) runUndo(log *runLog, preview bool, confirm func() bool) error {
	plan := planUndo(log.lines)
	var back, gone []*undoItem
	for _, it := range plan {
		if it.gone != "" {
			gone = append(gone, it)
		} else {
			back = append(back, it)
		}
	}
	outf("↩️  Undo '%s' from %s\n", log.command, log.when)
	outf("   Library: %s\n", log.root)
	if log.source != log.root {
		outf("   Other folder: %s\n", log.source)
	}
	outf("   %s file(s) to put back\n", formatNumber(len(back)))
	if len(gone) > 0 {
		outf("   %s file(s) this can't put back; they are listed at the end\n", formatNumber(len(gone)))
	}
	if !preview && confirm != nil && !confirm() {
		return errCancelled
	}

	failures := newFileFailures("undo")
	emptied := map[string]bool{}
	restored := 0
	retry := false // the drive or permissions got in the way, not a later change
	defer enterGraceful()()
	// A file may have to wait for another to leave its old place, so go round
	// again for as long as that helps.
	for waiting := back; len(waiting) > 0; {
		occupied := map[string]bool{}
		for _, it := range waiting {
			occupied[it.now] = true
			if it.replaces != nil {
				occupied[it.replaces.now] = true
			}
		}
		var later []*undoItem
		for _, it := range waiting {
			if stopRequested() {
				outf("🛑 Stopped after putting back %d file(s). Run undo again to carry on.\n", restored)
				return errInterrupted
			}
			own := it.replaces != nil && it.replaces.now == it.origin
			if occupied[it.origin] && !own {
				later = append(later, it)
				continue
			}
			done, err := it.check()
			retry = retry || err != nil && !errors.Is(err, errChangedSince) && !errors.Is(err, fs.ErrNotExist)
			if err == nil && !done {
				if preview {
					outf("   %s → %s\n", it.now, it.origin)
				} else {
					err = it.putBack(ses, log.root)
					retry = retry || err != nil && !errors.Is(err, fs.ErrExist)
				}
			}
			delete(occupied, it.now)
			if it.replaces != nil && err == nil {
				delete(occupied, it.replaces.now)
			}
			if err != nil {
				failures.add(it.now, fmt.Errorf("left where it is: %w", err))
				continue
			}
			restored++
			emptied[filepath.Dir(it.now)] = true
		}
		if len(later) == len(waiting) {
			for _, it := range later {
				failures.add(it.now, fmt.Errorf("left where it is: another file is using its old name %s", it.origin))
			}
			break
		}
		waiting = later
	}

	if len(gone) > 0 {
		outf("\nℹ️  These can't be put back by undo:\n")
		for _, it := range gone {
			outf("   %s %s; it was in %s\n", filepath.Base(it.origin), it.gone, filepath.Dir(it.origin))
		}
	}
	if preview {
		outf("\n🔍 Preview: %d file(s) would be put back; nothing was changed.\n", restored)
		return failures.errOrNil()
	}
	removeEmptiedFolders(log.root, emptied)
	outf("\n✅ Put back %d of %d file(s)\n", restored, len(back))
	if retry {
		outln("   Some files couldn't be read or moved. Once that is fixed, run undo again to put back the rest.")
	} else if !strings.HasSuffix(log.path, undoneSuffix) {
		if err := renameNoReplace(log.path, log.path+undoneSuffix); err != nil {
			outf("⚠️  Can't mark the log as undone: %v\n", err)
		}
	}
	return failures.errOrNil()
}

func (ses *session) runUndoCmd(args []string) error {
	fs := ses.newFlagSet("undo", "<library>",
		"Put files back where they were before the last command that changed <library>.",
		`Works for sort, dedupe, fix-dates and convert. Run it again to undo the command
before that. Files that changed since then are left where they are, and nothing
is overwritten. Files in the macOS Trash are listed, for you to put back with
Finder. JPEGs that convert made are not removed.

<library> is the folder that was sorted into, deduplicated and so on.`)
	var preview, yes bool
	addPreview(fs, &preview, "move nothing")
	addYes(fs, &yes, "don't ask for confirmation")
	pos, help, err := parseOrHelp(fs, args, 1)
	if help || err != nil {
		return err
	}
	return ses.undoLast(pos[0], preview, yes)
}

func (ses *session) undoLast(library string, preview, yes bool) error {
	if err := requireDir("Library", library); err != nil {
		return err
	}
	library = absPath(library)
	if err := refuseManagedFolder(library); err != nil {
		return err
	}
	path, err := newestLog(library)
	if err != nil {
		return err
	}
	log, err := ses.readRunLog(path, library)
	if err != nil {
		return err
	}
	if err := requireDir("The folder the files came from", log.source); err != nil {
		return fmt.Errorf("%w (is its drive connected?)", err)
	}
	if err := refuseManagedFolder(log.source); err != nil {
		return err
	}
	if !preview {
		release, err := lockFolders(log.source, log.root)
		if err != nil {
			return err
		}
		defer release()
	}
	var confirm func() bool
	if !yes {
		confirm = func() bool { return askYesNo(ses.stdin, "\nPut them back?", false) }
	}
	return ses.runUndo(log, preview, confirm)
}
