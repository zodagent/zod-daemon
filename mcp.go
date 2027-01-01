package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

func rpcResult(id json.RawMessage, result any) map[string]any {
	return map[string]any{"jsonrpc": "2.0", "id": json.RawMessage(id), "result": result}
}

func rpcError(id json.RawMessage, code int, msg string) map[string]any {
	return map[string]any{"jsonrpc": "2.0", "id": json.RawMessage(id), "error": map[string]any{"code": code, "message": msg}}
}

func textOut(v any, isError bool) map[string]any {
	var s string
	if str, ok := v.(string); ok {
		s = str
	} else {
		b, _ := json.MarshalIndent(v, "", " ")
		s = string(b)
	}
	return map[string]any{"content": []any{map[string]any{"type": "text", "text": s}}, "isError": isError}
}

// handleRPC answers one JSON-RPC message; nil means "no reply" (a notification).
func (d *Daemon) handleRPC(ctx context.Context, m rpcRequest) map[string]any {
	hasID := len(m.ID) > 0 && string(m.ID) != "null"
	switch {
	case m.Method == "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(m.Params, &p)
		return rpcResult(m.ID, map[string]any{
			"protocolVersion": orStr(p.ProtocolVersion, "2025-03-26"),
			"capabilities":    map[string]any{"tools": map[string]any{"listChanged": true}, "prompts": map[string]any{}},
			"serverInfo":      map[string]any{"name": "zod-daemon", "version": Version},
			"instructions":    d.instructions(),
		})
	case m.Method == "ping":
		return rpcResult(m.ID, map[string]any{})
	case m.Method == "tools/list":
		list := make([]any, 0, len(tools))
		for _, t := range allTools() {
			if !d.groupOn(t.Group) { // a switched-off group is not offered at all
				continue
			}
			list = append(list, map[string]any{"name": t.Name, "description": t.Desc, "inputSchema": toolSchema(t)})
		}
		if !d.paused.Load() {
			for _, t := range d.connectorTools() {
				list = append(list, t)
			}
		}
		return rpcResult(m.ID, map[string]any{"tools": list})
	case m.Method == "prompts/list":
		return rpcResult(m.ID, map[string]any{"prompts": d.promptsList()})
	case m.Method == "prompts/get":
		var p struct {
			Name string         `json:"name"`
			Args map[string]any `json:"arguments"`
		}
		_ = json.Unmarshal(m.Params, &p)
		args := map[string]string{}
		for k, v := range p.Args {
			args[k] = fmt.Sprint(v)
		}
		if r, ok := d.promptGet(p.Name, args); ok {
			return rpcResult(m.ID, r)
		}
		return rpcError(m.ID, -32602, "no prompt "+p.Name)
	case m.Method == "tools/call":
		var p struct {
			Name string         `json:"name"`
			Args map[string]any `json:"arguments"`
		}
		_ = json.Unmarshal(m.Params, &p)
		return rpcResult(m.ID, d.callTool(ctx, p.Name, p.Args))
	case len(m.Method) > 14 && m.Method[:14] == "notifications/":
		return nil
	case !hasID:
		return nil
	}
	return rpcError(m.ID, -32601, "unknown method "+m.Method)
}

