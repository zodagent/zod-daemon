package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

// A local stand-in for the model repository (private until its owner publishes it): the real files, served from a folder, with a counter. Nothing here uses the network.
func modelServer(t *testing.T, files map[string][]byte) (base string, hits *atomic.Int32) {
	t.Helper()
	root := t.TempDir()
	for name, data := range files {
		p := filepath.Join(root, "model", filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	hits = new(atomic.Int32)
	fs := http.FileServer(http.Dir(root))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1); fs.ServeHTTP(w, r) }))
	t.Cleanup(srv.Close)
	return srv.URL + "/model/", hits
}

func readTestdata(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("modelpack", "testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func modelEnv(t *testing.T, base string) {
	t.Helper()
	t.Setenv("ZOD_DAEMON_DIR", t.TempDir())
	t.Setenv("ZOD_DAEMON_MODEL_URL", base)
	t.Setenv("ZOD_DAEMON_MODEL_AUTOUPDATE", "")
}

func model(t *testing.T, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	err := runModel(&out, args)
	return out.String(), err
}

func TestModelCommandsEndToEnd(t *testing.T) {
	base, hits := modelServer(t, map[string][]byte{
		"manifest.json":                          readTestdata(t, "manifest.json"),
		"packs/blind-controller-1.0.0.pack.json": readTestdata(t, "blind-controller-1.0.0.pack.json"),
	})
	modelEnv(t, base)

	out, err := model(t, "status")
	if err != nil || !strings.Contains(out, "none installed") || !strings.Contains(out, "auto      off") {
		t.Fatalf("status before: %q %v", out, err)
	}
	if hits.Load() != 0 {
		t.Fatal("status made a request")
	}

	out, err = model(t, "install")
	if err != nil {
		t.Fatalf("install: %v\n%s", err, out)
	}
	for _, want := range []string{"Fetching the manifest", "Downloading packs/blind-controller-1.0.0.pack.json", "Checking the 48724 bytes", "Validating", "Self-test: 24 conformance vectors", "Installed blind-controller 1.0.0", "shadow only"} {
		if !strings.Contains(out, want) {
			t.Errorf("the install output lacks %q:\n%s", want, out)
		}
	}
	if _, err := os.Stat(filepath.Join(dataDir(), "models", "blind-controller.pack.json")); err != nil {
		t.Fatalf("the pack is not in the daemon's folder: %v", err)
	}

	out, err = model(t, "status")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"blind-controller 1.0.0 is installed", "24 of 24 test vectors", "shadow only", "nothing runs it yet", "48 inputs (core), 13 hidden, 21 outputs; 931 trained weights", "G1 pass, G2 pass", "G6 fail", "G9 not-demonstrated, G10 not-demonstrated", "last try  worked"} {
		if !strings.Contains(out, want) {
			t.Errorf("status lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "\x1b") {
		t.Error("control characters in the output")
	}

	out, _ = model(t, "status", "--json")
	var v struct {
		Installed  map[string]any
		ShadowOnly bool
		AutoUpdate bool
	}
	if err := json.Unmarshal([]byte(out), &v); err != nil || v.Installed["Version"] != "1.0.0" || v.Installed["Mode"] != "shadow-only" || !v.ShadowOnly || v.AutoUpdate {
		t.Fatalf("status --json: %v %s", err, out)
	}
	if _, has := v.Installed["Weights"]; !has {
		t.Fatal("the summary counts the weights")
	}
	if strings.Contains(out, "0.5") && strings.Contains(out, "observation") {
		t.Error("the status must not carry weights or observations")
	}

	out, err = model(t, "install")
	if err != nil || !strings.Contains(out, "up to date") || strings.Contains(out, "Downloading") {
		t.Fatalf("installing again downloads nothing: %q %v", out, err)
	}

	out, err = model(t, "remove")
	if err != nil || !strings.Contains(out, "removed") {
		t.Fatalf("remove: %q %v", out, err)
	}
	if out, _ = model(t, "status"); !strings.Contains(out, "none installed") {
		t.Fatalf("status after remove: %q", out)
	}
	if out, _ = model(t, "remove"); !strings.Contains(out, "no model pack was installed") {
		t.Fatalf("remove twice: %q", out)
	}
	if _, err := model(t, "frobnicate"); err == nil || !strings.Contains(err.Error(), "usage") {
		t.Fatalf("unknown subcommand: %v", err)
	}
}

// A failed install says which step failed, in words, and leaves the installed pack alone.
func TestModelInstallFailureNamesTheStep(t *testing.T) {
	good := readTestdata(t, "blind-controller-1.0.0.pack.json")
	base, _ := modelServer(t, map[string][]byte{
		"manifest.json":                          readTestdata(t, "manifest.json"),
		"packs/blind-controller-1.0.0.pack.json": good,
	})
	modelEnv(t, base)
	if _, err := model(t, "install"); err != nil {
		t.Fatal(err)
	}

	// the same manifest, a pack that is not the one it lists
	bad := bytes.Replace(good, []byte(`"description": "A 931`), []byte(`"description": "A 930`), 1)
	if bytes.Equal(bad, good) {
		t.Fatal("the test did not change the pack")
	}
	other, _ := modelServer(t, map[string][]byte{
		"manifest.json":                          bytes.Replace(readTestdata(t, "manifest.json"), []byte(`6003b1499a49d9d78a9fc174f9cc39fe1220b1fef67a8d7e039725cc24ddd28e`), []byte(strings.Repeat("a", 64)), 1),
		"packs/blind-controller-1.0.0.pack.json": bad,
	})
	t.Setenv("ZOD_DAEMON_MODEL_URL", other)
	out, err := model(t, "install")
	if err == nil {
		t.Fatalf("a pack that is not the one the manifest lists was installed:\n%s", out)
	}
	for _, want := range []string{"failed at the verify step", "checking the file against the manifest's SHA-256", "SHA-256 differs", "Nothing was changed: blind-controller 1.0.0 is still installed"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the error lacks %q: %v", want, err)
		}
	}
	st, _ := model(t, "status")
	if !strings.Contains(st, "blind-controller 1.0.0 is installed") || !strings.Contains(st, "last try  failed at the verify step") || !strings.Contains(st, "automatic tries wait until") {
		t.Fatalf("status after a failure:\n%s", st)
	}

	// the repository is not public yet: a 404 says so
	t.Setenv("ZOD_DAEMON_MODEL_URL", base+"missing/")
	if _, err := model(t, "install"); err == nil || !strings.Contains(err.Error(), "download step") || !strings.Contains(err.Error(), "may not be public yet") {
		t.Fatalf("404: %v", err)
	}

	// an address that is not allowed
	t.Setenv("ZOD_DAEMON_MODEL_URL", "http://example.com/model/")
	if _, err := model(t, "install"); err == nil || !strings.Contains(err.Error(), "https://") {
		t.Fatalf("plain http to another computer: %v", err)
	}
}

func TestModelInstallRefusesAFileThatWasEditedWhenLoaded(t *testing.T) {
	base, _ := modelServer(t, map[string][]byte{
		"manifest.json":                          readTestdata(t, "manifest.json"),
		"packs/blind-controller-1.0.0.pack.json": readTestdata(t, "blind-controller-1.0.0.pack.json"),
	})
	modelEnv(t, base)
	if _, err := model(t, "install"); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dataDir(), "models", "blind-controller.pack.json")
	data, _ := os.ReadFile(p)
	_ = os.WriteFile(p, bytes.Replace(data, []byte(`"weights": [`), []byte(`"weights": [9, `), 1), 0o600)
	out, _ := model(t, "status")
	if !strings.Contains(out, "not usable and was ignored") || !strings.Contains(out, "zod-daemon model install") || strings.Contains(out, "is installed") {
		t.Fatalf("status of an edited pack:\n%s", out)
	}
}

