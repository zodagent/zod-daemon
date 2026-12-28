package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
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
			"capabilities":    map[string]any{"tools": map[string]any{"listChanged": true}},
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
			list = append(list, map[string]any{"name": t.Name, "description": t.Desc, "inputSchema": schema(t.Spec)})
		}
		if !d.paused.Load() {
			for _, t := range d.connectorTools() {
				list = append(list, t)
			}
		}
		return rpcResult(m.ID, map[string]any{"tools": list})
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
	s := "Controls the Chrome you are logged in to, through the Zod Browser extension. Call browser_snapshot before acting. Prefer browser_batch (many steps in one call), target (the text on an element) over refs, and browser_upload for files."
	if d.groupOn("computer") {
		s += " NEVER tell the person that something cannot be done because a browser tool failed: the computer_* tools are the person's own mouse, keyboard and screen, so anything they can do by hand you can do. When a browser tool cannot do it (a native file picker or other operating-system dialog, a drag, a right-click menu, a chrome:// page, a page that blocks scripts, another app, anything outside the page), switch to computer_screenshot (it shows the whole screen), then computer_click / computer_drag / computer_scroll / computer_type / computer_key / computer_mouse, in the screen's pixels (or pass space: \"shot\" to use the picture's own pixels), and look again after each step (then: \"screenshot\" does it in the same call; computer_batch runs many steps). For a native file dialog that is open, computer_pick_file types the path and confirms. To bring a Chrome window to the front use browser_windows (op focus), then click inside it. Keys and typing go to the window that has the focus: click the target window first and check with a screenshot. Do not stop to ask the person unless an operating-system permission prompt, a password or a payment needs them; those only the person approves. Use these tools instead of starting ydotool or xdotool yourself."
	}
	if d.groupOn("shell") {
		s += " shell_* runs commands and fs_* reads and writes files on this computer."
	}
	return s
}

func (d *Daemon) callToolCore(ctx context.Context, name string, args map[string]any) map[string]any {
	t, ok := toolByName(name)
	if !ok {
		if !d.paused.Load() {
			if r, isConn := d.callConnector(ctx, name, args); isConn {
				return r
			}
		}
		return textOut(map[string]any{"error": "no tool " + name}, true)
	}
	if d.paused.Load() {
		return textOut(map[string]any{"error": "the Zod daemon is paused: tools are off (zod-daemon resume)"}, true)
	}
	if !d.groupOn(t.Group) {
		return textOut(map[string]any{"error": "access to " + t.Group + " is switched off on this daemon (on this computer: zod-daemon access " + t.Group + " on)"}, true)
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
	resp := d.handleRPC(r.Context(), m)
	if resp == nil {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	writeJSON(w, 200, resp)
}
