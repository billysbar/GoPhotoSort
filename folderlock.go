package main

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Two commands changing the same folder would work from file lists the other
// is making out of date: each could remove the copy the other keeps.
// lockFolders stops the second one. It covers this computer only; placing a
// file never overwrites another in any case (renameNoReplace).

// folderLockDir is where the lock files are kept, so none are left among the
// photos. A variable so tests don't use the real one.
var folderLockDir = func() (string, error) {
	cache, err := os.UserCacheDir()
	return filepath.Join(cache, appName, "locks"), err
}

// lockFolders reserves folders, and everything in them, for this command until
// release is called. It fails if another command has one of them, a folder
// inside one, or a folder around one. If lock files can't be written it
// warns and succeeds.
func lockFolders(folders ...string) (release func(), err error) {
	dir, err := folderLockDir()
	if err == nil {
		err = os.MkdirAll(dir, 0700)
	}
	if err != nil {
		warnNoLock(err)
		return func() {}, nil
	}
	// The folders themselves are locked for this command alone. The folders
	// around them are shared: other commands may work elsewhere inside them,
	// but none may take the whole.
	exclusive := map[string]bool{}
	for _, f := range folders {
		f = absPath(f)
		for p := filepath.Dir(f); ; p = filepath.Dir(p) {
			exclusive[p] = exclusive[p] || false
			if p == filepath.Dir(p) {
				break
			}
		}
		exclusive[f] = true
	}
	paths := make([]string, 0, len(exclusive))
	for p := range exclusive {
		paths = append(paths, p)
	}
	sort.Strings(paths)

	var held []*os.File
	var lockErr error
	release = func() {
		for _, f := range held {
			f.Close()
		}
	}
	for _, p := range paths {
		name := fmt.Sprintf("%x", sha256.Sum256([]byte(strings.ToLower(p))))
		f, err := os.OpenFile(filepath.Join(dir, name), os.O_RDWR|os.O_CREATE, 0600)
		if err != nil {
			lockErr = err
			continue
		}
		held = append(held, f)
		if tryLockFile(f, exclusive[p]) {
			release()
			return nil, fmt.Errorf("another %s command is working in %s; run this again when it has finished", appName, p)
		}
	}
	if lockErr != nil {
		warnNoLock(lockErr)
	}
	return release, nil
}

func warnNoLock(err error) {
	outf("⚠️  Can't check whether another %s command is using these folders (%v). Don't run two at once.\n", appName, err)
}
