package modelpack

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// A stand-in for the model repository: a local server (so nothing here touches the network) that serves what a test puts in it and records every request.
type repo struct {
	t       *testing.T
	srv     *httptest.Server
	mu      sync.Mutex
	routes  map[string]http.HandlerFunc
	hits    []string
	headers []http.Header
}

const (
	manifestPath = "/model/manifest.json"
	packPath     = "/model/packs/blind-controller-1.0.0.pack.json"
)

func newRepo(t *testing.T) *repo {
	r := &repo{t: t, routes: map[string]http.HandlerFunc{}}
	r.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		r.mu.Lock()
		h := r.routes[req.URL.Path]
		r.hits = append(r.hits, req.URL.Path)
		r.headers = append(r.headers, req.Header.Clone())
		r.mu.Unlock()
		if h == nil {
			http.NotFound(w, req)
			return
		}
		h(w, req)
	}))
	t.Cleanup(r.srv.Close)
	return r
}

func (r *repo) base() string { return r.srv.URL + "/model/" }

func (r *repo) route(path string, h http.HandlerFunc) {
	r.mu.Lock()
	r.routes[path] = h
	r.mu.Unlock()
}

func (r *repo) serve(path string, body []byte) {
	r.route(path, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(body) })
}

func (r *repo) hitsOn(path string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, h := range r.hits {
		if h == path {
			n++
		}
	}
	return n
}

func (r *repo) total() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.hits)
}

// publish serves a pack and a manifest that vouches for it.
func (r *repo) publish(pack []byte) {
	r.serve(packPath, pack)
	r.serve(manifestPath, manifestFor(SHA256Hex(pack), nil))
}

// manifestFor is the repository's manifest with the pack's hash replaced, and whatever else a test wants changed.
func manifestFor(sha string, change func(m, entry map[string]any)) []byte {
	b, _ := os.ReadFile("testdata/manifest.json")
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	entry := m["packs"].(map[string]any)["1.0.0"].(map[string]any)
	entry["sha256"] = sha
	if change != nil {
		change(m, entry)
	}
	out, _ := json.Marshal(m)
	return out
}

type clock struct{ now time.Time }

func (c *clock) Now() time.Time          { return c.now }
func (c *clock) advance(d time.Duration) { c.now = c.now.Add(d) }

func newClock() *clock { return &clock{time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)} }

func manager(t *testing.T, r *repo) (*Manager, *clock) {
	t.Helper()
	c := newClock()
	return &Manager{Dir: filepath.Join(t.TempDir(), "models"), Base: r.base(), Now: c.Now, UserAgent: "zod-daemon/test"}, c
}

func stepOf(err error) string {
	var se *StepError
	if errors.As(err, &se) {
		return se.Step
	}
	return "(not a step: " + err.Error() + ")"
}

func installed(t *testing.T, m *Manager) []byte {
	t.Helper()
	b, err := os.ReadFile(m.PackPath())
	if err != nil {
		t.Fatalf("nothing is installed: %v", err)
	}
	return b
}

func entries(t *testing.T, dir string) []string {
	t.Helper()
	list, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range list {
		names = append(names, e.Name())
	}
	return names
}

// ── install ──────────────────────────────────────────────────────────────────────

