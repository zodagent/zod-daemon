package hub

import (
	"context"
	"encoding/json"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Relays: what the person sees of routines and connectors as one feature (docs/relays-api.md). A relay is a routine with the apps it uses; a connected app is a connector.
// The two engines stay apart underneath: this file only joins what they say.

// builtinApps are the tool families a relay may use that are Zod's own: they are shown on its card, and there is nothing to connect.
var builtinApps = map[string]string{"browser": "Chrome", "web": "Web", "fs": "Files", "shell": "Terminal", "computer": "Desktop", "gmail": "Gmail", "whatsapp": "WhatsApp", "linkedin": "LinkedIn", "instagram": "Instagram"}

var (
	reRelayOne   = regexp.MustCompile(`^/api/relays/([^/]+)$`)
	reRelayApp   = regexp.MustCompile(`^/api/relays/apps/([^/]+)/(connect|disconnect|remove)$`)
	reQuotedTool = regexp.MustCompile("['\"`]([^'\"`\\s]+?)__[\\w.-]+['\"`]")               // 'github__create_issue': an app only when the daemon knows it
	reCalledTool = regexp.MustCompile("\\bzod\\.call\\(\\s*['\"`]([^'\"`\\s]+?)__[\\w.-]+") // zod.call('github__create_issue'): an app, known or not
	reOwnTool    = regexp.MustCompile("\\bzod\\.([a-z]+)\\.\\w|\\bzod\\.call\\(\\s*['\"`]([a-z]+)_[a-z]")
)

// appRow is a connected app (or one that was) as the daemon has it.
type appRow struct {
	id, name, status, err string
	tools                 []any
	offered               bool // only in the catalog: it was never connected here
}

// relayApps are the apps the daemon knows, by id: those running or meant to run, those switched off, and the catalog's; and the catalog as the page shows it.
func (h *Hub) relayApps(ctx context.Context) (map[string]appRow, []any) {
	_, r := h.api(ctx, "GET", "/api/daemon/connectors", nil)
	rows := map[string]appRow{}
	for _, x := range asList(r["servers"]) {
		m := asMap(x)
		id := str(m["id"])
		rows[id] = appRow{id: id, name: orDefault(str(m["name"]), id), status: str(m["status"]), err: str(m["error"]), tools: asList(m["tools"])}
	}
	for _, x := range asList(r["known"]) {
		m := asMap(x)
		id := str(m["id"])
		if _, ok := rows[id]; !ok {
			rows[id] = appRow{id: id, name: orDefault(str(m["name"]), id), status: "disconnected"}
		}
	}
	cat := asList(r["catalog"])
	if cat == nil {
		cat = []any{}
	}
	for _, x := range cat {
		m := asMap(x)
		id := str(m["id"])
		if _, ok := rows[id]; !ok {
			rows[id] = appRow{id: id, name: orDefault(str(m["name"]), id), status: "disconnected", offered: true}
		}
	}
	return rows, cat
}

// appsUsed are the apps a relay's script calls, in the order it names them.
func appsUsed(source string, rows map[string]appRow) []map[string]any {
	type hit struct {
		at  int
		app map[string]any
	}
	var hits []hit
	seen := map[string]bool{}
	add := func(at int, id, name, kind, status string) {
		if !seen[kind+id] {
			seen[kind+id] = true
			hits = append(hits, hit{at, map[string]any{"id": id, "name": name, "kind": kind, "status": status}})
		}
	}
	for _, m := range reQuotedTool.FindAllStringSubmatchIndex(source, -1) {
		if a, ok := rows[source[m[2]:m[3]]]; ok {
			add(m[2], a.id, a.name, "app", a.status)
		}
	}
	for _, m := range reCalledTool.FindAllStringSubmatchIndex(source, -1) {
		if id := source[m[2]:m[3]]; rows[id].id == "" {
			add(m[2], id, id, "app", "missing")
		}
	}
	for _, m := range reOwnTool.FindAllStringSubmatchIndex(source, -1) {
		g := 2
		if m[g] < 0 {
			g = 4
		}
		if name := builtinApps[source[m[g]:m[g+1]]]; name != "" {
			add(m[g], source[m[g]:m[g+1]], name, "builtin", "")
		}
	}
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].at < hits[j].at })
	out := []map[string]any{}
	for _, x := range hits {
		out = append(out, x.app)
	}
	return out
}

