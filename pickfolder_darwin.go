//go:build darwin

package main

import (
	"context"
	"os/exec"
	"strings"
)

// pathDialog is AppleScript's `choose folder` or `choose file`: the Finder's own window.
func pathDialog(ctx context.Context, title, start string, files bool) ([]string, error) {
	script := "on run argv\nactivate\nreturn POSIX path of (choose folder with prompt (item 1 of argv) default location (POSIX file (item 2 of argv)))\nend run"
	if files {
		script = "on run argv\nactivate\nset out to \"\"\nrepeat with f in (choose file with prompt (item 1 of argv) default location (POSIX file (item 2 of argv)) with multiple selections allowed)\nset out to out & POSIX path of f & linefeed\nend repeat\nreturn out\nend run"
	}
	c := exec.CommandContext(ctx, "osascript", "-e", script, "--", title, start)
	setupCmd(c)
	return dialogOutput(c, func(_ int, stderr string) bool { return strings.Contains(stderr, "-128") }) // "User canceled. (-128)", in any language
}