func TestInstallsTheShippedPackFromALocalServer(t *testing.T) {
	r := newRepo(t)
	r.publish(fixture(t))
	m, _ := manager(t, r)

	var said []string
	res, err := m.Install(context.Background(), func(s string) { said = append(said, s) })
	if err != nil {
		t.Fatalf("install: %v", err)
	}
	if !res.Changed || res.Latest != "1.0.0" || res.Installed.Version != "1.0.0" || res.Installed.Vectors != 24 || res.Installed.Mode != ShadowOnly || res.Installed.Trainable != 931 {
		t.Fatalf("result: %+v", res)
	}
	if !bytes.Equal(installed(t, m), fixture(t)) {
		t.Fatal("the installed file is not the downloaded one, byte for byte")
	}
	if got := entries(t, m.Dir); len(got) != 2 {
		t.Fatalf("expected the pack and the record of the attempt, nothing else: %v", got)
	}
	if runtime.GOOS != "windows" {
		if fi, _ := os.Stat(m.PackPath()); fi.Mode().Perm() != 0o600 {
			t.Errorf("the pack file is %v, want 0600", fi.Mode().Perm())
		}
	}
	if r.hitsOn(manifestPath) != 1 || r.hitsOn(packPath) != 1 {
		t.Fatalf("one manifest and one pack: %v", r.hits)
	}
	if !strings.Contains(strings.Join(said, "\n"), "Self-test: 24 conformance vectors") {
		t.Errorf("progress: %v", said)
	}
	// what the server saw: a User-Agent and nothing about the person
	for _, h := range r.headers {
		for _, bad := range []string{"Cookie", "Referer", "Authorization"} {
			if h.Get(bad) != "" {
				t.Errorf("the request carried a %s header", bad)
			}
		}
		if h.Get("User-Agent") != "zod-daemon/test" {
			t.Errorf("User-Agent %q", h.Get("User-Agent"))
		}
	}

	// the same again: the manifest is looked at, nothing is downloaded or written
	before := fileTime(t, m.PackPath())
	res, err = m.Install(context.Background(), nil)
	if err != nil || res.Changed {
		t.Fatalf("an install of the pack that is already there changes nothing: %+v %v", res, err)
	}
	if r.hitsOn(packPath) != 1 || fileTime(t, m.PackPath()) != before {
		t.Fatal("the pack was downloaded or rewritten again")
	}
	st := m.Status()
	if st.Installed == nil || st.Installed.Version != "1.0.0" || st.Problem != "" || st.LastFailure != nil || !st.NextTry.IsZero() {
		t.Fatalf("status: %+v", st)
	}
}

func fileTime(t *testing.T, p string) time.Time {
	fi, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	return fi.ModTime()
}

