package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"
)

// What makes the tools fast to use: fewer round trips and smaller answers. Everything here sits between the MCP call and the tools themselves:
//   - target: click, type, hover, select and fill can name what is on the page by its text instead of a ref (no find, no stale ref),
//   - verbose: an action's answer is the change, not a dump of the whole page, unless asked for,
//   - then: "screenshot": any action can end by showing the result,
//   - browser_batch / computer_batch: several steps in one call,
//   - browser_upload: put a file into a page without the operating system's file picker,
//   - eval: an expression needs no "return".

var thenTools = map[string]bool{
	"browser_open": true, "browser_navigate": true, "browser_hover": true, "browser_fill": true, "browser_activate": true, "browser_click": true,
	"browser_type": true, "browser_select": true, "browser_press": true, "browser_scroll": true, "browser_wait": true, "browser_wait_for": true, "browser_upload": true, "browser_settle": true,
	"computer_move": true, "computer_pick_file": true, "computer_click": true, "computer_drag": true, "computer_mouse": true, "computer_type": true, "computer_key": true, "computer_scroll": true,
}

// compactCmds are the browser commands whose answer carries the page after the action.
var compactCmds = map[string]bool{"click": true, "type": true, "fill": true, "select": true, "press": true, "scroll": true, "hover": true, "wait": true, "waitfor": true}

// withExtras adds the arguments every tool of a kind shares to its spec.
func withExtras(name, spec string) string {
	add := ""
	if thenTools[name] && !strings.Contains(spec, "then:") {
		add += " then:s?"
	}
	if t, ok := browserTool(name); ok && compactCmds[t.Cmd] && !strings.Contains(spec, "verbose:") {
		add += " verbose:b?"
	}
	return strings.TrimSpace(spec + add)
}

func browserTool(name string) (tool, bool) {
	for _, t := range tools {
		if t.Name == name {
			return t, true
		}
	}
	return tool{}, false
}

