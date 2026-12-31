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

var errNoFolderDialog = errors.New("this computer could not open a file or folder window (is the daemon running inside a desktop session?)")

// pickFolder opens the window at `start` (the home folder when it is empty or gone) and waits for the person. "" with no error means they closed it without choosing.
func pickFolder(ctx context.Context, title, start string) (string, error) {
	l, err := pickPaths(ctx, orText(title, "Choose a folder"), start, false)
	if err != nil || len(l) == 0 {
		return "", err
	}
	return l[0], nil
}

// pickFiles is the same window for files, one or more: the Zod app attaches them by path, so nothing is copied or uploaded. None with no error means it was closed.
func pickFiles(ctx context.Context, title, start string) ([]string, error) {
	return pickPaths(ctx, orText(title, "Choose files"), start, true)
}

func orText(s, or string) string {
	if strings.TrimSpace(s) == "" {
		return or
	}
	return s
}

func pickPaths(ctx context.Context, title, start string, files bool) ([]string, error) {
	kind := "folder"
	if files {
		kind = "file"
	}
	if !pickFolderMu.TryLock() {
		return nil, errors.New("a file or folder window is already open: look for it behind your other windows")
	}
	defer pickFolderMu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, pickFolderWait)
	defer cancel()
	got, err := pathDialog(ctx, clipLabel(title), pickStart(start), files)
	if ctx.Err() != nil {
		return nil, fmt.Errorf("the %s window was closed because nothing was chosen in time", kind)
	}
	if err != nil {
		return nil, err
	}
	var out []string
	for _, p := range got {
		if p == "" {
			continue
		}
		p = filepath.Clean(p)
		if fi, err := os.Stat(p); err != nil || fi.IsDir() == files {
			return nil, fmt.Errorf("%s is not a %s this computer can open", p, kind)
		}
		out = append(out, p)
	}
	return out, nil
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

// dialogOutput runs a dialog program and gives the paths it printed, one a line. `cancelled` tells from the exit code and the error text that the person closed it.
func dialogOutput(c *exec.Cmd, cancelled func(code int, stderr string) bool) ([]string, error) {
	var out, bad bytes.Buffer
	c.Stdout, c.Stderr = &out, &bad
	err := c.Run()
	if err == nil {
		return strings.Split(strings.ReplaceAll(strings.TrimRight(out.String(), "\r\n"), "\r\n", "\n"), "\n"), nil
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) && cancelled(exit.ExitCode(), bad.String()) {
		return nil, nil
	}
	return nil, fmt.Errorf("the window failed: %v %s", err, clipLabel(strings.TrimSpace(bad.String())))
}
