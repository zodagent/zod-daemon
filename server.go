package main

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/zodagent/zod-daemon/hub"
	"net"
	"net/http"
	"os"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/zodagent/zod-daemon/observe"
)

const notConnected = "Chrome is not connected. Install the Zod Browser extension (https://github.com/zodagent/zod-browser-extension/releases/latest), keep Chrome open, and it pairs with this daemon by itself within a few seconds."

type extClient struct {
	conn  *websocket.Conn
	name  string
	ver   string
	ext   string // the extension's own id (chrome.runtime.id), from its hello: the origin it may call from is chrome-extension://<ext>
	hello bool
	ultra bool // the extension speaks ultra_snapshot / ultra_act
}

type result struct {
	val json.RawMessage
	err string
}

// Daemon is the running process: the extension link, the control API and the MCP endpoint.
type Daemon struct {
	admin    string
	exposed  bool   // listening beyond this computer: the extension must present the admin token, nothing is handed out
	extToken string // the pairing token the extension reads from /api/browser; new for every run
	port     int
	started  time.Time
	paused   atomic.Bool
	quit     chan struct{}
	restart  atomic.Bool
	logf     func(format string, a ...any)

	mu      sync.Mutex
	clients map[*extClient]struct{}
	current *extClient
	seq     int64
	waiting map[int64]chan result

	conns *connectors // MCP servers this daemon runs for the person (connectors.go)

	tokens   pairingStore // one token per paired browser, revocable (auth.go)
	guesses  guessLimiter // wrong pairings, counted per address
	hub      hubStore     // the hub's files, the source of truth for the app (hubstore.go)
	sessions sessionStore // what each MCP client did, kept on disk for the app to show as a chat (sessions.go)
	ghubMu   sync.Mutex
	apiOnce  sync.Once
	apiH     http.Handler  // the daemon's own HTTP API, for the in-process hub
	ghub     *hub.Hub      // the hub in Go (hubgo.go)
	savings  savingsLedger // what the cost-saving layer spared the clients (savings.go)

	activity activityLog  // who called which tool: the feed the Zod app shows (activity.go); no arguments, no results
	pairings atomic.Int64 // web pages paired since the daemon started; only so the event stream can tell the app that something changed

	observed observe.Log // how its tool calls came out and how many routines wait for a slot: numbers only, shown in the status, read by nothing (shadow-only; see package observe)

	pairMu   sync.Mutex
	pairCode string
	pairExp  time.Time
}

func newDaemon(admin string, logf func(string, ...any)) *Daemon {
	return &Daemon{
		admin:    admin,
		extToken: randomHex(24),
		started:  time.Now(),
		quit:     make(chan struct{}),
		logf:     logf,
		clients:  map[*extClient]struct{}{},
		waiting:  map[int64]chan result{},
	}
}