// callToolShaped prepares the arguments, runs the tool, and shapes the answer. Callers use callTool (observed.go), which is this plus a note of how the call came out.
func (d *Daemon) callToolShaped(ctx context.Context, name string, args map[string]any) map[string]any {
	t, ok := toolByName(name)
	if !ok || d.paused.Load() || !d.groupOn(t.Group) {
		return d.callToolCore(ctx, name, args) // it says why not
	}
	a := make(map[string]any, len(args))
	for k, v := range args {
		a[k] = v
	}
	then, _ := a["then"].(string)
	var thenMap map[string]any
	if m, ok := a["then"].(map[string]any); ok { // then: { waitFor: "text", screenshot: true }
		thenMap = m
		if argBool(m, "screenshot", false) || fmt.Sprint(m["screenshot"]) == "last" {
			then = "screenshot"
		}
	}
	delete(a, "then")
	auto := false
	if name == "browser_type" {
		if s, _ := a["submit"].(string); strings.EqualFold(s, "auto") {
			auto = true
			delete(a, "submit")
		}
		if argBool(a, "send", false) {
			auto = true
		}
		delete(a, "send")
	}
	verbose := argBool(a, "verbose", false)
	delete(a, "verbose")
	if t.Group == "browser" {
		if err := d.resolveTargets(ctx, name, a); err != nil {
			res := textOut(map[string]any{"error": err.Error()}, true)
			if d.groupOn("computer") {
				addFallbackHint(res)
			}
			return res
		}
		if name == "browser_wait_for" {
			if u, ok := a["urlContains"].(string); ok {
				a["url"] = u
				delete(a, "urlContains")
			}
			if tc, _ := a["titleContains"].(string); tc != "" { // the title is waited for in the page itself
				delete(a, "titleContains")
				a["selector"] = "title"
				js := "return await new Promise((ok, no) => { const t0 = Date.now(); const q = " + jsString(tc) + ".toLowerCase(); (function tick() { if (document.title.toLowerCase().includes(q)) return ok(document.title); if (Date.now() - t0 > " + fmt.Sprint(int(argNum(a, "seconds", 10)*1000)) + ") return no(new Error('the title still is: ' + document.title)); setTimeout(tick, 150) })() })"
				delete(a, "selector")
				ea := map[string]any{"code": js}
				if a["tabId"] != nil {
					ea["tabId"] = a["tabId"]
				}
				return d.callToolCore(ctx, "browser_eval", ea)
			}
		}
		if name == "browser_eval" {
			evalCode(a)
			if code, ok := a["code"].(string); ok {
				a["code"] = implicitReturn(code)
			}
		}
	}
	var before map[string]winInfo
	if name == "browser_click" || name == "browser_press" || name == "browser_upload" {
		before = d.windowSet(ctx) // to tell the caller when the click opened a native window (a file picker)
	}
	res := d.callToolCore(ctx, name, a)
	if name == "browser_close_tab" && res["isError"] == true && strings.Contains(strings.ToLower(resultText(res)), "no tab with id") {
		return textOut(map[string]any{"ok": true, "closed": false, "reason": "gone", "tabId": a["tabId"]}, false) // already closed: nothing to do
	}
	if res["isError"] == true {
		if t.Group == "browser" && d.groupOn("computer") {
			addFallbackHint(res)
		}
		return res
	}
	if bt, ok := browserTool(name); ok && !verbose && compactCmds[bt.Cmd] {
		res = compactResult(res)
	}
	if auto && res["isError"] != true {
		res = d.autoSend(ctx, a, res)
	}
	if before != nil && res["isError"] != true {
		if ev := d.newWindows(ctx, before); len(ev) > 0 {
			addToResult(res, "events", ev)
		}
	}
	if name == "browser_windows" && res["isError"] != true {
		d.honestFocus(ctx, res)
	}
	if thenMap != nil && res["isError"] != true {
		if w := argStr(thenMap, "waitFor"); w != "" && t.Group == "browser" {
			wa := map[string]any{"text": w, "seconds": argNum(thenMap, "timeoutSec", 10)}
			if a["tabId"] != nil {
				wa["tabId"] = a["tabId"]
			}
			if _, err := d.relay(ctx, "waitfor", wa, 30*time.Second); err != nil {
				addToResult(res, "waitFor", map[string]any{"text": w, "met": false, "note": err.Error()})
			} else {
				addToResult(res, "waitFor", map[string]any{"text": w, "met": true})
			}
		}
	}
	if strings.EqualFold(then, "screenshot") && thenTools[name] {
		res = d.appendShot(ctx, t.Group, a, res)
	}
	return res
}

// resultText is the first text of a tool answer.
func resultText(res map[string]any) string {
	c, _ := res["content"].([]any)
	if len(c) == 0 {
		return ""
	}
	first, _ := c[0].(map[string]any)
	s, _ := first["text"].(string)
	return s
}

// addFallbackHint makes a browser failure end with the way round it: the computer tools reach what the extension cannot.
func addFallbackHint(res map[string]any) {
	c, _ := res["content"].([]any)
	if len(c) == 0 {
		return
	}
	first, _ := c[0].(map[string]any)
	txt, _ := first["text"].(string)
	var v map[string]any
	if json.Unmarshal([]byte(txt), &v) != nil || v["error"] == nil {
		return
	}
	e := strings.ToLower(fmt.Sprint(v["error"]))
	var hint string
	switch {
	case strings.Contains(e, "no tab with id"):
		hint = "That tab is gone: browser_tabs lists the open ones, or browser_open makes a new one."
	case strings.Contains(e, "not connected"):
		hint = "Chrome is not reachable through the extension, but the screen is: computer_screenshot, then drive Chrome (or open it with shell_run) with computer_click, computer_type and computer_key."
	case strings.Contains(e, "could not be reached") || strings.Contains(e, "cannot be controlled") || strings.Contains(e, "chrome://"):
		hint = "The extension cannot control this kind of page, but the computer tools can: computer_screenshot, then computer_click and computer_type on it."
	case strings.Contains(e, "no element") || strings.Contains(e, "stale"):
		hint = "Use target (the text on the element) instead of a ref, or browser_snapshot again."
	case strings.Contains(e, "trusted") || strings.Contains(e, "content security") || strings.Contains(e, "csp") || strings.Contains(e, "eval"):
		hint = "This page blocks injected scripts. Do not give up: browser_snapshot, browser_click, browser_type, browser_upload and browser_press need no script, and computer_* works the screen."
	default:
		hint = "This is not a dead end: computer_screenshot shows the real screen and computer_click, computer_type, computer_key, computer_drag do what the person would do with the mouse and keyboard. Try that before telling the person it cannot be done."
	}
	v["hint"] = hint
	b, _ := json.MarshalIndent(v, "", " ")
	first["text"] = string(b)
}

