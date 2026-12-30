// zod-daemon: tools, an MCP server and a local control API for Zod and any MCP client.
// One binary, no runtime: `zod-daemon help` lists the commands.
package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

const help = `zod-daemon ` + "%s" + ` : tools, an MCP server and a control API for Zod and any MCP client

  zod-daemon start              start in the background (does nothing if it is already running)
  zod-daemon stop               stop it
  zod-daemon restart            stop and start it again
  zod-daemon status [--json] [--check]   is it running, on which port, is Chrome connected, paused or not (--check exits 1 when it is not running)
  zod-daemon pause              switch the tools off but keep the daemon running
  zod-daemon resume             switch the tools on again
  zod-daemon pair               a one-time code, and a link, to pair the Zod web app with this daemon
  zod-daemon open               open the Zod web app in your browser, already paired (--print shows the link)
  zod-daemon origin add|remove|list [address]   which web pages may call the control API
  zod-daemon token              print the admin token (for MCP clients and scripts)
  zod-daemon logs [-f] [-n N]   show the log (-f follows it)
  zod-daemon tools              list the browser tools it offers
  zod-daemon mcp                MCP over stdio for an MCP client (starts the daemon if needed)
  zod-daemon autostart on|off|status   start at login
  zod-daemon update [--check]          check for a newer daemon and install it (signed releases only)
  zod-daemon autoupdate [on|off]       whether the daemon and its extension copy update themselves
  zod-daemon extension install|update|status|path|open   the Chrome extension: download it, open Chrome at it, keep it current
  zod-daemon password set|clear|status   a password the web app can pair with (from another computer too); stored as a PBKDF2 hash
  zod-daemon pairings [list|revoke <id>|--all]   the browsers paired with this daemon, one token each
  zod-daemon sessions [list|clear]   what MCP clients did through this daemon, and what the cost-saving layer spared them
  zod-daemon access [files|shell|computer|pairing|sessions on|off]   whether the daemon's file, shell and computer (screen, mouse, keyboard) tools are on, and whether the extension may pair the web app by itself
  zod-daemon runtime install|use|status|remove   the JavaScript runtime (Bun) that runs routines
  zod-daemon task add|list|run|logs|enable|disable|remove   routines the daemon runs on a schedule
  zod-daemon model status|install|remove|auto   the blind controller's model pack: download it, check it, keep it (it is only ever kept and checked, never acted on)
  zod-daemon serve              run in the foreground (what services use)
  zod-daemon version

Files live in %s (set ZOD_DAEMON_DIR to change it).
For a container or a server: ZOD_DAEMON_HOST=0.0.0.0  ZOD_DAEMON_PORT=8785  ZOD_DAEMON_TOKEN=<32+ characters>
`

func main() {
	args := os.Args[1:]
	cmd := "help"
	if len(args) > 0 {
		cmd, args = args[0], args[1:]
	}
	var err error
	switch cmd {
	case "serve":
		err = serve()
	case "start":
		err = cliStart()
	case "stop":
		err = cliStop()
	case "restart":
		err = cliRestart()
	case "status":
		err = cliStatus(has(args, "--json"), has(args, "--check"))
	case "pause", "resume":
		err = cliSimple(cmd)
	case "pair":
		err = cliPair()
	case "open":
		err = cliOpen(args)
	case "origin":
		err = cliOrigin(args)
	case "token":
		var t string
		if t, err = adminToken(); err == nil {
			fmt.Println(t)
		}
	case "logs":
		err = cliLogs(args)
	case "tools":
		for _, t := range allTools() {
			state := ""
			if t.Group != "browser" && !accessOn(t.Group, false) {
				state = " [switched off on this computer: zod-daemon access " + t.Group + " on]"
			}
			fmt.Printf("%-26s %s%s\n", t.Name, t.Desc, state)
		}
	case "mcp":
		err = cliMCP()
	case "autostart":
		err = cliAutostart(args)
	case "runtime":
		err = cliRuntime(args)
	case "access":
		err = cliAccess(args)
	case "password":
		err = cliPassword(args)
	case "pairings":
		err = cliPairings(args)
	case "sessions":
		err = cliSessions(args)
	case "update":
		err = cliUpdate(args)
	case "autoupdate":
		err = cliAutoUpdate(args)
	case "extension":
		err = cliExtension(args)
	case "task":
		err = cliTask(args)
	case "model":
		err = cliModel(args)
	case "version", "--version", "-v":
		fmt.Println(Version)
	case "help", "--help", "-h":
		fmt.Printf(help, Version, dataDir())
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n", cmd)
		fmt.Fprintf(os.Stderr, help, Version, dataDir())
		os.Exit(2)
	}
	if errors.Is(err, errSupervisedRestart) {
		os.Exit(exitSupervisedRestart)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "zod-daemon:", err)
		os.Exit(1)
	}
}

