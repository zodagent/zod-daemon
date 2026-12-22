//go:build !windows

package main

import (
	"os/exec"
	"syscall"
	"time"
)

// killProcessTree ends a command's whole process group.
func killProcessTree(c *exec.Cmd) { _ = syscall.Kill(-c.Process.Pid, syscall.SIGKILL) }

// setupGroup puts a command in its own process group, so stopping it also stops what it started.
func setupGroup(c *exec.Cmd) { c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} }

// setupCmd is setupGroup for a command built with exec.CommandContext: when its context ends, the whole group is killed.
func setupCmd(c *exec.Cmd) {
	setupGroup(c)
	c.Cancel = func() error { return syscall.Kill(-c.Process.Pid, syscall.SIGKILL) }
	c.WaitDelay = 2 * time.Second
}
