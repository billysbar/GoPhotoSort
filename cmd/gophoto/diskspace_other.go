//go:build !darwin && !linux

package main

var freeSpace = func(dir string) (free uint64, ok bool) { return 0, false }
