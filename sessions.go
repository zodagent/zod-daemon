package main

import (
	"bufio"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Sessions: a durable record of what each MCP client did through this daemon (Claude Code, Cursor, any client), so the Zod app can show it as a chat, next to the person's own, and
// it is still there after a restart. One append-only file per session in <data dir>/sessions/<id>.jsonl (mode 0600): an "open" line, then one "call" line per finished call.
//
// What is kept is for the person to read, not for a model: the tool, a clipped copy of its arguments (a long text cut, anything named like a secret hidden) and a clipped copy of the answer
// (images left out, anything that looks like a key hidden). It is switched with `zod-daemon access sessions on|off` (ZOD_DAEMON_SESSIONS). Only MCP clients are recorded: the Zod app keeps its own
// chats, and a step inside a script is part of the call that ran it.

const (
	sessionKeep      = 200  // sessions kept; the one idle longest goes first
	sessionCalls     = 1000 // calls kept per session (later ones still count)
	sessionStrClip   = 300  // a string in the arguments
	sessionArgsClip  = 1500 // the arguments as a whole
	sessionResultMax = 2000 // the answer
	sessionIDMax     = 80
)

// sessionHead is one row of the list: who, when, and how much (also what the cost-saving layer did, see savings.go).
type sessionHead struct {
	ID      string `json:"id"`
	Client  string `json:"client"`
	Version string `json:"version,omitempty"`
	Title   string `json:"title"`
	Since   int64  `json:"since"`
	Last    int64  `json:"last"`
	Calls   int    `json:"calls"`
	Failed  int    `json:"failed"`
	Active  bool   `json:"active"`
	// the cost-saving layer, in bytes the client was spared (not tokens: a number it can check)
	RawBytes   int64 `json:"rawBytes"`   // what the tools answered
	SentBytes  int64 `json:"sentBytes"`  // what the client was given
	SavedBytes int64 `json:"savedBytes"` // RawBytes - SentBytes, over the calls where it trimmed or replaced an answer
	Replayed   int   `json:"replayed"`   // calls answered from a recent identical one, with no new request to the web
}

// callRecord is one finished call in a session.
type callRecord struct {
	Seq    int    `json:"seq"`
	T      int64  `json:"t"`
	Tool   string `json:"tool"`
	Args   any    `json:"args,omitempty"`
	Result string `json:"result,omitempty"`
	OK     bool   `json:"ok"`
	Ms     int64  `json:"ms"`
	Error  string `json:"error,omitempty"`
	Raw    int    `json:"raw"`
	Sent   int    `json:"sent"`
	How    string `json:"how,omitempty"` // "compact", "unchanged" or "replay": what the saving layer did
}

type sessionStore struct {
	mu    sync.Mutex
	once  sync.Once
	heads map[string]*sessionHead
	gone  map[string]bool // removed by the person: a client that is still connected is not recorded again under that id
	shape atomic.Int64    // changes when a session appears or goes, so the event stream can tell the app to read the list again
	now   func() time.Time
}

func (s *sessionStore) clock() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

func sessionsDir() string { return path("sessions") }

func sessionFile(id string) string { return filepath.Join(sessionsDir(), id+".jsonl") }

var reSecretName = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

var reSessionID = regexp.MustCompile(`^[A-Za-z0-9:_.-]{1,80}$`)

func recording(exposed bool) bool { return accessOn("sessions", exposed) }

// load reads what earlier runs kept. It runs once, the first time anything asks.
func (s *sessionStore) load() {
	s.once.Do(func() {
		s.heads = map[string]*sessionHead{}
		s.gone = map[string]bool{}
		ents, err := os.ReadDir(sessionsDir())
		if err != nil {
			return
		}
		for _, e := range ents {
			name := e.Name()
			if e.IsDir() || !strings.HasSuffix(name, ".jsonl") {
				continue
			}
			if h := readSessionHead(strings.TrimSuffix(name, ".jsonl")); h != nil {
				s.heads[h.ID] = h
			}
		}
	})
}

// readSessionLines calls fn for each line of a session file that is JSON.
func readSessionLines(id string, fn func(raw json.RawMessage)) {
	f, err := os.Open(sessionFile(id))
	if err != nil {
		return
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	for sc.Scan() {
		if line := sc.Bytes(); len(line) > 0 && line[0] == '{' {
			fn(append(json.RawMessage(nil), line...))
		}
	}
}

func readSessionHead(id string) *sessionHead {
	var h *sessionHead
	readSessionLines(id, func(raw json.RawMessage) {
		var l struct {
			T       string     `json:"type"`
			ID      string     `json:"id"`
			Client  string     `json:"client"`
			Version string     `json:"version"`
			Since   int64      `json:"since"`
			Call    callRecord `json:"call"`
		}
		if json.Unmarshal(raw, &l) != nil {
			return
		}
		switch l.T {
		case "open":
			h = &sessionHead{ID: id, Client: l.Client, Version: l.Version, Since: l.Since, Last: l.Since}
			h.Title = sessionTitle(h)
		case "call":
			if h == nil {
				return
			}
			h.foldCall(l.Call)
		}
	})
	return h
}

func sessionTitle(h *sessionHead) string {
	t := orStr(h.Client, labelMCP)
	if h.Version != "" {
		t += " " + h.Version
	}
	return t
}

func (h *sessionHead) foldCall(c callRecord) {
	h.Calls++
	if !c.OK {
		h.Failed++
	}
	if c.T > h.Last {
		h.Last = c.T
	}
	h.RawBytes += int64(c.Raw)
	h.SentBytes += int64(c.Sent)
	if c.How != "" && c.Raw > c.Sent {
		h.SavedBytes += int64(c.Raw - c.Sent)
	}
	if c.How == "replay" {
		h.Replayed++
	}
}

// append adds one line to a session's file. The file is created with the person's own permissions only.
func appendSessionLine(id string, v any) {
	if err := os.MkdirAll(sessionsDir(), 0o700); err != nil {
		return
	}
	b, err := json.Marshal(v)
	if err != nil {
		return
	}
	f, err := os.OpenFile(sessionFile(id), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.Write(append(b, '\n'))
}

func recordable(c caller) bool {
	return !c.nested && strings.HasPrefix(c.session, "mcp-") && len(c.session) <= sessionIDMax && reSessionID.MatchString(c.session)
}

// open starts the record of a connection that has just said who it is.
func (s *sessionStore) open(id, client, version string, exposed bool) {
	if !recording(exposed) || !reSessionID.MatchString(id) {
		return
	}
	s.load()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.heads[id] != nil || s.gone[id] {
		return
	}
	now := s.clock().UnixMilli()
	h := &sessionHead{ID: id, Client: clipLabel(orStr(client, labelMCP)), Version: clipLabel(version), Since: now, Last: now}
	h.Title = sessionTitle(h)
	s.heads[id] = h
	appendSessionLine(id, map[string]any{"type": "open", "id": id, "client": h.Client, "version": h.Version, "since": now})
	s.prune()
	s.shape.Add(1)
}

// record notes one finished call of an MCP client (anyone else is not recorded).
func (s *sessionStore) record(c caller, rec callRecord, exposed bool) {
	if !recordable(c) || !recording(exposed) {
		return
	}
	s.load()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.gone[c.session] {
		return
	}
	h := s.heads[c.session]
	if h == nil { // a client that never sent initialize through this daemon (or whose record was pruned)
		now := s.clock().UnixMilli()
		h = &sessionHead{ID: c.session, Client: clipLabel(orStr(c.name, labelMCP)), Version: clipLabel(c.version), Since: now, Last: now}
		h.Title = sessionTitle(h)
		s.heads[c.session] = h
		appendSessionLine(c.session, map[string]any{"type": "open", "id": h.ID, "client": h.Client, "version": h.Version, "since": now})
		s.prune()
		s.shape.Add(1)
	}
	rec.Seq = h.Calls + 1
	if h.Calls < sessionCalls {
		appendSessionLine(c.session, map[string]any{"type": "call", "call": rec})
	}
	h.foldCall(rec)
}

// prune drops the sessions beyond the limit, the one idle longest first. Called with the lock held.
func (s *sessionStore) prune() {
	for len(s.heads) > sessionKeep {
		var oldest *sessionHead
		for _, h := range s.heads {
			if oldest == nil || h.Last < oldest.Last {
				oldest = h
			}
		}
		delete(s.heads, oldest.ID)
		_ = os.Remove(sessionFile(oldest.ID))
	}
}

// list is the sessions, the most recent first.
func (s *sessionStore) list(limit int) []sessionHead {
	s.load()
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.clock().UnixMilli()
	out := make([]sessionHead, 0, len(s.heads))
	for _, h := range s.heads {
		c := *h
		c.Active = c.Calls > 0 && now-c.Last < activeWindow.Milliseconds()
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Last != out[j].Last {
			return out[i].Last > out[j].Last
		}
		return out[i].ID < out[j].ID
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

func (s *sessionStore) count() int {
	s.load()
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.heads)
}

// get is one session and its calls after seq (oldest first, at most limit).
func (s *sessionStore) get(id string, since, limit int) (*sessionHead, []callRecord) {
	s.load()
	s.mu.Lock()
	h := s.heads[id]
	var head sessionHead
	if h != nil {
		head = *h
		head.Active = head.Calls > 0 && s.clock().UnixMilli()-head.Last < activeWindow.Milliseconds()
	}
	s.mu.Unlock()
	if h == nil {
		return nil, nil
	}
	var calls []callRecord
	readSessionLines(id, func(raw json.RawMessage) {
		var l struct {
			T    string     `json:"type"`
			Call callRecord `json:"call"`
		}
		if json.Unmarshal(raw, &l) == nil && l.T == "call" && l.Call.Seq > since && len(calls) < limit {
			calls = append(calls, l.Call)
		}
	})
	return &head, calls
}

// remove forgets one session and its file; the id is not recorded again while the daemon runs.
func (s *sessionStore) remove(id string) bool {
	s.load()
	s.mu.Lock()
	defer s.mu.Unlock()
	_, had := s.heads[id]
	delete(s.heads, id)
	s.gone[id] = true
	if reSessionID.MatchString(id) {
		_ = os.Remove(sessionFile(id))
	}
	if had {
		s.shape.Add(1)
	}
	return had
}

func (s *sessionStore) clear() int {
	s.load()
	s.mu.Lock()
	defer s.mu.Unlock()
	n := len(s.heads)
	for id := range s.heads {
		s.gone[id] = true
		_ = os.Remove(sessionFile(id))
	}
	s.heads = map[string]*sessionHead{}
	if n > 0 {
		s.shape.Add(1)
	}
	return n
}

// ── what is kept of a call ───────────────────────────────────────────────────────────────────

var reSecretKey = regexp.MustCompile(`(?i)(token|password|passwd|secret|authorization|api[-_]?key|cookie|credential|private[-_]?key)`)

func clipStr(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "") + "… (" + itoa(len(s)) + " chars)"
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

// clipArgs is a copy of a call's arguments that is safe and short enough to keep: long strings cut, secret-looking names hidden, a long list cut.
func clipArgs(v any, depth int) any {
	switch x := v.(type) {
	case string:
		if looksLikeSecret(x) {
			return "[hidden]"
		}
		return clipStr(x, sessionStrClip)
	case map[string]any:
		if depth > 4 {
			return "…"
		}
		out := make(map[string]any, len(x))
		for k, val := range x {
			if reSecretKey.MatchString(k) {
				out[k] = "[hidden]"
				continue
			}
			out[k] = clipArgs(val, depth+1)
		}
		return out
	case []any:
		if depth > 4 {
			return "…"
		}
		n := min(len(x), 20)
		out := make([]any, 0, n+1)
		for _, e := range x[:n] {
			out = append(out, clipArgs(e, depth+1))
		}
		if len(x) > n {
			out = append(out, "… ("+itoa(len(x)-n)+" more)")
		}
		return out
	}
	return v
}

func keptArgs(args map[string]any) any {
	if len(args) == 0 {
		return nil
	}
	c := clipArgs(args, 0)
	if b, err := json.Marshal(c); err == nil && len(b) > sessionArgsClip {
		return clipStr(string(b), sessionArgsClip)
	}
	return c
}

// keptResult is the text of an answer for the record: its text parts joined, images left out, key-looking words and the daemon's own tokens hidden, cut short.
func (d *Daemon) keptResult(res map[string]any) string {
	var parts []string
	if content, ok := res["content"].([]any); ok {
		for _, c := range content {
			m, _ := c.(map[string]any)
			switch m["type"] {
			case "text":
				if t, _ := m["text"].(string); t != "" {
					parts = append(parts, t)
				}
			case "image":
				parts = append(parts, "[image]")
			}
		}
	}
	s := strings.Join(parts, "\n")
	if len(s) > sessionResultMax*2 {
		s = strings.ToValidUTF8(s[:sessionResultMax*2], "")
	}
	for _, secret := range []string{d.admin, d.extToken} {
		if len(secret) >= 8 {
			s = strings.ReplaceAll(s, secret, "[token]")
		}
	}
	lines := strings.Split(s, "\n")
	for i, ln := range lines {
		if len(ln) < 24 {
			continue
		}
		words := strings.Split(ln, " ")
		for j, w := range words {
			if looksLikeSecret(w) {
				words[j] = "[hidden]"
			}
		}
		lines[i] = strings.Join(words, " ")
	}
	return clipStr(strings.Join(lines, "\n"), sessionResultMax)
}

// ── the API: GET /api/daemon/sessions, GET /api/daemon/sessions/<id>, POST /api/daemon/sessions/remove | clear ──

func (d *Daemon) sessionsAPI(w http.ResponseWriter, r *http.Request) {
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/daemon/sessions"), "/")
	switch {
	case rest == "" && r.Method == http.MethodGet:
		writeJSON(w, 200, map[string]any{"ok": true, "now": time.Now().UnixMilli(), "recording": recording(d.exposed), "sessions": d.sessions.list(int(min(max(queryInt(r, "limit", 100), 1), sessionKeep)))})
	case rest == "clear" && r.Method == http.MethodPost:
		writeJSON(w, 200, map[string]any{"ok": true, "removed": d.sessions.clear()})
	case rest == "remove" && r.Method == http.MethodPost:
		var b struct {
			ID string `json:"id"`
		}
		_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&b)
		if b.ID == "" {
			writeJSON(w, 400, map[string]any{"ok": false, "error": "which session? send {\"id\": ...}"})
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "removed": d.sessions.remove(b.ID)})
	case rest != "" && r.Method == http.MethodGet:
		h, calls := d.sessions.get(rest, int(queryInt(r, "since", 0)), int(min(max(queryInt(r, "limit", 200), 1), sessionCalls)))
		if h == nil {
			writeJSON(w, 404, map[string]any{"ok": false, "error": "no session " + rest})
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "now": time.Now().UnixMilli(), "session": h, "calls": calls})
	default:
		writeJSON(w, 405, map[string]any{"ok": false, "error": "GET the list or one session; POST remove or clear"})
	}
}

// lookup is a session's head if it is on record (a copy), nil otherwise.
func (s *sessionStore) lookup(id string) *sessionHead {
	if !reSessionID.MatchString(id) || !strings.HasPrefix(id, "mcp-") {
		return nil
	}
	s.load()
	s.mu.Lock()
	defer s.mu.Unlock()
	if h := s.heads[id]; h != nil {
		c := *h
		return &c
	}
	return nil
}
