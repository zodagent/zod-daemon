package main

import (
	"bufio"
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The hub as a sidecar. The agent loop of the Zod app (the harness, the decision models System 1 and System 3, chat runs, approvals) is JavaScript, and it is the same code the web app
// runs in a browser tab. The daemon runs it here, with the Bun runtime it already installs for routines (zod-daemon runtime install), as a child process:
//
//   - the hub's store is the daemon's own folder (hub/files, written atomically) and its model keys are the daemon's hub secrets (hub/secrets.json): one hub per folder, the sidecar
//     is started by this daemon only, listens on 127.0.0.1 on a random port and answers only a bearer token this daemon made up for the run, and ends when the daemon's end of its
//     input closes (the daemon went away, however it went);
//   - the web app talks to it through the daemon (POST /api/daemon/hubhost/call, GET /api/daemon/hubhost/events), with a paired browser's token only: the admin token, which MCP
//     clients hold, never reaches the owner's routes;
//   - an MCP client uses it through three tools (zod_start, zod_next, zod_stop; hubtools.go): the daemon says who the caller is (its MCP session), the client never does.
//
// hubhost/zod-hub.js is built from the zod-pwa repository (`bun run build:hub <path>` there) and embedded here, so the daemon needs nothing but Bun.

//go:embed hubhost/zod-hub.js
var hubBundle []byte

const (
	hubReadyWait   = 20 * time.Second
	hubCallTimeout = 90 * time.Second
)

type hubHost struct {
	mu       sync.Mutex
	state    string // off | no-runtime | starting | running | failed
	note     string
	port     int
	token    string
	cmd      *exec.Cmd
	since    time.Time
	restarts int
	client   *http.Client
}

func newHubHost() *hubHost {
	return &hubHost{state: "off", client: &http.Client{Timeout: hubCallTimeout}}
}

func (h *hubHost) set(state, note string) {
	h.mu.Lock()
	h.state, h.note = state, note
	h.mu.Unlock()
}

func (h *hubHost) snapshot() map[string]any {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := map[string]any{"state": h.state, "running": h.state == "running", "restarts": h.restarts, "bundle": shaOf(hubBundle)[:12]}
	if h.note != "" {
		out["note"] = h.note
	}
	if h.state == "running" {
		out["since"] = h.since.Format(time.RFC3339)
		if h.cmd != nil && h.cmd.Process != nil {
			out["pid"] = h.cmd.Process.Pid
		}
	}
	return out
}

// target is where the sidecar listens and what it wants to hear, or false when it is not up.
func (h *hubHost) target() (string, string, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.state != "running" {
		return "", "", false
	}
	return fmt.Sprintf("http://127.0.0.1:%d", h.port), h.token, true
}

// writeBundle puts the embedded hub where Bun can run it (only when it differs from what is there).
func writeBundle() (string, error) {
	p := filepath.Join(hubDir(), "zod-hub.js")
	if old, err := os.ReadFile(p); err == nil && bytes.Equal(old, hubBundle) {
		return p, nil
	}
	if err := os.MkdirAll(hubDir(), 0o700); err != nil {
		return "", err
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, hubBundle, 0o600); err != nil {
		return "", err
	}
	return p, os.Rename(tmp, p)
}

// reapOld ends a sidecar a crashed daemon left behind (the pid file names it; only a process whose command line is ours is touched).
func reapOld() {
	pf := filepath.Join(hubDir(), "sidecar.pid")
	b, err := os.ReadFile(pf)
	if err != nil {
		return
	}
	_ = os.Remove(pf)
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || pid <= 1 {
		return
	}
	cl, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid)) // Linux; elsewhere the closed input ends it
	if err != nil || !bytes.Contains(cl, []byte("zod-hub.js")) {
		return
	}
	if p, err := os.FindProcess(pid); err == nil {
		_ = p.Kill()
	}
}

