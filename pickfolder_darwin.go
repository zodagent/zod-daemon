//go:build darwin

package main

import (
	"context"
	"os/exec"
	"strings"
)

// folderDialog is AppleScript's `choose folder`: the Finder's own window.
func folderDialog(ctx context.Context, title, start string) (string, error) {
	const script = "on run argv\nactivate\nreturn POSIX path of (choose folder with prompt (item 1 of argv) default location (POSIX file (item 2 of argv)))\nend run"
	c := exec.CommandContext(ctx, "osascript", "-e", script, "--", title, start)
	setupCmd(c)
	return dialogOutput(c, func(_ int, stderr string) bool { return strings.Contains(stderr, "-128") }) // "User canceled. (-128)", in any language
}
