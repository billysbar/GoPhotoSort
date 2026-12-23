package main

import (
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
)

// `sort --preview` runs the same passes as a real sort. Each pass starts from
// what the one before it moved, so a preview keeps a plan of those moves. The
// functions that look at files (walkFiles, resolveTarget, readMediaMeta, …)
// see the folders as they would be by then, and nothing on disk changes.

// previewPlan is the moves and removals planned so far.
type previewPlan struct {
	mu sync.Mutex
	// planned holds the files that would be somewhere else, by planned path.
	planned map[string]plannedFile
	// gone holds the real paths whose file would have moved or been removed.
	gone map[string]bool
	// inDir holds the names of the planned files by the key of their folder.
	inDir map[string]map[string]bool
}

type plannedFile struct {
	path string // where it would be
	real string // where it is
}

// startPreviewPlan makes the file functions follow a new plan until stop.
func (ses *session) startPreviewPlan() (stop func()) {
	ses.sortPlan = &previewPlan{planned: map[string]plannedFile{}, gone: map[string]bool{}, inDir: map[string]map[string]bool{}}
	return func() {
		ses.onPreviewEnd()
		ses.sortPlan = nil
	}
}

// planKey ignores case where the usual file systems do.
func planKey(path string) string {
	path = filepath.Clean(path)
	if runtime.GOOS == "linux" {
		return path
	}
	return strings.ToLower(path)
}

// realPath returns where the file that would be at path is now.
func (ses *session) realPath(path string) string {
	if ses.sortPlan == nil {
		return path
	}
	ses.sortPlan.mu.Lock()
	defer ses.sortPlan.mu.Unlock()
	if f, ok := ses.sortPlan.planned[planKey(path)]; ok {
		return f.real
	}
	return path
}

// lstatPlanned is os.Lstat for a path that a plan may have changed.
func (ses *session) lstatPlanned(path string) (os.FileInfo, error) {
	if ses.sortPlan != nil {
		ses.sortPlan.mu.Lock()
		f, planned := ses.sortPlan.planned[planKey(path)]
		gone := ses.sortPlan.gone[planKey(path)]
		ses.sortPlan.mu.Unlock()
		if planned {
			return os.Lstat(f.real)
		}
		if gone {
			return nil, &fs.PathError{Op: "lstat", Path: path, Err: fs.ErrNotExist}
		}
	}
	return os.Lstat(path)
}

// planMove records that a preview would move src to dst.
func (ses *session) planMove(src, dst string) {
	if ses.sortPlan == nil {
		return
	}
	ses.sortPlan.mu.Lock()
	defer ses.sortPlan.mu.Unlock()
	ses.sortPlan.planned[planKey(dst)] = plannedFile{path: dst, real: ses.sortPlan.take(src)}
	dir := planKey(filepath.Dir(dst))
	if ses.sortPlan.inDir[dir] == nil {
		ses.sortPlan.inDir[dir] = map[string]bool{}
	}
	ses.sortPlan.inDir[dir][filepath.Base(dst)] = true
}

// planRemoval records that a preview would remove path.
func (ses *session) planRemoval(path string) {
	if ses.sortPlan == nil {
		return
	}
	ses.sortPlan.mu.Lock()
	defer ses.sortPlan.mu.Unlock()
	ses.sortPlan.take(path)
}

// take removes path from the plan and returns where its file really is. The
// caller holds mu.
func (p *previewPlan) take(path string) (real string) {
	if f, ok := p.planned[planKey(path)]; ok {
		delete(p.planned, planKey(path))
		delete(p.inDir[planKey(filepath.Dir(f.path))], filepath.Base(f.path))
		return f.real
	}
	p.gone[planKey(path)] = true
	return path
}

// isGone reports whether the file really at path would no longer be there.
func (p *previewPlan) isGone(path string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.gone[planKey(path)]
}

// namesIn returns the names of the files planned to be in dir.
func (p *previewPlan) namesIn(dir string) []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Collect(maps.Keys(p.inDir[planKey(dir)]))
}

// under returns the planned paths inside root, except those in folders that a
// walk with skipDir stays out of.
func (p *previewPlan) under(root string, skipDir func(path string) bool) []string {
	p.mu.Lock()
	var paths []string
	for _, f := range p.planned {
		paths = append(paths, f.path)
	}
	p.mu.Unlock()
	return slices.DeleteFunc(paths, func(path string) bool {
		rel, err := filepath.Rel(root, path)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return true
		}
		for dir := filepath.Dir(path); dir != filepath.Clean(root) && dir != filepath.Dir(dir); dir = filepath.Dir(dir) {
			if isOffLimitsDir(filepath.Base(dir)) || skipDir != nil && skipDir(dir) {
				return true
			}
		}
		return false
	})
}

// comparePaths orders paths as a folder walk visits them.
func comparePaths(a, b string) int {
	sep := string(filepath.Separator)
	return slices.Compare(strings.Split(a, sep), strings.Split(b, sep))
}

// previewFolderCleanup lists the folders under roots that sort would remove
// because the plan leaves them empty.
func (ses *session) previewFolderCleanup(roots []string) {
	// The folders that planned files would be in, and the ones around those.
	inUse := map[string]bool{}
	ses.sortPlan.mu.Lock()
	for _, f := range ses.sortPlan.planned {
		for dir := filepath.Dir(f.path); !inUse[planKey(dir)]; dir = filepath.Dir(dir) {
			inUse[planKey(dir)] = true
		}
	}
	ses.sortPlan.mu.Unlock()

	listed := map[string]bool{}
	for _, root := range roots {
		var empty []string
		// visit reports whether dir would be empty and so removed.
		var visit func(dir string) bool
		visit = func(dir string) bool {
			entries, err := os.ReadDir(dir)
			if err != nil {
				return false
			}
			isEmpty := !inUse[planKey(dir)]
			for _, e := range entries {
				path := filepath.Join(dir, e.Name())
				switch {
				case e.IsDir():
					if isOffLimitsDir(e.Name()) || !visit(path) {
						isEmpty = false
					}
				case !isJunkFile(e.Name()) && !ses.sortPlan.isGone(path):
					isEmpty = false
				}
			}
			if isEmpty && dir != root {
				empty = append(empty, dir)
			}
			return isEmpty
		}
		visit(root)
		slices.SortFunc(empty, comparePaths)
		for _, dir := range empty {
			if !listed[dir] {
				listed[dir] = true
				outf("🧹 Would remove empty folder %s\n", ses.displayPath(dir))
			}
		}
	}
}
