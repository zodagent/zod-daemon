package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"time"
)

// A daemon replaces itself only with a release the owner signed. checksums.txt lists the SHA-256 of every binary; checksums.txt.sig is an
// ed25519 signature of that file; the public key is built into the program. A bad or missing signature, or a hash that does not match, changes nothing.

// verifySigned checks sig (base64) over data against the base64 public key.
func verifySigned(data, sigB64 []byte, pubB64 string) error {
	pub, err := base64.StdEncoding.DecodeString(strings.TrimSpace(pubB64))
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return errors.New("this program has no valid update key")
	}
	sig, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(sigB64)))
	if err != nil || !ed25519.Verify(ed25519.PublicKey(pub), data, sig) {
		return errors.New("the release's signature is not valid: nothing was changed")
	}
	return nil
}

// UpdateInfo is what a check found.
type UpdateInfo struct {
	Current   string `json:"current"`
	Latest    string `json:"latest"`
	Available bool   `json:"available"`
	Auto      bool   `json:"auto"`
}

func checkUpdate() (UpdateInfo, ghRelease, error) {
	rel, err := latestRelease(repoDaemon)
	if err != nil {
		return UpdateInfo{Current: Version}, rel, err
	}
	return UpdateInfo{Current: Version, Latest: rel.version(), Available: newer(rel.version(), Version)}, rel, nil
}

// fetchVerified downloads this system's binary from a release and returns it only if the release's checksum list is signed and lists its hash.
func fetchVerified(rel ghRelease, asset string) ([]byte, error) {
	a, ok := rel.asset(asset)
	if !ok {
		return nil, fmt.Errorf("release %s has no build for this system (%s)", rel.Tag, asset)
	}
	sumsA, ok1 := rel.asset("checksums.txt")
	sigA, ok2 := rel.asset("checksums.txt.sig")
	if !ok1 || !ok2 {
		return nil, fmt.Errorf("release %s is not signed (no checksums.txt.sig): not installed", rel.Tag)
	}
	sums, err := httpGet(sumsA.URL, 1<<20)
	if err != nil {
		return nil, err
	}
	sig, err := httpGet(sigA.URL, 1<<16)
	if err != nil {
		return nil, err
	}
	if err := verifySigned(sums, sig, updatePublicKey); err != nil {
		return nil, err
	}
	want, err := checksumFor(string(sums), asset)
	if err != nil {
		return nil, err
	}
	bin, err := httpGet(a.URL, 200<<20)
	if err != nil {
		return nil, err
	}
	h := sha256.Sum256(bin)
	if hex.EncodeToString(h[:]) != want {
		return nil, errors.New("the download does not match its signed checksum: nothing was changed")
	}
	return bin, nil
}

// replaceExe puts bin where exe is. On Linux and macOS a running file can be replaced by renaming over it. On Windows a running .exe cannot be
// overwritten but can be renamed, so the old one is moved aside (and removed at the next start).
func replaceExe(exe string, bin []byte) error {
	tmp := exe + ".new"
	if err := os.WriteFile(tmp, bin, 0o755); err != nil {
		return fmt.Errorf("cannot write next to %s (%v): run the installer again, or install it somewhere you can write", exe, err)
	}
	if runtime.GOOS == "windows" {
		old := exe + ".old"
		_ = os.Remove(old)
		if err := os.Rename(exe, old); err != nil {
			_ = os.Remove(tmp)
			return err
		}
		if err := os.Rename(tmp, exe); err != nil {
			_ = os.Rename(old, exe)
			return err
		}
		return nil
	}
	if err := os.Rename(tmp, exe); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// applyUpdate downloads, verifies and installs the release over exe.
func applyUpdate(exe string, rel ghRelease) error {
	bin, err := fetchVerified(rel, thisAsset())
	if err != nil {
		return err
	}
	if len(bin) < 1<<20 || bytes.HasPrefix(bin, []byte("<!")) {
		return errors.New("the download is not a program: nothing was changed")
	}
	return replaceExe(exe, bin)
}

func cleanOldExe() { _ = os.Remove(selfExe + ".old") }

// busy says whether a routine or a background command is running: an update waits until they are done.
func busy() bool {
	runMu.Lock()
	n := len(activeRuns)
	runMu.Unlock()
	if n > 0 {
		return true
	}
	procMu.Lock()
	defer procMu.Unlock()
	for _, p := range procs {
		if running, _ := p.state(); running {
			return true
		}
	}
	return false
}

// updateOnce checks and, when there is something newer, installs it and restarts. It returns what happened in words.
func (d *Daemon) updateOnce() string {
	info, rel, err := checkUpdate()
	if err != nil {
		return "could not check for updates: " + err.Error()
	}
	if !info.Available {
		return "up to date (" + info.Current + ")"
	}
	if busy() {
		return "an update (" + info.Latest + ") is waiting for the running routines to finish"
	}
	if err := applyUpdate(selfExe, rel); err != nil {
		return "update to " + info.Latest + " failed: " + err.Error()
	}
	d.logf("updated %s -> %s; restarting", info.Current, info.Latest)
	d.stop(true)
	return "updated to " + info.Latest + "; restarting"
}

// updateLoop looks for a newer daemon (and extension) a few minutes after start and then every six hours, when updates are on.
func (d *Daemon) updateLoop(stop <-chan struct{}) {
	wait := 3 * time.Minute
	for {
		select {
		case <-stop:
			return
		case <-time.After(wait):
		}
		wait = 6 * time.Hour
		if !autoUpdateOn(d.exposed) {
			continue
		}
		if msg := d.updateOnce(); strings.HasPrefix(msg, "updated") {
			return
		} else if strings.Contains(msg, "failed") || strings.Contains(msg, "could not") {
			d.logf("%s", msg)
		}
		if msg := d.updateExtension(); msg != "" {
			d.logf("%s", msg)
		}
		if busy() {
			wait = 10 * time.Minute
		}
	}
}
