package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// managedExtensions are macOS packages and catalogues: folders that Finder
// shows as one file and that belong to another app. Taking a photo out of one
// breaks it (an Apple Photos library loses its original), so nothing in this
// tool looks inside them.
var managedExtensions = map[string]bool{
	".photoslibrary": true, ".photolibrary": true, ".aplibrary": true,
	".migratedphotolibrary": true, ".migratedaplibrary": true,
	".photoboothlibrary": true, ".imovielibrary": true, ".imovieproject": true,
	".fcpbundle": true, ".fcpproject": true, ".tvlibrary": true, ".theater": true,
	".musiclibrary": true, ".lrdata": true, ".lrlibrary": true, ".cocatalog": true,
	".cosessiondb": true, ".dvdmedia": true, ".app": true, ".bundle": true,
	".sparsebundle": true,
}

// managedNames are folders of the same kind that have no extension, and
// system folders that don't start with a dot. Lower-case.
var managedNames = map[string]bool{
	"photo booth library": true, "iphoto library": true, "aperture library": true,
	"$recycle.bin": true, "system volume information": true, "lost+found": true,
}

// isManagedFolder reports whether a folder of this name belongs to another app.
func isManagedFolder(name string) bool {
	name = strings.ToLower(name)
	return managedExtensions[filepath.Ext(name)] || managedNames[name]
}

// isOffLimitsDir reports whether walks stay out of a folder of this name:
// managed folders, and hidden ones (.Trashes, .git, this tool's own trash
// folder).
func isOffLimitsDir(name string) bool {
	return strings.HasPrefix(name, ".") || isManagedFolder(name)
}

// underOffLimitsDir reports whether a folder between root and path is off
// limits. For lists of files that didn't come from walkFiles.
func underOffLimitsDir(path, root string) bool {
	rel, err := filepath.Rel(root, filepath.Dir(path))
	if err != nil {
		return true
	}
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		if part != "." && part != ".." && isOffLimitsDir(part) {
			return true
		}
	}
	return false
}

// refuseManagedFolder fails if path is, or is inside, a folder that belongs to
// another app. For folders whose files a command would move or remove.
func refuseManagedFolder(path string) error {
	for dir := absPath(path); ; dir = filepath.Dir(dir) {
		if isManagedFolder(filepath.Base(dir)) {
			return fmt.Errorf("%s belongs to another app, and changing files inside it would damage it; export the photos from that app to an ordinary folder first", dir)
		}
		if dir == filepath.Dir(dir) {
			return nil
		}
	}
}

// walkReport is what walkFiles left out.
type walkReport struct {
	managed    []string // folders belonging to other apps
	links      int      // symbolic links
	unreadable *fileFailures
}

// print tells the user about anything skipped that they may have expected to
// be included. Unreadable folders have already been reported.
func (r *walkReport) print() {
	for _, p := range r.managed {
		outf("⏭️  Skipped %s: it belongs to another app\n", p)
	}
	if r.links > 0 {
		outf("⏭️  Skipped %d symbolic link(s)\n", r.links)
	}
}

// walkFiles calls visit for every regular file under root, in lexical order.
// Every command finds its files through it, so they all stay out of the same
// places:
//   - symbolic links, whose target may be outside the folder the user named;
//   - hidden folders and folders managed by other apps (isOffLimitsDir);
//   - folders for which skipDir (optional) returns true.
//
// A subfolder that can't be read is reported and recorded in the walkReport,
// and the walk goes on. An error from visit, or an unreadable root, ends it.
func (ses *session) walkFiles(root string, skipDir func(path string) bool, visit func(path string, info os.FileInfo) error) (*walkReport, error) {
	if ses.sortPlan != nil {
		return ses.walkPlanned(root, skipDir, visit)
	}
	return walkDisk(root, skipDir, visit)
}

// walkPlanned is walkFiles over the folder as sortPlan leaves it.
func (ses *session) walkPlanned(root string, skipDir func(path string) bool, visit func(path string, info os.FileInfo) error) (*walkReport, error) {
	files := ses.sortPlan.under(root, skipDir)
	report := &walkReport{unreadable: newFileFailures("unreadable folders")}
	_, err := os.Lstat(root)
	toBeCreated := errors.Is(err, fs.ErrNotExist) && len(ses.sortPlan.under(root, nil)) > 0
	if !toBeCreated {
		report, err = walkDisk(root, skipDir, func(path string, _ os.FileInfo) error {
			if !ses.sortPlan.isGone(path) {
				files = append(files, path)
			}
			return nil
		})
		if err != nil {
			return report, err
		}
	}
	slices.SortFunc(files, comparePaths)
	for _, path := range files {
		info, err := ses.lstatPlanned(path)
		if err != nil {
			continue // removed since its folder was listed
		}
		if err := visit(path, info); err != nil {
			return report, err
		}
	}
	return report, nil
}

func walkDisk(root string, skipDir func(path string) bool, visit func(path string, info os.FileInfo) error) (*walkReport, error) {
	report := &walkReport{unreadable: newFileFailures("unreadable folders")}
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			if path == root {
				return err
			}
			if errors.Is(err, fs.ErrNotExist) {
				return nil // removed since its folder was listed
			}
			report.unreadable.add(path, fmt.Errorf("skipped, can't be read: %w", err))
			return nil
		}
		if entry.IsDir() {
			switch {
			case path == root:
				return nil
			case isManagedFolder(entry.Name()):
				report.managed = append(report.managed, path)
				return filepath.SkipDir
			case isOffLimitsDir(entry.Name()), skipDir != nil && skipDir(path):
				return filepath.SkipDir
			}
			return nil
		}
		if entry.Type()&fs.ModeSymlink != 0 {
			report.links++
		}
		if !entry.Type().IsRegular() {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return nil // removed since its folder was listed
		}
		return visit(path, info)
	})
	return report, err
}

// isStagingDir reports whether path is a NO-GPS staging folder. Used as a
// walkFiles skipDir over a library, so staged files are never mistaken for
// organized ones.
func isStagingDir(path string) bool { return filepath.Base(path) == noGPSDirName }

// mediaFilesUnder lists the media files in dir, in the order the passes visit
// them.
func (ses *session) mediaFilesUnder(dir string, skipDir func(path string) bool) ([]string, *walkReport, error) {
	var files []string
	report, err := ses.walkFiles(dir, skipDir, func(path string, _ os.FileInfo) error {
		if stopRequested() {
			return errInterrupted
		}
		if ses.isMediaFile(path) {
			files = append(files, path)
		}
		return nil
	})
	return files, report, err
}

// joinFailures combines earlier per-file failures with a pass's own result. A result
// that isn't a per-file failure (such as an interrupt) is returned alone, so
// it still stops the run.
func joinFailures(earlier, err error) error {
	var ff *fileFailures
	if err != nil && !errors.As(err, &ff) {
		return err
	}
	return errors.Join(earlier, err)
}
