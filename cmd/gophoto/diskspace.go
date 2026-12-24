//go:build darwin || linux

package main

import "syscall"

// freeSpace returns how many bytes can still be written to the drive that holds
// dir. ok is false if the drive doesn't say. A variable so tests can fill it.
var freeSpace = func(dir string) (free uint64, ok bool) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil || st.Blocks == 0 {
		return 0, false
	}
	return st.Bavail * uint64(st.Bsize), true
}