func (d *Daemon) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/zod-browser", d.wsExtension)
	mux.HandleFunc("/api/browser/hello", d.guard(false, func(w http.ResponseWriter, r *http.Request) {
		d.mu.Lock()
		connected := d.current != nil && d.current.hello
		d.mu.Unlock()
		writeJSON(w, 200, map[string]any{"ok": true, "app": "zod-bridge", "daemon": true, "version": Version, "enabled": !d.paused.Load(), "connected": connected, "password": passwordSet(), "apiLevel": APILevel, "os": runtime.GOOS, "arch": runtime.GOARCH})
	}))
	mux.HandleFunc("/api/browser", d.guard(false, func(w http.ResponseWriter, r *http.Request) {
		if d.exposed && !d.isAdmin(r) { // on a network the pairing token is not given to whoever asks
			writeJSON(w, 401, map[string]any{"ok": false, "error": "this daemon is on a network: use its admin token (zod-daemon token) as the extension's token"})
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "token": d.extToken, "enabled": !d.paused.Load(), "bridge": true})
	}))
	mux.HandleFunc("/api/pair", d.guard(false, d.pair))
	mux.HandleFunc("/api/browser/pair-code", d.guard(false, d.extPairCode))
	mux.HandleFunc("/api/daemon/status", d.guard(true, func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, d.status()) }))
	mux.HandleFunc("/api/daemon/activity", d.guard(true, d.activityAPI))
	mux.HandleFunc("/api/daemon/events", d.guard(true, d.eventsAPI))
	mux.HandleFunc("/api/daemon/extension/install", d.guard(true, d.extensionInstallAPI))
	mux.HandleFunc("/api/daemon/password", d.guard(true, d.passwordAPI))
	mux.HandleFunc("/api/daemon/pairings", d.guard(true, d.pairingsAPI))
	mux.HandleFunc("/api/daemon/pairings/", d.guard(true, d.pairingsAPI))
	mux.HandleFunc("/api/daemon/hub/", d.guard(true, d.hubAPI))
	mux.HandleFunc("/api/daemon/hubhost", d.guard(true, d.hubHostAPI))
	mux.HandleFunc("/api/daemon/hubhost/", d.guard(true, d.hubHostAPI))
	mux.HandleFunc("/api/daemon/sessions", d.guard(true, d.sessionsAPI))
	mux.HandleFunc("/api/daemon/sessions/", d.guard(true, d.sessionsAPI))
	mux.HandleFunc("/api/daemon/savings", d.guard(true, d.savingsAPI))
	mux.HandleFunc("/api/daemon/pause", d.guard(true, d.post(func() any { d.paused.Store(true); d.logf("tools paused"); return d.status() })))
	mux.HandleFunc("/api/daemon/resume", d.guard(true, d.post(func() any { d.paused.Store(false); d.logf("tools resumed"); return d.status() })))
	mux.HandleFunc("/api/daemon/quit", d.guard(true, d.post(func() any { d.stop(false); return map[string]any{"ok": true, "quitting": true} })))
	mux.HandleFunc("/api/daemon/restart", d.guard(true, d.post(func() any { d.stop(true); return map[string]any{"ok": true, "restarting": true} })))
	mux.HandleFunc("/api/daemon/pair-code", d.guard(true, d.post(func() any { return map[string]any{"ok": true, "code": d.newPairCode(), "seconds": 300} })))
	mux.HandleFunc("/api/daemon/update", d.guard(true, d.updateAPI))
	mux.HandleFunc("/api/daemon/extension/announce", d.guard(true, d.post(func() any { d.announceExtension(); return map[string]any{"ok": true} })))
	mux.HandleFunc("/api/daemon/tasks", d.guard(true, d.tasksList))
	mux.HandleFunc("/api/daemon/tasks/run", d.guard(true, d.tasksRun))
	mux.HandleFunc("/api/daemon/tasks/save", d.guard(true, d.tasksSave))
	mux.HandleFunc("/api/daemon/tasks/set", d.guard(true, d.tasksSet))
	mux.HandleFunc("/api/daemon/tasks/remove", d.guard(true, d.tasksRemove))
	mux.HandleFunc("/api/daemon/tasks/log", d.guard(true, d.tasksLog))
	mux.HandleFunc("/api/daemon/connectors", d.guard(true, d.connectorsAPI))
	for _, op := range []string{"connect", "disconnect", "remove"} {
		mux.HandleFunc("/api/daemon/connectors/"+op, d.guard(true, d.connectorsOp(op)))
	}
	mux.HandleFunc("/mcp", d.guard(true, d.mcpHTTP))
	if os.Getenv("ZOD_DAEMON_DEBUG") != "" { // every request in the log, for finding out why a client does not connect
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			d.logf("request %s %s origin=%q upgrade=%q", r.Method, r.URL.Path, r.Header.Get("Origin"), r.Header.Get("Upgrade"))
			mux.ServeHTTP(w, r)
		})
	}
	return mux
}

// stop ends the process; with again it first asks main to start a fresh copy.
func (d *Daemon) stop(again bool) {
	d.restart.Store(again)
	select {
	case <-d.quit:
	default:
		close(d.quit)
	}
}

