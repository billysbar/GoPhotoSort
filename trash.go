package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// Files the tool removes (duplicates, JPG conversions of a HEIC, stale mirror
// copies) are not deleted outright. They go to:
//   - the macOS Trash, through the `trash` tool macOS 15+ ships, so Finder's
//     "Put Back" works and files on external drives use that drive's Trash;
//   - otherwise (Linux, older macOS) a trash folder inside the folder the
//     command works on: <root>/.gophoto-trash/<timestamp>/<relative path>;
//   - or nowhere, with --permanent: deleted immediately.

// trashDirName is the fallback trash folder. Walks skip it, like all hidden folders,
// so trashed files are never sorted, converted or deduplicated again.
const trashDirName = ".gophoto-trash"

// macTrashCommand is the path of macOS's trash tool, or "" when the trash
// folder is used instead. A variable so tests can force either route.
var macTrashCommand = findMacTrash()

func findMacTrash() string {
	if runtime.GOOS != "darwin" {
		return ""
	}
	const p = "/usr/bin/trash" // macOS 15 and later
	if info, err := os.Stat(p); err == nil && info.Mode().IsRegular() {
		return p
	}
	return ""
}

// discardBatch is how many files one trash-tool run handles. One run per file
// costs ~25 ms; batching makes large dedupes an order of magnitude faster
// while still checking for Ctrl+C between batches.
const discardBatch = 200

// discardFiles removes every path the way described above. root is the folder
// the command works on; it decides where the fallback trash folder goes.
// The result holds one error per path: nil when the path is gone. If the user
// interrupts, the paths not yet reached get errInterrupted.
func (ses *session) discardFiles(root string, paths []string) []error {
	errs := make([]error, len(paths))
	stamp := time.Now().Format("2006-01-02-150405")
	for start := 0; start < len(paths); start += discardBatch {
		end := min(start+discardBatch, len(paths))
		if stopRequested() {
			for i := start; i < len(paths); i++ {
				errs[i] = errInterrupted
			}
			return errs
		}
		chunk, chunkErrs := paths[start:end], errs[start:end]
		switch {
		case ses.permanentDelete:
			for i, p := range chunk {
				if chunkErrs[i] = os.Remove(p); chunkErrs[i] == nil {
					ses.logChange(logDeleted, p, "")
				}
			}
		case macTrashCommand != "":
			trashWithCommand(chunk, chunkErrs)
			for i, p := range chunk {
				if chunkErrs[i] == nil {
					ses.logChange(logTrashed, p, "")
				}
			}
		default:
			for i, p := range chunk {
				chunkErrs[i] = ses.moveToTrashFolder(root, stamp, p)
			}
		}
	}
	return errs
}

// trashWithCommand runs the macOS trash tool on paths and records, per path,
// whether it is gone. The tool carries on past a bad path and exits non-zero,
// so success is decided by checking each path afterwards, not by exit status.
func trashWithCommand(paths []string, errs []error) {
	args := make([]string, 0, len(paths))
	idx := make([]int, 0, len(paths))
	for i, p := range paths {
		// A path that is already missing must not count as trashed.
		if _, err := os.Lstat(p); err != nil {
			errs[i] = err
			continue
		}
		args = append(args, absEntry(p)) // absolute, so no path can look like an option
		idx = append(idx, i)
	}
	if len(args) == 0 {
		return
	}
	out, runErr := toolCombinedOutput(toolBulkLimit, macTrashCommand, args...)
	var exitErr *exec.ExitError
	if runErr != nil && !errors.As(runErr, &exitErr) && !errors.Is(runErr, errToolTimeout) {
		for _, i := range idx {
			errs[i] = fmt.Errorf("could not run %s: %w", macTrashCommand, runErr)
		}
		return
	}
	for _, i := range idx {
		if _, err := os.Lstat(paths[i]); errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if errors.Is(runErr, errToolTimeout) {
			errs[i] = fmt.Errorf("could not move it to the Trash: %w", runErr)
			continue
		}
		errs[i] = fmt.Errorf("could not move it to the Trash (%s)", firstLine(out))
	}
}

// trashFolderMu serialises picking a free name in the trash folder, since
// sort's workers can discard files with the same name at the same time.
var trashFolderMu sync.Mutex

// moveToTrashFolder moves p to <root>/.gophoto-trash/<stamp>/<path of p
// relative to root> (just its name if p is outside root), adding -1, -2, ...
// when that name is taken. It never overwrites anything.
func (ses *session) moveToTrashFolder(root, stamp, p string) error {
	root, abs := absPath(root), absEntry(p)
	rel, err := filepath.Rel(root, abs)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		rel = filepath.Base(abs)
	}
	target := filepath.Join(trashFolder(root), stamp, rel)
	if err := ses.makeFolder(filepath.Dir(target)); err != nil {
		return err
	}
	trashFolderMu.Lock()
	defer trashFolderMu.Unlock()
	ext := filepath.Ext(target)
	stem := target[:len(target)-len(ext)]
	for n := 1; ; n++ {
		_, err := os.Lstat(target)
		if errors.Is(err, fs.ErrNotExist) {
			break
		}
		if err != nil {
			return err
		}
		target = fmt.Sprintf("%s-%d%s", stem, n, ext)
	}
	if err := ses.safeFileMove(abs, target); err != nil {
		return err
	}
	ses.logChange(logTrashed, abs, target)
	return nil
}

// discardRoot is where the fallback trash folder goes for a file sort
// removes: the library being sorted into, or else the file's own folder.
func (ses *session) discardRoot(p string) string {
	if ses.sortLibrary != "" {
		return ses.sortLibrary
	}
	return filepath.Dir(p)
}

func trashFolder(root string) string { return filepath.Join(absPath(root), trashDirName) }

// discardDestination says where discardFiles puts files, for messages:
// "moved to the Trash", "moved to /lib/.gophoto-trash" or
// "deleted permanently".
func (ses *session) discardDestination(root string) string {
	switch {
	case ses.permanentDelete:
		return "deleted permanently"
	case macTrashCommand != "":
		return "moved to the Trash"
	default:
		return "moved to " + trashFolder(root)
	}
}

// absEntry returns the absolute path of the directory entry p itself. Unlike
// absPath it does not follow p when p is a symbolic link: the thing to remove
// is the link, never the file it points to, which may be anywhere.
func absEntry(p string) string {
	return filepath.Join(absPath(filepath.Dir(p)), filepath.Base(p))
}

func firstLine(b []byte) string {
	for i, c := range b {
		if c == '\n' {
			return string(b[:i])
		}
	}
	if len(b) == 0 {
		return "no details"
	}
	return string(b)
}
