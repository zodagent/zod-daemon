package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// Caller says who asks. The daemon sets it, never a page or a client: Kind "owner" is the person's own window (a paired browser); Kind "mcp" is a third-party agent with its MCP
// session and client name. A third party may do everything the person can (revised 2026-12-30); what it did is on its record.
type Caller struct {
	Kind    string `json:"kind"`
	Session string `json:"session,omitempty"`
	Client  string `json:"client,omitempty"`
}

func (c Caller) Owner() bool { return c.Kind == "owner" }

// Request is one call of a route.
type Request struct {
	Method, Path, Search, Body string
	Caller                     Caller
	Site                       string // where the page was loaded from (the hub reads the site's own files, such as the wallpaper list, from there)
}

// Reply is the answer: a JSON body, or text, or a picture as a data address.
type Reply struct {
	Status  int     `json:"status"`
	JSON    any     `json:"json,omitempty"`
	Text    *string `json:"text,omitempty"`
	DataURL string  `json:"dataUrl,omitempty"`
}

func jsonReply(v any, status ...int) Reply {
	s := 200
	if len(status) > 0 {
		s = status[0]
	}
	return Reply{Status: s, JSON: v}
}

func textReply(s string, status int) Reply { return Reply{Status: status, Text: &s} }

// SessionSource is what MCP clients did through the daemon, as the daemon records it (its sessions.go): the hub shows each as a read-only chat.
type SessionSource interface {
	Heads(limit int) []map[string]any // newest first; each { id, title, calls, failed, savedBytes, rawBytes, since, last }
	Get(id string, limit int) (head map[string]any, calls []map[string]any, ok bool)
	Remove(id string)
}

// Options is everything the hub needs from its host.
type Options struct {
	Files        Store
	Secrets      Secrets
	Fetch        func(req *http.Request) (*http.Response, error) // the network (the model provider, the site); http.DefaultClient.Do when nil
	Version      string
	Build        string
	Origin       string
	Notify       func(title, body string)                                         // a desktop notification, best effort
	PickFolder   func(ctx context.Context, title, start string) (string, error)   // the system's own folder window; "" when the person closed it
	PickFiles    func(ctx context.Context, title, start string) ([]string, error) // the same window for files, one or more
	SavePicture  func(data []byte, ext string) (string, error)                    // keeps a pasted picture as a file and answers with its path
	Sessions     SessionSource
	Link         Link          // the daemon's tools, in process
	ApprovalWait time.Duration // how long a question waits for the person (two minutes when 0)
	RetryWait    time.Duration // the first wait for a busy provider (1.5 s when 0)
	StepWait     time.Duration // how long a zod_next waits for the next ask (20 s when 0)
	ListenWait   time.Duration // how long a zod_listen waits (25 s when 0)
}

// Hub answers the app's routes and runs its chats.
type Hub struct {
	o        Options
	mu       sync.Mutex
	settings map[string]any
	subs     map[int]func(string)
	nextSub  int
	logs     []any
	window   map[string]any
	notes    *notes
	chats    *chats
	site     string
	runner   *Runner
	steps    *Steps
	lib      *library
	agents   *agents
	walls    *wallpapers
	routines *routines
	listener *listenerT
	model    httpModel
	madeChat string
	compacts sync.Map // chat id -> the lock of its compaction
	winMu    sync.Mutex
	windows  map[string]windowSeen // by provider address
}

// New makes a hub and reads its settings.
func New(o Options) *Hub {
	if o.Fetch == nil {
		o.Fetch = http.DefaultClient.Do
	}
	h := &Hub{o: o, subs: map[int]func(string){}, window: map[string]any{}}
	h.notes = &notes{files: o.Files, emit: h.Emit, settings: h.Settings, raise: o.Notify}
	h.chats = &chats{files: o.Files, emit: h.Emit}
	h.chats.stop = func(id string) {
		h.runner.Stop(id)
		for i := 0; i < 30 && h.runner.isRunning(id); i++ {
			time.Sleep(100 * time.Millisecond)
		}
	}
	h.runner = newRunner(h)
	h.steps = newSteps(h)
	h.lib = &library{h: h}
	h.agents = &agents{h: h}
	h.walls = &wallpapers{h: h}
	h.routines = &routines{h: h}
	h.listener = newListener(h)
	h.initModel()
	h.Refresh()
	return h
}