func (d *Daemon) status() map[string]any {
	d.mu.Lock()
	defer d.mu.Unlock()
	ext := map[string]any{"connected": false}
	if d.current != nil && d.current.hello {
		ext = map[string]any{"connected": true, "name": d.current.name, "version": d.current.ver}
	}
	return map[string]any{
		"ok": true, "app": "zod-daemon", "version": Version, "port": d.port, "paused": d.paused.Load(),
		"uptimeSeconds": int(time.Since(d.started).Seconds()), "extension": ext, "tools": len(allTools()), "tasks": len(loadTasks()), "access": map[string]any{"browser": true, "files": d.groupOn("files"), "shell": d.groupOn("shell"), "pairing": d.groupOn("pairing")},
		"autoUpdate": autoUpdateOn(d.exposed), "extensionVersion": extVersion(),
		"apiLevel": APILevel, "os": runtime.GOOS, "arch": runtime.GOARCH, "password": passwordSet(), "exposed": d.exposed, "pairedBrowsers": len(d.tokens.all()), "extensionPath": extPathIfInstalled(), "mcpClients": d.mcpClientCount(), "sessions": d.sessions.count(), "recording": recording(d.exposed), "savings": d.savings.snapshot(),
		"observed": d.observed.Snapshot(), // numbers about its own work; shadow-only, nothing acts on them (package observe)
	}
}

func (d *Daemon) isAdmin(r *http.Request) bool {
	h := r.Header.Get("Authorization")
	t := strings.TrimSpace(strings.TrimPrefix(h, "Bearer "))
	return t != "" && (subtle.ConstantTimeCompare([]byte(t), []byte(d.admin)) == 1 || d.tokens.valid(t))
}

// guard enforces the Origin rule (only the extension, no Origin, or an allowed page such as the PWA) and, for admin routes, the bearer token.
func (d *Daemon) guard(admin bool, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		cfg := loadConfig()
		if !originAllowed(origin, cfg) {
			http.Error(w, "this page is not allowed to use the Zod daemon (zod-daemon origin add <address>)", http.StatusForbidden)
			return
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		if origin != "" && !strings.HasPrefix(origin, "chrome-extension://") {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Vary", "Origin")
			w.Header().Set("Access-Control-Allow-Headers", "authorization, content-type, mcp-session-id, last-event-id")
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
			w.Header().Set("Access-Control-Allow-Private-Network", "true")
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if admin && !d.isAdmin(r) {
			writeJSON(w, 401, map[string]any{"ok": false, "error": "missing or wrong token (zod-daemon token)"})
			return
		}
		next(w, r)
	}
}

func (d *Daemon) post(f func() any) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, 405, map[string]any{"ok": false, "error": "use POST"})
			return
		}
		writeJSON(w, 200, f())
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// ── pairing for web pages (the PWA) ───────────────────────────────────────────────

func (d *Daemon) newPairCode() string {
	d.pairMu.Lock()
	defer d.pairMu.Unlock()
	d.pairCode = strings.ToUpper(randomHex(4))
	d.pairExp = time.Now().Add(5 * time.Minute)
	return d.pairCode
}

