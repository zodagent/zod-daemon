package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/coder/websocket"
)

// The daemon keeps a copy of the Zod Browser extension in its own folder and keeps it current. Chrome will not let any program switch an unpacked
// extension on for you (Developer mode and Load unpacked are the person's), so install prepares the folder, opens chrome://extensions and copies the
// folder's path; after that one-time step the daemon does the rest: it replaces the files when a new release is out and tells the running extension,
// which reloads itself from the folder (the extension does this when a host offers a newer version).

func extDir() string { return path("extension") }

// extVersion is the version of the managed copy, or "" when there is none.
func extVersion() string {
	b, err := os.ReadFile(filepath.Join(extDir(), "manifest.json"))
	if err != nil {
		return ""
	}
	var m struct {
		Version string `json:"version"`
	}
	if json.Unmarshal(b, &m) != nil {
		return ""
	}
	return m.Version
}

// unzipSafe extracts a zip into dir; a name that would land outside dir is refused.
func unzipSafe(zipBytes []byte, dir string) error {
	zr, err := zip.NewReader(bytes.NewReader(zipBytes), int64(len(zipBytes)))
	if err != nil {
		return err
	}
	root := filepath.Clean(dir) + string(filepath.Separator)
	for _, f := range zr.File {
		name := filepath.FromSlash(f.Name)
		target := filepath.Join(dir, name)
		if !strings.HasPrefix(target+string(filepath.Separator), root) && target != filepath.Clean(dir) {
			return fmt.Errorf("the zip has a file outside its folder (%s): refused", f.Name)
		}
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		data, err := io.ReadAll(io.LimitReader(rc, 32<<20))
		rc.Close()
		if err != nil {
			return err
		}
		if err := os.WriteFile(target, data, 0o644); err != nil {
			return err
		}
	}
	return nil
}

// installExtension puts a release's zip in the managed folder (replacing what was there) and returns its version.
func installExtension(rel ghRelease) (string, error) {
	var a ghAsset
	for _, x := range rel.Assets {
		if strings.HasSuffix(x.Name, ".zip") {
			a = x
			break
		}
	}
	if a.URL == "" {
		return "", fmt.Errorf("release %s has no zip", rel.Tag)
	}
	zb, err := httpGet(a.URL, 64<<20)
	if err != nil {
		return "", err
	}
	if want, ok := strings.CutPrefix(a.Digest, "sha256:"); ok { // GitHub's own hash of the file, when it gave one
		h := sha256.Sum256(zb)
		if hex.EncodeToString(h[:]) != strings.ToLower(want) {
			return "", errors.New("the extension download does not match GitHub's checksum: nothing was changed")
		}
	}
	if err := ensureDir(); err != nil {
		return "", err
	}
	tmp := extDir() + ".new"
	_ = os.RemoveAll(tmp)
	if err := unzipSafe(zb, tmp); err != nil {
		_ = os.RemoveAll(tmp)
		return "", err
	}
	if _, err := os.Stat(filepath.Join(tmp, "manifest.json")); err != nil {
		_ = os.RemoveAll(tmp)
		return "", errors.New("the zip is not a Chrome extension (no manifest.json)")
	}
	old := extDir() + ".old"
	_ = os.RemoveAll(old)
	if _, err := os.Stat(extDir()); err == nil {
		if err := os.Rename(extDir(), old); err != nil {
			// a folder Chrome holds open on Windows: write the files over the top instead
			if err2 := unzipSafe(zb, extDir()); err2 != nil {
				return "", err2
			}
			_ = os.RemoveAll(tmp)
			return extVersion(), nil
		}
	}
	if err := os.Rename(tmp, extDir()); err != nil {
		return "", err
	}
	_ = os.RemoveAll(old)
	return extVersion(), nil
}

// updateExtension keeps an installed extension current and tells the connected one. It says nothing when there is nothing to do.
func (d *Daemon) updateExtension() string {
	have := extVersion()
	if have == "" {
		return ""
	}
	rel, err := latestRelease(repoExtension)
	if err != nil || !newer(rel.version(), have) {
		return ""
	}
	v, err := installExtension(rel)
	if err != nil {
		return "extension update failed: " + err.Error()
	}
	d.announceExtension()
	return "extension updated " + have + " -> " + v
}

// welcomeMessage is what a connecting extension is told; it carries the version of the managed copy so an older extension reloads itself.
func welcomeMessage() []byte {
	m := map[string]any{"type": "welcome", "server": "daemon"}
	if v := extVersion(); v != "" {
		m["extension"] = v
	}
	b, _ := json.Marshal(m)
	return b
}

func (d *Daemon) announceExtension() {
	d.mu.Lock()
	defer d.mu.Unlock()
	msg := welcomeMessage()
	for c := range d.clients {
		if c.hello {
			go c.conn.Write(context.Background(), websocket.MessageText, msg)
		}
	}
}

// ── opening Chrome at the extensions page, and the path on the clipboard (best effort, each system its own way) ───────────

