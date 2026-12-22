//go:build !windows

package main

import (
	"os/exec"
	"syscall"
)

// detach lets the child outlive the CLI and the terminal.
func detach(c *exec.Cmd) { c.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }
