package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

// Edit files (sidecars) hold what an app knows about a photo or video beside
// it: Lightroom's IMG_1.xmp or IMG_1.CR3.xmp, Apple's IMG_1.AAE, a camera's
// IMG_1.THM. Apps find them by name, so whatever moves or renames a photo has
// to do the same to its edit files.

var sidecarExtensions = map[string]bool{".xmp": true, ".aae": true, ".thm": true}

func isSidecarFile(path string) bool {
	return !isAppleDouble(path) && sidecarExtensions[strings.ToLower(filepath.Ext(path))]
}

// renderedExtensions are the photo formats that aren't a camera's RAW format.
var renderedExtensions = map[string]bool{
	".jpg": true, ".jpeg": true, ".png": true, ".heic": true, ".heif": true, ".tiff": true,
	".tif": true, ".gif": true, ".webp": true, ".bmp": true, ".avif": true, ".jxl": true,
}

func splitExt(name string) (stem, ext string) {
	ext = filepath.Ext(name)
	return strings.TrimSuffix(name, ext), ext
}

// sameName compares names as the usual file systems do.
func sameName(a, b string) bool {
	if runtime.GOOS == "linux" {
		return a == b
	}
	return strings.EqualFold(a, b)
}

// sidecarRank says how good a claim a photo or video has on an edit file in
// the same folder; 0 is none. IMG_1.CR3.xmp names its photo. IMG_1.xmp may
// have several candidates: apps write it for the RAW file, as a JPG can hold
// its edits itself, and a Live Photo's edits are kept with the photo.
func (ses *session) sidecarRank(media, sidecar string) int {
	root, ext := splitExt(sidecar)
	if sameName(media, root) {
		return 10
	}
	stem, mediaExt := splitExt(media)
	if !sameName(stem, root) {
		return 0
	}
	mediaExt = strings.ToLower(mediaExt)
	switch {
	case ses.isVideoFile(media) && strings.EqualFold(ext, ".thm"):
		return 5
	case ses.isVideoFile(media):
		return 1
	case !renderedExtensions[mediaExt]:
		return 4
	case isHeicFile(media):
		return 3
	default:
		return 2
	}
}

// ownsSidecar reports whether media is the one of names that sidecar is for.
func (ses *session) ownsSidecar(media, sidecar string, names []string) bool {
	rank := ses.sidecarRank(media, sidecar)
	if rank == 0 {
		return false
	}
	for _, n := range names {
		if !ses.isMediaFile(n) || sameName(n, media) {
			continue
		}
		if r := ses.sidecarRank(n, sidecar); r > rank || r == rank && n < media {
			return false
		}
	}
	return true
}

// sidecarName is what sidecar is called once its photo old is called new.
func sidecarName(sidecar, old, new string) string {
	root, ext := splitExt(sidecar)
	if sameName(root, old) {
		return new + ext
	}
	stem, _ := splitExt(new)
	return stem + ext
}

// mayHaveSidecars is a quick check that saves listing the folder of every
// photo that has none.
func (ses *session) mayHaveSidecars(media string) bool {
	stem, _ := splitExt(media)
	for ext := range sidecarExtensions {
		for _, e := range []string{ext, strings.ToUpper(ext)} {
			for _, p := range []string{stem + e, media + e} {
				if _, err := ses.lstatPlanned(p); err == nil {
					return true
				}
			}
		}
	}
	return false
}

