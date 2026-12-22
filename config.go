package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// Version is set at build time: -ldflags "-X main.Version=0.1.0".
var Version = "0.1.0-dev"

// dataDir holds the daemon's own files: admin token, state, log, config.
// ZOD_DAEMON_DIR overrides it (tests and throwaway runs use that).
func dataDir() string {
	if d := os.Getenv("ZOD_DAEMON_DIR"); d != "" {
		return d
	}
	base, err := os.UserConfigDir()
	if err != nil {
		base = os.TempDir()
	}
	return filepath.Join(base, "zod-daemon")
}

func path(name string) string { return filepath.Join(dataDir(), name) }

func ensureDir() error { return os.MkdirAll(dataDir(), 0o700) }

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// adminToken is the secret the CLI, the PWA and MCP clients present. It lives in a 0600 file and is never served over HTTP.
func adminToken() (string, error) {
	if err := ensureDir(); err != nil {
		return "", err
	}
	p := path("token")
	if b, err := os.ReadFile(p); err == nil && len(strings.TrimSpace(string(b))) >= 32 {
		return strings.TrimSpace(string(b)), nil
	}
	t := randomHex(24)
	if err := os.WriteFile(p, []byte(t+"\n"), 0o600); err != nil {
		return "", err
	}
	return t, nil
}

// Config is the small user-editable file (config.json).
type Config struct {
	// Origins are the web pages (for example the PWA) allowed to call the control API from a browser.
	Origins []string `json:"origins"`
	// Port is the preferred listening port; 0 means the first free of 8780-8789.
	Port int `json:"port"`
}

func loadConfig() Config {
	var c Config
	if b, err := os.ReadFile(path("config.json")); err == nil {
		_ = json.Unmarshal(b, &c)
	}
	return c
}

func saveConfig(c Config) error {
	if err := ensureDir(); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(c, "", "  ")
	return writeAtomic(path("config.json"), b, 0o600)
}

// State is what a running daemon records so the CLI can find it.
type State struct {
	PID     int    `json:"pid"`
	Port    int    `json:"port"`
	Version string `json:"version"`
	Started string `json:"started"`
}

func loadState() (State, bool) {
	var s State
	b, err := os.ReadFile(path("state.json"))
	if err != nil || json.Unmarshal(b, &s) != nil || s.Port == 0 {
		return s, false
	}
	return s, true
}

func saveState(s State) error {
	b, _ := json.Marshal(s)
	return writeAtomic(path("state.json"), b, 0o600)
}

func writeAtomic(p string, b []byte, mode os.FileMode) error {
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, b, mode); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

func originAllowed(origin string, c Config) bool {
	if origin == "" || strings.HasPrefix(origin, "chrome-extension://") {
		return true
	}
	for _, o := range c.Origins {
		if strings.EqualFold(strings.TrimRight(o, "/"), strings.TrimRight(origin, "/")) {
			return true
		}
	}
	return false
}