func TestModelAutoUpdateIsOffByDefaultAndSwitchable(t *testing.T) {
	t.Setenv("ZOD_DAEMON_DIR", t.TempDir())
	t.Setenv("ZOD_DAEMON_MODEL_AUTOUPDATE", "")
	if modelAutoOn() {
		t.Fatal("the background check must be off by default")
	}
	if out, _ := model(t, "auto"); !strings.Contains(out, "model auto-update off (default)") {
		t.Fatalf("auto: %q", out)
	}
	if out, err := model(t, "auto", "on"); err != nil || !strings.Contains(out, "now on") || !strings.Contains(out, "at most once a day") {
		t.Fatalf("auto on: %q %v", out, err)
	}
	if !modelAutoOn() || loadConfig().ModelAutoUpdate == nil || !*loadConfig().ModelAutoUpdate {
		t.Fatal("the switch is kept in config.json")
	}
	t.Setenv("ZOD_DAEMON_MODEL_AUTOUPDATE", "0")
	if modelAutoOn() {
		t.Fatal("the environment wins over the file")
	}
	t.Setenv("ZOD_DAEMON_MODEL_AUTOUPDATE", "")
	if _, err := model(t, "auto", "off"); err != nil || modelAutoOn() {
		t.Fatalf("auto off: %v", err)
	}
	if _, err := model(t, "auto", "maybe"); err == nil {
		t.Fatal("a usage error")
	}
	if _, err := model(t, "auto", "on", "off"); err == nil {
		t.Fatal("a usage error")
	}
}

