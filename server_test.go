package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func testDaemon(t *testing.T) (*Daemon, *httptest.Server) {
	t.Helper()
	t.Setenv("ZOD_DAEMON_DIR", t.TempDir())
	d := newDaemon("admin-token-admin-token-admin-token", func(string, ...any) {})
	srv := httptest.NewServer(d.handler())
	t.Cleanup(srv.Close)
	return d, srv
}

func do(t *testing.T, method, url, token, origin, body string) (int, map[string]any) {
	t.Helper()
	req, _ := http.NewRequest(method, url, strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

// fakeExtension connects like the Chrome extension: reads the token over HTTP, opens the WebSocket, says hello and answers commands.
func fakeExtension(t *testing.T, srv *httptest.Server, answer func(cmd string, args map[string]any) (any, string)) {
	t.Helper()
	_, hello := do(t, "GET", srv.URL+"/api/browser", "", "chrome-extension://abc", "")
	tok := hello["token"].(string)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+"/zod-browser?token="+tok, &websocket.DialOptions{HTTPHeader: http.Header{"Origin": {"chrome-extension://abc"}}})
	if err != nil {
		t.Fatal(err)
	}
	_ = conn.Write(ctx, websocket.MessageText, []byte(`{"type":"hello","name":"Chrome","version":"1.17.0","id":"kfpimnlefmdmcignkjflbkkndfboamdl","instance":"abc123","label":""}`))
	_, _, _ = conn.Read(ctx) // welcome
	go func() {
		for {
			_, data, err := conn.Read(ctx)
			if err != nil {
				return
			}
			var m struct {
				ID   int64          `json:"id"`
				Cmd  string         `json:"cmd"`
				Args map[string]any `json:"args"`
			}
			_ = json.Unmarshal(data, &m)
			res, e := answer(m.Cmd, m.Args)
			reply := map[string]any{"id": m.ID, "ok": e == "", "result": res, "error": e}
			b, _ := json.Marshal(reply)
			_ = conn.Write(ctx, websocket.MessageText, b)
		}
	}()
	for i := 0; i < 50; i++ {
		if _, st := do(t, "GET", srv.URL+"/api/browser/hello", "", "", ""); st["connected"] == true {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("extension never showed as connected")
}

func mcp(t *testing.T, srv *httptest.Server, msg string) map[string]any {
	t.Helper()
	req, _ := http.NewRequest("POST", srv.URL+"/mcp", bytes.NewReader([]byte(msg)))
	req.Header.Set("Authorization", "Bearer admin-token-admin-token-admin-token")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return out
}

func TestAdminTokenAndOrigins(t *testing.T) {
	_, srv := testDaemon(t)
	if code, _ := do(t, "GET", srv.URL+"/api/daemon/status", "", "", ""); code != 401 {
		t.Fatalf("status without a token: %d", code)
	}
	if code, _ := do(t, "GET", srv.URL+"/api/daemon/status", "wrong", "", ""); code != 401 {
		t.Fatalf("status with a wrong token: %d", code)
	}
	if code, _ := do(t, "GET", srv.URL+"/api/daemon/status", "admin-token-admin-token-admin-token", "", ""); code != 200 {
		t.Fatalf("status with the token: %d", code)
	}
	// a web page that is not allowed gets nothing, even with the right token
	if code, _ := do(t, "GET", srv.URL+"/api/daemon/status", "admin-token-admin-token-admin-token", "https://evil.example", ""); code != 403 {
		t.Fatalf("a foreign origin must be refused: %d", code)
	}
	if code, _ := do(t, "GET", srv.URL+"/api/browser", "", "https://evil.example", ""); code != 403 {
		t.Fatalf("a foreign origin must not read the pairing token: %d", code)
	}
}

func TestPairingForAllowedPage(t *testing.T) {
	d, srv := testDaemon(t)
	if err := saveConfig(Config{Origins: []string{"https://app.example"}}); err != nil {
		t.Fatal(err)
	}
	if code, _ := do(t, "POST", srv.URL+"/api/pair", "", "https://app.example", `{"code":"NOPE"}`); code != 403 {
		t.Fatalf("a wrong code: %d", code)
	}
	code := d.newPairCode()
	_, out := do(t, "POST", srv.URL+"/api/pair", "", "https://app.example", `{"code":"`+strings.ToLower(code)+`"}`)
	if tok, _ := out["token"].(string); tok == "" || tok == d.admin { // a browser gets its own token, never the admin one
		t.Fatalf("pairing did not hand out a token of its own: %v", out)
	} else if c, _ := do(t, "GET", srv.URL+"/api/daemon/status", tok, "", ""); c != 200 {
		t.Fatalf("the token it handed out does not work: %d", c)
	}
	if c, _ := do(t, "POST", srv.URL+"/api/pair", "", "https://app.example", `{"code":"`+code+`"}`); c != 403 {
		t.Fatalf("a code must work once: %d", c)
	}
	// and the page may now use the control API
	if c, _ := do(t, "GET", srv.URL+"/api/daemon/status", d.admin, "https://app.example", ""); c != 200 {
		t.Fatalf("paired page status: %d", c)
	}
}

func TestMCPToolsThroughTheExtensionAndPause(t *testing.T) {
	d, srv := testDaemon(t)
	list := mcp(t, srv, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	if n := len(list["result"].(map[string]any)["tools"].([]any)); n != len(allTools()) {
		t.Fatalf("tools/list gave %d, want %d", n, len(allTools()))
	}
	// no Chrome yet: a clear message, not a hang
	r := mcp(t, srv, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"browser_tabs","arguments":{}}}`)
	if r["result"].(map[string]any)["isError"] != true {
		t.Fatalf("a call with no Chrome must be an error: %v", r)
	}
	fakeExtension(t, srv, func(cmd string, args map[string]any) (any, string) {
		if cmd == "tabs" {
			return []any{map[string]any{"id": 7, "title": "Zod"}}, ""
		}
		if cmd == "click" {
			return nil, "no such element"
		}
		return map[string]any{"cmd": cmd}, ""
	})
	r = mcp(t, srv, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"browser_tabs","arguments":{}}}`)
	text := r["result"].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
	if !strings.Contains(text, `"title":"Zod"`) { // answers are compact JSON (savings.go)
		t.Fatalf("the tab list did not come back: %s", text)
	}
	r = mcp(t, srv, `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"browser_click","arguments":{"ref":1}}}`)
	if res := r["result"].(map[string]any); res["isError"] != true || !strings.Contains(res["content"].([]any)[0].(map[string]any)["text"].(string), "no such element") {
		t.Fatalf("an extension error must come back as a tool error: %v", r)
	}
	// pause: tools off, daemon alive; resume: on again
	do(t, "POST", srv.URL+"/api/daemon/pause", d.admin, "", "")
	r = mcp(t, srv, `{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"browser_tabs","arguments":{}}}`)
	if !strings.Contains(r["result"].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string), "paused") {
		t.Fatalf("paused daemon must refuse tools: %v", r)
	}
	if _, h := do(t, "GET", srv.URL+"/api/browser/hello", "", "", ""); h["enabled"] != false {
		t.Fatalf("hello must say enabled:false while paused: %v", h)
	}
	do(t, "POST", srv.URL+"/api/daemon/resume", d.admin, "", "")
	r = mcp(t, srv, `{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"browser_tabs","arguments":{}}}`)
	if r["result"].(map[string]any)["isError"] == true {
		t.Fatalf("resumed daemon must work: %v", r)
	}
}

func TestWebSocketNeedsTheToken(t *testing.T) {
	_, srv := testDaemon(t)
	_, _, err := websocket.Dial(context.Background(), "ws"+strings.TrimPrefix(srv.URL, "http")+"/zod-browser?token=wrong", nil)
	if err == nil {
		t.Fatal("a wrong pairing token must be refused")
	}
}

func TestQuitAndRestartFlags(t *testing.T) {
	d, srv := testDaemon(t)
	do(t, "POST", srv.URL+"/api/daemon/restart", d.admin, "", "")
	select {
	case <-d.quit:
	case <-time.After(time.Second):
		t.Fatal("restart must end the run")
	}
	if !d.restart.Load() {
		t.Fatal("restart must ask for a new copy")
	}
}

func TestExposedModeHandsNothingOut(t *testing.T) {
	d, srv := testDaemon(t)
	d.exposed = true
	// on a network the pairing token is not given to whoever asks
	if code, out := do(t, "GET", srv.URL+"/api/browser", "", "", ""); code != 401 || out["token"] != nil {
		t.Fatalf("exposed daemon handed out a token: %d %v", code, out)
	}
	// the extension, with the admin token pasted in, reads it and connects with it
	if code, _ := do(t, "GET", srv.URL+"/api/browser", d.admin, "chrome-extension://abc", ""); code != 200 {
		t.Fatalf("admin token must work: %d", code)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+"/zod-browser?token="+d.admin, &websocket.DialOptions{HTTPHeader: http.Header{"Origin": {"chrome-extension://abc"}}})
	if err != nil {
		t.Fatalf("the admin token must open the socket: %v", err)
	}
	conn.CloseNow()
	// and a browser page from anywhere is still refused
	if code, _ := do(t, "GET", srv.URL+"/api/daemon/status", d.admin, "https://evil.example", ""); code != 403 {
		t.Fatalf("foreign page: %d", code)
	}
}

func TestListenSettingsAndToken(t *testing.T) {
	t.Setenv("ZOD_DAEMON_DIR", t.TempDir())
	if listenHost(Config{}) != "127.0.0.1" || !isLoopback("127.0.0.1") || !isLoopback("::1") || isLoopback("0.0.0.0") || isLoopback("10.0.0.5") {
		t.Fatal("host defaults or loopback detection wrong")
	}
	t.Setenv("ZOD_DAEMON_HOST", "0.0.0.0")
	t.Setenv("ZOD_DAEMON_PORT", "8785")
	if listenHost(Config{}) != "0.0.0.0" || listenPort(Config{Port: 9}) != 8785 {
		t.Fatal("the environment must win")
	}
	t.Setenv("ZOD_DAEMON_TOKEN", "short")
	if _, err := adminToken(); err == nil {
		t.Fatal("a short token must be refused")
	}
	long := strings.Repeat("a", 40)
	t.Setenv("ZOD_DAEMON_TOKEN", long)
	if tok, err := adminToken(); err != nil || tok != long {
		t.Fatalf("a long token must be used as given: %v %q", err, tok)
	}
}

func TestExtensionGetsAPairingCodeForTheWebApp(t *testing.T) {
	d, srv := testDaemon(t)
	url := srv.URL + "/api/browser/pair-code"
	const ext = "kfpimnlefmdmcignkjflbkkndfboamdl" // the id fakeExtension says in its hello
	// nothing is connected yet: not even the extension's own origin gets a code
	if code, _ := do(t, "POST", url, d.extToken, "chrome-extension://"+ext, ""); code != 403 {
		t.Fatalf("before the extension connects: %d", code)
	}
	fakeExtension(t, srv, func(string, map[string]any) (any, string) { return nil, "" })
	// a web page, even an allowed one, is never the extension
	if err := saveConfig(Config{Origins: []string{"https://app.example"}}); err != nil {
		t.Fatal(err)
	}
	if code, _ := do(t, "POST", url, d.extToken, "https://app.example", ""); code != 403 {
		t.Fatalf("an allowed page must not get a code this way: %d", code)
	}
	if code, _ := do(t, "POST", url, d.extToken, "", ""); code != 403 {
		t.Fatalf("a caller with no origin must not get a code: %d", code)
	}
	// the right origin but another extension's id, or the right id without the token
	if code, _ := do(t, "POST", url, d.extToken, "chrome-extension://someotherextension", ""); code != 403 {
		t.Fatalf("another extension: %d", code)
	}
	if code, _ := do(t, "POST", url, "wrong", "chrome-extension://"+ext, ""); code != 401 {
		t.Fatalf("a wrong token: %d", code)
	}
	if code, _ := do(t, "GET", url, d.extToken, "chrome-extension://"+ext, ""); code != 405 {
		t.Fatalf("GET: %d", code)
	}
	// the connected extension, with its token, gets a code the web app can swap for access, once
	code, out := do(t, "POST", url, d.extToken, "chrome-extension://"+ext, "")
	if code != 200 || out["code"] == nil {
		t.Fatalf("the extension must get a code: %d %v", code, out)
	}
	_, paired := do(t, "POST", srv.URL+"/api/pair", "", "https://app.example", `{"code":"`+out["code"].(string)+`"}`)
	if tok, _ := paired["token"].(string); tok == "" || tok == d.admin {
		t.Fatalf("the code did not pair the page: %v", paired)
	}
	if c, _ := do(t, "POST", srv.URL+"/api/pair", "", "https://app.example", `{"code":"`+out["code"].(string)+`"}`); c != 403 {
		t.Fatalf("the code must work once: %d", c)
	}
	// the person can switch it off
	t.Setenv("ZOD_DAEMON_PAIRING", "off")
	if c, _ := do(t, "POST", url, d.extToken, "chrome-extension://"+ext, ""); c != 403 {
		t.Fatalf("pairing switched off must refuse: %d", c)
	}
	t.Setenv("ZOD_DAEMON_PAIRING", "")
	// on a network it needs the admin token as well
	d.exposed = true
	if c, _ := do(t, "POST", url, d.extToken, "chrome-extension://"+ext, ""); c != 401 {
		t.Fatalf("exposed daemon handed a code to the pairing token: %d", c)
	}
}

func TestOwnSystemdUnitIsRecognisedFromItsCgroup(t *testing.T) {
	in := "0::/user.slice/user-1000.slice/user@1000.service/app.slice/zod-daemon.service\n"
	if !inOwnUnit(in) {
		t.Fatal("the daemon's own unit must be recognised")
	}
	for _, other := range []string{
		"0::/user.slice/user-1000.slice/user@1000.service/app.slice/app-gnome-terminal-1234.scope\n", // started by hand in a terminal
		"0::/user.slice/user-1000.slice/user@1000.service/app.slice/not-zod-daemon.service.d/x\n",
		"0::/user.slice/user-1000.slice/user@1000.service/app.slice/other-zod-daemon.service\n",
		"",
	} {
		if inOwnUnit(other) {
			t.Fatalf("not the daemon's unit, but recognised: %q", other)
		}
	}
	if exitSupervisedRestart == 0 {
		t.Fatal("a supervised restart must exit non-zero or Restart=on-failure ignores it")
	}
}
