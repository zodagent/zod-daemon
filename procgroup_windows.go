//go:build windows

package main

import (
	"os/exec"
	"strconv"
	"syscall"
	"time"
)

// killProcessTree ends a command and everything it started (taskkill /T walks the tree).
func killProcessTree(c *exec.Cmd) {
	_ = exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(c.Process.Pid)).Run()
	_ = c.Process.Kill()
}

// setupGroup hides the console window of a command.
func setupGroup(c *exec.Cmd) { c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true} }

// setupCmd is setupGroup for a command built with exec.CommandContext: when its context ends, the whole tree is killed.
func setupCmd(c *exec.Cmd) {
	setupGroup(c)
	c.Cancel = func() error { killProcessTree(c); return nil }
	c.WaitDelay = 2 * time.Second
}
