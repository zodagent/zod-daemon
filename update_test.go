package main

import (
	"archive/zip"
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestVersionOrder(t *testing.T) {
	cases := []struct {
		a, b string
		want bool
	}{
		{"0.5.1", "0.5.0", true}, {"0.5.0", "0.5.0", false}, {"0.10.0", "0.9.9", true}, {"1.0.0", "0.99.99", true},
		{"v0.5.0", "0.4.0", true}, {"0.5.0", "0.5.0-dev", true}, {"0.5.0-dev", "0.5.0", false}, {"0.4.0", "0.5.0", false},
	}
	for _, c := range cases {
		if got := newer(c.a, c.b); got != c.want {
			t.Fatalf("newer(%q, %q) = %v, want %v", c.a, c.b, got, c.want)
		}
	}
}

func keypair(t *testing.T) (ed25519.PrivateKey, string) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return priv, base64.StdEncoding.EncodeToString(pub)
}

func sign(priv ed25519.PrivateKey, data []byte) []byte {
	return []byte(base64.StdEncoding.EncodeToString(ed25519.Sign(priv, data)))
}

func TestSignatureCheck(t *testing.T) {
	priv, pub := keypair(t)
	_, otherPub := keypair(t)
	data := []byte("abc  zod-daemon_linux_amd64\n")
	if err := verifySigned(data, sign(priv, data), pub); err != nil {
		t.Fatalf("a good signature must pass: %v", err)
	}
	if verifySigned([]byte("tampered"), sign(priv, data), pub) == nil {
		t.Fatal("a changed file must fail")
	}
	if verifySigned(data, sign(priv, data), otherPub) == nil {
		t.Fatal("a signature from another key must fail")
	}
	if verifySigned(data, []byte("not base64!!"), pub) == nil || verifySigned(data, nil, pub) == nil {
		t.Fatal("a missing or broken signature must fail")
	}
	if verifySigned(data, sign(priv, data), "") == nil {
		t.Fatal("no key built in must fail")
	}
}

// release builds a fake release server for this system: a "binary", checksums.txt and its signature.
func release(t *testing.T, priv ed25519.PrivateKey, mutate func(bin, sums, sig *[]byte)) (ghRelease, *httptest.Server) {
	t.Helper()
	bin := append([]byte("#!/bin/sh\necho new version\n"), bytes.Repeat([]byte("x"), 1<<20)...)
	h := sha256.Sum256(bin)
	sums := []byte(fmt.Sprintf("%s  %s\n", hex.EncodeToString(h[:]), thisAsset()))
	sig := sign(priv, sums)
	if mutate != nil {
		mutate(&bin, &sums, &sig)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/bin", func(w http.ResponseWriter, _ *http.Request) { w.Write(bin) })
	mux.HandleFunc("/sums", func(w http.ResponseWriter, _ *http.Request) { w.Write(sums) })
	mux.HandleFunc("/sig", func(w http.ResponseWriter, _ *http.Request) { w.Write(sig) })
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return ghRelease{Tag: "v9.9.9", Assets: []ghAsset{
		{Name: thisAsset(), URL: srv.URL + "/bin"},
		{Name: "checksums.txt", URL: srv.URL + "/sums"},
		{Name: "checksums.txt.sig", URL: srv.URL + "/sig"},
	}}, srv
}

func TestApplyUpdate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake binary is a shell script")
	}
	priv, pub := keypair(t)
	old := updatePublicKey
	updatePublicKey = pub
	t.Cleanup(func() { updatePublicKey = old })

	exe := filepath.Join(t.TempDir(), "zod-daemon")
	os.WriteFile(exe, []byte("OLD"), 0o755)

	// a good release replaces the file
	rel, _ := release(t, priv, nil)
	if err := applyUpdate(exe, rel); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(exe); !strings.Contains(string(b), "new version") {
		t.Fatal("the file was not replaced")
	}
	if fi, _ := os.Stat(exe); fi.Mode()&0o111 == 0 {
		t.Fatal("the new file must be executable")
	}

	// each kind of bad release leaves the old file alone
	bad := map[string]func(bin, sums, sig *[]byte){
		"a signature from another key":              func(_, _, sig *[]byte) { _, k := keypair(t); _ = k; p2, _ := keypair(t); *sig = sign(p2, []byte("x")) },
		"a binary that does not match its checksum": func(bin, _, _ *[]byte) { *bin = append([]byte("evil"), (*bin)...) },
		"checksums changed after signing": func(_, sums, _ *[]byte) {
			*sums = []byte(strings.Replace(string(*sums), "  ", "  ", 1) + "\n# edited\n")
		},
	}
	for name, m := range bad {
		os.WriteFile(exe, []byte("OLD"), 0o755)
		r, _ := release(t, priv, m)
		if err := applyUpdate(exe, r); err == nil {
			t.Fatalf("%s: must be refused", name)
		}
		if b, _ := os.ReadFile(exe); string(b) != "OLD" {
			t.Fatalf("%s: the old file must be untouched", name)
		}
	}
	// an unsigned release (no .sig asset) is refused
	r, _ := release(t, priv, nil)
	r.Assets = r.Assets[:2]
	if err := applyUpdate(exe, r); err == nil || !strings.Contains(err.Error(), "not signed") {
		t.Fatalf("an unsigned release must be refused: %v", err)
	}
	// a tiny download is not a program
	r, _ = release(t, priv, func(bin, sums, sig *[]byte) {
		*bin = []byte("<!doctype html>")
		h := sha256.Sum256(*bin)
		*sums = []byte(fmt.Sprintf("%s  %s\n", hex.EncodeToString(h[:]), thisAsset()))
		*sig = sign(priv, *sums)
	})
	if err := applyUpdate(exe, r); err == nil {
		t.Fatal("an html page is not a program")
	}
}