func (h *Hub) readSettings() map[string]any {
	m := map[string]any{}
	if t, ok := h.o.Files.Read("workspace/settings.json"); ok {
		var v map[string]any
		if json.Unmarshal([]byte(t), &v) == nil && v != nil {
			m = v
		}
	}
	return m
}

// Refresh reads the settings again (the file is the truth; the daemon's app or an editor may have changed it).
func (h *Hub) Refresh() map[string]any {
	s := h.readSettings()
	h.mu.Lock()
	h.settings = s
	h.mu.Unlock()
	return s
}

// Settings is a copy of the settings as last read.
func (h *Hub) Settings() map[string]any {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make(map[string]any, len(h.settings))
	for k, v := range h.settings {
		out[k] = v
	}
	return out
}

func (h *Hub) key(name string) string { return h.o.Secrets.Get(name) }

// Subscribe listens to the hub's events (each one JSON text, as the page's chat socket had it); the returned func stops it.
func (h *Hub) Subscribe(f func(string)) func() {
	h.mu.Lock()
	id := h.nextSub
	h.nextSub++
	h.subs[id] = f
	h.mu.Unlock()
	return func() { h.mu.Lock(); delete(h.subs, id); h.mu.Unlock() }
}

// Windows is how many windows listen.
func (h *Hub) Windows() int { h.mu.Lock(); defer h.mu.Unlock(); return len(h.subs) }

// Emit tells every window an event of a run ("" for no run).
func (h *Hub) Emit(runID string, ev map[string]any) {
	b, _ := json.Marshal(map[string]any{"type": "chat", "runId": runID, "event": ev})
	h.mu.Lock()
	fs := make([]func(string), 0, len(h.subs))
	for _, f := range h.subs {
		fs = append(fs, f)
	}
	h.mu.Unlock()
	for _, f := range fs {
		f(string(b))
	}
}

// setSettings is a chat changing a setting (zod_set): kept in the settings file, and the open page is told.
func (h *Hub) setSettings(patch map[string]any) {
	next := h.readSettings()
	for k, v := range patch {
		next[k] = v
	}
	b, _ := json.MarshalIndent(next, "", "  ")
	_ = h.o.Files.Write("workspace/settings.json", string(b))
	h.Refresh()
	h.Emit("", map[string]any{"kind": "state_patch", "patch": map[string]any{"settings": next}})
}

