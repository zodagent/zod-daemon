package main

import (
	"context"
	"encoding/json"
	"net/http"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

// The hub is Go, inside this daemon (package hub, hubgo.go): the agent loop of the Zod app (the harness, the decision models, chat runs, approvals), its files (hub/files), its model
// keys (hub/secrets.json) and the step API for MCP clients. The web app talks to it through the daemon (POST /api/daemon/hubhost/call, GET /api/daemon/hubhost/events); a paired
// browser's token is the owner, the admin token (the CLI, MCP clients on this computer) is a third-party agent. Bun is the runtime of routines only.

var hubStarted = time.Now()

// hubStatus is how the hub stands, for GET /api/daemon/hubhost (the app asks whether the hub is up before it takes it).
func (d *Daemon) hubStatus() map[string]any {
	return map[string]any{"state": "running", "running": true, "engine": "go", "restarts": 0, "since": hubStarted.Format(time.RFC3339)}
}

// osNotify shows a desktop notification, best effort: notify-send on Linux, osascript on macOS, a message box through PowerShell on Windows. Nothing to install; a failure is not an error.
func osNotify(title, body string) {
	title, body = clipLabel(title), clipLabel(body)
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "linux":
		cmd = exec.Command("notify-send", "--", title, body)
	case "darwin":
		cmd = exec.Command("osascript", "-e", "on run argv\ndisplay notification (item 2 of argv) with title (item 1 of argv)\nend run", "--", title, body)
	case "windows":
		cmd = exec.Command("powershell", "-NoProfile", "-Command", "Add-Type -AssemblyName System.Windows.Forms; $n = New-Object System.Windows.Forms.NotifyIcon; $n.Icon = [System.Drawing.SystemIcons]::Information; $n.Visible = $true; $n.ShowBalloonTip(8000, $args[0], $args[1], 'Info'); Start-Sleep 9; $n.Dispose()", title, body)
	default:
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	c := exec.CommandContext(ctx, cmd.Path, cmd.Args[1:]...)
	_ = c.Run()
}

type hubReply struct {
	Status  int             `json:"status"`
	JSON    json.RawMessage `json:"json,omitempty"`
	Text    *string         `json:"text,omitempty"`
	DataURL string          `json:"dataUrl,omitempty"` // a picture (a wallpaper) as a data address
}

// hubCaller says who is asking the hub's own routes and lets in both kinds of caller the person trusts: a paired browser (the Zod app: the owner) and the admin token (the CLI, MCP
// clients on this computer: a third-party agent). A third party may do anything the person can; what it did is on its own record (its session and client name travel with the call).
func (d *Daemon) hubCaller(w http.ResponseWriter, r *http.Request) (map[string]any, bool) {
	t := strings.TrimSpace(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	if t != "" && d.tokens.valid(t) {
		return map[string]any{"kind": "owner"}, true
	}
	if d.isAdmin(r) {
		return map[string]any{"kind": "mcp", "session": "admin", "client": "the admin token"}, true
	}
	writeJSON(w, 403, map[string]any{"ok": false, "error": "the hub's own routes are for a paired browser or the admin token"})
	return nil, false
}

func (d *Daemon) hubHostAPI(w http.ResponseWriter, r *http.Request) {
	op := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/daemon/hubhost"), "/")
	switch {
	case op == "" && r.Method == http.MethodGet:
		writeJSON(w, 200, map[string]any{"ok": true, "hub": d.hubStatus()})
	case op == "call" && r.Method == http.MethodPost:
		caller, ok := d.hubCaller(w, r)
		if !ok {
			return
		}
		var body struct {
			Method string `json:"method"`
			Path   string `json:"path"`
			Search string `json:"search"`
			Body   string `json:"body"`
			Site   string `json:"site"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, hubFileMax+1<<20)).Decode(&body); err != nil {
			writeJSON(w, 400, map[string]any{"ok": false, "error": "could not read the request"})
			return
		}
		rep := d.goHubCall(r.Context(), map[string]any{"caller": caller, "method": body.Method, "path": body.Path, "search": body.Search, "body": body.Body, "site": body.Site})
		writeJSON(w, 200, map[string]any{"ok": true, "status": rep.Status, "json": rep.JSON, "text": rep.Text, "dataUrl": rep.DataURL})
	case op == "events" && r.Method == http.MethodGet:
		if _, ok := d.hubCaller(w, r); ok {
			d.goHubEvents(w, r)
		}
	default:
		writeJSON(w, 404, map[string]any{"ok": false, "error": "no such route"})
	}
}
