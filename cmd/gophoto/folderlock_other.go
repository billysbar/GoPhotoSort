//go:build !(darwin || linux || freebsd || netbsd || openbsd || dragonfly)

package main

import "os"

func tryLockFile(*os.File, bool) (busy bool) { return false }