func TestCheckUpdateAndAutoDefaults(t *testing.T) {
	t.Setenv("ZOD_DAEMON_DIR", t.TempDir())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(ghRelease{Tag: "v99.0.0"})
	}))
	defer srv.Close()
	old := apiBase
	apiBase = srv.URL
	defer func() { apiBase = old }()
	info, _, err := checkUpdate()
	if err != nil || !info.Available || info.Latest != "99.0.0" {
		t.Fatalf("check: %+v %v", info, err)
	}
	// on a computer: on; beyond it: off; the setting and the environment decide
	if inContainer() {
		t.Skip("the default differs in a container")
	}
	if !autoUpdateOn(false) || autoUpdateOn(true) {
		t.Fatal("default: on locally, off when exposed")
	}
	off := false
	saveConfig(Config{AutoUpdate: &off})
	if autoUpdateOn(false) {
		t.Fatal("config must switch it off")
	}
	t.Setenv("ZOD_DAEMON_AUTOUPDATE", "1")
	if !autoUpdateOn(true) {
		t.Fatal("the environment wins")
	}
}

func zipOf(files map[string]string) []byte {
	var b bytes.Buffer
	zw := zip.NewWriter(&b)
	for n, c := range files {
		w, _ := zw.Create(n)
		w.Write([]byte(c))
	}
	zw.Close()
	return b.Bytes()
}

func TestExtensionInstallUpdateAndZipSafety(t *testing.T) {
	t.Setenv("ZOD_DAEMON_DIR", t.TempDir())
	serve := func(files map[string]string, digest string) ghRelease {
		zb := zipOf(files)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Write(zb) }))
		t.Cleanup(srv.Close)
		d := digest
		if d == "" {
			h := sha256.Sum256(zb)
			d = "sha256:" + hex.EncodeToString(h[:])
		}
		return ghRelease{Tag: "v1.0.0", Assets: []ghAsset{{Name: "ext.zip", URL: srv.URL, Digest: d}}}
	}
	if extVersion() != "" {
		t.Fatal("nothing is installed yet")
	}
	v, err := installExtension(serve(map[string]string{"manifest.json": `{"version":"1.2.3"}`, "sub/a.js": "x"}, ""))
	if err != nil || v != "1.2.3" || extVersion() != "1.2.3" {
		t.Fatalf("install: %q %v", v, err)
	}
	if _, err := os.Stat(filepath.Join(extDir(), "sub", "a.js")); err != nil {
		t.Fatal("files must be extracted with their folders")
	}
	// the welcome an extension gets carries the version so an older one reloads itself
	var w map[string]any
	json.Unmarshal(welcomeMessage(), &w)
	if w["extension"] != "1.2.3" || w["type"] != "welcome" {
		t.Fatalf("welcome: %v", w)
	}
	// an update replaces the folder (a file that is gone stays gone)
	if _, err := installExtension(serve(map[string]string{"manifest.json": `{"version":"1.3.0"}`}, "")); err != nil {
		t.Fatal(err)
	}
	if extVersion() != "1.3.0" {
		t.Fatal("not updated")
	}
	if _, err := os.Stat(filepath.Join(extDir(), "sub")); err == nil {
		t.Fatal("the old files must be gone")
	}
	// refused: a wrong digest, a path outside the folder, a zip with no manifest. The installed copy stays.
	if _, err := installExtension(serve(map[string]string{"manifest.json": `{"version":"9.0.0"}`}, "sha256:00")); err == nil {
		t.Fatal("a wrong digest must be refused")
	}
	if _, err := installExtension(serve(map[string]string{"manifest.json": `{"version":"9.0.0"}`, "../escape.txt": "x"}, "")); err == nil {
		t.Fatal("a file outside the folder must be refused")
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(extDir()), "escape.txt")); err == nil {
		t.Fatal("nothing may be written outside the folder")
	}
	if _, err := installExtension(serve(map[string]string{"readme.txt": "no manifest"}, "")); err == nil {
		t.Fatal("a zip that is not an extension must be refused")
	}
	if extVersion() != "1.3.0" {
		t.Fatalf("the installed copy must survive refused updates: %q", extVersion())
	}
}