// instructions is what a client tells its model about this server: the browser first, and the computer tools as the way out of its limits.
func (d *Daemon) instructions() string {
	var b strings.Builder
	b.WriteString("ZOD DAEMON: the person's own browser (browser_*), screen, mouse and keyboard (computer_*), files (fs_*), shell (shell_*) and the web, as one set of tools you can MIX in a single call.\n")
	b.WriteString("\nWORK IN SCRIPTS, NOT STEP BY STEP. run_script (or browser_batch / computer_batch) runs many steps in one call with the decisions and waits inside it: steps are {op:\"click\", target:\"Send\"} (op = a tool name without its prefix; browser_ and computer_ tools can be mixed in run_script), and control steps {if: COND, do, else}, {repeat: N, do}, {while: COND, do, max}, {wait: COND, timeoutSec}, {set, value}, {try, catch}, {return}, {fail}. COND is a text (is it on the page) or {visible|gone|selector|url|title|eval|window|focused|var|lastOk|not|all|any}. A step may use $name / ${name} from an earlier step's set. Steps follow the tab opened before them. One script = one round trip: open, fill, upload, wait until the upload shows, click, confirm, handle a dialog.\n")
	b.WriteString("\nCOST: answers are compact JSON. A file you already read that has not changed is not sent again: you get {unchanged:true} (use what you read, or pass fresh:true). The same web_fetch / web_search within 90 s is replayed (fresh:true asks the web again). Each answer's _meta.zod says what was saved. Every call of this session is recorded for the person to read in the Zod app (zod-daemon sessions).\n")
	b.WriteString("\nBROWSER: target (the text or label on an element) replaces refs; browser_upload {path,target} puts a file into a page with no file picker; browser_type {send:true} types and sends; then:{waitFor:\"text\",screenshot:true} on any action; browser_settle / wait_for {networkIdle} wait for a page to be quiet instead of a fixed time; answers are compact (verbose:true for all). Recipes do a whole job: gmail_send, instagram_dm, whatsapp_send, linkedin_message (they send only with send:true). browser_act {goal} drives a page with a language model if the person configured one.\n")
	if d.groupOn("computer") {
		b.WriteString("\nDESKTOP (use it when the browser cannot): NEVER tell the person that something cannot be done because a browser tool failed: computer_* is their real mouse, keyboard and screen, so anything they can do by hand you can do. Native file pickers and other dialogs, drags, right-click menus, chrome:// pages, pages that block scripts, other apps. computer_screenshot shows the screen (shotId; pass space:\"shot\" to click in the picture's pixels; window / region to show less); computer_windows lists windows and which has the focus; computer_focus {title} brings one forward; computer_click {name:\"Open\", window:\"Open Files\"} presses a control by its accessible name; computer_pick_file {path} finishes an open file dialog. Keys and typing go to the FOCUSED window: pass window:\"Chrome\" (or the app) on computer_key / computer_type / computer_click so it refuses, and names the focused window, when the focus is elsewhere. A browser click that opens a native window answers events:[{type:\"fileChooserOpened\"}]: do not click again, finish it with computer_pick_file.\n")
		b.WriteString("\nMIXING, THE USUAL PATTERNS: (1) a page with a file input: browser_upload. (2) a button that opens a native picker: browser_click, then computer_pick_file in the same script, guarded by {wait:{window:\"Open File\"}}. (3) a site that blocks scripts: browser_snapshot / click / type / upload need none, computer_* needs none. (4) unknown screen: computer_screenshot, act, then:{screenshot:true}. (5) decide from the page: {if:{visible:\"Sign in\"},do:[{fail:\"signed out\"}]}. (6) recover: {try:[...],catch:[...]} and retry:{times:2}.\n")
		b.WriteString("\nSAFETY: do not stop to ask the person unless an operating-system permission prompt, a password, a CAPTCHA or a payment needs them: those only the person approves. Anything that sends, posts, pays or deletes someone else's data needs the person's go-ahead first (the recipes and browser_act only do it with send:true / allowSend:true). Use these tools instead of starting ydotool or xdotool yourself. Pass window guards so keys never go to the wrong app.\n")
	}
	if d.groupOn("shell") {
		b.WriteString("\nshell_run runs `sh -c` (pkill -f can kill its own shell: use pkill -x); fs_* reads and writes files. Use prompts/get zod-playbook for worked examples.")
	}
	return b.String()
}

// ── prompts: worked examples an MCP client can offer or an agent can read ────────────────────────────────────────────────

type mcpPrompt struct {
	Name, Description string
	Args              []string
	Text              func(a map[string]string) string
}

func argOr(a map[string]string, k, def string) string {
	if v := strings.TrimSpace(a[k]); v != "" {
		return v
	}
	return def
}