// appendShot adds a picture of the result after an action.
func (d *Daemon) appendShot(ctx context.Context, group string, a map[string]any, res map[string]any) map[string]any {
	var shot map[string]any
	if group == "computer" {
		sleep(ctx, 150*time.Millisecond) // the screen needs a moment to show what the action did
		shot = d.callToolCore(ctx, "computer_screenshot", map[string]any{"maxWidth": 1000.0})
	} else {
		args := map[string]any{}
		if v, ok := a["tabId"]; ok {
			args["tabId"] = v
		}
		shot = d.callToolCore(ctx, "browser_screenshot", args)
	}
	c1, _ := res["content"].([]any)
	c2, _ := shot["content"].([]any)
	if shot["isError"] == true {
		return res
	}
	res["content"] = append(c1, c2...)
	return res
}

// ── compact answers ──────────────────────────────────────────────────────────

// compactResult shortens the "after" snapshot an action returns: unless the address changed (a new page: its refs are needed) or the page is small,
// the list of elements becomes a count, and the text is cut. Nothing else changes.
func compactResult(res map[string]any) map[string]any {
	c, _ := res["content"].([]any)
	if len(c) == 0 {
		return res
	}
	first, _ := c[0].(map[string]any)
	text, _ := first["text"].(string)
	var v map[string]any
	if json.Unmarshal([]byte(text), &v) != nil {
		return res
	}
	after, _ := v["after"].(map[string]any)
	if after == nil {
		return res
	}
	if changed, _ := after["addressChanged"].(bool); !changed {
		if els, ok := after["elements"].([]any); ok && len(els) > 12 {
			delete(after, "elements")
			after["elementCount"] = len(els)
			after["note"] = "browser_snapshot lists the elements; or repeat this with verbose: true"
		}
		if s, ok := after["text"].(string); ok && len([]rune(s)) > 700 {
			after["text"] = string([]rune(s)[:700]) + "…"
		}
	}
	b, _ := json.MarshalIndent(v, "", " ")
	first["text"] = string(b)
	return res
}

// implicitReturn lets browser_eval take a single expression: "document.title" returns it. Code that has a return, several statements or a
// declaration is left alone.
var reStatement = regexp.MustCompile(`^\s*(return|const|let|var|if|for|while|function|class|try|throw|switch|do|import|export|//)\b`)

func implicitReturn(code string) string {
	c := strings.TrimSpace(code)
	if c == "" || strings.Contains(c, "return") || strings.Contains(c, "\n") || reStatement.MatchString(c) || strings.HasPrefix(c, "//") {
		return code
	}
	if strings.Contains(strings.TrimSuffix(c, ";"), ";") {
		return code
	}
	return "return " + strings.TrimSuffix(c, ";")
}

// ── target: what is on the page, by its text ─────────────────────────────────