func tryStart(name string, args ...string) bool {
	p, err := exec.LookPath(name)
	if err != nil {
		return false
	}
	c := exec.Command(p, args...)
	setupGroup(c)
	return c.Start() == nil
}

func openExtensionsPage() bool {
	const page = "chrome://extensions"
	switch runtime.GOOS {
	case "darwin":
		for _, app := range []string{"Google Chrome", "Chromium", "Brave Browser", "Microsoft Edge"} {
			if tryStart("open", "-a", app, page) {
				return true
			}
		}
	case "windows":
		return tryStart("cmd", "/c", "start", "chrome", page)
	default:
		for _, b := range []string{"google-chrome", "google-chrome-stable", "chromium", "chromium-browser", "brave-browser", "microsoft-edge"} {
			if tryStart(b, page) {
				return true
			}
		}
	}
	return false
}

func copyToClipboard(text string) bool {
	var cmds [][]string
	switch runtime.GOOS {
	case "darwin":
		cmds = [][]string{{"pbcopy"}}
	case "windows":
		cmds = [][]string{{"clip"}}
	default:
		cmds = [][]string{{"wl-copy"}, {"xclip", "-selection", "clipboard"}, {"xsel", "-ib"}}
	}
	for _, c := range cmds {
		p, err := exec.LookPath(c[0])
		if err != nil {
			continue
		}
		cmd := exec.Command(p, c[1:]...)
		cmd.Stdin = strings.NewReader(text)
		if cmd.Run() == nil {
			return true
		}
	}
	return false
}

func cliExtension(a []string) error {
	sub := "status"
	if len(a) > 0 {
		sub = a[0]
	}
	switch sub {
	case "path":
		fmt.Println(extDir())
	case "status":
		have := extVersion()
		if have == "" {
			fmt.Println("not installed: zod-daemon extension install")
			return nil
		}
		fmt.Printf("installed %s in %s\n", have, extDir())
		if rel, err := latestRelease(repoExtension); err == nil && newer(rel.version(), have) {
			fmt.Printf("%s is out: zod-daemon extension update\n", rel.version())
		}
	case "install", "update":
		rel, err := latestRelease(repoExtension)
		if err != nil {
			return err
		}
		have := extVersion()
		if have != "" && !newer(rel.version(), have) && sub == "update" {
			fmt.Printf("up to date (%s)\n", have)
			return nil
		}
		v, err := installExtension(rel)
		if err != nil {
			return err
		}
		fmt.Printf("extension %s is in %s\n", v, extDir())
		if sub == "update" || has(a, "--no-open") {
			if st, ok := running(); ok && sub == "update" {
				_, _ = api("POST", "/api/daemon/extension/announce", nil)
				_ = st
			}
			return nil
		}
		return guideInstall()
	case "open":
		return guideInstall()
	default:
		return fmt.Errorf("usage: zod-daemon extension install|update|status|path|open")
	}
	return nil
}

// guideInstall does what a program can: open the extensions page and copy the folder's path. The person does the two clicks Chrome keeps for itself.
func guideInstall() error {
	if extVersion() == "" {
		return errors.New("the extension is not downloaded yet: zod-daemon extension install")
	}
	opened := openExtensionsPage()
	copied := copyToClipboard(extDir())
	fmt.Println()
	if opened {
		fmt.Println("Chrome is open at chrome://extensions.")
	} else {
		fmt.Println("Open chrome://extensions in Chrome.")
	}
	fmt.Println("1. Switch on Developer mode (top right).")
	fmt.Println("2. Press Load unpacked and choose this folder:")
	fmt.Println("     " + extDir())
	if copied {
		fmt.Println("   (the path is on your clipboard)")
	}
	fmt.Println("That is the only step Chrome keeps for you. From then on the daemon keeps this folder current and the extension reloads itself.")
	return nil
}

// POST /api/daemon/extension/install: what `zod-daemon extension install` does, for the web app's setup screen: download the extension into the daemon's folder if it is not there yet, open Chrome
// at its extensions page and put the folder's path on the clipboard. The two clicks Chrome keeps (Developer mode, Load unpacked) stay the person's.
func (d *Daemon) extensionInstallAPI(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, 405, map[string]any{"ok": false, "error": "use POST"})
		return
	}
	if extVersion() == "" {
		rel, err := latestRelease(repoExtension)
		if err != nil {
			writeJSON(w, 502, map[string]any{"ok": false, "error": "could not look up the extension: " + err.Error()})
			return
		}
		if _, err := installExtension(rel); err != nil {
			writeJSON(w, 502, map[string]any{"ok": false, "error": "could not download the extension: " + err.Error()})
			return
		}
	}
	opened := openExtensionsPage()
	copied := copyToClipboard(extDir())
	writeJSON(w, 200, map[string]any{"ok": true, "version": extVersion(), "path": extDir(), "opened": opened, "copied": copied})
}

// extPathIfInstalled is the managed extension folder, or "" when it has not been downloaded.
func extPathIfInstalled() string {
	if extVersion() == "" {
		return ""
	}
	return extDir()
}