// Status, Load and running the model are local: a client that fails the test on any request is never used.
func TestRunningTheModelMakesNoNetworkCall(t *testing.T) {
	r := newRepo(t)
	r.publish(fixture(t))
	m, _ := manager(t, r)
	if _, err := m.Install(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	offline := &Manager{Dir: m.Dir, Base: m.Base, Client: &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		t.Errorf("a network call to %s", req.URL)
		return nil, errors.New("offline")
	})}}
	before := r.total()
	p, err := offline.Load()
	if err != nil || p == nil {
		t.Fatal(err)
	}
	_ = offline.Status()
	for _, c := range p.Conformance {
		if _, err := p.NewRunner().Propose(c.Observation, c.Legal, true); err != nil {
			t.Fatal(err)
		}
	}
	if r.total() != before {
		t.Fatal("the server was asked something")
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestInstalledPackIsCheckedAgainEveryTimeItIsLoaded(t *testing.T) {
	r := newRepo(t)
	r.publish(fixture(t))
	m, _ := manager(t, r)
	if p, err := m.Load(); p != nil || err != nil {
		t.Fatalf("nothing installed is not an error: %v %v", p, err)
	}
	if _, err := m.Install(context.Background(), nil); err != nil {
		t.Fatal(err)
	}

	// a weight edited on disk: the weights no longer match their hash
	edited := damaged(t, func(p map[string]any) { w := weightsOf(p); w[0] = w[0].(float64) + 0.25 })
	if err := os.WriteFile(m.PackPath(), edited, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Load(); stepOf(err) != "validate" {
		t.Fatalf("a damaged stored pack must be refused at validate: %v", err)
	}
	st := m.Status()
	if st.Installed != nil || !strings.Contains(st.Problem, "not usable and was ignored") || !strings.Contains(st.Problem, "hash") {
		t.Fatalf("status of a damaged pack: %+v", st)
	}

	// vectors edited on disk: validation passes, the self-test does not
	tampered := damaged(t, func(p map[string]any) { l := vector(p, 1)["logits"].([]any); l[3] = l[3].(float64) + 0.5 })
	_ = os.WriteFile(m.PackPath(), tampered, 0o600)
	if _, err := m.Load(); stepOf(err) != "self-test" {
		t.Fatalf("tampered vectors must be refused at self-test: %v", err)
	}

	// truncated, empty, and too large
	for _, bad := range [][]byte{fixture(t)[:1000], {}, bytes.Repeat([]byte("x"), MaxPackBytes+10)} {
		_ = os.WriteFile(m.PackPath(), bad, 0o600)
		if _, err := m.Load(); err == nil {
			t.Fatalf("a stored file of %d bytes was accepted", len(bad))
		}
	}

	// installing repairs it
	res, err := m.Install(context.Background(), nil)
	if err != nil || !res.Changed {
		t.Fatalf("install over a damaged pack: %+v %v", res, err)
	}
	if !bytes.Equal(installed(t, m), fixture(t)) {
		t.Fatal("not repaired")
	}
}

func TestRemove(t *testing.T) {
	r := newRepo(t)
	r.publish(fixture(t))
	m, _ := manager(t, r)
	if had, err := m.Remove(); had || err != nil {
		t.Fatalf("removing nothing: %v %v", had, err)
	}
	if _, err := m.Install(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(m.Dir, "something-else.txt")
	_ = os.WriteFile(other, []byte("not ours"), 0o600)
	if had, err := m.Remove(); !had || err != nil {
		t.Fatalf("remove: %v %v", had, err)
	}
	if got := entries(t, m.Dir); len(got) != 1 || got[0] != "something-else.txt" {
		t.Fatalf("only the pack and its record go: %v", got)
	}
	if st := m.Status(); st.Installed != nil || st.Problem != "" {
		t.Fatalf("status after remove: %+v", st)
	}
}

// ── a failed install changes nothing ─────────────────────────────────────────────

func TestFailedInstallLeavesTheInstalledPackAlone(t *testing.T) {
	good := fixture(t)
	tamper := func(change func(p map[string]any)) []byte { return damaged(t, change) }
	huge := bytes.Repeat([]byte("x"), MaxPackBytes+1)
	gz := func() []byte {
		var b bytes.Buffer
		w := gzip.NewWriter(&b)
		_, _ = w.Write(bytes.Repeat([]byte("x"), 10<<20)) // 10 MB that travels as a few KB
		_ = w.Close()
		return b.Bytes()
	}()

	type scenario struct {
		name  string
		setup func(r *repo)
		step  string
		want  string // a phrase the message must contain
	}
	notJSON := []byte("{not json")
	cases := []scenario{
		{"the server answers 500", func(r *repo) {
			r.route(manifestPath, func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "boom", 500) })
		}, "download", "answered 500"},
		{"the repository is private (404)", func(r *repo) { delete(r.routes, manifestPath) }, "download", "may not be public yet"},
		{"the pack is missing", func(r *repo) {
			r.publish(tamper(func(p map[string]any) { p["description"] = "a newer description" }))
			delete(r.routes, packPath)
		}, "download", "answered 404"},
		{"a manifest that is not JSON", func(r *repo) { r.serve(manifestPath, notJSON) }, "manifest", "not JSON"},
		{"a manifest of another format", func(r *repo) {
			r.serve(manifestPath, manifestFor(SHA256Hex(good), func(m, _ map[string]any) { m["format"] = "zod-model-manifest/2" }))
		}, "manifest", "format"},
		{"a manifest for another model", func(r *repo) {
			r.serve(manifestPath, manifestFor(SHA256Hex(good), func(m, _ map[string]any) { m["name"] = "other" }))
		}, "manifest", "another model"},
		{"a manifest whose latest is not x.y.z", func(r *repo) {
			r.serve(manifestPath, manifestFor(SHA256Hex(good), func(m, _ map[string]any) { m["latest"] = "../1.0.0" }))
		}, "manifest", "x.y.z"},
		{"a manifest with no entry for its latest", func(r *repo) {
			r.serve(manifestPath, manifestFor(SHA256Hex(good), func(m, _ map[string]any) { m["latest"] = "9.9.9" }))
		}, "manifest", "no entry"},
		{"a manifest with a sha256 that is not hex", func(r *repo) {
			r.serve(manifestPath, manifestFor(strings.ToUpper(SHA256Hex(good)), nil))
		}, "manifest", "sha256"},
		{"a manifest oversize", func(r *repo) {
			r.serve(manifestPath, append(manifestFor(SHA256Hex(good), nil), bytes.Repeat([]byte(" "), MaxManifestBytes)...))
		}, "download", "larger than 100000"},
		{"a pack that is not the one the manifest lists", func(r *repo) { r.serve(manifestPath, manifestFor(strings.Repeat("0", 64), nil)) }, "verify", "SHA-256 differs"},
		{"a pack that changed after the manifest was written", func(r *repo) {
			r.publish(tamper(func(p map[string]any) { p["description"] = "a newer description" }))
			r.serve(packPath, append(append([]byte{}, good...), ' '))
		}, "verify", "SHA-256 differs"},
		{"a pack oversize, announced", func(r *repo) {
			r.serve(manifestPath, manifestFor(SHA256Hex(huge), nil))
			r.route(packPath, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Length", strconv.Itoa(len(huge))) // announced: refused before it is read
				_, _ = w.Write(huge[:10])
			})
		}, "download", "larger than 2000000"},
		{"a pack oversize, not announced (streamed)", func(r *repo) {
			r.serve(manifestPath, manifestFor(SHA256Hex(huge), nil))
			r.route(packPath, func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write(huge[:1000])
				w.(http.Flusher).Flush() // no Content-Length: the server cannot say how much is coming
				_, _ = w.Write(huge[1000:])
			})
		}, "download", "larger than 2000000"},
		{"a pack that expands past its limit on the way (gzip)", func(r *repo) {
			r.serve(manifestPath, manifestFor(SHA256Hex(huge), nil))
			r.route(packPath, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Encoding", "gzip")
				_, _ = w.Write(gz)
			})
		}, "download", "larger than 2000000"},
		{"a pack with a changed weight, vouched for by the manifest", func(r *repo) {
			r.publish(tamper(func(p map[string]any) { w := weightsOf(p); w[7] = w[7].(float64) + 0.01 }))
		}, "validate", "hash"},
		{"a pack for another protocol", func(r *repo) {
			r.publish(tamper(func(p map[string]any) { sub(p, "protocol")["hash"] = strings.Repeat("f", 64) }))
		}, "validate", "protocol hash"},
		{"a pack with a status that contradicts itself", func(r *repo) {
			r.publish(tamper(func(p map[string]any) { sub(p, "status")["promoted"] = true }))
		}, "validate", "disagrees"},
		{"a pack with vectors that do not reproduce", func(r *repo) {
			r.publish(tamper(func(p map[string]any) { l := vector(p, 3)["logits"].([]any); l[0] = l[0].(float64) + 0.01 }))
		}, "self-test", "vector 3"},
		{"a pack with re-hashed weights", func(r *repo) {
			r.publish(tamper(func(p map[string]any) {
				w := weightsOf(p)
				w[11] = w[11].(float64) + 0.5
				ws := make([]float64, len(w))
				for i, v := range w {
					ws[i] = v.(float64)
				}
				sub(p, "integrity")["sha256"] = WeightsSHA256(ws)
			}))
		}, "self-test", "disagrees"},
		{"a pack of another version than the manifest says", func(r *repo) {
			r.publish(tamper(func(p map[string]any) { p["version"] = "1.0.1" }))
		}, "verify", "1.0.1"},
		{"a pack of another model than the manifest says", func(r *repo) {
			r.publish(tamper(func(p map[string]any) { p["name"] = "other-model" }))
		}, "verify", "other-model"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := newRepo(t)
			r.publish(good)
			m, _ := manager(t, r)
			if _, err := m.Install(context.Background(), nil); err != nil {
				t.Fatal(err)
			}
			c.setup(r)
			res, err := m.Install(context.Background(), nil)
			if err == nil {
				t.Fatalf("the bad update was installed: %+v", res)
			}
			var se *StepError
			if !errors.As(err, &se) || se.Step != c.step || !strings.Contains(se.Msg, c.want) {
				t.Fatalf("failed at the wrong step or for the wrong reason: %v (want step %s, %q)", err, c.step, c.want)
			}
			if !bytes.Equal(installed(t, m), good) {
				t.Fatal("the installed pack changed")
			}
			if p, err := m.Load(); err != nil || p == nil {
				t.Fatalf("the installed pack is not usable any more: %v", err)
			}
			if got := entries(t, m.Dir); len(got) != 2 {
				t.Fatalf("a failed install left something behind: %v", got)
			}
			st := m.Status()
			if st.LastFailure == nil || st.LastFailure.Step != c.step || st.NextTry.IsZero() || st.Installed == nil {
				t.Fatalf("the failure must be remembered next to the intact pack: %+v", st)
			}
		})
	}
}

