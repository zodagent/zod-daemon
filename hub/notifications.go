package hub

import (
	"encoding/json"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The bell: one small JSON file per notification in workspace/notifications/<id>.json, written here (the app's answer to /api/notifications/op) and pushed to the window as a
// state_patch. A result or a problem stays in the bell; a "now doing this…" (ephemeral) goes a minute later. What stays is also shown on the desktop through Options.Notify.

const (
	notesDir      = "workspace/notifications"
	notesCap      = 500
	sameUnreadMS  = 10 * 60 * 1000
	statusMS      = 24 * 60 * 60 * 1000
	notesNoSuffix = ".json"
)

var (
	reStatusLine = regexp.MustCompile(`^Zod is up to date$`)
	reNoteID     = regexp.MustCompile(`[^\w.-]`)
)

type note = map[string]any

func num(v any) float64 {
	switch t := v.(type) {
	case float64:
		return t
	case int:
		return float64(t)
	case int64:
		return float64(t)
	case string:
		f, _ := strconv.ParseFloat(strings.TrimSpace(t), 64)
		return f
	}
	return 0
}

// repeats says whether n is the same notification as the stored o again.
func repeats(o, n note) bool {
	if truthy(o["ephemeral"]) || truthy(n["ephemeral"]) || n["kind"] == "approval" || o["kind"] != n["kind"] || o["title"] != n["title"] || o["body"] != n["body"] {
		return false
	}
	if n["tone"] == "error" || n["tone"] == "warning" {
		return false
	}
	dt := num(n["at"]) - num(o["at"])
	if reStatusLine.MatchString(str(n["title"])) {
		return dt < statusMS
	}
	return !truthy(o["read"]) && dt < sameUnreadMS
}

type notes struct {
	mu       sync.Mutex
	files    Store
	emit     func(runID string, ev map[string]any)
	settings func() map[string]any
	raise    func(title, body string)
}

func notePath(id string) string { return notesDir + "/" + reNoteID.ReplaceAllString(id, "_") + ".json" }

func (n *notes) read() []note {
	var out []note
	for _, e := range n.files.List(notesDir) {
		if e.Dir || !strings.HasSuffix(e.Name, notesNoSuffix) {
			continue
		}
		t, _ := n.files.Read(notesDir + "/" + e.Name)
		var d note
		if json.Unmarshal([]byte(t), &d) != nil || !truthy(d["id"]) {
			continue
		}
		d["id"], d["title"], d["body"] = str(d["id"]), str(d["title"]), str(d["body"])
		out = append(out, d)
	}
	sort.SliceStable(out, func(i, j int) bool { return num(out[i]["at"]) > num(out[j]["at"]) })
	return out
}

func (n *notes) save(x note) {
	b, _ := json.MarshalIndent(x, "", "  ")
	_ = n.files.Write(notePath(str(x["id"])), string(b))
}

func (n *notes) drop(id string) { _ = n.files.Remove(notePath(id)) }

func (n *notes) add(item note) map[string]any {
	if !truthy(item["title"]) {
		return map[string]any{"ok": false, "error": "a notification needs a title"}
	}
	items := n.read()
	now := time.Now().UnixMilli()
	if len(items) > 0 {
		now = max(now, int64(num(items[0]["at"]))+1) // newest first stays true for two notes in one millisecond
	}
	at := int64(num(item["at"]))
	if at == 0 {
		at = now
	}
	id := str(item["id"])
	if id == "" {
		id = "n-" + strconv.FormatInt(now, 36) + "-" + newID("")[8:]
	}
	x := note{
		"id": id, "kind": orDefault(str(item["kind"]), "toast"), "tone": str(item["tone"]),
		"title": clipRunes(str(item["title"]), 160), "body": clipRunes(str(item["body"]), 4000),
		"at": at, "read": false, "sessionId": str(item["sessionId"]), "runId": str(item["runId"]), "link": str(item["link"]),
	}
	if truthy(item["ephemeral"]) {
		x["ephemeral"] = true
	}
	for _, old := range items {
		if truthy(old["ephemeral"]) && float64(at)-num(old["at"]) > 60000 {
			n.drop(str(old["id"])) // what only said "now doing this" is not kept
		}
	}
	if len(items) > 0 {
		top := items[0]
		if top["kind"] == x["kind"] && top["title"] == x["title"] && float64(at)-num(top["at"]) < 2000 {
			return map[string]any{"ok": true, "item": top, "same": true}
		}
	}
	for _, old := range items {
		if repeats(old, x) { // the same thing again is one notification with a count, not another line
			c := num(old["count"])
			if c == 0 {
				c = 1
			}
			old["count"], old["at"] = c+1, x["at"]
			n.save(old)
			return map[string]any{"ok": true, "item": old, "bumped": true}
		}
	}
	n.save(x)
	if len(items) >= notesCap {
		for _, old := range items[notesCap-1:] {
			n.drop(str(old["id"]))
		}
	}
	if !truthy(x["ephemeral"]) && n.settings()["notify"] != false && n.raise != nil {
		title := "Zod"
		if x["kind"] == "approval" {
			title = "Zod needs your OK"
		}
		body := str(x["title"])
		if str(x["body"]) != "" {
			body += " — " + str(x["body"])
		}
		n.raise(title, body)
	}
	return map[string]any{"ok": true, "item": x}
}

// op is { op: add, item } | { op: read, id } | { op: readAll } | { op: dismiss, id } | { op: clear }.
func (n *notes) op(body map[string]any) map[string]any {
	n.mu.Lock()
	defer n.mu.Unlock()
	out := map[string]any{"ok": true}
	switch what := str(body["op"]); what {
	case "add":
		out = n.add(asMap(body["item"]))
	case "read", "readAll":
		for _, x := range n.read() {
			if !truthy(x["read"]) && (what == "readAll" || x["id"] == str(body["id"])) {
				x["read"] = true
				n.save(x)
			}
		}
	case "dismiss":
		n.drop(str(body["id"]))
	case "clear":
		for _, x := range n.read() {
			n.drop(str(x["id"]))
		}
	default:
		return map[string]any{"ok": false, "error": "op is add, read, readAll, dismiss or clear"}
	}
	if out["ok"] == true && out["same"] != true {
		n.emit("", map[string]any{"kind": "state_patch", "patch": map[string]any{"notifications": map[string]any{"items": n.itemsOrEmpty()}}})
	}
	return out
}

func (n *notes) itemsOrEmpty() []note {
	if l := n.read(); l != nil {
		return l
	}
	return []note{}
}

// Add is for the hub's own notes (an approval waits, a client started listening).
func (n *notes) Add(item note) map[string]any { return n.op(note{"op": "add", "item": item}) }
