package main

import (
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The activity feed: who called which tool, when and how it came out, kept in memory so the Zod app can show the person what is happening on their computer (including what an MCP client such
// as Claude Code is doing). It is what the person sees, so it keeps NO arguments and NO results: a tool name, a label for the caller, a time, ok or not, how long, and a short error.
// It is separate from package observe (numbers only, shadow-only): nothing here feeds a model or acts on anything. It lives in memory only and starts again when the daemon restarts.

const (
	activityRing   = 500              // how many calls are kept
	activeWindow   = 60 * time.Second // a client is active when it made a call this recently
	maxSessions    = 64               // clients kept in the table; the one idle longest goes first
	maxErrorLen    = 120
	labelMCP       = "mcp-client" // an MCP caller that never said who it is
	labelApp       = "zod-app"
	labelRoutine   = "routine"
	labelDaemon    = "daemon" // a call made inside the daemon with no caller known (not a client of the control API or MCP)
	viaScript      = "script"
	sessionHeader  = "Mcp-Session-Id"
	onBehalfHeader = "X-Zod-On-Behalf"
	hubHeader      = "X-Zod-Hub" // "1" from the hub's own tool calls (with the admin token)
	labelHub       = "zod-hub"
	clientHeader   = "X-Zod-Client"
	taskHeader     = "X-Zod-Task"
	maxActivityLim = 500
)

// activityItem is one finished tool call. The JSON names are the contract (README, "Activity feed").
type activityItem struct {
	Seq     int64  `json:"seq"`
	T       int64  `json:"t"` // unix ms, when the call finished
	Tool    string `json:"tool"`
	Client  string `json:"client"`
	Session string `json:"session"`
	Via     string `json:"via,omitempty"` // "script" for a step run inside another call (run_script, a batch, browser_act, a recipe)
	OK      bool   `json:"ok"`
	Ms      int64  `json:"ms"`
	Error   string `json:"error,omitempty"`
}

// activityClient is one row of the clients table: a connection (an MCP session), the Zod app, or a routine.
type activityClient struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Version string `json:"version"`
	Since   int64  `json:"since"` // unix ms, first seen
	Last    int64  `json:"last"`  // unix ms, its last call (first seen until it makes one)
	Calls   int    `json:"calls"`
	Active  bool   `json:"active"`
}

type activitySession struct {
	id, name, version, addr string
	since, last             time.Time
	calls                   int
}

// activityLog is safe for concurrent use; its zero value is ready.
type activityLog struct {
	mu       sync.Mutex
	buf      [activityRing]activityItem // the call with sequence number s is in buf[(s-1)%activityRing]
	seq      int64
	sessions map[string]*activitySession
	subs     map[chan struct{}]struct{}
	now      func() time.Time // for tests
}

func (a *activityLog) clock() time.Time {
	if a.now != nil {
		return a.now()
	}
	return time.Now()
}

// caller is who a call is made for. It travels in the context, from the door the call came in at (mcpHTTP) down to every step a script or browser_act runs.
type caller struct {
	session, name, version string
	nested                 bool // the call is a step inside another call
	hub                    bool // the call is the hub's own, for a run of its own: it has not seen what an earlier call answered, so the saving layer's "not sent again" shortcuts do not apply
}

type callerKey struct{}

func withCaller(ctx context.Context, c caller) context.Context {
	return context.WithValue(ctx, callerKey{}, c)
}

func callerOf(ctx context.Context) caller {
	if c, ok := ctx.Value(callerKey{}).(caller); ok {
		return c
	}
	return caller{session: labelDaemon, name: labelDaemon}
}

// open registers an MCP connection that has just said who it is (the initialize request) and returns the id the client is to send back as Mcp-Session-Id.
func (a *activityLog) open(name, version, addr string) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	id := "mcp-" + randomHex(6)
	now := a.clock()
	a.touch(&activitySession{id: id, name: clipLabel(orStr(name, labelMCP)), version: clipLabel(version), addr: addr, since: now, last: now})
	return id
}

func (a *activityLog) touch(s *activitySession) {
	if a.sessions == nil {
		a.sessions = map[string]*activitySession{}
	}
	a.sessions[s.id] = s
	for len(a.sessions) > maxSessions { // drop the one idle longest
		var oldest *activitySession
		for _, o := range a.sessions {
			if o != s && (oldest == nil || o.last.Before(oldest.last)) {
				oldest = o
			}
		}
		delete(a.sessions, oldest.id)
	}
}