// A manifest that names a file outside packs/ is refused without a single request for it.
func TestManifestPathsThatLeaveTheFolderAreRefused(t *testing.T) {
	for _, file := range []string{
		"../../x", "../packs/blind-controller-1.0.0.pack.json", "packs/../../evil.pack.json", "packs/../evil.pack.json", "/etc/passwd", "/model/packs/blind-controller-1.0.0.pack.json",
		"https://evil.example/packs/x.pack.json", "//evil.example/packs/x.pack.json", "packs/x.pack.json?a=b", "packs/x.pack.json#f", "packs/x.json",
		"packs/sub/x.pack.json", `packs\x.pack.json`, "packs/%2e%2e/x.pack.json", "packs/X.pack.json", "packs/ x.pack.json", "packs/x.pack.json\n", "", "x.pack.json", "packs/",
	} {
		t.Run(file, func(t *testing.T) {
			r := newRepo(t)
			trap := []byte("TRAP")
			r.serve("/x", trap)
			r.serve("/evil.pack.json", trap)
			r.serve("/etc/passwd", trap)
			r.serve("/model/evil.pack.json", trap)
			r.serve(manifestPath, manifestFor(SHA256Hex(fixture(t)), func(_, e map[string]any) { e["file"] = file }))
			m, _ := manager(t, r)
			_, err := m.Install(context.Background(), nil)
			if stepOf(err) != "manifest" {
				t.Fatalf("a manifest listing %q must be refused at the manifest step: %v", file, err)
			}
			if r.total() != 1 || r.hitsOn(manifestPath) != 1 {
				t.Fatalf("nothing but the manifest may be requested: %v", r.hits)
			}
			if _, statErr := os.Stat(m.PackPath()); statErr == nil {
				t.Fatal("something was installed")
			}
		})
	}
}

