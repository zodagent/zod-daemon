package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"time"
)

// Connectors: other MCP servers (stdio) that the daemon starts and speaks to, so the Zod app and any MCP client get their tools through the one daemon.
// A connector's tools are offered as <id>__<tool>. Starting one runs a command on this computer, so it is the same switch as the shell (access shell),
// and only the admin API can add or start one: an agent calling tools cannot.

type connSpec struct {
	Name    string            `json:"name"`
	Command string            `json:"command"`
	Args    []string          `json:"args,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
	Enabled bool              `json:"enabled"`
	Custom  bool              `json:"custom,omitempty"`
}

type connTool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"`
}

type connProc struct {
	id      string
	spec    connSpec
	cmd     *exec.Cmd
	in      io.WriteCloser
	mu      sync.Mutex
	seq     int64
	pending map[int64]chan json.RawMessage
	tools   []connTool
	status  string // connecting, connected, failed, stopped
	err     string
}

type connectors struct {
	mu    sync.Mutex
	procs map[string]*connProc
}

// the servers people most often add; each needs Node (npx) on this computer
var connCatalog = []struct {
	ID, Name, Cat, Desc string
	Command             string
	Args                []string
	Popular             bool
}{
	{"memory", "Memory", "Productivity", "A small knowledge graph the agent can remember things in.", "npx", []string{"-y", "@modelcontextprotocol/server-memory"}, true},
	{"sequential-thinking", "Sequential thinking", "Productivity", "Step-by-step problem solving with revisions.", "npx", []string{"-y", "@modelcontextprotocol/server-sequential-thinking"}, false},
	{"context7", "Context7", "Developer", "Up-to-date library documentation.", "npx", []string{"-y", "@upstash/context7-mcp"}, true},
	{"playwright", "Playwright", "Developer", "Drive a separate browser: pages, forms, screenshots.", "npx", []string{"-y", "@playwright/mcp@latest"}, false},
	{"filesystem", "Filesystem (home folder)", "Developer", "Read and write files under your home folder through the reference server.", "npx", []string{"-y", "@modelcontextprotocol/server-filesystem", "~"}, false},
}

func loadConnSpecs() map[string]connSpec {
	out := map[string]connSpec{}
	if b, err := os.ReadFile(path("connectors.json")); err == nil {
		_ = json.Unmarshal(b, &out)
	}
	return out
}

func saveConnSpecs(m map[string]connSpec) error {
	if err := ensureDir(); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(m, "", "  ")
	tmp := path("connectors.json.tmp")
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path("connectors.json"))
}

func (d *Daemon) connList() *connectors {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.conns == nil {
		d.conns = &connectors{procs: map[string]*connProc{}}
	}
	return d.conns
}

func specFor(id string) (connSpec, bool) {
	if s, ok := loadConnSpecs()[id]; ok {
		return s, true
	}
	for _, c := range connCatalog {
		if c.ID == id {
			return connSpec{Name: c.Name, Command: c.Command, Args: c.Args}, true
		}
	}
	return connSpec{}, false
}

func expandHome(args []string) []string {
	home, _ := os.UserHomeDir()
	out := make([]string, len(args))
	for i, a := range args {
		if a == "~" {
			a = home
		}
		out[i] = a
	}
	return out
}

func (p *connProc) send(v any) error {
	b, _ := json.Marshal(v)
	p.mu.Lock()
	defer p.mu.Unlock()
	_, err := p.in.Write(append(b, '\n'))
	return err
}

// request sends a JSON-RPC request and waits for its answer.
func (p *connProc) request(ctx context.Context, method string, params any, timeout time.Duration) (json.RawMessage, error) {
	p.mu.Lock()
	p.seq++
	id := p.seq
	ch := make(chan json.RawMessage, 1)
	p.pending[id] = ch
	p.mu.Unlock()
	defer func() { p.mu.Lock(); delete(p.pending, id); p.mu.Unlock() }()
	if err := p.send(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params}); err != nil {
		return nil, err
	}
	select {
	case raw, ok := <-ch:
		if !ok {
			return nil, errors.New("the connector stopped")
		}
		var m struct {
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal(raw, &m) != nil {
			return nil, errors.New("the connector sent something unreadable")
		}
		if m.Error != nil {
			return nil, errors.New(m.Error.Message)
		}
		return m.Result, nil
	case <-time.After(timeout):
		return nil, errors.New("the connector did not answer in time")
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (p *connProc) readLoop(r io.Reader) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 1<<20), 32<<20)
	for sc.Scan() {
		var m struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		line := append([]byte(nil), sc.Bytes()...)
		if json.Unmarshal(line, &m) != nil || m.Method != "" || len(m.ID) == 0 {
			continue // a notification or a request of the server's: not needed here
		}
		var id int64
		if json.Unmarshal(m.ID, &id) != nil {
			continue
		}
		p.mu.Lock()
		ch := p.pending[id]
		p.mu.Unlock()
		if ch != nil {
			ch <- line
		}
	}
	p.mu.Lock()
	for id, ch := range p.pending {
		close(ch)
		delete(p.pending, id)
	}
	if p.status != "stopped" {
		p.status = "failed"
		if p.err == "" {
			p.err = "the connector exited"
		}
	}
	p.mu.Unlock()
}

