package hub

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// A chat as markdown: the one reader and writer of the format (zod-pwa src/shared/chat-markdown.js). A message is a map (a turn may carry any meta the app set); a run is the chat.

// Run is a chat: the header of its file and its messages.
type Run struct {
	ID         string
	Title      string
	Type       string
	CreatedAt  int64
	UpdatedAt  int64
	SubagentOf string
	Context    float64
	Folder     string
	Project    string
	Messages   []map[string]any
}

var keepOut = map[string]bool{"role": true, "text": true, "toolRuns": true, "error": true, "thinking": true, "flowLog": true, "archive": true, "thought": true}

var (
	reSpace  = regexp.MustCompile(`\s+`)
	reStruct = regexp.MustCompile(`^(\\*)(## |<!-- | {4}- (?:tool|error|hint|thought) )`)
	reUnesc  = regexp.MustCompile(`^\\+(## |<!-- | {4}- (?:tool|error|hint|thought) )`)
	reTurn   = regexp.MustCompile(`^## (user|assistant|system)\s*$`)
	reHead   = regexp.MustCompile(`^- (id|created|updated|kind|parent|project|folder|context): (.*)$`)
	reTool   = regexp.MustCompile(`^ {4}- tool (\S+) (\S+) #(\S*)(?: · (.*?))?(?: → (.*))?$`)
	reImage  = regexp.MustCompile(` ⟦image (\S+) (\S*)⟧$`)
	reBy     = regexp.MustCompile(` ⟦by (\S+) (\S+)⟧$`)
	reAt     = regexp.MustCompile(`@(\d+)$`)
)

func clipRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

func oneLine(v any, n int) string {
	var s string
	switch t := v.(type) {
	case nil:
		s = ""
	case string:
		s = t
	default:
		s = jsonString(t)
	}
	s = strings.TrimSpace(strings.ReplaceAll(reSpace.ReplaceAllString(s, " "), " → ", " -> "))
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}

// jsonString is JSON without HTML escaping (what JSON.stringify gives).
func jsonString(v any) string {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if enc.Encode(v) != nil {
		return ""
	}
	return strings.TrimRight(b.String(), "\n")
}