func TestRedirectsStayOnTheSameHost(t *testing.T) {
	other := newRepo(t) // another host (another port)
	other.publish(fixture(t))
	r := newRepo(t)
	r.route(manifestPath, func(w http.ResponseWriter, req *http.Request) {
		http.Redirect(w, req, other.srv.URL+manifestPath, http.StatusFound)
	})
	m, _ := manager(t, r)
	_, err := m.Install(context.Background(), nil)
	if stepOf(err) != "download" || !strings.Contains(err.Error(), "another host") {
		t.Fatalf("a redirect to another host must be refused: %v", err)
	}
	if other.total() != 0 {
		t.Fatal("the other host was contacted")
	}

	loop := newRepo(t)
	loop.route(manifestPath, func(w http.ResponseWriter, req *http.Request) { http.Redirect(w, req, manifestPath, http.StatusFound) })
	m2, _ := manager(t, loop)
	if _, err := m2.Install(context.Background(), nil); stepOf(err) != "download" {
		t.Fatalf("a redirect loop: %v", err)
	}

	// a redirect within the same host is followed, for the manifest and for the pack
	same := newRepo(t)
	same.publish(fixture(t))
	same.route("/old/manifest.json", func(w http.ResponseWriter, req *http.Request) {
		http.Redirect(w, req, manifestPath, http.StatusMovedPermanently)
	})
	same.route("/old/packs/blind-controller-1.0.0.pack.json", func(w http.ResponseWriter, req *http.Request) { http.Redirect(w, req, packPath, http.StatusFound) })
	m3 := &Manager{Dir: filepath.Join(t.TempDir(), "m"), Base: same.srv.URL + "/old/"}
	if res, err := m3.Install(context.Background(), nil); err != nil || !res.Changed {
		t.Fatalf("a redirect within the host is followed: %+v %v", res, err)
	}
}

