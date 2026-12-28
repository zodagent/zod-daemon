package main

import (
	"errors"
	"os"
	"runtime"
	"strings"
)

// A restart (zod-daemon restart, or an update that replaces the program) used to end the run and start "a new copy" as a child. Under systemd that
// does not work: the unit's Restart=on-failure does not restart a clean exit, and the child is in the unit's cgroup, so stopping the unit kills it. The
// daemon was simply gone after every update until the next login. When the daemon runs as its own systemd user unit it now exits with a status that
// is a failure, and systemd starts the new program itself, three seconds later (RestartSec). `zod-daemon stop` still exits cleanly and stays stopped.

// errSupervisedRestart makes main exit with exitSupervisedRestart without printing anything.
var errSupervisedRestart = errors.New("restarting under systemd")

// exitSupervisedRestart is EX_TEMPFAIL: "try again", and non-zero, so Restart=on-failure acts on it.
const exitSupervisedRestart = 75

// inOwnUnit says whether a /proc/<pid>/cgroup text belongs to a zod-daemon*.service unit (the one autostart writes is zod-daemon.service).
func inOwnUnit(cgroup string) bool {
	for _, line := range strings.Split(cgroup, "\n") {
		base := line[strings.LastIndex(line, "/")+1:]
		base = strings.TrimSpace(base)
		if strings.HasPrefix(base, "zod-daemon") && strings.HasSuffix(base, ".service") {
			return true
		}
	}
	return false
}

// underOwnSystemdUnit is true only for a daemon that systemd runs as zod-daemon.service (not one started by hand from a terminal).
func underOwnSystemdUnit() bool {
	if runtime.GOOS != "linux" {
		return false
	}
	b, err := os.ReadFile("/proc/self/cgroup")
	return err == nil && inOwnUnit(string(b))
}