var mcpPrompts = []mcpPrompt{
	{"zod-playbook", "How to combine the browser, the desktop, files and scripts in the Zod daemon: the rules and the patterns.", nil, func(map[string]string) string {
		return `Zod daemon playbook.

1. One call per intent. Use run_script (or browser_batch / computer_batch): a list of steps with if / else, repeat, while, wait, set, try / catch, return. Browser and computer steps mix freely.
2. Prefer the cheapest tool that works: browser_* by target text > browser_upload > computer_* by name (computer_click {name}) > computer_* by pixels.
3. Never give up because a browser tool failed: computer_* is the person's own screen, mouse and keyboard.
4. Keys and typing go to the focused window: pass window:"Chrome" (or the app name) so a wrong focus is refused, not obeyed. computer_focus {title} fixes the focus.
5. After anything that might open a native window, read events: a fileChooserOpened means finish it with computer_pick_file, never click again.
6. Wait for conditions, not seconds: {wait:{visible:"Message sent"}}, wait_for {networkIdle:true}, browser_settle.
7. Verify: end scripts with then:{screenshot:true} or {return:...} of what the page shows. Only the last screenshot returns.
8. Sending, posting, paying, deleting: only with the person's go-ahead (send:true / allowSend:true).
9. Operating-system permission prompts, passwords, CAPTCHAs, payments: stop and tell the person.
10. A goal with no known steps: browser_act {goal} drives the page with a language model, but only if the person configured one (ZOD_DAEMON_LLM_*): otherwise it answers "not configured"; it stops before anything that sends, posts, pays or deletes unless allowSend:true. Prefer a script when you know the steps.
11. Date, time, datetime-local, month and week fields: browser_fill takes any common format ("15/01/2026", "3pm", "Jan 15, 2026"), sets it, reads it back and says verified:true, or errors when the page refuses it.

Patterns:
- Upload: [{"op":"open","url":U},{"op":"upload","path":P,"target":"Attach files"},{"wait":{"visible":"P-name"},"timeoutSec":20}]
- Native picker: [{"op":"click","target":"Upload"},{"wait":{"window":"Open"},"timeoutSec":5},{"op":"computer_pick_file","path":P}]
- Decide: [{"if":{"visible":"Sign in"},"do":[{"fail":"not signed in"}]}, ...]
- Retry: {"op":"click","target":"Next","retry":{"times":3,"delayMs":500}}
- Recover: {"try":[...],"catch":[{"op":"computer_screenshot"}]}`
	}},
	{"listen-to-zod", "Answer the model's part of the person's Zod chats while they use the app: the app asks, you write, in a loop.", nil, func(map[string]string) string {
		return `The person told you to listen to Zod. Call zod_listen with no arguments. It waits up to 25 seconds and returns {state:"idle"} (call it again at once) or {state:"ask", ask:{id, run, kind, instruction, request, earlier?, ask?, steps?, tools?}}. Answer an ask by calling zod_listen again with answer:{id, text} (kind reply: the words to say to the person; kind plan: only the JSON asked for), or answer:{id, calls:[{name, arguments}]} (kind args or step: the tool to call, with its arguments, from the tools listed; or text if no tool is needed). The call that carries your answer also waits for the next ask, so the loop is one call after another. Zod's decision model has already chosen the step: you only write what the ask says. Do not do anything else for the person while listening, do not ask them questions in the terminal for these asks, and stop with zod_listen {stop:true} when they say so. Run the loop in the background if your client can.`
	}},
	{"send-email-with-attachment", "Compose an email in the person's Gmail with attachments, leave it for review or send it.", []string{"to", "subject", "body", "attachments", "send"}, func(a map[string]string) string {
		return "Use gmail_send {to:" + argOr(a, "to", "<address>") + ", subject:" + argOr(a, "subject", "<subject>") + ", body:" + argOr(a, "body", "<text>") + ", attachments:[" + argOr(a, "attachments", "<absolute file paths>") + "], send:" + argOr(a, "send", "false") + "}. Without send:true it stays an open draft in a tab: tell the person, do not send on your own. If Gmail is not signed in it says so: stop and tell the person. Check the evidence it returns (attachment names, \"Message sent\")."
	}},
	{"fill-form-and-upload", "Fill a web form, attach a file, wait for it to show, submit: as one script.", []string{"url", "fields", "file", "submit_label"}, func(a map[string]string) string {
		return `Write ONE run_script call: open ` + argOr(a, "url", "<url>") + `, then fill {fields:[{target:"<label>",value:"..."}]} for ` + argOr(a, "fields", "the fields") + `, then upload {path:"` + argOr(a, "file", "<file>") + `",target:"<attach button text>"}, then {wait:{visible:"<file name>"},timeoutSec:20}, then click {target:"` + argOr(a, "submit_label", "Submit") + `"} ONLY if the person said to submit, then {wait:{visible:"<success text>"}} and a final screenshot. Add {if:{visible:"Sign in"},do:[{fail:"signed out"}]} first. If browser_upload cannot find a file input, click the button and finish the native dialog with computer_pick_file.`
	}},
	{"handle-native-dialog", "A native window (file picker, permission sheet, save dialog) is open or about to open: drive it.", []string{"path", "title"}, func(a map[string]string) string {
		return `1. computer_windows: is "` + argOr(a, "title", "Open") + `" listed? 2. If it is not focused: computer_focus {title:"` + argOr(a, "title", "Open") + `"}. 3. File chooser: computer_pick_file {path:"` + argOr(a, "path", "<absolute path>") + `"} (types the path, confirms). Other controls: computer_click {name:"<button>", window:"` + argOr(a, "title", "Open") + `"} presses by accessible name; else computer_screenshot {window:...} and click by pixels. 4. Never click the page that opened it again: that stacks dialogs. 5. Verify with then:{screenshot:true}. OS permission or security prompts are for the person to approve: stop and say so.`
	}},
	{"desktop-task", "Do something in any app on the screen (not a web page): look, act, verify.", []string{"goal"}, func(a map[string]string) string {
		return `Goal: ` + argOr(a, "goal", "<what to do>") + `. Loop in one run_script where you can: computer_windows (is the app open and focused? computer_focus if not), computer_screenshot (note shotId), act with computer_click {name} or {x,y,space:"shot",shotId}, computer_type {text,window:"<app>"}, computer_key {key:"ctrl+s",window:"<app>"}, {wait:{window:"<dialog title>"}} for dialogs, then:{screenshot:true} to verify. Stop and tell the person for OS permission prompts, passwords, CAPTCHAs and payments.`
	}},
}

