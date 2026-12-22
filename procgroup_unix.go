//go:build !windows

package main

import (
	"os/exec"
	"syscall"
	"time"
)

// setupCmd puts a routine in its own process group, so stopping it also stops what it started.
func setupCmd(c *exec.Cmd) {
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	c.Cancel = func() error { return syscall.Kill(-c.Process.Pid, syscall.SIGKILL) }
	c.WaitDelay = 2 * time.Second
}
