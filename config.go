package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
)

// Version is set at build time: -ldflags "-X main.Version=0.1.0".
var Version = "0.1.0-dev"

// APILevel is the version of the control API the Zod app talks to. It goes up when the app may rely on something new: 5 added relays (the hub's /api/relays, docs/relays-api.md); 4 added the hub (GET /api/daemon/hubhost, the app talks to the agent the daemon runs, zod_start / zod_next / zod_listen); 3 added the password endpoint (POST /api/daemon/password) and `password` in the hello answer; 2 added the session records (/api/daemon/sessions), the savings
// counters (/api/daemon/savings), and the operating system and processor in the status. The app compares it with what it needs and says "update the daemon" when it is behind.
const APILevel = 5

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
	// a deployment can hand the token in (a secret, an environment variable); it must be long enough to resist guessing
	if t := strings.TrimSpace(os.Getenv("ZOD_DAEMON_TOKEN")); t != "" {
		if len(t) < 32 {
			return "", fmt.Errorf("ZOD_DAEMON_TOKEN must be at least 32 characters (try: openssl rand -hex 24)")
		}
		return t, nil
	}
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
	// Host is the address to listen on. The default 127.0.0.1 is this computer only; 0.0.0.0 is for a container or a server (see "exposed").
	Host string `json:"host"`
	// Files and Shell switch the daemon's file and shell tools. Unset means on for a daemon on this computer only, off once it listens beyond it.
	Files *bool `json:"files,omitempty"`
	Shell *bool `json:"shell,omitempty"`
	// Computer switches the daemon's desktop tools (the whole screen, the mouse and the keyboard). Unset: like files and shell.
	Computer *bool `json:"computer,omitempty"`
	// AutoUpdate switches the daemon (and the extension it manages) updating itself. Unset: on for a daemon on this computer only.
	AutoUpdate *bool `json:"autoUpdate,omitempty"`
	// Pairing lets the connected Chrome extension ask for a pairing code for the web app by itself (the app in the extension's side panel then pairs with
	// nothing typed). Unset: on for a daemon on this computer only. Off it, `zod-daemon pair` and `zod-daemon open` are the only ways to pair.
	Pairing *bool `json:"pairing,omitempty"`
	// Sessions keeps a record of what each MCP client did (sessions.go), for the app to show. Unset: on for a daemon on this computer only.
	Sessions *bool `json:"sessions,omitempty"`
	// ModelAutoUpdate lets the daemon fetch the blind controller's model pack by itself (a few minutes after it starts, then at most once a day) and keep it current.
	// Always OFF unless set here (or by ZOD_DAEMON_MODEL_AUTOUPDATE): the daemon contacts nothing for the model until the person asks, by `zod-daemon model install` or by this switch.
	ModelAutoUpdate *bool `json:"modelAutoUpdate,omitempty"`
	// ModelURL is the folder the model pack is downloaded from (it holds manifest.json). Empty: the model repository on GitHub. https only, or http for this computer.
	ModelURL string `json:"modelUrl,omitempty"`
}

// listenHost: ZOD_DAEMON_HOST, else the config file, else this computer only.
func listenHost(c Config) string {
	if h := os.Getenv("ZOD_DAEMON_HOST"); h != "" {
		return h
	}
	if c.Host != "" {
		return c.Host
	}
	return "127.0.0.1"
}

// listenPort: ZOD_DAEMON_PORT, else the config file, else 0 (the first free of 8780-8789).
func listenPort(c Config) int {
	var p int
	if v := os.Getenv("ZOD_DAEMON_PORT"); v != "" {
		fmt.Sscan(v, &p)
	}
	if p > 0 {
		return p
	}
	return c.Port
}

// isLoopback says whether a listen address only this computer can reach.
func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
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

// appOrigins are the pages that may ask this daemon for a pairing: the Zod web app. A page still needs the one-time code from `zod-daemon pair`.
var appOrigins = []string{"https://zodagent.github.io"}

func originAllowed(origin string, c Config) bool {
	if origin == "" || strings.HasPrefix(origin, "chrome-extension://") {
		return true
	}
	for _, o := range appOrigins {
		if strings.EqualFold(o, origin) {
			return true
		}
	}
	for _, o := range c.Origins {
		if strings.EqualFold(strings.TrimRight(o, "/"), strings.TrimRight(origin, "/")) {
			return true
		}
	}
	return false
}