func TestModelSourceOrder(t *testing.T) {
	t.Setenv("ZOD_DAEMON_MODEL_URL", "")
	if got := modelSource(Config{}); got != "https://raw.githubusercontent.com/zodagent/zod-blind-controller/main/model/" {
		t.Fatalf("the default is the model repository: %s", got)
	}
	if got := modelSource(Config{ModelURL: "https://mirror.example/model/"}); got != "https://mirror.example/model/" {
		t.Fatalf("config: %s", got)
	}
	t.Setenv("ZOD_DAEMON_MODEL_URL", "http://127.0.0.1:1/model/")
	if got := modelSource(Config{ModelURL: "https://mirror.example/model/"}); got != "http://127.0.0.1:1/model/" {
		t.Fatalf("the environment wins: %s", got)
	}
}

// The background check: nothing unless the person switched it on, and then at most once a day.
func TestBackgroundModelCheck(t *testing.T) {
	base, hits := modelServer(t, map[string][]byte{
		"manifest.json":                          readTestdata(t, "manifest.json"),
		"packs/blind-controller-1.0.0.pack.json": readTestdata(t, "blind-controller-1.0.0.pack.json"),
	})
	modelEnv(t, base)
	d := newDaemon("admin-token-admin-token-admin-token", func(string, ...any) {})

	if msg := d.modelOnce(); msg != "" || hits.Load() != 0 {
		t.Fatalf("switched off (the default): no request, got %q after %d", msg, hits.Load())
	}
	t.Setenv("ZOD_DAEMON_MODEL_AUTOUPDATE", "1")
	d.paused.Store(true)
	if msg := d.modelOnce(); msg != "" || hits.Load() != 0 {
		t.Fatalf("paused: no request, got %q after %d", msg, hits.Load())
	}
	d.paused.Store(false)
	if msg := d.modelOnce(); !strings.Contains(msg, "installed blind-controller 1.0.0 (shadow only)") {
		t.Fatalf("switched on: %q", msg)
	}
	n := hits.Load()
	if n == 0 {
		t.Fatal("it should have asked the server")
	}
	if msg := d.modelOnce(); msg != "" || hits.Load() != n {
		t.Fatalf("a check at most once a day: %q, %d requests more", msg, hits.Load()-n)
	}
}

func TestBackgroundModelCheckBacksOffAfterAFailure(t *testing.T) {
	base, hits := modelServer(t, map[string][]byte{}) // an empty repository: 404
	modelEnv(t, base)
	t.Setenv("ZOD_DAEMON_MODEL_AUTOUPDATE", "1")
	d := newDaemon("admin-token-admin-token-admin-token", func(string, ...any) {})
	msg := d.modelOnce()
	if !strings.Contains(msg, "update failed at the download step") || !strings.Contains(msg, "may not be public yet") {
		t.Fatalf("%q", msg)
	}
	n := hits.Load()
	if msg := d.modelOnce(); msg != "" || hits.Load() != n {
		t.Fatalf("held back for half an hour: %q, %d requests more", msg, hits.Load()-n)
	}
}
