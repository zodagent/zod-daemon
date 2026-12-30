package main

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/zodagent/zod-daemon/hub"
)

// The hub in Go (package hub), running inside this daemon. ZOD_HUB_ENGINE=go uses it in place of the Bun sidecar of hubhost.go; the sidecar goes when the Go hub has everything.

func hubEngineGo() bool { return os.Getenv("ZOD_HUB_ENGINE") == "go" }

// hubDisk is the hub's files on this daemon's disk (hub/files), through the store that tells every window of each change.
type hubDisk struct{ s *hubStore }

func (d hubDisk) Read(p string) (string, bool) {
	t, _, err := d.s.get(p)
	return t, err == nil
}
func (d hubDisk) Write(p, text string) error { _, err := d.s.put(p, text, false); return err }
func (d hubDisk) Remove(p string) error      { _, err := d.s.remove(p); return err }
func (d hubDisk) List(dir string) []hub.Entry {
	abs := hubFilesDir()
	if dir = strings.Trim(dir, "/"); dir != "" {
		a, _, err := hubPath(dir)
		if err != nil {
			return nil
		}
		abs = a
	}
	ents, err := os.ReadDir(abs)
	if err != nil {
		return nil
	}
	var out []hub.Entry
	for _, e := range ents {
		if strings.HasPrefix(e.Name(), ".tmp-") {
			continue
		}
		fi, err := e.Info()
		if err != nil {
			continue
		}
		en := hub.Entry{Name: e.Name(), Dir: e.IsDir(), MTime: fi.ModTime().UnixMilli()}
		if !e.IsDir() {
			en.Size = fi.Size()
		}
		out = append(out, en)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// hubKeys are the model keys in the daemon's private secrets file.
type hubKeys struct{}

func (hubKeys) Get(n string) string {
	hubSecretsMu.Lock()
	defer hubSecretsMu.Unlock()
	return readHubSecrets()[n]
}
func (hubKeys) Set(n, v string) {
	hubSecretsMu.Lock()
	defer hubSecretsMu.Unlock()
	m := readHubSecrets()
	if v == "" {
		delete(m, n)
	} else {
		m[n] = v
	}
	b, _ := json.Marshal(m)
	_ = os.MkdirAll(hubDir(), 0o700)
	_ = writeAtomic(hubSecretsFile(), b, 0o600)
}

// hubSessions gives the hub what MCP clients did (sessions.go).
type hubSessions struct{ s *sessionStore }

func asMap(v any) map[string]any {
	b, _ := json.Marshal(v)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	return m
}

func (h hubSessions) Heads(limit int) []map[string]any {
	var out []map[string]any
	for _, x := range h.s.list(limit) {
		out = append(out, asMap(x))
	}
	return out
}
func (h hubSessions) Get(id string, limit int) (map[string]any, []map[string]any, bool) {
	head, calls := h.s.get(id, 0, limit)
	if head == nil {
		return nil, nil, false
	}
	var cs []map[string]any
	for _, c := range calls {
		cs = append(cs, asMap(c))
	}
	return asMap(head), cs, true
}
func (h hubSessions) Remove(id string) { h.s.remove(id) }

var goHubOnce sync.Once

// goHub is this daemon's hub in Go, made on first use.
func (d *Daemon) goHub() *hub.Hub {
	goHubOnce.Do(func() {
		d.ghub = hub.New(hub.Options{
			Files:    hubDisk{&d.hub},
			Secrets:  hubKeys{},
			Version:  Version,
			Sessions: hubSessions{&d.sessions},
			Notify:   func(t, b string) { go osNotify(t, b) },
		})
	})
	return d.ghub
}

func (d *Daemon) goHubCall(ctx context.Context, req map[string]any) hubReply {
	s := func(k string) string { v, _ := req[k].(string); return v }
	var who hub.Caller
	if c, ok := req["caller"].(map[string]any); ok {
		who.Kind, _ = c["kind"].(string)
		who.Session, _ = c["session"].(string)
		who.Client, _ = c["client"].(string)
	}
	if req["op"] == "step" {
		b, _ := json.Marshal(map[string]any{"ok": false, "error": "the steps are not in the Go hub yet"})
		return hubReply{Status: 501, JSON: b}
	}
	r := d.goHub().Handle(ctx, hub.Request{Method: s("method"), Path: s("path"), Search: s("search"), Body: s("body"), Site: s("site"), Caller: who})
	out := hubReply{Status: r.Status, Text: r.Text, DataURL: r.DataURL}
	if r.JSON != nil {
		out.JSON, _ = json.Marshal(r.JSON)
	}
	return out
}

// goHubEvents streams the Go hub's events to a window.
func (d *Daemon) goHubEvents(w http.ResponseWriter, r *http.Request) {
	rc := http.NewResponseController(w)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	ch := make(chan string, 256)
	stop := d.goHub().Subscribe(func(s string) {
		select {
		case ch <- s:
		default: // a window that cannot keep up misses events; it reads the files again when its stream comes back
		}
	})
	defer stop()
	write := func(s string) bool {
		_ = rc.SetWriteDeadline(time.Now().Add(sseWriteLimit))
		_, err := w.Write([]byte(s))
		return err == nil && rc.Flush() == nil
	}
	if !write(": open\n\n") {
		return
	}
	tick := time.NewTicker(20 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-d.quit:
			return
		case s := <-ch:
			if !write("data: " + s + "\n\n") {
				return
			}
		case <-tick.C:
			if !write(": keepalive\n\n") {
				return
			}
		}
	}
}

var _ = filepath.Join
