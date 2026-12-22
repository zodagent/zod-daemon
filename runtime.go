package main

import (
	"archive/zip"
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// The routines runtime is Bun, a JavaScript runtime. The daemon is a small Go program, so it fetches Bun once (checked against the
// SHA-256 list that Bun publishes with the release) and runs routines as child processes.

// bunVersion is the Bun release the daemon installs by default.
const bunVersion = "1.4.4"

// bunAsset names the archive for a system, as Bun publishes it. musl is the Alpine and Docker-on-Alpine case.
func bunAsset(goos, goarch string, musl bool) (string, error) {
	var os_, arch string
	switch goos {
	case "linux":
		os_ = "linux"
	case "darwin":
		os_ = "darwin"
	case "windows":
		os_ = "windows"
	default:
		return "", fmt.Errorf("no Bun build for %s", goos)
	}
	switch goarch {
	case "amd64":
		arch = "x64"
	case "arm64":
		arch = "aarch64"
	default:
		return "", fmt.Errorf("no Bun build for %s", goarch)
	}
	name := "bun-" + os_ + "-" + arch
	if musl && goos == "linux" {
		name += "-musl"
	}
	return name, nil
}

func isMusl() bool {
	if runtime.GOOS != "linux" {
		return false
	}
	if _, err := os.Stat("/etc/alpine-release"); err == nil {
		return true
	}
	m, _ := filepath.Glob("/lib/ld-musl-*")
	return len(m) > 0
}

func bunBinaryName() string {
	if runtime.GOOS == "windows" {
		return "bun.exe"
	}
	return "bun"
}

func runtimeDir() string { return path("runtime") }

// findBun returns the Bun to run routines with: ZOD_DAEMON_BUN, a path chosen with `runtime use`, or the one the daemon installed.
func findBun() (string, bool) {
	if p := os.Getenv("ZOD_DAEMON_BUN"); p != "" {
		if _, err := os.Stat(p); err == nil {
			return p, true
		}
	}
	if b, err := os.ReadFile(filepath.Join(runtimeDir(), "use")); err == nil {
		if p := strings.TrimSpace(string(b)); p != "" {
			if _, err := os.Stat(p); err == nil {
				return p, true
			}
		}
	}
	p := filepath.Join(runtimeDir(), bunBinaryName())
	if _, err := os.Stat(p); err == nil {
		return p, true
	}
	return "", false
}

func bunVersionOf(bun string) string {
	out, err := exec.Command(bun, "--version").Output()
	if err != nil {
		return "unknown"
	}
	return strings.TrimSpace(string(out))
}

// checksumFor reads Bun's SHASUMS256.txt ("<hash>  <file>" per line) and returns the hash for a file name.
func checksumFor(list, file string) (string, error) {
	sc := bufio.NewScanner(strings.NewReader(list))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) == 2 && strings.TrimPrefix(f[1], "*") == file {
			return strings.ToLower(f[0]), nil
		}
	}
	return "", fmt.Errorf("no checksum for %s in the release's SHASUMS256.txt", file)
}

func httpGet(url string, max int64) ([]byte, error) {
	c := http.Client{Timeout: 5 * time.Minute}
	resp, err := c.Get(url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("%s: HTTP %d", url, resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, max))
}

// installBun downloads Bun, checks its SHA-256 against the release's own list, and unpacks the one binary into the daemon's folder.
// base is where the release files are (tests point it at a local server); empty means GitHub.
func installBun(version, base string, say func(string)) (string, error) {
	asset, err := bunAsset(runtime.GOOS, runtime.GOARCH, isMusl())
	if err != nil {
		return "", err
	}
	if base == "" {
		base = "https://github.com/oven-sh/bun/releases/download/bun-v" + version
	}
	say("Downloading " + asset + ".zip (Bun " + version + ") ...")
	sums, err := httpGet(base+"/SHASUMS256.txt", 1<<20)
	if err != nil {
		return "", err
	}
	want, err := checksumFor(string(sums), asset+".zip")
	if err != nil {
		return "", err
	}
	zipb, err := httpGet(base+"/"+asset+".zip", 300<<20)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(zipb)
	if hex.EncodeToString(sum[:]) != want {
		return "", fmt.Errorf("the download does not match Bun's published checksum; nothing was installed")
	}
	zr, err := zip.NewReader(strings.NewReader(string(zipb)), int64(len(zipb)))
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(runtimeDir(), 0o700); err != nil {
		return "", err
	}
	dest := filepath.Join(runtimeDir(), bunBinaryName())
	for _, f := range zr.File {
		if f.FileInfo().IsDir() || filepath.Base(f.Name) != bunBinaryName() {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return "", err
		}
		tmp := dest + ".tmp"
		out, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
		if err != nil {
			rc.Close()
			return "", err
		}
		_, cerr := io.Copy(out, rc)
		rc.Close()
		out.Close()
		if cerr != nil {
			return "", cerr
		}
		if err := os.Rename(tmp, dest); err != nil {
			return "", err
		}
		_ = os.Remove(filepath.Join(runtimeDir(), "use")) // an installed Bun replaces a path chosen earlier
		return dest, nil
	}
	return "", fmt.Errorf("%s.zip has no %s inside", asset, bunBinaryName())
}

func cliRuntime(a []string) error {
	sub := "status"
	if len(a) > 0 {
		sub = a[0]
	}
	switch sub {
	case "install":
		version := bunVersion
		for i, x := range a {
			if x == "--version" && i+1 < len(a) {
				version = strings.TrimPrefix(a[i+1], "v")
			}
		}
		p, err := installBun(version, os.Getenv("ZOD_DAEMON_BUN_BASE_URL"), func(s string) { fmt.Println(s) })
		if err != nil {
			return err
		}
		fmt.Printf("Installed %s (Bun %s)\n", p, bunVersionOf(p))
	case "use":
		if len(a) < 2 {
			return fmt.Errorf("usage: zod-daemon runtime use /path/to/bun")
		}
		abs, err := filepath.Abs(a[1])
		if err != nil {
			return err
		}
		if _, err := os.Stat(abs); err != nil {
			return fmt.Errorf("no such file: %s", abs)
		}
		if err := os.MkdirAll(runtimeDir(), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(runtimeDir(), "use"), []byte(abs+"\n"), 0o600); err != nil {
			return err
		}
		fmt.Printf("Routines will run with %s (Bun %s)\n", abs, bunVersionOf(abs))
	case "remove":
		_ = os.RemoveAll(runtimeDir())
		fmt.Println("removed the routines runtime")
	case "status":
		if p, ok := findBun(); ok {
			fmt.Printf("installed: %s (Bun %s)\n", p, bunVersionOf(p))
		} else {
			asset, _ := bunAsset(runtime.GOOS, runtime.GOARCH, isMusl())
			fmt.Printf("not installed (needs %s). Run: zod-daemon runtime install\n", asset)
		}
	default:
		return fmt.Errorf("usage: zod-daemon runtime install [--version X] | use <path> | status | remove")
	}
	return nil
}