func titleOf(id string) string {
	t := strings.TrimSpace(strings.NewReplacer("-", " ", "_", " ").Replace(id))
	if t == "" {
		return id
	}
	return strings.ToUpper(t[:1]) + t[1:]
}

// relayCard is one relay as the page shows it.
func (rt *routines) relayCard(id, source string, rows map[string]appRow, task map[string]any) map[string]any {
	when, what, sched, bad := routineHead(source)
	_, off := rt.h.o.Files.Read(routineOff(id))
	apps := appsUsed(source, rows)
	card := map[string]any{"id": id, "title": titleOf(id), "what": what, "when": when, "schedule": sched, "nextRun": str(task["nextRun"]), "on": !off, "apps": apps, "last": nil, "state": "new", "problem": ""}
	if off {
		card["nextRun"] = ""
	}
	if runs := rt.runs(id); len(runs) > 0 {
		l := runs[0]
		card["last"] = map[string]any{"status": l["status"], "startedAt": l["startedAt"], "finishedAt": l["finishedAt"], "result": clipRunes(str(l["result"]), 300)}
		card["state"] = "ok"
		if str(l["status"]) != "ok" {
			card["state"], card["problem"] = "failing", "The last run failed"
		}
	}
	for _, a := range apps {
		name := str(a["name"])
		var why string
		switch str(a["status"]) {
		case "failed":
			why = name + " needs reconnecting"
		case "disconnected":
			why = name + " needs reconnecting"
			if rows[str(a["id"])].offered {
				why = name + " is not connected"
			}
		case "missing":
			why = name + " is not connected"
		}
		if why != "" {
			card["state"], card["problem"] = "needs_app", why
			break
		}
	}
	if bad != "" {
		card["state"], card["problem"] = "broken", "Its first line cannot be read: "+bad
	}
	return card
}

// tasks are the daemon's own rows of the routines, by name, and whether the runtime they need is installed.
func (rt *routines) tasks(ctx context.Context) (map[string]map[string]any, bool) {
	_, r := rt.api(ctx, "GET", "/api/daemon/tasks", nil)
	out := map[string]map[string]any{}
	for _, x := range asList(r["tasks"]) {
		m := asMap(x)
		out[str(m["name"])] = m
	}
	return out, truthy(asMap(r["runtime"])["installed"])
}

// fresh brings in a run the daemon made since the last one kept here.
func (rt *routines) fresh(ctx context.Context, id string, task map[string]any) {
	ran, err := time.Parse(time.RFC3339, str(task["lastRun"]))
	if err != nil {
		return
	}
	if runs := rt.runs(id); len(runs) == 0 || ran.After(startOf(runs[0])) {
		rt.pull(ctx, id)
	}
}

