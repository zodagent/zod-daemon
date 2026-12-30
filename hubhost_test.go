package main

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// hubDaemon starts a daemon with its hub sidecar (the real bundle, run by the real Bun). It skips when there is no Bun on this computer.
func hubDaemon(t *testing.T) (*Daemon, string) {
	t.Helper()
	bun, err := exec.LookPath("bun")
	if err != nil {
		t.Skip("no bun on this computer")
	}
	t.Setenv("ZOD_DAEMON_BUN", bun)
	t.Setenv("ZOD_HUB_WAIT_MS", "600")
	d, srv := testDaemon(t)
	d.port = portOf(t, srv.URL)
	stop := make(chan struct{})
	t.Cleanup(func() { close(stop) })
	go d.hubHostRun(stop)
	for i := 0; i < 200; i++ {
		if d.hub2.snapshot()["running"] == true {
			return d, srv.URL
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("the hub did not start: %v", d.hub2.snapshot())
	return nil, ""
}

func portOf(t *testing.T, u string) int {
	t.Helper()
	i := strings.LastIndex(u, ":")
	n := 0
	for _, c := range u[i+1:] {
		n = n*10 + int(c-'0')
	}
	return n
}

func mcpCtx(session string) context.Context {
	return withCaller(context.Background(), caller{session: session, name: "claude-code"})
}

// step calls a hub tool as an MCP client and returns what the client's model would read.
func step(t *testing.T, d *Daemon, session, tool string, args map[string]any) map[string]any {
	t.Helper()
	res := d.callTool(mcpCtx(session), tool, args)
	text := res["content"].([]any)[0].(map[string]any)["text"].(string)
	var out map[string]any
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatalf("%s answered %q", tool, text)
	}
	if res["isError"] == true {
		out["_isError"] = true
	}
	return out
}

func TestHubSidecarRunsTheLoopForAnMCPClient(t *testing.T) {
	d, _ := hubDaemon(t)
	d.sessions.open("mcp-a", "claude-code", "1", false)
	file := filepath.Join(t.TempDir(), "note.txt")
	if err := os.WriteFile(file, []byte("the answer is 42"), 0o600); err != nil {
		t.Fatal(err)
	}
	// no decision model is set up here, so the client chooses the step, then writes the reply: the same loop, and every ask is the client's
	r := step(t, d, "mcp-a", "zod_start", map[string]any{"task": "read " + file + " and say what it says"})
	ask, _ := r["ask"].(map[string]any)
	if r["state"] != "ask" || ask["kind"] != "step" {
		t.Fatalf("first: %v", r)
	}
	// a long tool list is not repeated to a client that has it: the ask says "any tool of the daemon", and never offers the hub's doors or Zod's own settings
	if len(ask["tools"].([]any)) != 1 || ask["tools"].([]any)[0] != "(any tool of the daemon)" || strings.Contains(jsonOf(ask), "zod_") || strings.Contains(jsonOf(ask), "chat_manage") {
		t.Fatalf("tools in the ask: %v", ask["tools"])
	}
	r2 := step(t, d, "mcp-a", "zod_next", map[string]any{"run": r["run"], "answer": map[string]any{"id": ask["id"], "calls": []any{map[string]any{"name": "fs_read", "arguments": map[string]any{"path": file}}}}})
	ask2, _ := r2["ask"].(map[string]any)
	if r2["state"] != "ask" || !strings.Contains(strings.ToLower(jsonOf(ask2)), "42") {
		t.Fatalf("the tool ran in the daemon and its result is in the next ask: %v", r2)
	}
	end := step(t, d, "mcp-a", "zod_next", map[string]any{"run": r["run"], "answer": map[string]any{"id": ask2["id"], "text": "It says the answer is 42."}})
	if end["state"] != "done" || end["reply"] != "It says the answer is 42." {
		t.Fatalf("end: %v", end)
	}
	// the tool the hub ran for the run is on this client's own record, not on a session of the hub's
	_, calls := d.sessions.get("mcp-a", 0, 100)
	seen := false
	for _, c := range calls {
		if c.Tool == "fs_read" {
			seen = true
		}
	}
	if !seen {
		t.Fatalf("fs_read is not on the client's record: %+v", calls)
	}
	// the run belongs to its session
	other := step(t, d, "mcp-b", "zod_next", map[string]any{"run": r["run"]})
	if other["ok"] != false {
		t.Fatalf("another session must not reach this run: %v", other)
	}
}

func jsonOf(v any) string { b, _ := json.Marshal(v); return string(b) }

func TestHubRoutesAreOpenToThePairedBrowserAndTheAdminToken(t *testing.T) {
	d, url := hubDaemon(t)
	body := `{"method":"GET","path":"/api/running"}`
	if code, out := do(t, "POST", url+"/api/daemon/hubhost/call", d.admin, "", body); code != 200 {
		t.Fatalf("the admin token (an MCP client) reaches the hub's routes like the person's window: %d %v", code, out)
	}
	if code, _ := do(t, "POST", url+"/api/daemon/hubhost/call", "", "", body); code != 401 {
		t.Fatalf("no token: %d", code)
	}
	tok := d.tokens.issue("test browser", "test")
	code, out := do(t, "POST", url+"/api/daemon/hubhost/call", tok, "", body)
	j, _ := out["json"].(map[string]any)
	if code != 200 || out["status"] != float64(200) || j["ok"] != true {
		t.Fatalf("a paired browser: %d %v", code, out)
	}
	// settings written by the owner are the daemon's file, and an MCP client's run cannot change them
	put := `{"method":"PUT","path":"/api/files/workspace/settings.json","body":"{\"yolo\":false}"}`
	if code, _ := do(t, "POST", url+"/api/daemon/hubhost/call", tok, "", put); code != 200 {
		t.Fatal("owner write")
	}
	b, err := os.ReadFile(filepath.Join(hubFilesDir(), "workspace", "settings.json"))
	if err != nil || string(b) != `{"yolo":false}` {
		t.Fatalf("the hub's files are the daemon's folder: %q %v", b, err)
	}
	r := step(t, d, "mcp-a", "zod_start", map[string]any{"task": "turn on Auto mode", "settings": map[string]any{"yolo": true}})
	step(t, d, "mcp-a", "zod_stop", map[string]any{"run": r["run"]})
	b, _ = os.ReadFile(filepath.Join(hubFilesDir(), "workspace", "settings.json"))
	if string(b) != `{"yolo":false}` {
		t.Fatalf("a client changed the owner's settings: %s", b)
	}
	// the status is for any token
	if code, st := do(t, "GET", url+"/api/daemon/hubhost", d.admin, "", ""); code != 200 || st["hub"].(map[string]any)["running"] != true {
		t.Fatalf("status: %d %v", code, st)
	}
}

func TestHubToolsAreOfferedToMCPClientsAndNotToTheZodApp(t *testing.T) {
	d, _ := testDaemon(t)
	resp := d.handleRPC(context.Background(), rpcRequest{JSONRPC: "2.0", ID: json.RawMessage("1"), Method: "tools/list"})
	list := resp["result"].(map[string]any)["tools"].([]any)
	got := map[string]map[string]any{}
	for _, x := range list {
		m := x.(map[string]any)
		got[m["name"].(string)] = m
	}
	for _, n := range []string{"zod_start", "zod_next", "zod_stop"} {
		if got[n] == nil {
			t.Fatalf("%s is not offered", n)
		}
	}
	if props := got["zod_next"]["inputSchema"].(map[string]any)["properties"].(map[string]any); props["answer"] == nil || props["run"] == nil {
		t.Fatalf("zod_next schema: %v", got["zod_next"]["inputSchema"])
	}
	// the Zod app's own window never goes through the tool (it has the owner routes)
	res := d.callTool(withCaller(context.Background(), caller{session: labelApp, name: labelApp}), "zod_start", map[string]any{"task": "x"})
	if res["isError"] != true {
		t.Fatalf("the app must use its own route: %v", res)
	}
	// and with no hub running the tool says so
	res = d.callTool(mcpCtx("mcp-a"), "zod_start", map[string]any{"task": "x"})
	if res["isError"] != true || !strings.Contains(jsonOf(res), "not running") {
		t.Fatalf("no hub: %v", res)
	}
}

func TestHubSaysWhenThereIsNoRuntime(t *testing.T) {
	t.Setenv("ZOD_DAEMON_BUN", filepath.Join(t.TempDir(), "nobun"))
	d, _ := testDaemon(t)
	t.Setenv("PATH", "")
	if _, err := d.hubStartOnce(); err == nil || d.hub2.snapshot()["state"] != "no-runtime" {
		t.Fatalf("state: %v %v", d.hub2.snapshot(), err)
	}
}

func TestOSNotifyNeverFails(t *testing.T) {
	t.Setenv("PATH", "") // no notify-send, no osascript: nothing to show it with is not an error
	osNotify("Zod needs your OK", "a client was refused")
}

func TestListenModeAnswersTheOwnersChatFromAnMCPClient(t *testing.T) {
	d, url := hubDaemon(t)
	d.sessions.open("mcp-l", "claude-code", "1", false)
	tok := d.tokens.issue("test browser", "test")
	if first := step(t, d, "mcp-l", "zod_listen", map[string]any{}); first["state"] != "idle" {
		t.Fatalf("attach: %v", first)
	}
	// the owner chats in the app; no model is set up, and nobody but the listener could answer
	body := `{"method":"POST","path":"/api/chat","body":"{\"runId\":\"c1\",\"prompt\":\"say hello\"}"}`
	if code, out := do(t, "POST", url+"/api/daemon/hubhost/call", tok, "", body); code != 200 || out["ok"] != true {
		t.Fatalf("chat: %d %v", code, out)
	}
	r := step(t, d, "mcp-l", "zod_listen", map[string]any{})
	ask, _ := r["ask"].(map[string]any)
	if r["state"] != "ask" || ask["run"] != "c1" || ask["request"] != "say hello" {
		t.Fatalf("the ask: %v", r)
	}
	// answering also waits for the next ask: the run ends, so the loop goes idle
	end := step(t, d, "mcp-l", "zod_listen", map[string]any{"answer": map[string]any{"id": ask["id"], "text": "Hello from the listener."}})
	if end["state"] != "idle" {
		t.Fatalf("after the answer: %v", end)
	}
	var text string
	for i := 0; i < 40; i++ {
		b, _ := os.ReadFile(filepath.Join(hubFilesDir(), "chats", "c1.md"))
		if text = string(b); strings.Contains(text, "Hello from the listener.") {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !strings.Contains(text, "Hello from the listener.") {
		t.Fatalf("the chat file in the daemon's folder: %q", text)
	}
	// a client cannot listen with the app's own door, and it stops cleanly
	if st := step(t, d, "mcp-l", "zod_listen", map[string]any{"stop": true}); st["state"] != "stopped" {
		t.Fatalf("stop: %v", st)
	}
}

func TestHubOwnCallsAreNeverAnsweredWithNotSentAgain(t *testing.T) {
	d, _ := testDaemon(t)
	f := filepath.Join(t.TempDir(), "n.txt")
	_ = os.WriteFile(f, []byte("same words"), 0o600)
	read := func(c caller) string {
		res := d.callTool(withCaller(context.Background(), c), "fs_read", map[string]any{"path": f})
		return res["content"].([]any)[0].(map[string]any)["text"].(string)
	}
	client := caller{session: "mcp-z", name: "claude-code"}
	read(client)
	if !strings.Contains(read(client), "unchanged") {
		t.Fatal("a client that read the file a moment ago is told it is unchanged (the saving layer)")
	}
	hub := caller{session: "mcp-z", name: "claude-code", hub: true}
	if txt := read(hub); strings.Contains(txt, "unchanged") || !strings.Contains(txt, "same words") {
		t.Fatalf("the hub's own call has not seen the earlier read and must get the content: %s", txt)
	}
}

func TestPicturesOfAnAskComeAsPicturesNotText(t *testing.T) {
	out := map[string]any{"state": "ask", "ask": map[string]any{"id": "a1", "images": []any{"data:image/png;base64,iVBORw0KGgo=", "not a picture", "data:text/html;base64,AAAA"}}}
	pics := takePictures(out)
	if len(pics) != 1 || pics[0].(map[string]any)["mimeType"] != "image/png" || pics[0].(map[string]any)["data"] != "iVBORw0KGgo=" {
		t.Fatalf("pictures: %v", pics)
	}
	if _, left := out["ask"].(map[string]any)["images"]; left {
		t.Fatal("the picture must not stay in the text the model reads")
	}
	if takePictures(map[string]any{"state": "done"}) != nil {
		t.Fatal("no ask, no pictures")
	}
}
