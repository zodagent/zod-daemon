//go:build windows

package main

import "errors"

func signal0(pid int) error { return errors.New("not checked on Windows") }