// namesIn lists a folder, in no particular order, as a preview's plan leaves it.
// A folder that doesn't exist has none. It is called for every photo with an edit
// file, so it only reads the names: os.ReadDir takes a third longer in a big
// folder. They aren't kept for the next photo, because a move by another worker
// or program could make them wrong and part a photo from its edits.
func (ses *session) namesIn(dir string) ([]string, error) {
	var names []string
	f, err := os.Open(dir)
	if err == nil {
		names, err = f.Readdirnames(-1)
		f.Close()
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if ses.sortPlan != nil {
		names = slices.DeleteFunc(names, func(n string) bool { return ses.sortPlan.isGone(filepath.Join(dir, n)) })
		names = append(names, ses.sortPlan.namesIn(dir)...)
	}
	return names, nil
}

// sidecarSet is the edit files of one photo or video.
type sidecarSet struct {
	media string   // its path before the move
	names []string // edit files beside it
}

// claimSidecars finds the edit files of media. Call it before moving media, and
// then one of follow, settle or release.
func (ses *session) claimSidecars(media string) (*sidecarSet, error) {
	set := &sidecarSet{media: media}
	if !ses.mayHaveSidecars(media) {
		return set, nil
	}
	ses.sidecarClaims.Lock()
	defer ses.sidecarClaims.Unlock()
	names, err := ses.namesIn(filepath.Dir(media))
	if err != nil {
		return nil, fmt.Errorf("can't look for edit files: %w", err)
	}
	for _, n := range names {
		if !isSidecarFile(n) || !ses.ownsSidecar(filepath.Base(media), n, names) || ses.sidecarClaims.m[set.path(n)] {
			continue
		}
		if info, err := ses.lstatPlanned(set.path(n)); err != nil || !info.Mode().IsRegular() {
			continue
		}
		set.names = append(set.names, n)
	}
	slices.Sort(set.names)
	for _, n := range set.names {
		ses.sidecarClaims.m[set.path(n)] = true
	}
	return set, nil
}

func (s *sidecarSet) path(name string) string { return filepath.Join(filepath.Dir(s.media), name) }

// release gives up the claim, for when the photo stays where it is.
func (s *sidecarSet) release(ses *session) {
	for _, n := range s.names {
		s.releaseOne(ses, n)
	}
}

func (s *sidecarSet) releaseOne(ses *session, name string) {
	ses.sidecarClaims.Lock()
	delete(ses.sidecarClaims.m, s.path(name))
	ses.sidecarClaims.Unlock()
}

// nameTaken reports whether the photo can't be called candidate because of edit
// files: its own would clash with another or pass for another photo's, or it
// would itself take over an edit file that is already there.
func (s *sidecarSet) nameTaken(ses *session, candidate string) (bool, error) {
	if len(s.names) == 0 && !ses.mayHaveSidecars(candidate) {
		return false, nil
	}
	names, err := ses.namesIn(filepath.Dir(candidate))
	if err != nil {
		return false, err
	}
	name := filepath.Base(candidate)
	for _, n := range names {
		if isSidecarFile(n) && ses.ownsSidecar(name, n, names) && !s.has(filepath.Join(filepath.Dir(candidate), n)) {
			return true, nil
		}
	}
	for _, n := range s.names {
		if !ses.ownsSidecar(name, sidecarName(n, filepath.Base(s.media), name), names) {
			return true, nil
		}
	}
	return false, nil
}

func (s *sidecarSet) has(path string) bool {
	for _, n := range s.names {
		if s.path(n) == path {
			return true
		}
	}
	return false
}

// follow moves the edit files after the photo, which is now at media. An edit
// file that can't be moved stays claimed, so that no other photo takes it.
func (s *sidecarSet) follow(ses *session, media string, dryRun bool) error {
	var errs []error
	for _, n := range s.names {
		target := filepath.Join(filepath.Dir(media), sidecarName(n, filepath.Base(s.media), filepath.Base(media)))
		if err := s.move(ses, n, target, dryRun); err != nil {
			// %v: to the caller, ErrExist would mean that the photo didn't move.
			errs = append(errs, fmt.Errorf("moved to %s, but its edit file %s was left behind: %v", media, s.path(n), err))
		}
	}
	return errors.Join(errs...)
}

func (s *sidecarSet) move(ses *session, name, target string, dryRun bool) error {
	from := s.path(name)
	if dryRun {
		ses.planMove(from, target)
	} else {
		if err := ses.safeFileMove(from, target); err != nil {
			return err
		}
		ses.logChange(logMoved, from, target)
	}
	s.releaseOne(ses, name)
	if ses.sortLibrary != "" && !isWithin(target, noGPSDir(ses.sortLibrary)) {
		ses.sidecarsMoved.Add(1)
	}
	return nil
}

// settle deals with the edit files of a photo that was removed because kept is
// identical. They move to kept if it has none. Edits are only removed if kept
// has the very same ones; otherwise they stay, and the user is told.
func (s *sidecarSet) settle(ses *session, kept string, dryRun bool) error {
	if len(s.names) == 0 {
		return nil
	}
	defer s.release(ses)
	dir := filepath.Dir(kept)
	names, err := ses.namesIn(dir)
	if err != nil {
		return err
	}
	prefix := ""
	if dryRun {
		prefix = "[DRY RUN] "
	}
	// %v below: to placeFile, ErrExist would mean that the photo didn't move.
	var errs []error
	for _, n := range s.names {
		from := s.path(n)
		newName := sidecarName(n, filepath.Base(s.media), filepath.Base(kept))
		target := filepath.Join(dir, newName)
		if planKey(target) == planKey(from) {
			continue // the two photos shared it
		}
		taken, identical := false, false
		for _, other := range names {
			taken = taken || strings.EqualFold(other, newName)
		}
		if taken {
			identical, _ = ses.sameContent(from, target) // if unsure, both are kept
		}
		switch {
		case !taken && ses.ownsSidecar(filepath.Base(kept), newName, names):
			if err := s.move(ses, n, target, dryRun); err != nil {
				errs = append(errs, fmt.Errorf("its edit file %s was left behind: %v", from, err))
				continue
			}
			names = append(names, newName)
			outf("📝 %sEdit file %s → %s\n", prefix, ses.displayPath(from), ses.displayPath(target))
		case identical:
			if dryRun {
				ses.planRemoval(from)
			} else if err := ses.discardFiles(ses.discardRoot(from), []string{from})[0]; err != nil {
				errs = append(errs, fmt.Errorf("couldn't remove its edit file %s: %v", from, err))
			}
		default:
			outf("⚠️  %sKept edit file %s: its photo was a duplicate of %s, which has other edits\n", prefix, ses.displayPath(from), ses.displayPath(kept))
		}
	}
	return errors.Join(errs...)
}
