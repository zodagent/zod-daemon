package hub

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

// diskLink is a daemon with a few files: a write without its content is refused, as the real one does.
type diskLink struct {
	fakeLink
	files map[string]string
}

func (l diskLink) Call(_ context.Context, name string, a map[string]any, _ string) CallResult {
	p := str(a["path"])
	switch name {
	case "fs_stat":
		_, ok := l.files[p]
		b, _ := json.Marshal(map[string]any{"path": p, "exists": ok})
		return CallResult{OK: true, Text: string(b)}
	case "fs_write":
		c, ok := a["content"].(string)
		if !ok {
			return CallResult{Text: "no content was given, so nothing was written"}
		}
		l.files[p] = c
		return CallResult{OK: true, Text: "written"}
	}
	return CallResult{Text: "no such tool"}
}

// writeRun runs one request in which the decision model picks fs_write and the chat model gives `args` for it; `body` is what it writes when asked for the text of a file.
func writeRun(t *testing.T, prompt, args, body string, files map[string]string, decision bool) (*scripted, string) {
	t.Helper()
	s := &scripted{
		chat: func(_ int, b map[string]any) (string, []map[string]any) {
			if b["stream"] == false {
				return body, nil
			}
			if msgs, _ := json.Marshal(b["messages"]); len(asList(b["tools"])) > 0 && !strings.Contains(string(msgs), `"role":"tool"`) {
				return "", []map[string]any{{"name": "fs_write", "arguments": args}}
			}
			return "Finished.", nil
		},
		decide: func(_ int, qs map[string]any, state string) map[string]any {
			a := map[string]any{}
			if _, ok := qs["next"]; !ok {
				for k := range qs {
					a[k] = map[string]any{"type": "extract_text", "value": nil}
				}
				return a
			}
			done := 0.05
			if strings.Contains(state, "fs_write {") {
				done = 0.95
			}
			a["done"] = map[string]any{"type": "noul", "noul": done}
			a["more_to_do"] = map[string]any{"type": "noul", "noul": 1 - done}
			next := "fs_write"
			if strings.Contains(state, "-> failed") {
				next = "answer"
			}
			a["next"] = map[string]any{"type": "choice", "choice": next, "probabilities": map[string]any{next: 0.9}}
			return a
		},
	}
	set := map[string]any{"yolo": true}
	if decision {
		set["decisionModel"] = "jev"
	}
	h, _, ev := harness(t, s, set)
	h.o.Link = diskLink{files: files, fakeLink: fakeLink{tools: []ToolDef{{Name: "fs_write", Description: "Write a file", Parameters: map[string]any{
		"type": "object", "properties": map[string]any{"path": map[string]any{"type": "string"}, "content": map[string]any{"type": "string"}}, "required": []any{"path", "content"}}}}}}
	start(h, "w1", prompt)
	ev.waitDone(t)
	text, _ := replyText(h, "w1")
	return s, text
}

// A file asked for by name only is written with a first version, in both loops, whichever way the text went missing.
func TestNewFileWithoutTextGetsAFirstVersion(t *testing.T) {
	for _, decision := range []bool{true, false} {
		for _, args := range []string{`{"path":"~/browser-automation-check.md","content":null}`, `{"path":"~/browser-automation-check.md"}`, `{"path":"~/browser-automation-check.md","content":" "}`} {
			files := map[string]string{}
			s, said := writeRun(t, "create browser-automation-check.md", args, "```markdown\n# Browser automation check\n```", files, decision)
			if got := files["~/browser-automation-check.md"]; got != "# Browser automation check\n" {
				t.Errorf("decision=%v %s: wrote %q, said %q (%d chat requests)", decision, args, got, said, s.chats)
			}
		}
	}
}

// Text nobody asked for never replaces a file that is there, a file asked for empty stays empty, and text that was given is not touched.
func TestFirstVersionStaysOutOfTheWay(t *testing.T) {
	const p = "~/notes.md"
	for name, c := range map[string]struct{ prompt, args, before, after string }{
		"existing file":  {"write notes.md", `{"path":"~/notes.md","content":""}`, "keep me", "keep me"},
		"asked to clear": {"clear notes.md", `{"path":"~/notes.md","content":""}`, "old", ""},
		"given text":     {"write hi in notes.md", `{"path":"~/notes.md","content":"hi"}`, "old", "hi"},
		"json as json":   {"write notes.md", `{"path":"~/notes.md","content":{"a":1}}`, "old", "{\n  \"a\": 1\n}\n"},
	} {
		files := map[string]string{p: c.before}
		if _, said := writeRun(t, c.prompt, c.args, "INVENTED", files, true); files[p] != c.after {
			t.Errorf("%s: %q, said %q", name, files[p], said)
		}
	}
	files := map[string]string{}
	writeRun(t, "make an empty file notes.md", `{"path":"~/notes.md","content":""}`, "INVENTED", files, true)
	if got, ok := files[p]; !ok || got != "" {
		t.Errorf("an empty file asked for: %q %v", got, ok)
	}
}
