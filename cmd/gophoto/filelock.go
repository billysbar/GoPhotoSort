package main

import (
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

// dirLocks serialises "resolve a free name + move" for files heading into the
// same directory, so concurrent workers never claim the same target name.
// Locks are keyed by directory (case-folded for case-insensitive filesystems),
// so the map grows with the number of destination folders, not files.
var dirLocks = struct {
	mu    sync.Mutex
	locks map[string]*sync.Mutex
}{locks: make(map[string]*sync.Mutex)}

func lockKey(dir string) string {
	return strings.ToLower(filepath.Clean(dir))
}

func dirLock(dir string) *sync.Mutex {
	key := lockKey(dir)
	dirLocks.mu.Lock()
	defer dirLocks.mu.Unlock()
	l, ok := dirLocks.locks[key]
	if !ok {
		l = &sync.Mutex{}
		dirLocks.locks[key] = l
	}
	return l
}

// WithBatchLocks runs fn while holding the locks for all directories. Locks are
// acquired in sorted order so overlapping batches cannot deadlock.
func WithBatchLocks(directories []string, fn func() error) error {
	keys := make([]string, 0, len(directories))
	seen := make(map[string]bool)
	for _, d := range directories {
		k := lockKey(d)
		if !seen[k] {
			seen[k] = true
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)

	locks := make([]*sync.Mutex, len(keys))
	for i, k := range keys {
		locks[i] = dirLock(k)
		locks[i].Lock()
	}
	defer func() {
		for i := len(locks) - 1; i >= 0; i-- {
			locks[i].Unlock()
		}
	}()
	return fn()
}