// resolveTargets turns a "target" (the text of a button, the label of a field) into a ref, for the tools that take one.
func (d *Daemon) resolveTargets(ctx context.Context, name string, a map[string]any) error {
	tabID := a["tabId"]
	switch name {
	case "browser_click", "browser_hover", "browser_select", "browser_type":
		if tg, _ := a["target"].(string); tg != "" {
			delete(a, "target")
			if a["ref"] != nil {
				return nil // a ref given as well: the ref is exact
			}
			m, err := d.findTarget(ctx, tg, tabID)
			if err != nil {
				return err
			}
			a["ref"] = m.Ref
		}
	case "browser_fill":
		fields, _ := a["fields"].([]any)
		for i, f := range fields {
			fm, _ := f.(map[string]any)
			tg, _ := fm["target"].(string)
			if fm == nil || tg == "" {
				continue
			}
			nf := map[string]any{}
			for k, v := range fm {
				if k != "target" {
					nf[k] = v
				}
			}
			if nf["ref"] == nil {
				m, err := d.findTarget(ctx, tg, tabID)
				if err != nil {
					return err
				}
				nf["ref"] = m.Ref
			}
			fields[i] = nf
		}
	}
	return nil
}

type match struct {
	Ref         int    `json:"ref"`
	Tag         string `json:"tag"`
	Label       string `json:"label"`
	Text        string `json:"text"`
	Interactive bool   `json:"interactive"`
}

// findTarget finds the element that best matches the text: an interactive one whose label is exactly it, then one that contains it, then any.
func (d *Daemon) findTarget(ctx context.Context, text string, tabID any) (match, error) {
	args := map[string]any{"query": text, "limit": 12.0}
	if tabID != nil {
		args["tabId"] = tabID
	}
	raw, err := d.relay(ctx, "find", args, 30*time.Second)
	if err != nil {
		return match{}, err
	}
	var r struct {
		Matches []match `json:"matches"`
	}
	if err := json.Unmarshal(raw, &r); err != nil || len(r.Matches) == 0 {
		return match{}, fmt.Errorf("nothing on the page shows %q: read the page with browser_snapshot, or use a ref", text)
	}
	best, score := r.Matches[0], -1
	for _, m := range r.Matches {
		s := 0
		if m.Interactive {
			s += 4
		}
		if strings.EqualFold(strings.TrimSpace(m.Label), text) || strings.EqualFold(strings.TrimSpace(m.Text), text) {
			s += 2
		}
		if s > score {
			best, score = m, s
		}
	}
	return best, nil
}

// ── browser_upload ───────────────────────────────────────────────────────────

func init() {
	localTools = append(localTools,
		tool{Name: "browser_upload", Group: "browser", Spec: "path:s ref:n? target:s? tabId:n? then:s?", Desc: "Put a file (an absolute path on this computer; several separated by a new line or |) into a web page WITHOUT the operating system's file picker: give the file input's ref, or target (the text of the button or label that opens the picker, for example \"Attach files\"); with neither, the page's file input is used, even a hidden one. Use this instead of clicking the paperclip.", Local: browserUpload},
		tool{Name: "browser_batch", Group: "browser", Spec: "steps:o stopOnError:b? screenshots:s? timeoutSec:n?", Desc: batchDesc("browser"), Local: batchFor("browser")},
		tool{Name: "computer_batch", Group: "computer", Spec: "steps:o stopOnError:b? screenshots:s? timeoutSec:n?", Desc: batchDesc("computer"), Local: batchFor("computer")},
	)
}

func batchDesc(group string) string {
	ex := `[{"op":"open","url":"https://example.com/form"},{"op":"fill","fields":[{"target":"Subject","value":"Hello"}]},{"if":{"visible":"Attach files"},"do":[{"op":"upload","path":"/tmp/a.pdf","target":"Attach files"}]},{"wait":{"visible":"a.pdf"},"timeoutSec":15},{"op":"click","target":"Send"},{"op":"screenshot"}]`
	if group == "computer" {
		ex = `[{"op":"click","x":100,"y":200},{"op":"key","key":"ctrl+l"},{"op":"type","text":"/tmp/a.pdf"},{"op":"key","key":"Return"},{"wait":{"window":"Open File"},"onTimeout":"continue","timeoutSec":3},{"op":"screenshot","maxWidth":1000}]`
	}
	return "Run a script in one call: steps in order, with decisions and waits, and one answer. " + scriptHelp + " Example: " + ex
}