// resolve says who an MCP request is from: by the session id it sends back, else (for a client that ignores it) by the connection it came on, else as an unnamed MCP client.
func (a *activityLog) resolve(sessionID, addr string) caller {
	a.mu.Lock()
	defer a.mu.Unlock()
	if s := a.sessions[sessionID]; s != nil && sessionID != "" {
		return caller{session: s.id, name: s.name, version: s.version}
	}
	var best *activitySession
	for _, s := range a.sessions {
		if s.addr == addr && addr != "" && strings.HasPrefix(s.id, "mcp-") && (best == nil || s.since.After(best.since)) {
			best = s
		}
	}
	if best != nil {
		return caller{session: best.id, name: best.name, version: best.version}
	}
	return caller{session: labelMCP, name: labelMCP}
}

// record notes a finished call and wakes whoever is following the feed.
func (a *activityLog) record(c caller, tool string, ok bool, ms int64, errText string) {
	a.mu.Lock()
	now := a.clock()
	a.seq++
	it := activityItem{Seq: a.seq, T: now.UnixMilli(), Tool: tool, Client: c.name, Session: c.session, OK: ok, Ms: ms}
	if c.nested {
		it.Via = viaScript
	}
	if !ok {
		it.Error = errText
	}
	a.buf[(it.Seq-1)%activityRing] = it
	s := a.sessions[c.session]
	if s == nil {
		s = &activitySession{id: c.session, name: c.name, version: c.version, since: now}
	}
	s.calls++
	s.last = now
	a.touch(s)
	for ch := range a.subs {
		select {
		case ch <- struct{}{}:
		default: // it already has a wake-up waiting
		}
	}
	a.mu.Unlock()
}

// since returns the calls newer than seq, oldest first, at most limit, and the latest sequence number. With seq 0 (nothing seen yet) it returns the newest limit calls instead,
// so a first look shows what is happening now; with a later seq it returns the oldest limit after it, so a follower pages forward without a gap.
func (a *activityLog) since(seq int64, limit int) (int64, []activityItem) {
	a.mu.Lock()
	defer a.mu.Unlock()
	first := a.seq - activityRing // the oldest still kept is first+1
	if first < 0 {
		first = 0
	}
	from := max(seq, first)
	if seq <= 0 && a.seq-from > int64(limit) {
		from = a.seq - int64(limit)
	}
	to := min(a.seq, from+int64(limit))
	out := make([]activityItem, 0, max(to-from, 0))
	for s := from + 1; s <= to; s++ {
		out = append(out, a.buf[(s-1)%activityRing])
	}
	return a.seq, out
}

// clients is the table, the most recently active first.
func (a *activityLog) clients() []activityClient {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.clock()
	out := make([]activityClient, 0, len(a.sessions))
	for _, s := range a.sessions {
		out = append(out, activityClient{ID: s.id, Name: s.name, Version: s.version, Since: s.since.UnixMilli(), Last: s.last.UnixMilli(), Calls: s.calls, Active: s.calls > 0 && now.Sub(s.last) < activeWindow})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Last != out[j].Last {
			return out[i].Last > out[j].Last
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func (a *activityLog) latest() int64 {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.seq
}

func (a *activityLog) subscribe() chan struct{} {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.subs == nil {
		a.subs = map[chan struct{}]struct{}{}
	}
	ch := make(chan struct{}, 1)
	a.subs[ch] = struct{}{}
	return ch
}

func (a *activityLog) unsubscribe(ch chan struct{}) {
	a.mu.Lock()
	delete(a.subs, ch)
	a.mu.Unlock()
}

func (a *activityLog) subscribers() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.subs)
}

func clipLabel(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > 60 {
		s = strings.ToValidUTF8(s[:60], "")
	}
	return s
}

// errorTextOf is the short error kept for a failed call: the "error" the tool answered, on one line, cut short, with the daemon's own tokens and anything that looks like a key taken out.
// It is only the error: never the arguments or the answer.
func (d *Daemon) errorTextOf(res map[string]any) string {
	var msg string
	if content, ok := res["content"].([]any); ok && len(content) > 0 {
		if first, ok := content[0].(map[string]any); ok {
			text, _ := first["text"].(string)
			var body struct {
				Error string `json:"error"`
			}
			if json.Unmarshal([]byte(text), &body) == nil && body.Error != "" {
				msg = body.Error
			} else {
				msg = text
			}
		}
	}
	msg = strings.Join(strings.Fields(msg), " ")
	for _, secret := range []string{d.admin, d.extToken} {
		if len(secret) >= 8 {
			msg = strings.ReplaceAll(msg, secret, "[token]")
		}
	}
	words := strings.Split(msg, " ")
	for i, w := range words {
		if looksLikeSecret(w) {
			words[i] = "[hidden]"
		}
	}
	msg = strings.Join(words, " ")
	if len(msg) > maxErrorLen {
		msg = strings.ToValidUTF8(msg[:maxErrorLen], "") + "..."
	}
	return msg
}

// looksLikeSecret: a long run of key-like characters (a hex or base64 token, a Bearer value, an API key).
func looksLikeSecret(w string) bool {
	w = strings.Trim(w, `"'.,;:()[]{}<>`)
	if len(w) < 24 {
		return false
	}
	for _, r := range w {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '+' || r == '=') {
			return false
		}
	}
	return true
}