// relays is GET /api/relays.
func (h *Hub) relays(ctx context.Context) map[string]any {
	rt := h.routines
	rows, catalog := h.relayApps(ctx)
	tasks, installed := rt.tasks(ctx)
	cards := []map[string]any{}
	usedBy := map[string][]string{}
	on, attention, connected := 0, 0, 0
	for _, id := range rt.ids() {
		src, _ := h.o.Files.Read(routinePath(id))
		rt.fresh(ctx, id, tasks[id])
		c := rt.relayCard(id, src, rows, tasks[id])
		for _, a := range c["apps"].([]map[string]any) {
			if a["kind"] == "app" {
				usedBy[str(a["id"])] = append(usedBy[str(a["id"])], id)
			}
		}
		if c["on"] == true {
			on++
			if c["problem"] != "" {
				attention++
			}
		}
		cards = append(cards, c)
	}
	apps := []map[string]any{}
	for id, a := range rows {
		if a.offered {
			continue
		}
		if a.status == "connected" {
			connected++
		}
		tools, by := a.tools, usedBy[id]
		if tools == nil {
			tools = []any{}
		}
		if by == nil {
			by = []string{}
		}
		apps = append(apps, map[string]any{"id": id, "name": a.name, "status": a.status, "error": a.err, "tools": tools, "relays": by})
	}
	sort.Slice(apps, func(i, j int) bool {
		a, b := strings.ToLower(str(apps[i]["name"])), strings.ToLower(str(apps[j]["name"]))
		return a < b || a == b && str(apps[i]["id"]) < str(apps[j]["id"])
	})
	return map[string]any{"ok": true, "relays": cards, "apps": apps, "catalog": catalog, "runtime": map[string]any{"installed": installed},
		"counts": map[string]any{"relays": len(cards), "on": on, "attention": attention, "apps": len(apps), "connected": connected}}
}

// relay is one relay's card as it is now; nil when there is none.
func (h *Hub) relay(ctx context.Context, id string) (card map[string]any, source string) {
	source, ok := h.o.Files.Read(routinePath(id))
	if !ok || !reRoutineID.MatchString(id) {
		return nil, ""
	}
	rows, _ := h.relayApps(ctx)
	tasks, _ := h.routines.tasks(ctx)
	h.routines.fresh(ctx, id, tasks[id])
	return h.routines.relayCard(id, source, rows, tasks[id]), source
}

// relayOp is POST /api/relays/op: run | set | toggle | remove | save.
func (h *Hub) relayOp(ctx context.Context, b map[string]any) map[string]any {
	rt := h.routines
	op, id := str(b["op"]), str(b["id"])
	if !reRoutineID.MatchString(id) {
		return map[string]any{"ok": false, "error": "a relay id is lowercase letters, digits, - and _ (up to 64)"}
	}
	_, exists := h.o.Files.Read(routinePath(id))
	if !exists && op != "save" {
		return map[string]any{"ok": false, "error": `no relay "` + id + `"`}
	}
	_, off := h.o.Files.Read(routineOff(id))
	want, given := b["on"].(bool)
	var out map[string]any
	switch op {
	case "run":
		out = rt.run(ctx, id)
	case "set":
		if !given {
			return map[string]any{"ok": false, "error": "on is true or false"}
		}
		out = rt.set(ctx, id, want)
	case "toggle":
		out = rt.set(ctx, id, off)
	case "remove":
		return rt.remove(ctx, id)
	case "save":
		src := str(b["source"])
		if src == "" {
			src = routineSource(str(b["when"]), str(b["what"]), str(b["script"]))
		}
		if !given {
			want = !off
		}
		out = rt.saveAs(ctx, id, src, want)
	default:
		return map[string]any{"ok": false, "error": "unknown operation " + op}
	}
	if c, _ := h.relay(ctx, id); c != nil {
		out["relay"] = c
	}
	return out
}

// relayRoutes answers /api/relays and what is under it; false when the path is not one of its own.
func (h *Hub) relayRoutes(ctx context.Context, method, path string, body map[string]any) (Reply, bool) {
	if path == "/api/relays" && method == "GET" {
		return jsonReply(h.relays(ctx)), true
	}
	if path == "/api/relays/op" && method == "POST" {
		return jsonReply(h.relayOp(ctx, body)), true
	}
	if m := reRelayApp.FindStringSubmatch(path); m != nil && method == "POST" {
		id, _ := url.PathUnescape(m[1])
		return jsonReply(h.connectorsOp(ctx, id, m[2], body)), true
	}
	if m := reRelayOne.FindStringSubmatch(path); m != nil && method == "GET" {
		id, _ := url.PathUnescape(m[1])
		c, src := h.relay(ctx, id)
		if c == nil {
			return jsonReply(map[string]any{"ok": false, "error": `no relay "` + id + `"`}, 404), true
		}
		runs := h.routines.runs(id)
		if runs == nil {
			runs = []map[string]any{}
		}
		return jsonReply(map[string]any{"ok": true, "relay": c, "source": src, "runs": runs}), true
	}
	return Reply{}, false
}