const scriptHelp = `A step is {op: a tool's name without its prefix, ...its arguments}, or a control step: {if: COND, do: [...], else: [...]}, {repeat: N, as: "i", do: [...]}, {while: COND, do: [...], max: 20}, {wait: COND, timeoutSec: 10, onTimeout: "continue"}, {set: "name", value: ANY} (or a step's own set: "name" keeps its result), {inc: "name"}, {try: [...], catch: [...]} (catch gets $error), {sleep: seconds}, {return: ANY}, {fail: "message"}. COND is a text (is it on the page), or {visible}, {gone}, {selector}, {url}, {title}, {eval: a JavaScript expression in the page}, {window: title part}, {focused: title or app part}, {var: "name", equals | contains | exists | gt | lt}, {lastOk: true}, {not}, {all: [...]}, {any: [...]}. Use $name, $name.field or ${name} in arguments. Steps follow the tab opened before them; a step may have retry {times, delayMs} and onError: "continue". It stops at the first failed step (stopOnError: false carries on), at most 400 steps and timeoutSec (default 120). Only the last screenshot comes back unless screenshots: "all".`

func browserUpload(d *Daemon, ctx context.Context, a map[string]any) (any, error) {
	var files []string
	for _, p := range strings.FieldsFunc(argStr(a, "path"), func(r rune) bool { return r == '\n' || r == '|' }) {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		ep, err := expand(p)
		if err != nil {
			return nil, err
		}
		if fi, err := os.Stat(ep); err != nil || fi.IsDir() {
			return nil, fmt.Errorf("%s is not a file on this computer", ep)
		}
		files = append(files, ep)
	}
	if len(files) == 0 {
		return nil, errors.New("path is needed: the absolute path of the file")
	}
	tabID := a["tabId"]
	ref := a["ref"]
	var kind string // what the element is, when known
	if tg := argStr(a, "target"); tg != "" && ref == nil {
		m, err := d.findTarget(ctx, tg, tabID)
		if err != nil {
			return nil, err
		}
		ref, kind = m.Ref, m.Tag
	}
	call := func(cmd string, args map[string]any) (map[string]any, error) {
		if tabID != nil {
			args["tabId"] = tabID
		}
		raw, err := d.relay(ctx, cmd, args, 60*time.Second)
		if err != nil {
			return nil, err
		}
		var v map[string]any
		_ = json.Unmarshal(raw, &v)
		return v, nil
	}
	joined := strings.Join(files, "\n")
	if ref == nil { // no element named: the page's file input, hidden or not
		v, err := call("eval", map[string]any{"code": "//zod:upload input[type=file] " + strings.Join(files, "|")})
		if err != nil {
			return nil, err
		}
		if v["uploaded"] == nil {
			return nil, fmt.Errorf("no file input was found on the page (%v): give the ref or the target of the button that opens the picker", firstNonNil(v["error"], v["note"], "no answer"))
		}
		return uploadAnswer(v), nil
	}
	// a file input takes the path itself; a button that opens the picker takes file:<path>
	forms := []string{joined, "file:" + joined}
	if kind != "" && kind != "input" {
		forms = []string{"file:" + joined, joined}
	}
	var lastErr error
	for _, text := range forms {
		v, err := call("type", map[string]any{"ref": ref, "text": text})
		if err != nil {
			lastErr = err
			continue
		}
		if v["uploaded"] != nil {
			return uploadAnswer(v), nil
		}
		lastErr = fmt.Errorf("the page did not take the file (%v)", firstNonNil(v["error"], v["note"], "no answer"))
	}
	return nil, lastErr
}