// complete is one answer from the linked model as text (labels, summaries).
func (h *Hub) complete(ctx context.Context, prompt, system string) (string, error) {
	p := providerOf(h.Settings(), h.key("llmApiKey"))
	if !p.Ready {
		return "", &hubErr{"no model is linked: " + p.Reason}
	}
	var msgs []map[string]any
	if system != "" {
		msgs = append(msgs, map[string]any{"role": "system", "content": system})
	}
	msgs = append(msgs, map[string]any{"role": "user", "content": prompt})
	body, _ := json.Marshal(map[string]any{"model": p.Model, "stream": false, "messages": msgs})
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, p.Base+"/chat/completions", strings.NewReader(string(body)))
	req.Header.Set("content-type", "application/json")
	if p.Key != "" {
		req.Header.Set("authorization", "Bearer "+p.Key)
	}
	res, err := h.o.Fetch(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	if res.StatusCode >= 300 {
		return "", &hubErr{"the model answered " + http.StatusText(res.StatusCode)}
	}
	var j struct {
		Choices []struct {
			Message struct {
				Content any `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if json.NewDecoder(res.Body).Decode(&j) != nil || len(j.Choices) == 0 {
		return "", nil
	}
	return str(j.Choices[0].Message.Content), nil
}

type hubErr struct{ s string }

func (e *hubErr) Error() string { return e.s }

var (
	modelSettings = map[string]bool{"llmBaseUrl": true, "llmModel": true, "decisionModel": true, "decisionBaseUrl": true}
	secretKeys    = []string{"llmApiKey", "decisionApiKey"}
	reLookTheme   = regexp.MustCompile(`^[\w-]{1,40}$`)
	reLookWall    = regexp.MustCompile(`^(https?://|/)[^\s"')]+$`)
	reConnectorOp = regexp.MustCompile(`^/api/connectors/([^/]+)/(connect|disconnect)$`)
	reShot        = regexp.MustCompile(`^/api/shots/([\w-]{1,80})$`)
)

// lookOK says whether a value is one the setup screen may set for the look: the appearance, the colour theme, the wallpaper.
func lookOK(k string, v any) bool {
	switch k {
	case "appearance":
		s, _ := v.(string)
		return s == "dark" || s == "light" || s == "auto"
	case "colorTheme":
		s, ok := v.(string)
		return ok && reLookTheme.MatchString(s)
	case "wallUrl":
		s, ok := v.(string)
		return ok && len(s) <= 1500 && reLookWall.MatchString(s)
	case "wallOn":
		_, ok := v.(bool)
		return ok
	}
	return false
}

func (h *Hub) linked() map[string]any {
	p := providerOf(h.Settings(), h.key("llmApiKey"))
	return map[string]any{"ready": p.Ready, "name": orDefault(sget(h.Settings(), "llmModel"), defaultModel), "hasKey": p.Key != "", "base": p.Base}
}

func (h *Hub) unified() Reply {
	s := h.Refresh()
	d := decisionOf(s, h.key)
	dec := map[string]any{"ready": false, "name": "", "off": truthy(s["decisionOff"]), "base": orDefault(sget(s, "decisionBaseUrl"), sget(s, "llmBaseUrl"))}
	if d != nil {
		dec["ready"], dec["name"] = d.Ready, d.Model
	}
	return jsonReply(map[string]any{
		"ok": true, "origin": h.o.Origin, "version": h.o.Version, "boot": "browser",
		"app":      map[string]any{"base": h.o.Origin + "/api", "namespaces": []string{"bootstrap", "state", "chat", "stop", "running", "confirm", "version", "unified"}, "pages": []any{}},
		"model":    h.linked(),
		"listener": h.listener.Status(),
		"look": map[string]any{
			"appearance": orDefault(sget(s, "appearance"), "dark"),
			"colorTheme": orDefault(sget(s, "colorTheme"), "default"),
			"wallUrl":    sget(s, "wallUrl"),
		},
		"decision": dec, "websockets": []any{}, "defaults": map[string]any{}, "browser": true,
	})
}

func bodyMap(body string) map[string]any {
	var m map[string]any
	if body != "" && json.Unmarshal([]byte(body), &m) == nil && m != nil {
		return m
	}
	return map[string]any{}
}

// Handle answers one request: the routes of the app, as the browser hub answered them.
func (h *Hub) Handle(ctx context.Context, r Request) Reply {
	method := strings.ToUpper(r.Method)
	pathname := r.Path
	if r.Site != "" {
		h.mu.Lock()
		h.site = r.Site
		h.mu.Unlock()
	}
	path := strings.TrimRight(pathname, "/")
	if path == "" {
		path = "/"
	}
	var body map[string]any
	if !strings.HasPrefix(pathname, "/api/files/") {
		body = bodyMap(r.Body)
	}

	if strings.HasPrefix(pathname, "/api/files/") || path == "/api/files" {
		return h.filesAPI(method, pathname, r.Body)
	}
	if path == "/api/settings/patch" && method == "POST" {
		// the setup screen sets the provider, the models and the look: only these keys, merged into the settings (never a key or a permission)
		patch := map[string]any{}
		for k, v := range asMap(body["patch"]) {
			if s, ok := v.(string); (modelSettings[k] && ok) || lookOK(k, v) {
				_ = s
				patch[k] = v
			}
		}
		h.setSettings(patch)
		keys := make([]string, 0, len(patch))
		for k := range patch {
			keys = append(keys, k)
		}
		return jsonReply(map[string]any{"ok": true, "set": keys})
	}
	if m := reShot.FindStringSubmatch(path); m != nil && method == "GET" {
		if t, ok := h.o.Files.Read("shots/" + m[1] + ".txt"); ok && strings.HasPrefix(t, "data:") {
			return Reply{Status: 200, DataURL: t}
		}
		return textReply("", 404)
	}
	switch path {
	case "/api/bootstrap":
		return jsonReply(map[string]any{"ok": true, "theme": "cursor-dark", "version": h.o.Version, "unified": "/api/unified", "remote": false})
	case "/api/unified":
		return h.unified()
	case "/api/state":
		if method != "POST" {
			return jsonReply(map[string]any{"ok": false, "error": "not found"}, 404)
		}
		rest := map[string]any{}
		for k, v := range asMap(body["settings"]) {
			rest[k] = v
		}
		for _, k := range secretKeys {
			if v, ok := rest[k]; ok {
				if truthy(v) {
					h.o.Secrets.Set(k, str(v))
				}
				delete(rest, k)
			}
		}
		b, _ := json.MarshalIndent(rest, "", "  ")
		_ = h.o.Files.Write("workspace/settings.json", string(b))
		if p, ok := body["projects"]; ok && truthy(p) {
			pb, _ := json.Marshal(p)
			_ = h.o.Files.Write("workspace/projects.json", string(pb))
		}
		h.Refresh()
		return jsonReply(map[string]any{"ok": true})
	case "/api/log":
		if method == "POST" {
			h.mu.Lock()
			h.logs = append(h.logs, body)
			if len(h.logs) > 200 {
				h.logs = h.logs[1:]
			}
			h.mu.Unlock()
		}
		return jsonReply(map[string]any{"ok": true})
	case "/flow/zod/chats":
		if method == "POST" {
			if id := sessionChatID("chats/" + str(body["id"]) + ".md"); str(body["op"]) == "delete" && id != "" {
				return jsonReply(h.sessionRemove(id))
			}
			return jsonReply(h.chats.op(body))
		}
		return jsonReply(map[string]any{"ok": true, "chats": h.chats.list()})
	case "/flow/zod/ui":
		if method == "POST" {
			h.mu.Lock()
			h.window = body
			h.mu.Unlock()
		}
		return jsonReply(map[string]any{"ok": true})
	case "/flow/zod/routines":
		return jsonReply(map[string]any{"ok": true, "routines": []any{}, "safe": false, "ui": map[string]any{}})
	case "/api/notifications/op":
		return jsonReply(h.notes.op(body))
	case "/api/running":
		return jsonReply(map[string]any{"ok": true, "runIds": h.runner.Running()})
	case "/api/chat":
		if method != "POST" {
			return jsonReply(map[string]any{"ok": false, "error": "not found"}, 404)
		}
		h.Refresh()
		runID, prompt := str(body["runId"]), body["prompt"]
		if _, isStr := prompt.(string); runID == "" || !isStr {
			return jsonReply(map[string]any{"ok": false, "error": "a chat and words are needed"}, 400)
		}
		// a caller and its writer are given by the step API only, never by a request body
		ex := runExtra{model: str(body["model"]), ui: str(body["ui"])}
		if _, ok := body["folder"]; ok {
			ex.folder, ex.hasFolder = str(body["folder"]), true
		}
		if r.Caller.Kind == "mcp" {
			c := r.Caller
			ex.caller = &c
		}
		return jsonReply(h.runner.start(runID, prompt.(string), ex))
	case "/api/stop":
		return jsonReply(map[string]any{"ok": true, "stopped": h.runner.Stop(str(body["runId"]))})
	case "/api/stop-step":
		if method != "POST" {
			return jsonReply(map[string]any{"ok": false, "error": "not found"}, 404)
		}
		return jsonReply(map[string]any{"ok": true, "stopped": h.runner.StopStep(str(body["runId"]), str(body["step"]))})
	case "/api/confirm":
		return jsonReply(map[string]any{"ok": h.runner.Answer(str(body["id"]), truthy(body["ok"]))})
	case "/api/compact":
		return jsonReply(h.compact(ctx, str(body["runId"])))
	case "/flow/llm/window":
		s := h.Settings()
		prompt, tools := h.carries(s)
		return jsonReply(map[string]any{"window": h.windowOf(ctx, s), "prompt": prompt, "tools": tools})
	case "/api/models":
		return h.models(ctx, r.Search)
	case "/api/backup", "/api/backup/run", "/api/backup/restore":
		return jsonReply(h.backup(ctx, path, body))
	case "/api/mentions":
		h.Refresh()
		q, _ := url.ParseQuery(strings.TrimPrefix(r.Search, "?"))
		var folder string
		if q.Has("folder") {
			folder = q.Get("folder")
		}
		return jsonReply(map[string]any{"ok": true, "items": h.lib.mentions(ctx, q.Get("q"), folder)})
	case "/api/connectors":
		return jsonReply(h.connectorsList(ctx))
	case "/api/connectors/catalog":
		return jsonReply(h.connectorsCatalog(ctx))
	case "/api/workspace/browse":
		return jsonReply(h.browse(ctx, r.Search))
	case "/api/workspace/pick":
		if method != "POST" { // it opens a window on the person's screen: never on a plain read
			return jsonReply(map[string]any{"ok": false, "error": "not found"}, 404)
		}
		return jsonReply(h.pickFolder(ctx, body))
	case "/api/workspace/pick-files":
		if method != "POST" {
			return jsonReply(map[string]any{"ok": false, "error": "not found"}, 404)
		}
		return jsonReply(h.pickFiles(ctx, body))
	case "/api/workspace/paste-picture":
		if method != "POST" {
			return jsonReply(map[string]any{"ok": false, "error": "not found"}, 404)
		}
		return jsonReply(h.pastePicture(body))
	case "/api/workspace/picture":
		q, _ := url.ParseQuery(strings.TrimPrefix(r.Search, "?"))
		return h.picture(ctx, q.Get("path"))
	case "/api/terminal", "/api/terminal/stop":
		return jsonReply(h.terminal(ctx, path, body))
	case "/api/schedules/op":
		return jsonReply(h.routines.op(ctx, str(body["op"]), str(body["ref"]), body))
	case "/api/i18n":
		h.Refresh()
		return jsonReply(h.i18n(ctx, method, r.Search, r.Body))
	case "/api/colors":
		return jsonReply(h.colors(ctx, r.Search))
	case "/api/ui":
		return jsonReply(h.ui(ctx, r.Search))
	case "/api/updater/status":
		return jsonReply(h.updaterStatus())
	case "/api/updater/check":
		s := h.updaterStatus()
		s["ok"] = true
		return jsonReply(s)
	case "/api/updater/apply":
		return jsonReply(map[string]any{"ok": true})
	case "/api/workspace":
		return jsonReply(map[string]any{"ok": true, "folder": "", "name": ""})
	case "/api/schedules":
		return jsonReply(map[string]any{"ok": true, "schedules": []any{}})
	}
	if a, ok := h.relayRoutes(ctx, method, path, body); ok {
		return a
	}
	if strings.HasPrefix(path, "/api/wallpaper") {
		if w, ok := h.walls.route(ctx, method, pathname, r.Search, r.Body); ok {
			return w
		}
	}
	if m := reConnectorOp.FindStringSubmatch(path); m != nil && method == "POST" {
		id, _ := url.PathUnescape(m[1])
		return jsonReply(h.connectorsOp(ctx, id, m[2], body))
	}
	if strings.HasPrefix(path, "/api/") {
		return h.more(ctx, method, path, r, body)
	}
	return jsonReply(map[string]any{"ok": false, "error": "not found"}, 404)
}

// more is the routes a later phase adds; until then they answer plainly that they are not here.
// PullRoutines brings in the runs the daemon made of the routines while the app was closed.
func (h *Hub) PullRoutines(ctx context.Context) { h.routines.pullRuns(ctx) }

func (h *Hub) more(ctx context.Context, method, path string, r Request, body map[string]any) Reply {
	status := 404
	if strings.HasPrefix(path, "/api/workspace") {
		status = 200
	}
	return jsonReply(map[string]any{"ok": false, "error": "this route is not in the daemon's hub yet: " + path}, status)
}

func (h *Hub) filesAPI(method, pathname, body string) Reply {
	rel := strings.TrimPrefix(pathname, "/api/files")
	var parts []string
	for _, p := range strings.Split(rel, "/") {
		if p == "" {
			continue
		}
		if u, err := url.PathUnescape(p); err == nil {
			p = u
		}
		parts = append(parts, p)
	}
	rel = strings.Join(parts, "/")
	mcpID := sessionChatID(rel) // what an MCP client did through the daemon: a read-only chat, read from the daemon
	switch {
	case method == "GET" && strings.HasSuffix(pathname, "/"):
		entries := h.o.Files.List(rel)
		if entries == nil {
			entries = []Entry{}
		}
		if rel == "chats" {
			entries = append(entries, h.sessionEntries()...)
		}
		return jsonReply(map[string]any{"ok": true, "entries": entries})
	case method == "GET":
		var t string
		var ok bool
		if mcpID != "" {
			t, ok = h.sessionRead(mcpID)
		} else {
			t, ok = h.o.Files.Read(rel)
		}
		if !ok {
			return textReply("", 404)
		}
		return textReply(t, 200)
	case mcpID != "" && method == "DELETE":
		return jsonReply(h.sessionRemove(mcpID))
	case mcpID != "":
		return jsonReply(map[string]any{"ok": true}) // a session is the daemon's record: the window cannot write it
	case method == "PUT":
		if err := h.o.Files.Write(rel, body); err != nil {
			return jsonReply(map[string]any{"ok": false, "error": err.Error()}, 400)
		}
		if rel == "workspace/settings.json" {
			h.Emit("", map[string]any{"kind": "state_patch", "patch": map[string]any{"settings": h.Refresh()}}) // whoever wrote it (an agent, an editor), the window follows
		}
		return jsonReply(map[string]any{"ok": true})
	case method == "DELETE":
		_ = h.o.Files.Remove(rel)
		return jsonReply(map[string]any{"ok": true})
	}
	return jsonReply(map[string]any{"ok": false, "error": "not found"}, 404)
}

// models is GET /api/models: the models of the linked provider; ?for=decision lists the decision model's own address.
func (h *Hub) models(ctx context.Context, search string) Reply {
	h.Refresh()
	q, _ := url.ParseQuery(strings.TrimPrefix(search, "?"))
	decision := q.Get("for") == "decision"
	if q.Get("for") == "benchmark" {
		return jsonReply(h.benchmark(ctx))
	}
	all, err := h.providerModels(ctx, decision)
	if err != nil {
		return jsonReply(map[string]any{"ok": false, "error": err.Error(), "models": []string{}})
	}
	if all == nil {
		all = []string{}
	}
	if !decision {
		return jsonReply(map[string]any{"ok": true, "models": all})
	}
	cfg := providerOf(h.Settings(), h.key("llmApiKey"))
	if d := decisionOf(h.Settings(), h.key); d != nil {
		cfg = *d
	}
	ids := h.decisionIds(ctx, cfg.Base) // the decision models of that address come first
	own := []string{}
	for id := range ids {
		own = append(own, id)
	}
	sort.Strings(own)
	list := append([]string(nil), own...)
	for _, id := range all {
		if !ids[id] {
			list = append(list, id)
		}
	}
	return jsonReply(map[string]any{"ok": true, "models": list, "decisions": len(own)})
}

// Step is the step API and listen mode for a third party: op is start, next, stop or listen. The caller (its MCP session and client name) is set by the daemon, never by the request.
func (h *Hub) Step(ctx context.Context, who Caller, op string, body map[string]any) map[string]any {
	if who.Kind != "mcp" || who.Session == "" {
		return map[string]any{"ok": false, "error": "a step needs a caller session"}
	}
	switch op {
	case "start":
		tools, _ := body["tools"].([]any)
		return h.steps.Start(ctx, who, str(body["task"]), tools)
	case "next":
		return h.steps.Next(ctx, who, str(body["run"]), body["answer"])
	case "stop":
		return h.steps.Stop(who, str(body["run"]))
	case "listen":
		return h.listener.Poll(ctx, who, body["answer"], truthy(body["stop"]))
	}
	return map[string]any{"ok": false, "error": "no such step"}
}
