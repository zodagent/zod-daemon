package hub

import (
	"fmt"
	"regexp"
	"strings"
	"time"
)

// What the MCP clients did through the daemon (Claude Code, Cursor, any client), as chats the window lists and opens next to the person's own. The daemon keeps the record
// (its sessions.go); this turns it into the chat file format, read-only.

const (
	sessionsShown = 30
	burstMS       = 60000
	callsMax      = 400
)

var reSessionChat = regexp.MustCompile(`^chats/(mcp-[\w.-]{1,70})\.md$`)

func sessionChatID(rel string) string {
	if m := reSessionChat.FindStringSubmatch(rel); m != nil {
		return m[1]
	}
	return ""
}

func kb(n float64) string {
	if n < 1024 {
		return fmt.Sprintf("%d B", int64(n+0.5))
	}
	return fmt.Sprintf("%.1f KB", n/1024)
}

func plural(n int, word string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, word)
	}
	return fmt.Sprintf("%d %ss", n, word)
}

func sessionSummary(head map[string]any) string {
	spared := ""
	if saved := num(head["savedBytes"]); saved > 0 {
		pct := ""
		if raw := num(head["rawBytes"]); raw > 0 {
			pct = fmt.Sprintf(" (%d%% of what the tools said)", int(saved/raw*100+0.5))
		}
		spared = " Zod's cost saving spared it " + kb(saved) + " of answers" + pct + "."
	}
	failed := ""
	if f := int(num(head["failed"])); f > 0 {
		failed = fmt.Sprintf(", %d failed", f)
	}
	return str(head["title"]) + " used Zod through MCP: " + plural(int(num(head["calls"])), "call") + failed + "." + spared
}

// SessionRun is a session and its calls as the run a chat file is written from: one message per burst of calls.
func SessionRun(head map[string]any, calls []map[string]any) *Run {
	msgs := []map[string]any{{"role": "user", "text": sessionSummary(head)}}
	var burst map[string]any
	var runs []any
	var at float64
	if len(calls) > callsMax {
		calls = calls[len(calls)-callsMax:]
	}
	for _, c := range calls {
		t := num(c["t"])
		if burst == nil || t-at > burstMS {
			runs = nil
			burst = map[string]any{"role": "assistant", "text": time.UnixMilli(int64(t)).Format("15:04:05")}
			msgs = append(msgs, burst)
		}
		at = t
		tr := map[string]any{"id": c["seq"], "name": c["tool"], "status": "err"}
		res := c["error"]
		if c["ok"] == true {
			tr["status"], res = "ok", c["result"]
		} else if !truthy(res) {
			res = c["result"]
		}
		tr["result"] = res
		switch a := c["args"].(type) {
		case map[string]any:
			tr["args"] = a
		case nil:
		default:
			if truthy(a) {
				tr["args"] = map[string]any{"value": a}
			}
		}
		runs = append(runs, tr)
		burst["toolRuns"] = runs
	}
	for _, m := range msgs {
		if tr := asList(m["toolRuns"]); tr != nil {
			m["text"] = str(m["text"]) + " · " + plural(len(tr), "call")
		}
	}
	return &Run{ID: str(head["id"]), Title: str(head["title"]) + " · MCP", Type: "direct", CreatedAt: int64(num(head["since"])), UpdatedAt: int64(num(head["last"])), Messages: msgs}
}

func (h *Hub) sessionEntries() []Entry {
	if h.o.Sessions == nil {
		return nil
	}
	var out []Entry
	for _, s := range h.o.Sessions.Heads(sessionsShown) {
		out = append(out, Entry{Name: str(s["id"]) + ".md", Size: int64(200 + num(s["calls"])*120), MTime: int64(num(s["last"]))})
	}
	return out
}

func (h *Hub) sessionRead(id string) (string, bool) {
	if h.o.Sessions == nil {
		return "", false
	}
	head, calls, ok := h.o.Sessions.Get(id, 1000)
	if !ok {
		return "", false
	}
	return ToMarkdown(SessionRun(head, calls)), true
}

func (h *Hub) sessionRemove(id string) map[string]any {
	if h.o.Sessions != nil {
		h.o.Sessions.Remove(strings.TrimSpace(id))
	}
	return map[string]any{"ok": true}
}
