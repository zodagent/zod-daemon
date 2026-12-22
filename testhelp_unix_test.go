//go:build !windows

package main

import "syscall"

// signal0 says whether a process still exists (signal 0 sends nothing).
func signal0(pid int) error { return syscall.Kill(pid, 0) }