// relayList is relay_list's answer: the cards in as few words as say it.
func (h *Hub) relayList(ctx context.Context) []map[string]any {
	out := []map[string]any{}
	for _, c := range h.relays(ctx)["relays"].([]map[string]any) {
		last := "never run"
		if l := asMap(c["last"]); l != nil {
			last = str(l["status"]) + " " + str(l["startedAt"])
		}
		row := map[string]any{"id": c["id"], "when": c["when"], "what": c["what"], "on": c["on"], "last": last}
		var apps []string
		for _, a := range c["apps"].([]map[string]any) {
			apps = append(apps, str(a["name"]))
		}
		if len(apps) > 0 {
			row["apps"] = strings.Join(apps, ", ")
		}
		if p := str(c["problem"]); p != "" {
			row["problem"] = p
		}
		out = append(out, row)
	}
	return out
}

// relayStatus is what zod_status says of relays and connected apps.
func (h *Hub) relayStatus(ctx context.Context) (relays, apps map[string]any) {
	all := h.relays(ctx)
	n := asMap(all["counts"])
	problems := map[string]any{}
	for _, c := range all["relays"].([]map[string]any) {
		if c["on"] == true && c["problem"] != "" {
			problems[str(c["id"])] = c["problem"]
		}
	}
	relays = map[string]any{"total": n["relays"], "on": n["on"]}
	if len(problems) > 0 {
		relays["problems"] = problems
	}
	apps = map[string]any{}
	for _, a := range all["apps"].([]map[string]any) {
		apps[str(a["id"])] = a["status"]
	}
	return relays, apps
}

// relayTool is a relay tool's name today: the chat's tools were called routine_* until 0.12.
func relayTool(name string) string {
	switch name {
	case "routine_save", "routine_list", "routine_run", "routine_toggle", "routine_remove":
		return "relay_" + strings.TrimPrefix(name, "routine_")
	}
	return name
}

// openPage is the page a chat asked for as the app's command names it. The app knew Routines and Connectors before Relays, so those stay the names on the wire, and tab says which
// half of the Relays page is meant.
func openPage(page string) map[string]any {
	switch strings.ToLower(strings.TrimSpace(page)) {
	case "relays", "relay", "my relays", "routines", "routine":
		return map[string]any{"page": "Routines", "tab": "relays"}
	case "connected apps", "connectors", "connector", "apps":
		return map[string]any{"page": "Connectors", "tab": "apps"}
	}
	return map[string]any{"page": page}
}

// ── the runs kept of a routine ──────────────────────────────────────────────────────────────────────────────────────────

func startOf(run map[string]any) time.Time {
	t, _ := time.Parse(time.RFC3339Nano, str(run["startedAt"]))
	return t
}

func (rt *routines) runs(id string) []map[string]any {
	doc := struct{ Runs []map[string]any }{}
	if t, ok := rt.h.o.Files.Read(routineRuns(id)); ok {
		_ = json.Unmarshal([]byte(t), &doc)
	}
	return doc.Runs
}

// keep adds runs to those kept: newest first, 30 at most.
func (rt *routines) keep(id string, add ...map[string]any) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	all := rt.runs(id)
	known := map[string]bool{}
	for _, x := range all {
		known[str(x["startedAt"])] = true
	}
	n := len(all)
	for _, x := range add {
		if !known[str(x["startedAt"])] {
			all = append(all, x)
		}
	}
	if len(all) == n {
		return
	}
	sort.SliceStable(all, func(i, j int) bool { return startOf(all[i]).After(startOf(all[j])) })
	if len(all) > 30 {
		all = all[:30]
	}
	b, _ := json.Marshal(map[string]any{"runs": all})
	_ = rt.h.o.Files.Write(routineRuns(id), string(b))
}
