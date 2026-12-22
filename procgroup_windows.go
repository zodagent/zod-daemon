//go:build windows

package main

import (
	"os/exec"
	"syscall"
	"time"
)

// setupCmd hides the console window of a routine and gives a stopped routine a moment to release its output.
func setupCmd(c *exec.Cmd) {
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	c.WaitDelay = 2 * time.Second
}
