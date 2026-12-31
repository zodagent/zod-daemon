package hub

import (
	"context"
	"encoding/json"
	"net/url"
	"regexp"
	"strings"
	"sync"
)

// The rest of the app's routes: connectors, the folder picker, the terminal screen, the translation of labels, the update row. What needs a computer is the daemon's, reached through Link.

const needsDaemon = "This needs the Zod daemon on your computer. Install it from https://www.zodagent.com/resources/download."

// ── connectors (other MCP servers the daemon runs) ─────────────────────────────────────────────────────────────────────

func (h *Hub) connectorsList(ctx context.Context) map[string]any {
	st, r := h.api(ctx, "GET", "/api/daemon/connectors", nil)
	_ = st
	servers := asList(r["servers"])
	if servers == nil {
		servers = []any{}
	}
	return map[string]any{"ok": r == nil || r["ok"] != false, "servers": servers, "wasOff": []any{}}
}

func (h *Hub) connectorsCatalog(ctx context.Context) map[string]any {
	_, r := h.api(ctx, "GET", "/api/daemon/connectors", nil)
	mcp := asList(r["catalog"])
	if mcp == nil {
		mcp = []any{}
	}
	return map[string]any{"ok": r == nil || r["ok"] != false, "mcp": mcp, "apps": []any{}}
}

func (h *Hub) connectorsOp(ctx context.Context, id, act string, body map[string]any) map[string]any {
	if h.o.Link == nil {
		return map[string]any{"ok": false, "error": needsDaemon}
	}
	b := map[string]any{}
	for k, v := range body {
		b[k] = v
	}
	b["id"] = id
	_, r := h.api(ctx, "POST", "/api/daemon/connectors/"+act, b)
	if r == nil {
		return map[string]any{"ok": false, "error": "the daemon did not answer"}
	}
	return r
}

// api is the daemon's own HTTP API, in process.
func (h *Hub) api(ctx context.Context, method, path string, body any) (int, map[string]any) {
	if h.o.Link == nil {
		return 0, nil
	}
	return h.o.Link.API(ctx, method, path, body)
}

func (h *Hub) connectorsManage(r *run, a map[string]any) (bool, string) {
	op := orDefault(str(a["op"]), "list")
	if op == "list" {
		have, cat := h.connectorsList(r.ctx), h.connectorsCatalog(r.ctx)
		var mine, offer []string
		for _, c := range asList(have["servers"]) {
			m := asMap(c)
			mine = append(mine, orDefault(str(m["id"]), str(m["name"]))+" ("+orDefault(str(m["status"]), "known")+")")
		}
		for _, c := range asList(cat["mcp"]) {
			m := asMap(c)
			s := str(m["id"])
			if n := str(m["name"]); n != "" && n != s {
				s += " = " + n
			}
			offer = append(offer, s)
		}
		return have["ok"] == true, "Connected: " + orDefault(strings.Join(mine, ", "), "none") + ".\nOn offer (use the id to connect): " + orDefault(strings.Join(offer, ", "), "none listed") + "."
	}
	if op != "connect" && op != "disconnect" {
		return false, "op is list, connect or disconnect"
	}
	key := strings.TrimSpace(orDefault(str(a["id"]), str(a["name"])))
	if key == "" || isGap(key) {
		return false, "which connector? give its id from list (or, for a new one, a name and the command that starts it)"
	}
	body := map[string]any{}
	if op == "connect" && str(a["command"]) != "" {
		var args []string
		if l := asList(a["args"]); l != nil {
			for _, x := range l {
				args = append(args, str(x))
			}
		} else {
			args = strings.Fields(str(a["args"]))
		}
		body = map[string]any{"name": orDefault(str(a["name"]), key), "command": str(a["command"]), "args": args}
		if env := asMap(a["env"]); env != nil {
			body["env"] = env
		}
	}
	res := h.connectorsOp(r.ctx, key, op, body)
	if res["ok"] == true {
		if op == "connect" {
			return true, key + " connected: its tools are offered from the next step"
		}
		return true, key + " disconnected"
	}
	why := orDefault(str(res["error"]), orDefault(str(res["reason"]), "the daemon did not accept it"))
	if regexp.MustCompile(`(?i)token|key|credential|auth|env`).MatchString(why) {
		return false, why + ". It needs a secret only the person has: ask them to enter it on the Connectors page (Settings), never to paste it in the chat."
	}
	return false, why
}