func escapeText(text string) string {
	lines := strings.Split(text, "\n")
	for i, l := range lines {
		if reStruct.MatchString(l) {
			lines[i] = `\` + l
		}
	}
	return strings.Join(lines, "\n")
}

func unescapeText(text string) string {
	lines := strings.Split(text, "\n")
	for i, l := range lines {
		if reUnesc.MatchString(l) {
			lines[i] = l[1:]
		}
	}
	return strings.Join(lines, "\n")
}

func iso(ms int64) string {
	if ms == 0 {
		return ""
	}
	return time.UnixMilli(ms).UTC().Format("2006-01-02T15:04:05.000Z")
}

func parseMS(s string) int64 {
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05.000Z", "2006-01-02"} {
		if t, err := time.Parse(layout, strings.TrimSpace(s)); err == nil {
			return t.UnixMilli()
		}
	}
	return 0
}

func str(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return t
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64)
	case int:
		return strconv.Itoa(t)
	case int64:
		return strconv.FormatInt(t, 10)
	case bool:
		return strconv.FormatBool(t)
	}
	return jsonString(v)
}

func truthy(v any) bool {
	switch t := v.(type) {
	case nil:
		return false
	case bool:
		return t
	case string:
		return t != ""
	case float64:
		return t != 0
	case int:
		return t != 0
	}
	return true
}

func asMap(v any) map[string]any { m, _ := v.(map[string]any); return m }
func asList(v any) []any {
	switch t := v.(type) {
	case []any:
		return t
	case []map[string]any:
		out := make([]any, len(t))
		for i, m := range t {
			out[i] = m
		}
		return out
	case []string:
		out := make([]any, len(t))
		for i, m := range t {
			out[i] = m
		}
		return out
	}
	return nil
}

const codeMax = 8000

func argsLine(a any) string {
	m, ok := a.(map[string]any)
	if !ok {
		if a == nil {
			return ""
		}
		return oneLine(a, 160)
	}
	cut := map[string]any{}
	for k, v := range m {
		if s, ok := v.(string); ok && len([]rune(s)) > codeMax {
			v = clipRunes(s, codeMax) + "…"
		}
		cut[k] = v
	}
	return strings.ReplaceAll(jsonString(cut), "→", `→`)
}

func byTag(v any) string {
	m := asMap(v)
	chose, wrote := str(m["chose"]), str(m["wrote"])
	if chose == "" && wrote == "" {
		return ""
	}
	enc := func(s string) string {
		if s == "" {
			return "-"
		}
		return strings.ReplaceAll(url.QueryEscape(s), "+", "%20")
	}
	return " ⟦by " + enc(chose) + " " + enc(wrote) + "⟧"
}

// ToMarkdown writes one chat as markdown.
func ToMarkdown(run *Run) string {
	title := run.Title
	if title == "" {
		title = "New chat"
	}
	typ := run.Type
	if typ == "" {
		typ = "direct"
	}
	out := []string{"# " + oneLine(title, 200), "", "- id: " + run.ID}
	if run.CreatedAt != 0 {
		out = append(out, "- created: "+iso(run.CreatedAt))
	}
	if run.UpdatedAt != 0 {
		out = append(out, "- updated: "+iso(run.UpdatedAt))
	}
	out = append(out, "- kind: "+typ)
	if run.SubagentOf != "" {
		out = append(out, "- parent: "+run.SubagentOf)
	}
	if run.Context != 0 {
		out = append(out, fmt.Sprintf("- context: %d", int64(run.Context+0.5)))
	}
	if run.Folder != "" {
		out = append(out, "- folder: "+oneLine(run.Folder, 300))
	}
	if run.Project != "" {
		out = append(out, "- project: "+oneLine(run.Project, 80))
	}
	for _, m := range run.Messages {
		role := str(m["role"])
		if role == "" {
			continue
		}
		tools := asList(m["toolRuns"])
		if role == "assistant" && strings.TrimSpace(str(m["text"])) == "" && len(tools) == 0 && !truthy(m["streaming"]) && !truthy(m["thinking"]) && !truthy(m["error"]) {
			continue // a bubble that never got a word is not kept
		}
		meta := map[string]any{}
		for k, v := range m {
			if !keepOut[k] && v != nil {
				meta[k] = v
			}
		}
		out = append(out, "", "## "+role)
		if len(meta) > 0 {
			out = append(out, "<!-- "+strings.ReplaceAll(jsonString(meta), "--", `--`)+" -->")
		}
		out = append(out, "", strings.TrimRight(escapeText(str(m["text"])), "\n"))
		var lines []string
		if th, ok := m["thought"].(string); ok && strings.TrimSpace(th) != "" {
			lines = append(lines, "    - thought "+jsonString(th))
		}
		for _, tv := range tools {
			t := asMap(tv)
			if t == nil {
				continue
			}
			name := reSpace.ReplaceAllString(orDefault(str(t["name"]), "tool"), "_")
			status := reSpace.ReplaceAllString(orDefault(str(t["status"]), "ok"), "_")
			a := argsLine(t["args"])
			res := t["detail"]
			if !truthy(res) {
				res = t["result"]
			}
			r := oneLine(res, 6000)
			line := "    - tool " + name + " " + status + " #" + str(t["id"])
			if at, ok := t["at"].(float64); ok && at == float64(int64(at)) {
				line += "@" + strconv.FormatInt(int64(at), 10)
			}
			if a != "" {
				line += " · " + a
			}
			if r != "" {
				line += " → " + r
			}
			line += byTag(t["by"])
			if im := asMap(t["image"]); str(im["url"]) != "" {
				line += " ⟦image " + str(im["url"]) + " " + reSpace.ReplaceAllString(oneLine(im["name"], 80), "_") + "⟧"
			}
			lines = append(lines, line)
		}
		if e := m["error"]; truthy(e) {
			em := asMap(e)
			msg := e
			if em != nil {
				msg = em["message"]
				if !truthy(msg) {
					msg = e
				}
			}
			lines = append(lines, "    - error "+oneLine(msg, 400))
			if em != nil && truthy(em["hint"]) {
				lines = append(lines, "    - hint "+oneLine(em["hint"], 400))
			}
		}
		if len(lines) > 0 {
			out = append(out, "")
			out = append(out, lines...)
		}
	}
	return strings.Join(out, "\n") + "\n"
}

func orDefault(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

// FromMarkdown reads the chat a file holds; nil when it is not a chat (no id).
func FromMarkdown(text string) *Run {
	lines := strings.Split(text, "\n")
	run := &Run{Type: "direct"}
	i := 0
	if strings.HasPrefix(lines[0], "# ") {
		run.Title = strings.TrimSpace(lines[0][2:])
		i = 1
	}
	for ; i < len(lines) && !reTurn.MatchString(lines[i]); i++ {
		h := reHead.FindStringSubmatch(lines[i])
		if h == nil {
			continue
		}
		v := h[2]
		switch h[1] {
		case "id":
			run.ID = strings.TrimSpace(v)
		case "created":
			run.CreatedAt = parseMS(v)
		case "updated":
			run.UpdatedAt = parseMS(v)
		case "kind":
			run.Type = orDefault(strings.TrimSpace(v), "direct")
		case "project":
			run.Project = strings.TrimSpace(v)
		case "folder":
			run.Folder = strings.TrimSpace(v)
		case "context":
			run.Context, _ = strconv.ParseFloat(strings.TrimSpace(v), 64)
		default:
			run.SubagentOf = strings.TrimSpace(v)
		}
	}
	for i < len(lines) {
		role := ""
		if m := reTurn.FindStringSubmatch(lines[i]); m != nil {
			role = m[1]
		}
		i++
		var body []string
		for i < len(lines) && !reTurn.MatchString(lines[i]) {
			body = append(body, lines[i])
			i++
		}
		meta := map[string]any{}
		if len(body) > 0 && strings.HasPrefix(body[0], "<!-- ") && strings.HasSuffix(body[0], " -->") {
			_ = json.Unmarshal([]byte(body[0][5:len(body[0])-4]), &meta)
			if meta == nil {
				meta = map[string]any{}
			}
			body = body[1:]
		}
		var tools []any
		var errv map[string]any
		thought := ""
		var textLines []string
		for _, l0 := range body {
			l1 := l0
			var im []string
			if im = reImage.FindStringSubmatch(l0); im != nil {
				l1 = l0[:strings.LastIndex(l0, " ⟦image ")]
			}
			l := l1
			var by []string
			if by = reBy.FindStringSubmatch(l1); by != nil {
				l = l1[:strings.LastIndex(l1, " ⟦by ")]
			}
			if t := reTool.FindStringSubmatch(l); t != nil {
				tr := map[string]any{"name": t[1], "status": t[2]}
				if at := reAt.FindStringSubmatchIndex(t[3]); at != nil {
					tr["id"] = t[3][:at[0]]
					n, _ := strconv.ParseFloat(t[3][at[2]:at[3]], 64)
					tr["at"] = n
				} else {
					tr["id"] = t[3]
				}
				if t[4] != "" {
					tr["args"] = readArgs(t[4])
				}
				if t[5] != "" {
					tr["result"] = t[5]
				}
				if by != nil {
					b := map[string]any{}
					if by[1] != "-" {
						b["chose"], _ = url.QueryUnescape(by[1])
					}
					if by[2] != "-" {
						b["wrote"], _ = url.QueryUnescape(by[2])
					}
					tr["by"] = b
				}
				if im != nil {
					tr["image"] = map[string]any{"url": im[1], "name": strings.ReplaceAll(im[2], "_", " ")}
				}
				tools = append(tools, tr)
			} else if strings.HasPrefix(l, "    - thought ") {
				var s string
				if json.Unmarshal([]byte(l[14:]), &s) == nil {
					thought = s
				}
			} else if strings.HasPrefix(l, "    - error ") {
				errv = map[string]any{"type": "api", "message": l[12:]}
			} else if strings.HasPrefix(l, "    - hint ") && errv != nil {
				errv["hint"] = l[11:]
			} else {
				textLines = append(textLines, l)
			}
		}
		for len(textLines) > 0 && strings.TrimSpace(textLines[len(textLines)-1]) == "" {
			textLines = textLines[:len(textLines)-1]
		}
		if len(textLines) > 0 && textLines[0] == "" {
			textLines = textLines[1:]
		}
		msg := map[string]any{}
		for k, v := range meta {
			msg[k] = v
		}
		msg["role"] = role
		msg["text"] = unescapeText(strings.Join(textLines, "\n"))
		if len(tools) > 0 {
			msg["toolRuns"] = tools
		}
		if errv != nil {
			msg["error"] = errv
		}
		if thought != "" {
			msg["thought"] = thought
		}
		run.Messages = append(run.Messages, msg)
	}
	if run.ID == "" {
		return nil
	}
	return run
}

func readArgs(s string) any {
	if !strings.HasPrefix(s, "{") {
		return s
	}
	var v any
	if json.Unmarshal([]byte(s), &v) != nil {
		return s
	}
	return v
}
