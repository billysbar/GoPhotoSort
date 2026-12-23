//go:build unix

package main

import (
	"os/exec"
	"syscall"
)

func shieldFromInterrupt(cmd *exec.Cmd) *exec.Cmd {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	return cmd
}