func firstNonNil(v ...any) any {
	for _, x := range v {
		if x != nil {
			return x
		}
	}
	return nil
}

func uploadAnswer(v map[string]any) map[string]any {
	out := map[string]any{"uploaded": v["uploaded"]}
	if n, ok := v["note"]; ok {
		out["note"] = n
	}
	if after, ok := v["after"].(map[string]any); ok {
		out["after"] = map[string]any{"title": after["title"], "url": after["url"], "text": clip(fmt.Sprint(after["text"]), 400)}
	}
	return out
}

func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

// ── batches ──────────────────────────────────────────────────────────────────

func batchFor(group string) func(*Daemon, context.Context, map[string]any) (any, error) {
	return func(d *Daemon, ctx context.Context, a map[string]any) (any, error) { return runBatch(d, ctx, a, group) }
}

func runBatch(d *Daemon, ctx context.Context, a map[string]any, group string) (any, error) {
	return runScript(d, ctx, a, group)
}

// trimAfter cuts the "after" page snapshot of a step to its address, title and the start of its text.
func trimAfter(v map[string]any) {
	after, ok := v["after"].(map[string]any)
	if !ok {
		return
	}
	short := map[string]any{"url": after["url"], "title": after["title"], "text": clip(fmt.Sprint(after["text"]), 300)}
	if els, ok := after["elements"].([]any); ok {
		short["elementCount"] = len(els)
	}
	if ec, ok := after["elementCount"]; ok {
		short["elementCount"] = ec
	}
	if ch, ok := after["addressChanged"]; ok {
		short["addressChanged"] = ch
	}
	v["after"] = short
}

// opAlias: names models give to an op that means only one thing. Refusing them cost a round for nothing.
var opAlias = map[string]string{
	"tab_select": "browser_activate", "select_tab": "browser_activate", "activate_tab": "browser_activate", "focus_tab": "browser_activate", "switch_tab": "browser_activate",
	"tab_switch": "browser_activate", "use_tab": "browser_activate", "switch": "browser_activate", "tabs_list": "browser_tabs", "list_tabs": "browser_tabs", "get_tabs": "browser_tabs",
	"get_open_tabs": "browser_tabs", "computer_get_open_tabs": "browser_tabs", "goto": "browser_navigate", "go": "browser_navigate", "read": "browser_snapshot", "read_page": "browser_snapshot",
	"evaluate": "browser_eval", "js": "browser_eval", "script": "browser_eval", "execute_js": "browser_eval", "close": "browser_close_tab", "keypress": "browser_press", "input": "browser_type",
}

// wordForm turns {"click": {"ref": 17}} and {"click": "Send"} into {"op": "click", ...}: the same step in the other way people write it. Only for ops that are no script word.
var wordForm = map[string]string{"click": "target", "type": "text", "press": "key", "eval": "code", "navigate": "url", "open": "url", "snapshot": "", "scroll": "direction", "find": "query", "activate": "tabId"}

func opForm(sm map[string]any) map[string]any {
	if sm["op"] != nil || sm["tool"] != nil {
		return sm
	}
	for op, main := range wordForm {
		v, ok := sm[op]
		if !ok {
			continue
		}
		out := map[string]any{"op": op}
		for k, x := range sm {
			if k != op {
				out[k] = x
			}
		}
		if m, isMap := v.(map[string]any); isMap {
			for k, x := range m {
				out[k] = x
			}
		} else if main != "" {
			out[main] = v
		}
		return out
	}
	return sm
}

// evalCode: the script of browser_eval under another name ("expr", "script", "value") ran as nothing and answered null, which reads as "the page has no text".
func evalCode(a map[string]any) {
	if s, _ := a["code"].(string); s != "" {
		return
	}
	for _, k := range []string{"expr", "expression", "script", "js", "javascript", "value"} {
		if s, _ := a[k].(string); s != "" {
			a["code"] = s
			delete(a, k)
			return
		}
	}
}

