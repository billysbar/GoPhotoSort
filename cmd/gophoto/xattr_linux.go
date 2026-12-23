package main

import (
	"strings"
	"syscall"
)

func listXattr(path string, buf []byte) (int, error) { return syscall.Listxattr(path, buf) }

func getXattr(path, name string, buf []byte) (int, error) { return syscall.Getxattr(path, name, buf) }

func setXattr(path, name string, value []byte) error { return syscall.Setxattr(path, name, value, 0) }

// copiedXattr leaves out the attributes the system sets, such as security
// labels, which belong to the folder a file is in.
func copiedXattr(name string) bool { return strings.HasPrefix(name, "user.") }