// extPairCode gives the connected Chrome extension a one-time pairing code for the web app, so the app in the extension's side panel pairs by itself and
// the person types nothing (the same code `zod-daemon pair` prints, worked in by the extension instead of by hand). Only the extension may ask:
//   - the origin must be chrome-extension://<id> and <id> must be the extension that is connected right now (its hello said so): a web page can never send
//     that origin, and guard has already refused every page that is not allowed;
//   - it must hold the pairing token it was given (or the admin token), as for its socket;
//   - on a network the token is not handed out, so this needs the admin token there too.
func (d *Daemon) extPairCode(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, 405, map[string]any{"ok": false, "error": "use POST"})
		return
	}
	if d.exposed && !d.isAdmin(r) {
		writeJSON(w, 401, map[string]any{"ok": false, "error": "this daemon is on a network: use its admin token"})
		return
	}
	if !d.groupOn("pairing") {
		writeJSON(w, 403, map[string]any{"ok": false, "error": "pairing by the extension is switched off (zod-daemon access pairing on)"})
		return
	}
	id := strings.TrimPrefix(r.Header.Get("Origin"), "chrome-extension://")
	if id == "" || id == r.Header.Get("Origin") {
		writeJSON(w, 403, map[string]any{"ok": false, "error": "only the Zod Browser extension may ask for this"})
		return
	}
	given := []byte(strings.TrimSpace(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")))
	if subtle.ConstantTimeCompare(given, []byte(d.extToken)) != 1 && !d.isAdmin(r) {
		writeJSON(w, 401, map[string]any{"ok": false, "error": "missing or wrong pairing token"})
		return
	}
	d.mu.Lock()
	connected := d.current != nil && d.current.hello && d.current.ext == id
	d.mu.Unlock()
	if !connected {
		writeJSON(w, 403, map[string]any{"ok": false, "error": "that extension is not the one connected to this daemon"})
		return
	}
	d.logf("the extension asked for a pairing code for the web app")
	writeJSON(w, 200, map[string]any{"ok": true, "code": d.newPairCode(), "seconds": 300, "daemon": d.port})
}

// ── the extension link ───────────────────────────────────────────────────────────

func (d *Daemon) wsExtension(w http.ResponseWriter, r *http.Request) {
	origin := r.Header.Get("Origin")
	if origin != "" && !strings.HasPrefix(origin, "chrome-extension://") {
		d.logf("refused a socket from %s", origin)
		http.Error(w, "only the Zod Browser extension may use this", http.StatusForbidden)
		return
	}
	if r.Header.Get("Upgrade") == "" {
		http.Error(w, "expected a WebSocket", http.StatusBadRequest) // the extension probes the address with a plain request first: 400 means the token is right
		return
	}
	given := []byte(r.URL.Query().Get("token"))
	if subtle.ConstantTimeCompare(given, []byte(d.extToken)) != 1 && subtle.ConstantTimeCompare(given, []byte(d.admin)) != 1 {
		http.Error(w, "wrong pairing token", http.StatusUnauthorized)
		return
	}
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true}) // origin checked above
	if err != nil {
		d.logf("socket handshake failed: %v", err)
		return
	}
	conn.SetReadLimit(64 << 20)
	c := &extClient{conn: conn}
	d.mu.Lock()
	d.clients[c] = struct{}{}
	d.mu.Unlock()
	defer d.drop(c)
	ctx := r.Context()
	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			return
		}
		var m struct {
			Type    string          `json:"type"`
			Name    string          `json:"name"`
			Version string          `json:"version"`
			Ultra   bool            `json:"ultra"`
			ID      json.RawMessage `json:"id"` // a number in answers; the extension's own id (a string) in its hello
			OK      bool            `json:"ok"`
			Result  json.RawMessage `json:"result"`
			Error   string          `json:"error"`
		}
		if json.Unmarshal(data, &m) != nil {
			continue
		}
		switch {
		case m.Type == "hello":
			d.mu.Lock()
			c.name, c.ver, c.hello, c.ultra = trunc(orStr(m.Name, "Chrome"), 40), m.Version, true, m.Ultra
			var extID string
			if json.Unmarshal(m.ID, &extID) == nil {
				c.ext = trunc(extID, 64)
			}
			d.current = c
			d.mu.Unlock()
			_ = conn.Write(ctx, websocket.MessageText, welcomeMessage())
			d.logf("Chrome connected %s", m.Version)
		case m.Type == "ping":
			_ = conn.Write(ctx, websocket.MessageText, []byte(`{"type":"pong"}`))
		case m.Type == "":
			var id int64
			if json.Unmarshal(m.ID, &id) != nil || id == 0 {
				continue
			}
			d.mu.Lock()
			if c.hello {
				d.current = c
			}
			ch := d.waiting[id]
			delete(d.waiting, id)
			d.mu.Unlock()
			if ch != nil {
				if m.OK {
					ch <- result{val: m.Result}
				} else {
					ch <- result{err: orStr(m.Error, "the browser could not do that")}
				}
			}
		}
	}
}

func (d *Daemon) drop(c *extClient) {
	d.mu.Lock()
	delete(d.clients, c)
	wasCurrent := d.current == c
	if wasCurrent {
		d.current = nil
		for o := range d.clients {
			if o.hello {
				d.current = o
				break
			}
		}
	}
	var fail []chan result
	if wasCurrent && d.current == nil {
		for id, ch := range d.waiting {
			fail = append(fail, ch)
			delete(d.waiting, id)
		}
	}
	d.mu.Unlock()
	_ = c.conn.CloseNow()
	if wasCurrent {
		d.logf("Chrome disconnected")
	}
	for _, ch := range fail {
		ch <- result{err: "the browser extension disconnected"}
	}
}