// ── the folder picker ────────────────────────────────────────────────────────────────────────────────────────────────────

func parentOf(p string) string {
	s := strings.TrimRight(p, `\/`)
	i := strings.LastIndexAny(s, `/\`)
	switch {
	case i < 0:
		return ""
	case i == 0:
		if len(s) > 1 {
			return "/"
		}
		return ""
	case regexp.MustCompile(`^[A-Za-z]:$`).MatchString(s[:i]):
		return s[:i] + `\`
	}
	return s[:i]
}

var homeFolder struct {
	sync.Mutex
	path string
}

func (h *Hub) browse(ctx context.Context, search string) map[string]any {
	if h.o.Link == nil {
		return map[string]any{"ok": false, "error": needsDaemon}
	}
	q, _ := url.ParseQuery(strings.TrimPrefix(search, "?"))
	want := q.Get("path")
	list := func(p string) (map[string]any, error) {
		r := h.o.Link.Call(ctx, "fs_list", map[string]any{"path": p}, "")
		if !r.OK {
			return nil, &hubErr{orDefault(r.Text, "the daemon could not read that folder")}
		}
		var doc map[string]any
		if json.Unmarshal([]byte(r.Text), &doc) != nil {
			return nil, &hubErr{"the daemon's listing could not be read"}
		}
		return doc, nil
	}
	j, err := list(orDefault(want, "~"))
	if err != nil {
		return map[string]any{"ok": false, "error": clipRunes(err.Error(), 200)}
	}
	homeFolder.Lock()
	if homeFolder.path == "" {
		if want == "" {
			homeFolder.path = str(j["path"])
		} else if hj, err := list("~"); err == nil {
			homeFolder.path = str(hj["path"])
		}
	}
	home := homeFolder.path
	homeFolder.Unlock()
	dirs := []string{}
	for _, e := range asList(j["entries"]) {
		m := asMap(e)
		if n := str(m["name"]); str(m["type"]) == "dir" && !strings.HasPrefix(n, ".") && !strings.ContainsAny(n, `/\`) {
			dirs = append(dirs, n)
		}
	}
	return map[string]any{"ok": true, "path": j["path"], "home": home, "parent": parentOf(str(j["path"])), "dirs": dirs}
}

// pickFolder opens the system's own folder window on this computer and answers with the path chosen: { ok, path }, { ok: false, cancelled } or { ok: false, error }.
// It only answers: which chat or setting takes the folder is the caller's business.
func (h *Hub) pickFolder(ctx context.Context, body map[string]any) map[string]any {
	if h.o.PickFolder == nil {
		return map[string]any{"ok": false, "error": needsDaemon}
	}
	p, err := h.o.PickFolder(ctx, str(body["title"]), str(body["start"]))
	switch {
	case err != nil:
		return map[string]any{"ok": false, "error": clipRunes(err.Error(), 300)}
	case p == "":
		return map[string]any{"ok": false, "cancelled": true}
	}
	return map[string]any{"ok": true, "path": p}
}

// ── the terminal screen: the daemon's background commands, and stopping one ─────────────────────────────────────────────

func (h *Hub) terminal(ctx context.Context, path string, body map[string]any) map[string]any {
	if h.o.Link == nil {
		return map[string]any{"ok": true, "enabled": false, "processes": []any{}, "needs": "pair"}
	}
	if path == "/api/terminal/stop" {
		r := h.o.Link.Call(ctx, "shell_stop", map[string]any{"id": str(body["id"])}, "")
		if r.OK {
			return map[string]any{"ok": true}
		}
		return map[string]any{"ok": false, "error": r.Text}
	}
	r := h.o.Link.Call(ctx, "shell_list", nil, "")
	var doc struct{ Commands []map[string]any }
	_ = json.Unmarshal([]byte(r.Text), &doc)
	procs := []any{}
	for _, c := range doc.Commands {
		procs = append(procs, map[string]any{"id": c["id"], "command": c["command"], "pid": c["pid"], "running": c["running"]})
	}
	return map[string]any{"ok": true, "enabled": r.OK, "processes": procs}
}

// ── the window's words in another language ───────────────────────────────────────────────────────────────────────────────

var reLangCode = regexp.MustCompile(`^[a-z]{2,3}(-[A-Za-z]{2,4})?$`)

const (
	i18nMaxStrings = 60
	i18nMaxLen     = 160
)

// parseDict is the model's answer as an object (it may wrap it in a fence or a sentence).
func parseDict(text string) map[string]any {
	a, b := strings.Index(text, "{"), strings.LastIndex(text, "}")
	if a < 0 || b <= a {
		return map[string]any{}
	}
	var o map[string]any
	if json.Unmarshal([]byte(text[a:b+1]), &o) != nil || o == nil {
		return map[string]any{}
	}
	return o
}

var i18nMu sync.Mutex // one translation at a time: the file is written whole, and the model is asked in turn

func (h *Hub) i18n(ctx context.Context, method, search, body string) map[string]any {
	file := func(lang string) string { return "state/i18n/" + lang + ".json" }
	dictOf := func(lang string) map[string]any {
		t, _ := h.o.Files.Read(file(lang))
		var d map[string]any
		if json.Unmarshal([]byte(t), &d) != nil || d == nil {
			return map[string]any{}
		}
		return d
	}
	if method == "GET" {
		q, _ := url.ParseQuery(strings.TrimPrefix(search, "?"))
		lang := q.Get("lang")
		if !reLangCode.MatchString(lang) {
			return map[string]any{"ok": false, "error": "a language code is needed"}
		}
		return map[string]any{"ok": true, "lang": lang, "dict": dictOf(lang)}
	}
	b := bodyMap(body)
	lang := str(b["lang"])
	if !reLangCode.MatchString(lang) {
		return map[string]any{"ok": false, "error": "a language code is needed"}
	}
	var asked []string
	for _, s := range asList(b["strings"]) {
		if t, ok := s.(string); ok && t != "" && len([]rune(t)) <= i18nMaxLen && len(asked) < i18nMaxStrings {
			asked = append(asked, t)
		}
	}
	i18nMu.Lock()
	defer i18nMu.Unlock()
	dict := dictOf(lang)
	var todo []string
	for _, s := range asked {
		if _, ok := dict[s]; !ok {
			todo = append(todo, s)
		}
	}
	if len(todo) > 0 {
		list, _ := json.Marshal(todo)
		prompt := "Translate these labels of a desktop app into " + orDefault(str(b["name"]), lang) + ". Answer with ONLY one JSON object that maps each original label, exactly as given, to its translation. Keep numbers, names, code and punctuation as they are.\n" + string(list)
		text, err := h.complete(ctx, prompt, "You translate user-interface labels. You output JSON and nothing else.")
		if err == nil {
			got := parseDict(text)
			add := map[string]any{}
			for _, k := range todo {
				v, ok := got[k].(string)
				v = strings.TrimSpace(v)
				if ok && v != "" && len([]rune(v)) <= len([]rune(k))*3+40 && !strings.ContainsAny(v, "\r\n") {
					add[k] = v
					dict[k] = v
				}
			}
			if len(add) > 0 {
				nb, _ := json.Marshal(dict)
				_ = h.o.Files.Write(file(lang), string(nb))
			}
		}
	}
	out := map[string]any{}
	for _, s := range asked {
		if v, ok := dict[s]; ok {
			out[s] = v
		}
	}
	return map[string]any{"ok": true, "lang": lang, "dict": out}
}

// ── the update row ─────────────────────────────────────────────────────────────────────────────────────────────────────────

// updater: the page updates itself from the site, and the daemon updates itself (zod-daemon update): the hub only says what version runs.
func (h *Hub) updaterStatus() map[string]any {
	return map[string]any{"state": "idle", "info": nil, "progress": 0, "error": nil, "current": h.o.Version}
}

func (h *Hub) updateManage(r *run, a map[string]any) (bool, string) {
	switch op := orDefault(str(a["op"]), "status"); op {
	case "status", "check":
		return true, "running v" + h.o.Version + ". The app updates from its site (the sidebar's update row says when a newer one is out) and the daemon with zod-daemon update."
	case "apply":
		return false, "installing is done from the sidebar's update row: the page reloads, and the person presses it"
	}
	return false, "op is status, check or apply"
}