// startOnce starts the sidecar and waits until it says it listens. It returns the command so the caller can wait for its end.
func (d *Daemon) hubStartOnce() (*exec.Cmd, error) {
	bun, ok := findBun()
	if !ok {
		d.hub2.set("no-runtime", "the JavaScript runtime is not installed: zod-daemon runtime install")
		return nil, errors.New("no runtime")
	}
	file, err := writeBundle()
	if err != nil {
		return nil, err
	}
	reapOld()
	token := randomHex(24)
	cmd := exec.Command(bun, "run", file)
	cmd.Dir = hubDir()
	cmd.Env = append(os.Environ(),
		"ZOD_HUB_DIR="+hubDir(),
		"ZOD_HUB_TOKEN="+token,
		fmt.Sprintf("ZOD_DAEMON_URL=http://127.0.0.1:%d", d.port),
		"ZOD_DAEMON_TOKEN="+d.admin,
		"ZOD_HUB_VERSION="+Version,
	)
	setupGroup(cmd)
	in, err := cmd.StdinPipe() // held open for the sidecar's life: when the daemon goes, it closes, and the sidecar ends
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	errb := &limitedBuffer{limit: 8 << 10}
	cmd.Stderr = errb
	d.hub2.set("starting", "")
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	_ = os.WriteFile(filepath.Join(hubDir(), "sidecar.pid"), []byte(strconv.Itoa(cmd.Process.Pid)), 0o600)
	ready := make(chan int, 1)
	go func() {
		sc := bufio.NewScanner(out)
		for sc.Scan() {
			if rest, ok := strings.CutPrefix(sc.Text(), "ZOD_HUB_NOTIFY "); ok {
				var n struct{ Title, Body string }
				if json.Unmarshal([]byte(rest), &n) == nil {
					go osNotify(n.Title, n.Body)
				}
			}
			if rest, ok := strings.CutPrefix(sc.Text(), "ZOD_HUB_READY "); ok {
				if n, err := strconv.Atoi(strings.TrimSpace(rest)); err == nil {
					ready <- n
				}
			}
		}
		_, _ = io.Copy(io.Discard, out)
	}()
	select {
	case port := <-ready:
		d.hub2.mu.Lock()
		d.hub2.state, d.hub2.note, d.hub2.port, d.hub2.token, d.hub2.cmd, d.hub2.since = "running", "", port, token, cmd, time.Now()
		d.hub2.mu.Unlock()
		d.logf("hub sidecar running on 127.0.0.1:%d (pid %d)", port, cmd.Process.Pid)
		go func() { <-d.quit; _ = in.Close() }()
		return cmd, nil
	case <-time.After(hubReadyWait):
	}
	killTreeCmd(cmd)
	_ = cmd.Wait()
	return nil, fmt.Errorf("the hub did not start in %s: %s", hubReadyWait, strings.TrimSpace(errb.String()))
}

func killTreeCmd(c *exec.Cmd) {
	if c.Process != nil {
		killProcessTree(c)
	}
}