func (d *Daemon) connect(id string) error {
	if !d.groupOn("shell") {
		return errors.New("starting a connector runs a command here: switch shell access on first (zod-daemon access shell on)")
	}
	spec, ok := specFor(id)
	if !ok {
		return fmt.Errorf("no connector %q", id)
	}
	cs := d.connList()
	cs.mu.Lock()
	if old := cs.procs[id]; old != nil && old.status == "connected" {
		cs.mu.Unlock()
		return nil
	}
	cs.mu.Unlock()
	if _, err := exec.LookPath(spec.Command); err != nil {
		return fmt.Errorf("%s is not installed on this computer (it is needed to start %s)", spec.Command, spec.Name)
	}
	cmd := exec.Command(spec.Command, expandHome(spec.Args)...)
	cmd.Env = os.Environ()
	for k, v := range spec.Env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	setupGroup(cmd)
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	cmd.Stderr = nil
	if err := cmd.Start(); err != nil {
		return err
	}
	p := &connProc{id: id, spec: spec, cmd: cmd, in: in, pending: map[int64]chan json.RawMessage{}, status: "connecting"}
	cs.mu.Lock()
	cs.procs[id] = p
	cs.mu.Unlock()
	go p.readLoop(out)
	go func() { _ = cmd.Wait() }()

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second) // the first npx start downloads the package
	defer cancel()
	fail := func(e error) error {
		p.mu.Lock()
		p.status, p.err = "failed", e.Error()
		p.mu.Unlock()
		killProcessTree(cmd)
		return e
	}
	if _, err := p.request(ctx, "initialize", map[string]any{"protocolVersion": "2025-03-26", "capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "zod-daemon", "version": Version}}, 90*time.Second); err != nil {
		return fail(err)
	}
	_ = p.send(map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"})
	raw, err := p.request(ctx, "tools/list", map[string]any{}, 30*time.Second)
	if err != nil {
		return fail(err)
	}
	var tl struct {
		Tools []connTool `json:"tools"`
	}
	_ = json.Unmarshal(raw, &tl)
	p.mu.Lock()
	p.tools, p.status, p.err = tl.Tools, "connected", ""
	p.mu.Unlock()
	specs := loadConnSpecs()
	spec.Enabled = true
	specs[id] = spec
	_ = saveConnSpecs(specs)
	d.logf("connector %s connected (%d tools)", id, len(tl.Tools))
	return nil
}

func (d *Daemon) disconnect(id string, forget bool) {
	cs := d.connList()
	cs.mu.Lock()
	p := cs.procs[id]
	delete(cs.procs, id)
	cs.mu.Unlock()
	if p != nil {
		p.mu.Lock()
		p.status = "stopped"
		p.mu.Unlock()
		killProcessTree(p.cmd)
	}
	specs := loadConnSpecs()
	if s, ok := specs[id]; ok {
		if forget { // one of the catalog can be connected again from there
			delete(specs, id)
		} else {
			s.Enabled = false
			specs[id] = s
		}
		_ = saveConnSpecs(specs)
	}
}

// stopConnectors ends every connector (the daemon is quitting).
func (d *Daemon) stopConnectors() {
	cs := d.connList()
	cs.mu.Lock()
	defer cs.mu.Unlock()
	for _, p := range cs.procs {
		p.mu.Lock()
		p.status = "stopped"
		p.mu.Unlock()
		killProcessTree(p.cmd)
	}
}

// startConnectors brings back the connectors that were on when the daemon last ran.
func (d *Daemon) startConnectors() {
	for id, s := range loadConnSpecs() {
		if !s.Enabled {
			continue
		}
		go func(id string) {
			if err := d.connect(id); err != nil {
				d.logf("connector %s did not start: %v", id, err)
			}
		}(id)
	}
}

// connectorTools are the tools of every connected connector, named <id>__<tool>.
func (d *Daemon) connectorTools() []map[string]any {
	cs := d.connList()
	cs.mu.Lock()
	defer cs.mu.Unlock()
	var out []map[string]any
	for id, p := range cs.procs {
		p.mu.Lock()
		if p.status == "connected" {
			for _, t := range p.tools {
				var sch any = map[string]any{"type": "object", "properties": map[string]any{}}
				if len(t.InputSchema) > 0 {
					_ = json.Unmarshal(t.InputSchema, &sch)
				}
				out = append(out, map[string]any{"name": id + "__" + t.Name, "description": "[" + p.spec.Name + "] " + t.Description, "inputSchema": sch})
			}
		}
		p.mu.Unlock()
	}
	sort.Slice(out, func(i, j int) bool { return out[i]["name"].(string) < out[j]["name"].(string) })
	return out
}

// callConnector runs one connector tool; ok is false when the name is not a connector tool.
func (d *Daemon) callConnector(ctx context.Context, name string, args map[string]any) (map[string]any, bool) {
	id, tool, found := strings.Cut(name, "__")
	if !found {
		return nil, false
	}
	cs := d.connList()
	cs.mu.Lock()
	p := cs.procs[id]
	cs.mu.Unlock()
	if p == nil {
		return nil, false
	}
	p.mu.Lock()
	up := p.status == "connected"
	p.mu.Unlock()
	if !up {
		return textOut(map[string]any{"error": "the connector " + id + " is not running"}, true), true
	}
	if args == nil {
		args = map[string]any{}
	}
	raw, err := p.request(ctx, "tools/call", map[string]any{"name": tool, "arguments": args}, 5*time.Minute)
	if err != nil {
		return textOut(map[string]any{"error": err.Error()}, true), true
	}
	var res map[string]any
	if json.Unmarshal(raw, &res) != nil || res == nil {
		return textOut(string(raw), false), true
	}
	return res, true
}

// ---- the admin API (the Zod app's Connectors screen) ----

func (d *Daemon) connectorsAPI(w http.ResponseWriter, r *http.Request) {
	specs := loadConnSpecs()
	cs := d.connList()
	servers := []map[string]any{}
	seen := map[string]bool{}
	add := func(id, name string) {
		seen[id] = true
		row := map[string]any{"id": id, "name": name, "status": "disconnected", "tools": []any{}, "transport": "stdio"}
		cs.mu.Lock()
		p := cs.procs[id]
		cs.mu.Unlock()
		if p != nil {
			p.mu.Lock()
			row["status"] = p.status
			if p.err != "" {
				row["error"] = p.err
			}
			tl := []any{}
			for _, t := range p.tools {
				tl = append(tl, map[string]any{"name": t.Name, "description": t.Description})
			}
			row["tools"] = tl
			p.mu.Unlock()
		}
		servers = append(servers, row)
	}
	for id, s := range specs {
		if s.Enabled || cs.procs[id] != nil {
			add(id, s.Name)
		}
	}
	known := []map[string]any{} // set up here but switched off: a relay that uses one says so, and it can be connected again by its id
	for id, s := range specs {
		if !seen[id] {
			known = append(known, map[string]any{"id": id, "name": s.Name})
		}
	}
	catalog := []map[string]any{}
	for _, c := range connCatalog {
		catalog = append(catalog, map[string]any{"id": c.ID, "name": c.Name, "cat": c.Cat, "desc": c.Desc, "transport": "stdio", "popular": c.Popular, "added": seen[c.ID]})
	}
	writeJSON(w, 200, map[string]any{"ok": true, "servers": servers, "known": known, "catalog": catalog})
}

func (d *Daemon) connectorsOp(op string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, 405, map[string]any{"ok": false, "error": "use POST"})
			return
		}
		var b struct {
			ID      string            `json:"id"`
			Name    string            `json:"name"`
			Command string            `json:"command"`
			Args    []string          `json:"args"`
			Env     map[string]string `json:"env"`
		}
		_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&b)
		id := strings.TrimSpace(b.ID)
		if id == "" || strings.Contains(id, "__") {
			writeJSON(w, 400, map[string]any{"ok": false, "error": "a connector needs an id (without double underscores)"})
			return
		}
		switch op {
		case "connect":
			if b.Command != "" { // a custom server
				specs := loadConnSpecs()
				specs[id] = connSpec{Name: orStr(b.Name, id), Command: b.Command, Args: b.Args, Env: b.Env, Custom: true}
				_ = saveConnSpecs(specs)
			}
			if err := d.connect(id); err != nil {
				writeJSON(w, 200, map[string]any{"ok": false, "error": err.Error()})
				return
			}
		case "disconnect":
			d.disconnect(id, false)
		case "remove":
			d.disconnect(id, true)
		}
		writeJSON(w, 200, map[string]any{"ok": true})
	}
}