func has(a []string, s string) bool {
	for _, x := range a {
		if x == s {
			return true
		}
	}
	return false
}

// ── serve ──────────────────────────────────────────────────────────────────────

func serve() error {
	if err := ensureDir(); err != nil {
		return err
	}
	if st, ok := loadState(); ok && ping(st.Port) {
		return fmt.Errorf("already running on port %d", st.Port)
	}
	admin, err := adminToken()
	if err != nil {
		return err
	}
	lf, err := os.OpenFile(path("daemon.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer lf.Close()
	lg := log.New(io.MultiWriter(lf, os.Stderr), "", log.LstdFlags)
	d := newDaemon(admin, func(f string, a ...any) { lg.Printf(f, a...) })

	cfg := loadConfig()
	host := listenHost(cfg)
	ln, port, err := listen(host, listenPort(cfg))
	if err != nil {
		return fmt.Errorf("cannot listen on %s (8780-8789 busy?): %w", host, err)
	}
	d.port = port
	d.exposed = !isLoopback(host)
	if d.exposed {
		lg.Printf("WARNING: listening on %s, beyond this computer. Everything needs a token; put TLS in front of it (a reverse proxy or a tunnel): a browser will not call a plain http address from the web app.", host)
		if !passwordSet() {
			lg.Printf("WARNING: no password is set. Without one a browser can only pair with a one-time code that needs a command on this computer. Set one with: zod-daemon password set")
		}
		for _, g := range []string{"files", "shell"} {
			if d.groupOn(g) {
				lg.Printf("WARNING: %s access is ON while listening beyond this computer: anyone with the admin token can use it. Switch off with: zod-daemon access %s off", g, g)
			}
		}
	}
	srv := &http.Server{Handler: d.handler(), ReadHeaderTimeout: 10 * time.Second}
	_ = saveState(State{PID: os.Getpid(), Port: port, Version: Version, Started: time.Now().Format(time.RFC3339)})
	lg.Printf("zod-daemon %s listening on %s:%d", Version, host, port)

	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(ln) }()
	go d.scheduler(d.quit)
	go d.hubHostRun(d.quit)
	go d.updateLoop(d.quit)
	go d.modelLoop(d.quit)
	d.startConnectors()
	cleanOldExe()
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	select {
	case <-sig:
		lg.Printf("stopping (signal)")
	case <-d.quit:
		lg.Printf("stopping (asked to)")
	case err := <-errc:
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = srv.Shutdown(ctx)
	stopAllProcs()
	closeDesk() // the virtual keyboard and pointer go away with the daemon
	d.stopConnectors()
	_ = os.Remove(path("state.json"))
	if d.restart.Load() {
		if underOwnSystemdUnit() {
			lg.Printf("restarting: systemd starts the new copy")
			return errSupervisedRestart
		}
		lg.Printf("starting a new copy")
		return spawnDetached()
	}
	return nil
}

// ── helpers for the CLI ──────────────────────────────────────────────────────────

func ping(port int) bool {
	c := http.Client{Timeout: 700 * time.Millisecond}
	resp, err := c.Get(fmt.Sprintf("http://127.0.0.1:%d/api/browser/hello", port))
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	// it answers as a "zod-bridge" so the extension treats it like any agent bridge, and says daemon:true so the CLI knows it is this program
	var v struct {
		Daemon bool `json:"daemon"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&v)
	return v.Daemon
}

func running() (State, bool) {
	st, ok := loadState()
	if ok && ping(st.Port) {
		return st, true
	}
	return st, false
}

// api calls the running daemon's control API with the admin token.
func api(method, p string, body []byte) (map[string]any, error) {
	return apiWait(10*time.Second, method, p, body)
}

// apiWait is api with a longer wait, for a call that runs a routine.
func apiWait(wait time.Duration, method, p string, body []byte) (map[string]any, error) {
	st, ok := running()
	if !ok {
		return nil, fmt.Errorf("the daemon is not running (zod-daemon start)")
	}
	tok, err := adminToken()
	if err != nil {
		return nil, err
	}
	req, _ := http.NewRequest(method, fmt.Sprintf("http://127.0.0.1:%d%s", st.Port, p), bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", "application/json")
	resp, err := (&http.Client{Timeout: wait}).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	if resp.StatusCode >= 400 {
		return out, fmt.Errorf("%v", out["error"])
	}
	return out, nil
}

func waitFor(cond func() bool, d time.Duration) bool {
	end := time.Now().Add(d)
	for time.Now().Before(end) {
		if cond() {
			return true
		}
		time.Sleep(100 * time.Millisecond)
	}
	return cond()
}

func cliStart() error {
	if st, ok := running(); ok {
		fmt.Printf("already running on port %d\n", st.Port)
		return nil
	}
	if err := ensureDir(); err != nil {
		return err
	}
	if err := spawnDetached(); err != nil {
		return err
	}
	if !waitFor(func() bool { _, ok := running(); return ok }, 6*time.Second) {
		return fmt.Errorf("it did not start; see: zod-daemon logs")
	}
	st, _ := running()
	fmt.Printf("started on port %d\n", st.Port)
	return nil
}

func spawnDetached() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	c := exec.Command(exe, "serve")
	c.Stdin, c.Stdout, c.Stderr = nil, nil, nil
	detach(c)
	if err := c.Start(); err != nil {
		return err
	}
	return c.Process.Release()
}

func cliStop() error {
	st, ok := running()
	if !ok {
		fmt.Println("not running")
		return nil
	}
	if _, err := api("POST", "/api/daemon/quit", nil); err != nil {
		return err
	}
	if !waitFor(func() bool { return !ping(st.Port) }, 5*time.Second) {
		return fmt.Errorf("it did not stop in time")
	}
	fmt.Println("stopped")
	return nil
}

func cliRestart() error {
	if _, ok := running(); ok {
		if _, err := api("POST", "/api/daemon/restart", nil); err != nil {
			return err
		}
		time.Sleep(400 * time.Millisecond)
		if !waitFor(func() bool { _, ok := running(); return ok }, 8*time.Second) {
			return fmt.Errorf("it did not come back; see: zod-daemon logs")
		}
		st, _ := running()
		fmt.Printf("restarted on port %d\n", st.Port)
		return nil
	}
	return cliStart()
}

func cliSimple(what string) error {
	out, err := api("POST", "/api/daemon/"+what, nil)
	if err != nil {
		return err
	}
	if p, ok := out["paused"].(bool); ok {
		fmt.Println(map[bool]string{true: "paused: the tools are off", false: "running: the tools are on"}[p])
	}
	return nil
}

func cliStatus(asJSON, check bool) error {
	st, ok := running()
	if !ok {
		if check {
			return fmt.Errorf("not running") // for a container health check: a failing exit code
		}
		if asJSON {
			fmt.Println(`{"running":false}`)
		} else {
			fmt.Println("not running")
		}
		return nil
	}
	out, err := api("GET", "/api/daemon/status", nil)
	if err != nil {
		return err
	}
	out["running"], out["pid"] = true, st.PID
	if asJSON {
		b, _ := json.Marshal(out)
		fmt.Println(string(b))
		return nil
	}
	ext := "not connected"
	if e, _ := out["extension"].(map[string]any); e != nil && e["connected"] == true {
		ext = fmt.Sprintf("connected (%v %v)", e["name"], e["version"])
	}
	fmt.Printf("running  pid %d  port %v  version %v\ntools    %s\nChrome   %s\nuptime   %vs\n",
		st.PID, out["port"], out["version"], map[bool]string{true: "paused", false: "on"}[out["paused"] == true], ext, out["uptimeSeconds"])
	return nil
}

func cliPair() error {
	out, err := api("POST", "/api/daemon/pair-code", nil)
	if err != nil {
		return err
	}
	fmt.Printf("pairing code: %v  (works once, for 5 minutes)\nOr open the web app already paired: %s\n", out["code"], appLink(loadStatePort(), fmt.Sprint(out["code"])))
	return nil
}

func loadStatePort() int { st, _ := loadState(); return st.Port }

func cliOrigin(a []string) error {
	cfg := loadConfig()
	sub := "list"
	if len(a) > 0 {
		sub = a[0]
	}
	switch sub {
	case "list":
		if len(cfg.Origins) == 0 {
			fmt.Println("no web pages allowed yet (zod-daemon origin add https://...)")
		}
		for _, o := range cfg.Origins {
			fmt.Println(o)
		}
		return nil
	case "add", "remove":
		if len(a) < 2 {
			return fmt.Errorf("usage: zod-daemon origin %s https://address", sub)
		}
		o := strings.TrimRight(a[1], "/")
		var next []string
		for _, x := range cfg.Origins {
			if !strings.EqualFold(x, o) {
				next = append(next, x)
			}
		}
		if sub == "add" {
			next = append(next, o)
		}
		cfg.Origins = next
		return saveConfig(cfg)
	}
	return fmt.Errorf("usage: zod-daemon origin add|remove|list [address]")
}

func cliLogs(a []string) error {
	n := 50
	for i, x := range a {
		if x == "-n" && i+1 < len(a) {
			fmt.Sscan(a[i+1], &n)
		}
	}
	f, err := os.Open(path("daemon.log"))
	if err != nil {
		return fmt.Errorf("no log yet")
	}
	defer f.Close()
	var lines []string
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		lines = append(lines, sc.Text())
		if len(lines) > n {
			lines = lines[1:]
		}
	}
	fmt.Println(strings.Join(lines, "\n"))
	if !has(a, "-f") {
		return nil
	}
	pos, _ := f.Seek(0, io.SeekEnd)
	for {
		time.Sleep(500 * time.Millisecond)
		fi, err := f.Stat()
		if err != nil {
			return nil
		}
		if fi.Size() > pos {
			buf := make([]byte, fi.Size()-pos)
			if _, err := f.ReadAt(buf, pos); err == nil || err == io.EOF {
				fmt.Print(string(buf))
			}
			pos = fi.Size()
		}
	}
}

// cliMCP is MCP over stdio: each line is forwarded to the daemon's /mcp endpoint.
func cliMCP() error {
	if _, ok := running(); !ok {
		if err := cliStartQuiet(); err != nil {
			return err
		}
	}
	st, _ := running()
	tok, err := adminToken()
	if err != nil {
		return err
	}
	url := fmt.Sprintf("http://127.0.0.1:%d/mcp", st.Port)
	client := &http.Client{Timeout: 120 * time.Second}
	in := bufio.NewReaderSize(os.Stdin, 1<<20)
	out := bufio.NewWriter(os.Stdout)
	var outMu sync.Mutex
	var session atomic.Pointer[string] // the Mcp-Session-Id the daemon gave at initialize
	// A client reads the tool list once, when it connects. When it changes later (a switch, an update that brings new tools), tell the client, so a
	// session that is already open picks the new tools up instead of keeping the old list until it is restarted.
	go func() {
		var last [32]byte
		first := true
		probe := []byte(`{"jsonrpc":"2.0","id":"zod-poll","method":"tools/list"}`)
		for {
			time.Sleep(4 * time.Second)
			req, _ := http.NewRequest("POST", url, bytes.NewReader(probe))
			req.Header.Set("Authorization", "Bearer "+tok)
			req.Header.Set("Content-Type", "application/json")
			resp, e := client.Do(req)
			if e != nil {
				continue
			}
			body, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if resp.StatusCode != 200 {
				continue
			}
			sum := sha256.Sum256(body)
			if !first && sum != last {
				outMu.Lock()
				out.WriteString(`{"jsonrpc":"2.0","method":"notifications/tools/list_changed"}` + "\n")
				out.Flush()
				outMu.Unlock()
			}
			last, first = sum, false
		}
	}()
	for {
		line, err := in.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) > 0 {
			req, _ := http.NewRequest("POST", url, bytes.NewReader(line))
			req.Header.Set("Authorization", "Bearer "+tok)
			req.Header.Set("Content-Type", "application/json")
			if sid := session.Load(); sid != nil { // the daemon named this connection at initialize: say so on every message, so its calls show under the client's name
				req.Header.Set(sessionHeader, *sid)
			}
			if resp, e := client.Do(req); e != nil {
				fmt.Fprintln(os.Stderr, "zod-daemon: ", e)
			} else {
				body, _ := io.ReadAll(resp.Body)
				resp.Body.Close()
				if sid := resp.Header.Get(sessionHeader); sid != "" {
					session.Store(&sid)
				}
				if resp.StatusCode == 200 && len(body) > 0 {
					outMu.Lock()
					out.Write(bytes.TrimSpace(body))
					out.WriteByte('\n')
					out.Flush()
					outMu.Unlock()
				}
			}
		}
		if err != nil {
			return nil
		}
	}
}

func cliStartQuiet() error {
	if err := ensureDir(); err != nil {
		return err
	}
	if err := spawnDetached(); err != nil {
		return err
	}
	if !waitFor(func() bool { _, ok := running(); return ok }, 6*time.Second) {
		return fmt.Errorf("the daemon did not start; see: zod-daemon logs")
	}
	return nil
}