// batchResult is a batch's answer: the text of every step, then the pictures its steps took.
type batchResult struct {
	Text   any
	Images []any
}

// batchTool maps a step's op to a tool: "click" is the group's own click, "computer_key" is itself.
func batchTool(op, group string) (string, error) {
	if op == "" {
		return "", errors.New("a step needs an op (a tool's name)")
	}
	if op == "batch" || strings.HasSuffix(op, "_batch") {
		return "", errors.New("a batch cannot hold a batch")
	}
	if _, ok := toolByName(op); ok {
		return op, nil
	}
	prefixes := []string{"browser_", "computer_", "fs_", "shell_"}
	for i, p := range prefixes {
		if p == group+"_" {
			prefixes[0], prefixes[i] = prefixes[i], prefixes[0]
		}
	}
	for _, p := range prefixes {
		if _, ok := toolByName(p + op); ok {
			return p + op, nil
		}
	}
	if t := opAlias[strings.TrimPrefix(strings.ToLower(op), "browser_")]; t != "" {
		return t, nil
	}
	return "", fmt.Errorf("no tool %q (an op is a tool's name, like click or computer_key; for the browser: tabs, activate, open, navigate, snapshot, find, click, type, press, eval, scroll, wait_for, close_tab)", op)
}

// takesTab says whether a tool works in a tab it can be told (not opening one, and not the computer's).
func takesTab(name string) bool {
	t, ok := toolByName(name)
	return ok && t.Group == "browser" && name != "browser_open" && name != "browser_windows" && name != "browser_tabs" && strings.Contains(" "+withExtras(name, t.Spec)+" ", " tabId:")
}

// substituteRefs replaces "$last" with the tab the previous steps used and "$N.tabId" with the tab step N reported.
var reStepRef = regexp.MustCompile(`^\$(\d+)\.(\w+)$`)

// substituteVars replaces "$name" and "$name.field" with what an earlier step stored with set.
func substituteVars(args map[string]any, vars map[string]any) {
	for k, v := range args {
		switch x := v.(type) {
		case string:
			if r, ok := varValue(x, vars); ok {
				args[k] = r
			}
		case map[string]any:
			substituteVars(x, vars)
		case []any:
			for i, el := range x {
				switch y := el.(type) {
				case string:
					if r, ok := varValue(y, vars); ok {
						x[i] = r
					}
				case map[string]any:
					substituteVars(y, vars)
				}
			}
		}
	}
}

// varValue is the value of "$name" or "$name.field" (ok false when s is not one, or the variable is not set).
func varValue(s string, vars map[string]any) (any, bool) {
	if !strings.HasPrefix(s, "$") {
		return nil, false
	}
	name, field, _ := strings.Cut(s[1:], ".")
	val, ok := vars[name]
	if !ok {
		return nil, false
	}
	if field == "" {
		return val, true
	}
	if m, ok := val.(map[string]any); ok && m[field] != nil {
		return m[field], true
	}
	return nil, false
}

func substituteRefs(args map[string]any, results []any, lastTab any) {
	for k, v := range args {
		s, ok := v.(string)
		if !ok {
			continue
		}
		if s == "$last" && lastTab != nil {
			args[k] = lastTab
		} else if m := reStepRef.FindStringSubmatch(s); m != nil {
			n := 0
			fmt.Sscan(m[1], &n)
			if n >= 1 && n <= len(results) {
				if e, ok := results[n-1].(map[string]any); ok {
					if m[2] == "tabId" && e["tabId"] != nil {
						args[k] = e["tabId"]
					} else if r, ok := e["result"].(map[string]any); ok && r[m[2]] != nil {
						args[k] = r[m[2]]
					}
				}
			}
		}
	}
}

func jsString(s string) string { b, _ := json.Marshal(s); return string(b) }