// hubHostRun keeps the sidecar up for as long as the daemon runs: it starts it, waits for its end, and starts it again after a pause that grows (at most five minutes). No
// runtime is not an error: it is said in the status, and looked for again every half minute (the person may be installing it).
func (d *Daemon) hubHostRun(stop <-chan struct{}) {
	if hubEngineGo() { // the hub is in this process: nothing to start
		d.hub2.set("running", "")
		d.hub2.mu.Lock()
		d.hub2.since = time.Now()
		d.hub2.mu.Unlock()
		<-stop
		return
	}
	pause := 2 * time.Second
	triedInstall := false
	for {
		cmd, err := d.hubStartOnce()
		switch {
		case err == nil:
			done := make(chan struct{})
			go func() { _ = cmd.Wait(); close(done) }()
			select {
			case <-stop:
				killTreeCmd(cmd)
				<-done
				d.hub2.set("off", "")
				_ = os.Remove(filepath.Join(hubDir(), "sidecar.pid"))
				return
			case <-done:
			}
			d.logf("hub sidecar ended; starting it again in %s", pause)
			d.hub2.mu.Lock()
			d.hub2.restarts++
			d.hub2.mu.Unlock()
			d.hub2.set("failed", "the hub ended and is being started again")
			pause = min(pause*2, 5*time.Minute)
		case d.hub2.snapshot()["state"] == "no-runtime":
			pause = 30 * time.Second
			if !triedInstall && os.Getenv("ZOD_DAEMON_NO_RUNTIME_INSTALL") == "" {
				// the app lives in the hub, and the hub needs Bun: fetch it once (checked against Bun's published SHA-256, the same as `runtime install`)
				triedInstall = true
				d.hub2.set("no-runtime", "installing the JavaScript runtime (Bun) the hub runs on")
				d.logf("hub: installing the runtime (Bun %s)", bunVersion)
				if _, ierr := installBun(bunVersion, "", func(m string) { d.logf("hub: %s", m) }); ierr != nil {
					d.logf("hub: the runtime could not be installed: %v", ierr)
					d.hub2.set("no-runtime", "the runtime could not be installed ("+ierr.Error()+"): zod-daemon runtime install")
				}
				pause = time.Second
			}
		default:
			d.logf("hub sidecar: %v", err)
			d.hub2.set("failed", err.Error())
			pause = min(pause*2, 5*time.Minute)
		}
		select {
		case <-stop:
			return
		case <-time.After(pause):
		}
	}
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

// ── calling it ───────────────────────────────────────────────────────────────────────────────────────────────────────────

type hubReply struct {
	Status  int             `json:"status"`
	JSON    json.RawMessage `json:"json,omitempty"`
	Text    *string         `json:"text,omitempty"`
	DataURL string          `json:"dataUrl,omitempty"` // a picture (a wallpaper) as a data address
}

var errHubDown = errors.New("the Zod hub is not running on this daemon (zod-daemon runtime install, then it starts by itself)")

// hubCall sends one request to the sidecar. The caller is set here, by the daemon, never taken from what a page or a client sent.
func (d *Daemon) hubCall(ctx context.Context, req map[string]any) (hubReply, error) {
	if hubEngineGo() {
		return d.goHubCall(ctx, req), nil
	}
	base, token, ok := d.hub2.target()
	if !ok {
		return hubReply{}, errHubDown
	}
	b, _ := json.Marshal(req)
	r, _ := http.NewRequestWithContext(ctx, http.MethodPost, base+"/hub/call", bytes.NewReader(b))
	r.Header.Set("Authorization", "Bearer "+token)
	r.Header.Set("Content-Type", "application/json")
	resp, err := d.hub2.client.Do(r)
	if err != nil {
		return hubReply{}, fmt.Errorf("the Zod hub did not answer: %w", err)
	}
	defer resp.Body.Close()
	var out hubReply
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<20)).Decode(&out); err != nil {
		return hubReply{}, errors.New("the Zod hub gave an answer that could not be read")
	}
	return out, nil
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
		writeJSON(w, 200, map[string]any{"ok": true, "hub": d.hub2.snapshot()})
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
		rep, err := d.hubCall(r.Context(), map[string]any{"caller": caller, "method": body.Method, "path": body.Path, "search": body.Search, "body": body.Body, "site": body.Site})
		if err != nil {
			writeJSON(w, 503, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "status": rep.Status, "json": rep.JSON, "text": rep.Text, "dataUrl": rep.DataURL})
	case op == "events" && r.Method == http.MethodGet:
		if _, ok := d.hubCaller(w, r); ok {
			d.hubEvents(w, r)
		}
	default:
		writeJSON(w, 404, map[string]any{"ok": false, "error": "no such route"})
	}
}

// hubEvents passes the hub's events on, as they come, to a window.
func (d *Daemon) hubEvents(w http.ResponseWriter, r *http.Request) {
	if hubEngineGo() {
		d.goHubEvents(w, r)
		return
	}
	base, token, ok := d.hub2.target()
	if !ok {
		writeJSON(w, 503, map[string]any{"ok": false, "error": errHubDown.Error()})
		return
	}
	req, _ := http.NewRequestWithContext(r.Context(), http.MethodGet, base+"/hub/events", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := (&http.Client{}).Do(req)
	if err != nil {
		writeJSON(w, 503, map[string]any{"ok": false, "error": "the Zod hub did not answer"})
		return
	}
	defer resp.Body.Close()
	rc := http.NewResponseController(w)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	buf := make([]byte, 8<<10)
	for {
		n, err := resp.Body.Read(buf)
		if n > 0 {
			_ = rc.SetWriteDeadline(time.Now().Add(sseWriteLimit))
			if _, werr := w.Write(buf[:n]); werr != nil || rc.Flush() != nil {
				return
			}
		}
		if err != nil {
			return
		}
	}
}