func TestSlowAndUnreachableServersAreDownloadFailures(t *testing.T) {
	r := newRepo(t)
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	r.route(manifestPath, func(w http.ResponseWriter, req *http.Request) {
		select {
		case <-release:
		case <-req.Context().Done():
		}
	})
	m, _ := manager(t, r)
	m.Client = &http.Client{Timeout: 150 * time.Millisecond}
	if _, err := m.Install(context.Background(), nil); stepOf(err) != "download" {
		t.Fatalf("a server that never answers: %v", err)
	}
	m.Client = nil
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if _, err := m.Install(ctx, nil); stepOf(err) != "download" {
		t.Fatalf("a cancelled install: %v", err)
	}

	gone := newRepo(t)
	base := gone.base()
	gone.srv.Close()
	m2 := &Manager{Dir: filepath.Join(t.TempDir(), "m"), Base: base, Now: newClock().Now}
	_, err := m2.Install(context.Background(), nil)
	if stepOf(err) != "download" || !strings.Contains(err.Error(), "could not reach") {
		t.Fatalf("nothing is listening: %v", err)
	}
}

func TestAnInstallThatCannotWriteSaysSoAndLeavesNothing(t *testing.T) {
	r := newRepo(t)
	r.publish(fixture(t))
	m, _ := manager(t, r)
	if err := os.MkdirAll(m.PackPath(), 0o700); err != nil { // a directory where the file should go: the rename cannot succeed
		t.Fatal(err)
	}
	_, err := m.Install(context.Background(), nil)
	if stepOf(err) != "install" {
		t.Fatalf("expected the install step to fail: %v", err)
	}
	for _, name := range entries(t, m.Dir) {
		if strings.HasSuffix(name, ".tmp") {
			t.Fatalf("a temporary file was left behind: %s", name)
		}
	}
}

// ── the retry throttle ────────────────────────────────────────────────────────────

func TestAutomaticRetriesWaitHalfAnHourAfterAFailure(t *testing.T) {
	r := newRepo(t)
	r.route(manifestPath, func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "down", 503) })
	m, clk := manager(t, r)
	ctx := context.Background()

	if _, err := m.Ensure(ctx, nil); stepOf(err) != "download" {
		t.Fatalf("the first attempt goes out and fails: %v", err)
	}
	if r.total() != 1 {
		t.Fatalf("one request: %v", r.hits)
	}
	st := m.Status()
	if st.LastFailure == nil || st.LastFailure.Step != "download" || !st.NextTry.Equal(clk.now.Add(30*time.Minute)) {
		t.Fatalf("status: %+v", st)
	}

	var th *Throttled
	for _, wait := range []time.Duration{0, 10 * time.Minute, 29*time.Minute + 59*time.Second} {
		clk.now = newClock().now.Add(wait)
		if _, err := m.Ensure(ctx, nil); !errors.As(err, &th) {
			t.Fatalf("%v after the failure the next automatic try is not due: %v", wait, err)
		}
	}
	if r.total() != 1 {
		t.Fatalf("a held-back attempt must make no request: %v", r.hits)
	}

	// the person asking is never held back (the clock is at 29 minutes 59 seconds: this is the failure the next try is counted from)
	if _, err := m.Install(ctx, nil); stepOf(err) != "download" {
		t.Fatalf("an explicit install goes out: %v", err)
	}
	if r.total() != 2 {
		t.Fatalf("two requests: %v", r.hits)
	}

	// the throttle is kept on disk: another process (the daemon, after the CLI) is held back too
	m2 := &Manager{Dir: m.Dir, Base: m.Base, Now: clk.Now}
	clk.advance(5 * time.Minute)
	if _, err := m2.Ensure(ctx, nil); !errors.As(err, &th) || r.total() != 2 {
		t.Fatalf("a new Manager on the same folder must still be held back: %v", err)
	}
	clk.advance(24*time.Minute + 59*time.Second) // 29:59 after the last failure
	if _, err := m2.Ensure(ctx, nil); !errors.As(err, &th) || r.total() != 2 {
		t.Fatalf("one second early: %v", err)
	}

	// half an hour after the LAST failure it tries again; this time the repository is back
	clk.advance(time.Second)
	r.publish(fixture(t))
	if res, err := m2.Ensure(ctx, nil); err != nil || !res.Changed {
		t.Fatalf("the retry: %+v %v", res, err)
	}
	st = m2.Status()
	if st.LastFailure != nil || !st.NextTry.IsZero() || st.Installed == nil || st.LastSuccess.IsZero() {
		t.Fatalf("a success clears the failure: %+v", st)
	}
	if _, err := m2.Ensure(ctx, nil); err != nil {
		t.Fatalf("after a success nothing is held back: %v", err)
	}
}