// relay sends one command to the extension and waits for its answer.
func (d *Daemon) relay(ctx context.Context, cmd string, args map[string]any, timeout time.Duration) (json.RawMessage, error) {
	d.mu.Lock()
	c := d.current
	if c == nil || !c.hello {
		d.mu.Unlock()
		return nil, errors.New(notConnected)
	}
	d.seq++
	id := d.seq
	ch := make(chan result, 1)
	d.waiting[id] = ch
	d.mu.Unlock()
	cleanup := func() { d.mu.Lock(); delete(d.waiting, id); d.mu.Unlock() }
	if args == nil {
		args = map[string]any{}
	}
	msg, _ := json.Marshal(map[string]any{"id": id, "cmd": cmd, "args": args})
	if err := c.conn.Write(ctx, websocket.MessageText, msg); err != nil {
		cleanup()
		return nil, err
	}
	t := time.NewTimer(timeout)
	defer t.Stop()
	select {
	case r := <-ch:
		if r.err != "" {
			return nil, errors.New(r.err)
		}
		return r.val, nil
	case <-t.C:
		cleanup()
		return nil, fmt.Errorf("the browser did not answer in time (%s)", cmd)
	case <-ctx.Done():
		cleanup()
		return nil, ctx.Err()
	}
}

func listen(host string, preferred int) (net.Listener, int, error) {
	if preferred > 0 {
		ln, err := net.Listen("tcp", net.JoinHostPort(host, fmt.Sprint(preferred)))
		return ln, preferred, err
	}
	var last error
	for p := 8780; p <= 8789; p++ {
		ln, err := net.Listen("tcp", net.JoinHostPort(host, fmt.Sprint(p)))
		if err == nil {
			return ln, p, nil
		}
		last = err
	}
	return nil, 0, last
}

func trunc(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

func orStr(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

// tasksList: the routines, when each runs next, and whether the runtime is there.
func (d *Daemon) tasksList(w http.ResponseWriter, r *http.Request) {
	now := time.Now()
	list := []map[string]any{}
	for _, t := range loadTasks() {
		n := ""
		if nx := nextRun(t, now); !nx.IsZero() {
			n = nx.Format(time.RFC3339)
		}
		list = append(list, map[string]any{"name": t.Name, "title": t.Title, "what": t.What, "scheduleSpec": t.Sched, "schedule": scheduleText(t), "enabled": t.Enabled, "lastRun": t.LastRun, "lastStatus": t.LastStatus, "lastMs": t.LastMs, "nextRun": n, "timeoutSec": t.TimeoutSec})
	}
	bun, ok := findBun()
	writeJSON(w, 200, map[string]any{"ok": true, "tasks": list, "runtime": map[string]any{"installed": ok, "path": bun}})
}

// tasksRun runs one routine now and answers when it has finished.
func (d *Daemon) tasksRun(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, 405, map[string]any{"ok": false, "error": "use POST"})
		return
	}
	var body struct {
		Name string `json:"name"`
	}
	_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body)
	t, ok := findTask(body.Name)
	if !ok {
		writeJSON(w, 404, map[string]any{"ok": false, "error": "no such task"})
		return
	}
	run := d.runTask(r.Context(), t, "manual")
	writeJSON(w, 200, map[string]any{"ok": run.Status == "ok", "status": run.Status, "ms": run.Ms, "exitCode": run.ExitCode, "output": run.Output, "note": run.Note})
}

// updateAPI: GET looks for a newer daemon and extension; POST installs the daemon update (and the extension's) and restarts.
func (d *Daemon) updateAPI(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		msg := d.updateOnce()
		ext := d.updateExtension()
		writeJSON(w, 200, map[string]any{"ok": true, "message": msg, "extension": ext})
		return
	}
	info, _, err := checkUpdate()
	info.Auto = autoUpdateOn(d.exposed)
	out := map[string]any{"ok": err == nil, "update": info, "extension": map[string]any{"installed": extVersion()}}
	if err != nil {
		out["error"] = err.Error()
	}
	if rel, e := latestRelease(repoExtension); e == nil {
		out["extension"] = map[string]any{"installed": extVersion(), "latest": rel.version()}
	}
	writeJSON(w, 200, out)
}
