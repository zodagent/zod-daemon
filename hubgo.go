package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/zodagent/zod-daemon/hub"
)

// The hub's adapters to this daemon: its files on this daemon's disk, its model keys, the daemon's tools and HTTP API in process, and the sessions of MCP clients.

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

// hubLink gives the Go hub the daemon's tools, in process: no token, no pairing, no round trip over HTTP. A call for a client's run is put on that client's own record.
type hubLink struct{ d *Daemon }

func (l hubLink) Tools(ctx context.Context) []hub.ToolDef {
	res := l.d.handleRPC(ctx, rpcRequest{Method: "tools/list", ID: json.RawMessage("1")})
	var out struct {
		Result struct {
			Tools []struct {
				Name        string         `json:"name"`
				Description string         `json:"description"`
				InputSchema map[string]any `json:"inputSchema"`
			} `json:"tools"`
		} `json:"result"`
	}
	b, _ := json.Marshal(res)
	_ = json.Unmarshal(b, &out)
	var list []hub.ToolDef
	for _, t := range out.Result.Tools {
		list = append(list, hub.ToolDef{Name: t.Name, Description: t.Description, Parameters: t.InputSchema})
	}
	return list
}

func (l hubLink) Call(ctx context.Context, name string, args map[string]any, onBehalf string) hub.CallResult {
	c := caller{session: labelHub, name: labelHub, hub: true}
	if h := l.d.sessions.lookup(onBehalf); onBehalf != "" && h != nil {
		c = caller{session: onBehalf, name: h.Client, version: h.Version, hub: true}
	}
	res := l.d.callTool(withCaller(ctx, c), name, args)
	var out hub.CallResult
	out.OK, _ = res["isError"].(bool)
	out.OK = !out.OK
	var texts []string
	for _, c := range asAnyList(res["content"]) {
		m, _ := c.(map[string]any)
		switch m["type"] {
		case "text":
			t, _ := m["text"].(string)
			texts = append(texts, t)
		case "image":
			data, _ := m["data"].(string)
			mime, _ := m["mimeType"].(string)
			if out.Image == "" && data != "" {
				out.Image = "data:" + orStr(mime, "image/jpeg") + ";base64," + data
			}
		}
	}
	out.Text = strings.Join(texts, "\n")
	return out
}

// API is the daemon's own HTTP API called in process with the admin token (connectors, tasks ...).
func (l hubLink) API(ctx context.Context, method, path string, body any) (int, map[string]any) {
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequestWithContext(ctx, method, path, rd)
	req.Header.Set("Authorization", "Bearer "+l.d.admin)
	req.Header.Set(hubHeader, "1")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	l.d.apiOnce.Do(func() { l.d.apiH = l.d.handler() })
	l.d.apiH.ServeHTTP(rec, req)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

func asAnyList(v any) []any {
	switch t := v.(type) {
	case []any:
		return t
	case []map[string]any:
		out := make([]any, len(t))
		for i, m := range t {
			out[i] = m
		}
		return out
	}
	return nil
}

// goHub is this daemon's hub in Go, made on first use.
func (d *Daemon) goHub() *hub.Hub {
	d.ghubMu.Lock()
	defer d.ghubMu.Unlock()
	if d.ghub == nil {
		d.ghub = hub.New(hub.Options{
			Files:    hubDisk{&d.hub},
			Secrets:  hubKeys{},
			Version:  Version,
			Sessions: hubSessions{&d.sessions},
			Link:     hubLink{d},
			StepWait: hubWait(), ListenWait: hubWait(),
			Notify:      func(t, b string) { go osNotify(t, b) },
			PickFolder:  pickFolder,
			PickFiles:   pickFiles,
			SavePicture: savePasted,
		})
		go func() { // what the daemon ran for a routine while the app was closed is brought in, as the page used to do
			tick := time.NewTicker(time.Minute)
			defer tick.Stop()
			time.Sleep(2 * time.Second)
			for {
				d.ghub.PullRoutines(context.Background())
				select {
				case <-d.quit:
					return
				case <-tick.C:
				}
			}
		}()
	}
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
		body, _ := req["body"].(map[string]any)
		b, _ := json.Marshal(d.goHub().Step(ctx, who, s("step"), body))
		return hubReply{Status: 200, JSON: b}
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

// hubCall sends one request to the hub. The caller is set by the daemon, never taken from what a page or a client sent.
func (d *Daemon) hubCall(ctx context.Context, req map[string]any) (hubReply, error) {
	return d.goHubCall(ctx, req), nil
}

// hubWait is how long a zod_next or zod_listen waits for the next ask (ZOD_HUB_WAIT_MS shortens it, for tests); 0 is the hub's own (20 and 25 seconds).
func hubWait() time.Duration {
	n, _ := strconv.Atoi(os.Getenv("ZOD_HUB_WAIT_MS"))
	return time.Duration(n) * time.Millisecond
}