func TestAManagerWithNoFolderRefusesToGuess(t *testing.T) {
	here := t.TempDir()
	t.Chdir(here) // anything written to "the current folder" would land here
	m := &Manager{Base: "http://127.0.0.1:1/model/"}
	defer func() {
		if left := entries(t, here); len(left) != 0 {
			t.Errorf("a Manager with no folder wrote into the working directory: %v", left)
		}
	}()
	if _, err := m.Load(); err == nil {
		t.Error("Load with no folder must not read from the working directory")
	}
	if _, err := m.Install(context.Background(), nil); stepOf(err) != "install" {
		t.Errorf("Install with no folder: %v", err)
	}
}

func TestAGarbledRecordDoesNotBlockAnything(t *testing.T) {
	r := newRepo(t)
	r.publish(fixture(t))
	m, _ := manager(t, r)
	_ = os.MkdirAll(m.Dir, 0o700)
	_ = os.WriteFile(filepath.Join(m.Dir, stateFileName), []byte("{nextTry: tomorrow"), 0o600)
	if _, err := m.Ensure(context.Background(), nil); err != nil {
		t.Fatalf("%v", err)
	}
}

// ── the address ───────────────────────────────────────────────────────────────────

func TestTheModelAddressRules(t *testing.T) {
	for _, c := range []struct {
		base, want string // want "" means refused
	}{
		{"", DefaultBase},
		{"https://example.com/model/", "https://example.com/model/"},
		{"https://example.com/model", "https://example.com/model/"},
		{"http://127.0.0.1:8080/m/", "http://127.0.0.1:8080/m/"},
		{"http://localhost:8080/m/", "http://localhost:8080/m/"},
		{"http://[::1]:9/m/", "http://[::1]:9/m/"},
		{"http://example.com/model/", ""},
		{"ftp://example.com/model/", ""},
		{"file:///tmp/model/", ""},
		{"https://user:pass@example.com/model/", ""},
		{"https://example.com/model/?token=x", ""},
		{"https://example.com/model/#x", ""},
		{"not an address", ""},
		{"https://", ""},
	} {
		u, err := (&Manager{Base: c.base}).base()
		switch {
		case c.want == "" && err == nil:
			t.Errorf("%q was accepted as %s", c.base, u)
		case c.want != "" && (err != nil || u.String() != c.want):
			t.Errorf("%q: %v %v, want %s", c.base, u, err, c.want)
		}
	}
	if DefaultBase != "https://raw.githubusercontent.com/zodagent/zod-blind-controller/main/model/" {
		t.Error("the default address")
	}
}

func TestCleanMakesPackTextSafeToPrint(t *testing.T) {
	if got := Clean("G1\x1b[31m red\r\nline two", 100); strings.ContainsAny(got, "\x1b\r\n ") || !strings.Contains(got, "G1") {
		t.Errorf("%q", got)
	}
	if got := Clean(strings.Repeat("a", 50), 10); len([]rune(got)) != 11 {
		t.Errorf("%q", got)
	}
}
