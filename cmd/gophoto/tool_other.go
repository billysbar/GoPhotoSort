//go:build !unix

package main

import "os/exec"

func shieldFromInterrupt(cmd *exec.Cmd) *exec.Cmd { return cmd }