// callerFor says who an incoming /mcp request is from. A page (an Origin header, the Zod app in a tab or in the extension's side panel) is "zod-app"; the routines' helper says "routine"
// in its X-Zod-Client header (and which one in X-Zod-Task); anyone else is an MCP client, known by the session id from its initialize request. The label is only a label for the person to read:
// it gives no access, which the token alone does.
func (d *Daemon) callerFor(r *http.Request) caller {
	switch h := strings.TrimSpace(r.Header.Get(clientHeader)); {
	case h == labelRoutine:
		task := clipLabel(r.Header.Get(taskHeader))
		if task == "" {
			return caller{session: labelRoutine, name: labelRoutine}
		}
		return caller{session: labelRoutine + ":" + task, name: labelRoutine}
	case h == labelApp, r.Header.Get("Origin") != "":
		return caller{session: labelApp, name: labelApp}
	}
	// the hub's own tool calls for a client's run are put on that client's record (attribution only: the token, not this header, is the access)
	if d.isAdmin(r) && r.Header.Get(hubHeader) == "1" {
		if h := d.sessions.lookup(strings.TrimSpace(r.Header.Get(onBehalfHeader))); h != nil {
			return caller{session: strings.TrimSpace(r.Header.Get(onBehalfHeader)), name: h.Client, version: h.Version, hub: true}
		}
		return caller{session: labelHub, name: labelHub, hub: true}
	}
	id := r.Header.Get(sessionHeader)
	if c := d.activity.resolve(id, r.RemoteAddr); c.session != labelMCP || id == "" {
		return c
	}
	// a client that connected before this daemon started again still sends its old session id: the record on disk says who it is, and the activity table learns it again
	if h := d.sessions.lookup(id); h != nil {
		d.activity.adopt(id, h.Client, h.Version, r.RemoteAddr)
		return caller{session: id, name: h.Client, version: h.Version}
	}
	return caller{session: labelMCP, name: labelMCP}
}

// noteInitialize reads who an MCP client says it is from its initialize request, registers the connection and returns its session id ("" when the request is not from an MCP client).
func (d *Daemon) noteInitialize(r *http.Request, m rpcRequest) string {
	if c := d.callerFor(r); c.name == labelApp || c.name == labelRoutine {
		return ""
	}
	var p struct {
		ClientInfo struct {
			Name    string `json:"name"`
			Version string `json:"version"`
		} `json:"clientInfo"`
	}
	_ = json.Unmarshal(m.Params, &p)
	id := d.activity.open(p.ClientInfo.Name, p.ClientInfo.Version, r.RemoteAddr)
	d.sessions.open(id, p.ClientInfo.Name, p.ClientInfo.Version, d.exposed)
	return id
}

// ── GET /api/daemon/activity ────────────────────────────────────────────────────────────

func (d *Daemon) activityAPI(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, 405, map[string]any{"ok": false, "error": "use GET"})
		return
	}
	seq, items := d.activity.since(queryInt(r, "since", 0), int(min(max(queryInt(r, "limit", 100), 1), maxActivityLim)))
	writeJSON(w, 200, map[string]any{"ok": true, "seq": seq, "now": time.Now().UnixMilli(), "items": items, "clients": d.activity.clients()})
}

func queryInt(r *http.Request, key string, def int64) int64 {
	if v, err := strconv.ParseInt(r.URL.Query().Get(key), 10, 64); err == nil {
		return v
	}
	return def
}

// mcpClientCount is how many MCP clients have connected since the daemon started (the app's setup screen ticks "use it from Claude Code" when there is one).
func (d *Daemon) mcpClientCount() int {
	n := 0
	for _, c := range d.activity.clients() {
		if strings.HasPrefix(c.ID, "mcp-") {
			n++
		}
	}
	return n
}

// adopt puts a connection that was known before a restart back in the clients table under its old id.
func (a *activityLog) adopt(id, name, version, addr string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.sessions[id] != nil {
		return
	}
	now := a.clock()
	a.touch(&activitySession{id: id, name: clipLabel(orStr(name, labelMCP)), version: clipLabel(version), addr: addr, since: now, last: now})
}
