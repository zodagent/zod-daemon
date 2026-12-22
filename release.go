package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

const (
	repoDaemon    = "zodagent/zod-daemon"
	repoExtension = "zodagent/zod-browser-extension"
)

// apiBase is GitHub's API (tests point it at a local server).
var apiBase = "https://api.github.com"

type ghAsset struct {
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	URL    string `json:"browser_download_url"`
	Digest string `json:"digest"` // "sha256:<hex>" when GitHub computed one
}

type ghRelease struct {
	Tag    string    `json:"tag_name"`
	Assets []ghAsset `json:"assets"`
}

func (r ghRelease) asset(name string) (ghAsset, bool) {
	for _, a := range r.Assets {
		if a.Name == name {
			return a, true
		}
	}
	return ghAsset{}, false
}

func (r ghRelease) version() string { return strings.TrimPrefix(r.Tag, "v") }

func latestRelease(repo string) (ghRelease, error) {
	var rel ghRelease
	b, err := httpGet(fmt.Sprintf("%s/repos/%s/releases/latest", apiBase, repo), 4<<20)
	if err != nil {
		return rel, err
	}
	if err := json.Unmarshal(b, &rel); err != nil || rel.Tag == "" {
		return rel, fmt.Errorf("no release found for %s", repo)
	}
	return rel, nil
}

// newer says whether version a is later than b ("0.5.1" > "0.5.0"; a "-dev" build is older than the release it leads to).
func newer(a, b string) bool {
	pa, da := parseVersion(a)
	pb, db := parseVersion(b)
	for i := 0; i < 3; i++ {
		if pa[i] != pb[i] {
			return pa[i] > pb[i]
		}
	}
	return !da && db
}

func parseVersion(v string) ([3]int, bool) {
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	dev := strings.Contains(v, "-")
	if i := strings.IndexAny(v, "-+"); i >= 0 {
		v = v[:i]
	}
	var out [3]int
	for i, p := range strings.SplitN(v, ".", 3) {
		out[i], _ = strconv.Atoi(p)
	}
	return out, dev
}

// selfPath is where this program lives, worked out once at start: after an update replaces the file, the operating system may report the
// running program's path with " (deleted)" on the end, and a restart must start the new file at the same place.
var selfExe = func() string {
	p, err := os.Executable()
	if err != nil {
		return os.Args[0]
	}
	p = strings.TrimSuffix(p, " (deleted)")
	if r, err := filepath.EvalSymlinks(p); err == nil {
		p = r
	}
	return p
}()

func assetNameFor(goos, goarch string) string {
	n := "zod-daemon_" + goos + "_" + goarch
	if goos == "windows" {
		n += ".exe"
	}
	return n
}

func thisAsset() string { return assetNameFor(runtime.GOOS, runtime.GOARCH) }

func inContainer() bool {
	_, err := os.Stat("/.dockerenv")
	return err == nil
}

// autoUpdateOn: the environment (ZOD_DAEMON_AUTOUPDATE), then config.json, then the default: on for a daemon on this computer, off in a container
// or beyond this computer (there a new image or a deliberate update is the way).
func autoUpdateOn(exposed bool) bool {
	if v, ok := envBool("ZOD_DAEMON_AUTOUPDATE"); ok {
		return v
	}
	if c := loadConfig(); c.AutoUpdate != nil {
		return *c.AutoUpdate
	}
	return !exposed && !inContainer()
}

var updatePublicKey = "hsj0NdgAPeKYLOQiLM+hMQ6m6/hoXjGfiVrpil00OdM="
