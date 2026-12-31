package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// The system's own "choose a folder" window, for the Zod app (POST /api/workspace/pick of the hub). A web page's own directory picker never tells the page where the folder is, and the
// daemon needs the path, so the daemon opens the window: the desktop portal (then zenity or kdialog) on Linux, `choose folder` on macOS, FolderBrowserDialog on Windows.

const pickFolderWait = 10 * time.Minute // the person may take their time; a forgotten window does not stay for ever

var pickFolderMu sync.Mutex // one window at a time

var errNoFolderDialog = errors.New("this computer could not open a folder window (is the daemon running inside a desktop session?)")

// pickFolder opens the window at `start` (the home folder when it is empty or gone) and waits for the person. "" with no error means they closed it without choosing.
func pickFolder(ctx context.Context, title, start string) (string, error) {
	if !pickFolderMu.TryLock() {
		return "", errors.New("a folder window is already open: look for it behind your other windows")
	}
	defer pickFolderMu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, pickFolderWait)
	defer cancel()
	if strings.TrimSpace(title) == "" {
		title = "Choose a folder"
	}
	p, err := folderDialog(ctx, clipLabel(title), pickStart(start))
	if ctx.Err() != nil {
		return "", errors.New("the folder window was closed because nothing was chosen in time")
	}
	if err != nil || p == "" {
		return "", err
	}
	p = filepath.Clean(p)
	if fi, err := os.Stat(p); err != nil || !fi.IsDir() {
		return "", fmt.Errorf("%s is not a folder this computer can open", p)
	}
	return p, nil
}

// pickStart is the folder the window opens at.
func pickStart(start string) string {
	if p, err := expand(start); err == nil {
		if fi, err := os.Stat(p); err == nil && fi.IsDir() {
			return p
		}
	}
	home, _ := os.UserHomeDir()
	return home
}

// dialogOutput runs a dialog program and gives what it printed, without the line end. `cancelled` tells from the exit code and the error text that the person closed it.
func dialogOutput(c *exec.Cmd, cancelled func(code int, stderr string) bool) (string, error) {
	var out, bad bytes.Buffer
	c.Stdout, c.Stderr = &out, &bad
	err := c.Run()
	if err == nil {
		return strings.TrimRight(out.String(), "\r\n"), nil
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) && cancelled(exit.ExitCode(), bad.String()) {
		return "", nil
	}
	return "", fmt.Errorf("the folder window failed: %v %s", err, clipLabel(strings.TrimSpace(bad.String())))
}
