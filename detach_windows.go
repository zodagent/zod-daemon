//go:build windows

package main

import (
	"os/exec"
	"syscall"
)

// detach lets the child outlive the CLI and run with no console window.
func detach(c *exec.Cmd) {
	const detachedProcess = 0x00000008
	const createNewProcessGroup = 0x00000200
	const createNoWindow = 0x08000000
	c.SysProcAttr = &syscall.SysProcAttr{CreationFlags: detachedProcess | createNewProcessGroup | createNoWindow, HideWindow: true}
}
