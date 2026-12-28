//go:build !linux && !darwin && !windows

package main

import (
	"context"
	"errors"
	"image"
	"runtime"
)

// Windows and the rest: not supported yet. The tools exist and say so, so an agent is told why instead of finding nothing.
type noDesk struct{}

func newDesktop() (desktop, error) {
	return nil, errors.New("computer use (screen, mouse, keyboard) is not supported on " + runtime.GOOS + ": it is built for Linux, macOS and Windows. Use the browser tools, or the shell tools to run a program")
}

func (noDesk) info(context.Context) (screenInfo, error)         { return screenInfo{}, nil }
func (noDesk) capture(context.Context) (image.Image, error)     { return nil, nil }
func (noDesk) movePointer(context.Context, int, int) error      { return nil }
func (noDesk) button(context.Context, int, bool) error          { return nil }
func (noDesk) key(context.Context, string, bool) error          { return nil }
func (noDesk) wheel(context.Context, int, int) error            { return nil }
func (noDesk) typeText(context.Context, string) (string, error) { return "", nil }
func (noDesk) close()                                           {}