func (d *Daemon) promptsList() []any {
	out := make([]any, 0, len(mcpPrompts))
	for _, p := range mcpPrompts {
		args := make([]any, len(p.Args))
		for i, n := range p.Args {
			args[i] = map[string]any{"name": n, "required": false}
		}
		item := map[string]any{"name": p.Name, "description": p.Description}
		if len(args) > 0 {
			item["arguments"] = args
		}
		out = append(out, item)
	}
	return out
}

func (d *Daemon) promptGet(name string, args map[string]string) (map[string]any, bool) {
	for _, p := range mcpPrompts {
		if p.Name == name {
			return map[string]any{"description": p.Description, "messages": []any{map[string]any{"role": "user", "content": map[string]any{"type": "text", "text": p.Text(args)}}}}, true
		}
	}
	return nil, false
}

func (d *Daemon) callToolCore(ctx context.Context, name string, args map[string]any) map[string]any {
	t, ok := toolByName(name)
	if !ok {
		if !d.paused.Load() {
			if r, isConn := d.callConnector(ctx, name, args); isConn {
				return r
			}
		}
		return textOut(map[string]any{"error": msgNoToolPrefix + name}, true)
	}
	if d.paused.Load() {
		return textOut(map[string]any{"error": msgPaused}, true)
	}
	if !d.groupOn(t.Group) {
		return textOut(map[string]any{"error": msgGroupOff(t.Group)}, true)
	}
	if t.Local != nil {
		v, err := t.Local(d, ctx, args)
		if err != nil {
			return textOut(map[string]any{"error": err.Error()}, true)
		}
		if pic, ok := v.(imageResult); ok { // a tool with a picture to show: its text, then the image
			return map[string]any{"content": []any{
				textOut(pic.Text, false)["content"].([]any)[0],
				map[string]any{"type": "image", "data": pic.Data, "mimeType": pic.Mime},
			}}
		}
		if br, ok := v.(batchResult); ok {
			return map[string]any{"content": append([]any{textOut(br.Text, false)["content"].([]any)[0]}, br.Images...)}
		}
		return textOut(v, false)
	}
	if t.Cmd == "" { // browser_status
		d.mu.Lock()
		c := d.current
		d.mu.Unlock()
		out := map[string]any{"connected": c != nil && c.hello, "port": d.port}
		if c != nil && c.hello {
			out["chrome"] = map[string]any{"name": c.name, "version": c.ver}
			out["ultrafast"] = c.ultra
		} else {
			out["hint"] = notConnected
			if d.groupOn("computer") {
				out["hint"] = notConnected + " Meanwhile the screen is reachable: computer_screenshot, computer_click, computer_type and computer_key drive Chrome like a person would."
			}
		}
		return textOut(out, false)
	}
	timeout := 30 * time.Second
	if t.TimeoutMs > 0 {
		timeout = time.Duration(t.TimeoutMs) * time.Millisecond
	}
	raw, err := d.relay(ctx, t.Cmd, args, timeout)
	if err != nil {
		return textOut(map[string]any{"error": err.Error()}, true)
	}
	if t.Cmd == "screenshot" {
		var r struct {
			Data     string `json:"data"`
			MimeType string `json:"mimeType"`
			URL      string `json:"url"`
		}
		if json.Unmarshal(raw, &r) == nil && r.Data != "" {
			return map[string]any{"content": []any{
				map[string]any{"type": "text", "text": "The page " + r.URL + ":"},
				map[string]any{"type": "image", "data": r.Data, "mimeType": orStr(r.MimeType, "image/jpeg")},
			}}
		}
	}
	var v any
	if json.Unmarshal(raw, &v) != nil {
		v = string(raw)
	}
	return textOut(v, false)
}

// mcpHTTP is the MCP endpoint (JSON-RPC over POST; one message per request).
func (d *Daemon) mcpHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, 405, map[string]any{"ok": false, "error": "POST JSON-RPC messages here"})
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 32<<20))
	if err != nil {
		writeJSON(w, 400, rpcError(nil, -32700, "could not read the request"))
		return
	}
	var m rpcRequest
	if json.Unmarshal(body, &m) != nil {
		writeJSON(w, 400, rpcError(nil, -32700, "parse error"))
		return
	}
	ctx := withCaller(r.Context(), d.callerFor(r))
	if m.Method == "initialize" { // the connection says who it is: remember it under a session id the client sends back (Mcp-Session-Id), as the MCP transport allows
		if id := d.noteInitialize(r, m); id != "" {
			w.Header().Set(sessionHeader, id)
		}
	}
	resp := d.handleRPC(ctx, m)
	if resp == nil {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	writeJSON(w, 200, resp)
}
