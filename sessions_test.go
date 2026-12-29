package main

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// mcpCall runs one tool call as an MCP client with the given session id.
func mcpCall(d *Daemon, session, tool string, args map[string]any) map[string]any {
	ctx := withCaller(context.Background(), caller{session: session, name: "Claude Code", version: "2.1"})
	return d.callTool(ctx, tool, args)
}

func answerText(res map[string]any) string {
	c, _ := res["content"].([]any)
	if len(c) == 0 {
		return ""
	}
	m, _ := c[0].(map[string]any)
	s, _ := m["text"].(string)
	return s
}

func TestMCPCallsAreKeptAsASessionThatSurvivesARestart(t *testing.T) {
	d := observedDaemon(t)
	d.sessions.open("mcp-aaa111", "Claude Code", "2.1", false)
	mcpCall(d, "mcp-aaa111", "fs_stat", map[string]any{"path": "~"})
	mcpCall(d, "mcp-aaa111", "no_such_tool", map[string]any{"token": "abcdefghijklmnopqrstuvwxyz0123456789", "note": strings.Repeat("x", 900)})

	list := d.sessions.list(10)
	if len(list) != 1 || list[0].ID != "mcp-aaa111" || list[0].Calls != 2 || list[0].Failed != 1 || list[0].Client != "Claude Code" {
		t.Fatalf("list: %+v", list)
	}
	_, calls := d.sessions.get("mcp-aaa111", 0, 50)
	if len(calls) != 2 || calls[0].Tool != "fs_stat" || !calls[0].OK || calls[1].OK {
		t.Fatalf("calls: %+v", calls)
	}
	b, _ := json.Marshal(calls[1].Args)
	if strings.Contains(string(b), "abcdefghijklmnopqrstuvwxyz") || !strings.Contains(string(b), "[hidden]") {
		t.Fatalf("a secret-named argument was kept: %s", b)
	}
	if len(b) > sessionArgsClip+200 {
		t.Fatalf("arguments not clipped: %d bytes", len(b))
	}

	// a new process reads the same record from disk
	var again sessionStore
	again.heads = nil
	l := again.list(10)
	if len(l) != 1 || l[0].Calls != 2 || l[0].Failed != 1 {
		t.Fatalf("after a restart: %+v", l)
	}
	if info, err := os.Stat(filepath.Join(sessionsDir(), "mcp-aaa111.jsonl")); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("the record must be private: %v %v", err, info)
	}
}

func TestOnlyMCPClientsAreRecordedAndTheSwitchWorks(t *testing.T) {
	d := observedDaemon(t)
	mcpCall(d, "zod-app", "fs_stat", map[string]any{"path": "~"}) // the app keeps its own chats
	mcpCall(d, "routine:x", "fs_stat", map[string]any{"path": "~"})
	if n := d.sessions.count(); n != 0 {
		t.Fatalf("the app and routines are not sessions: %d", n)
	}
	nested := withCaller(context.Background(), caller{session: "mcp-bbb222", name: "c", nested: true})
	d.callTool(nested, "fs_stat", map[string]any{"path": "~"}) // a step of a script is part of the call that ran it
	if d.sessions.count() != 0 {
		t.Fatal("a nested step is not a session")
	}
	t.Setenv("ZOD_DAEMON_SESSIONS", "off")
	mcpCall(d, "mcp-ccc333", "fs_stat", map[string]any{"path": "~"})
	if d.sessions.count() != 0 {
		t.Fatal("switched off: nothing is kept")
	}
}

func TestRemovedSessionIsNotRecordedAgain(t *testing.T) {
	d := observedDaemon(t)
	mcpCall(d, "mcp-ddd444", "fs_stat", map[string]any{"path": "~"})
	if !d.sessions.remove("mcp-ddd444") || d.sessions.count() != 0 {
		t.Fatal("remove")
	}
	if _, err := os.Stat(sessionFile("mcp-ddd444")); err == nil {
		t.Fatal("the file must go")
	}
	mcpCall(d, "mcp-ddd444", "fs_stat", map[string]any{"path": "~"})
	if d.sessions.count() != 0 {
		t.Fatal("a session the person removed came back")
	}
	mcpCall(d, "mcp-eee555", "fs_stat", map[string]any{"path": "~"})
	if d.sessions.clear() != 1 || d.sessions.count() != 0 {
		t.Fatal("clear")
	}
}

func TestSessionsAPI(t *testing.T) {
	d, srv := testDaemon(t)
	mcpCall(d, "mcp-fff666", "fs_stat", map[string]any{"path": "~"})
	if code, _ := do(t, "GET", srv.URL+"/api/daemon/sessions", "", "", ""); code != 401 {
		t.Fatalf("it needs the token: %d", code)
	}
	code, out := do(t, "GET", srv.URL+"/api/daemon/sessions", d.admin, "", "")
	ss, _ := out["sessions"].([]any)
	if code != 200 || len(ss) != 1 {
		t.Fatalf("list: %d %v", code, out)
	}
	code, out = do(t, "GET", srv.URL+"/api/daemon/sessions/mcp-fff666", d.admin, "", "")
	calls, _ := out["calls"].([]any)
	if code != 200 || len(calls) != 1 {
		t.Fatalf("one: %d %v", code, out)
	}
	if code, _ = do(t, "GET", srv.URL+"/api/daemon/sessions/mcp-nope", d.admin, "", ""); code != 404 {
		t.Fatalf("unknown: %d", code)
	}
	if code, _ = do(t, "POST", srv.URL+"/api/daemon/sessions/remove", d.admin, "", `{"id":"mcp-fff666"}`); code != 200 || d.sessions.count() != 0 {
		t.Fatalf("remove: %d", code)
	}
	_, st := do(t, "GET", srv.URL+"/api/daemon/status", d.admin, "", "")
	if st["apiLevel"] != float64(APILevel) || st["os"] == "" || st["savings"] == nil {
		t.Fatalf("status lacks the new fields: %v", st)
	}
	_, hello := do(t, "GET", srv.URL+"/api/browser/hello", "", "", "")
	if hello["apiLevel"] != float64(APILevel) || hello["os"] == "" || hello["arch"] == "" {
		t.Fatalf("hello lacks the new fields: %v", hello)
	}
}

// ── the cost-saving layer ────────────────────────────────────────────────────────────────

func TestAnswersLoseTheirIndentation(t *testing.T) {
	d := observedDaemon(t)
	res := mcpCall(d, "mcp-ggg777", "fs_stat", map[string]any{"path": "~"})
	txt := answerText(res)
	if strings.Contains(txt, "\n") || !json.Valid([]byte(txt)) {
		t.Fatalf("not compact JSON: %q", txt)
	}
	meta, _ := res["_meta"].(map[string]any)
	z, _ := meta["zod"].(map[string]any)
	if z["how"] != "compact" || z["savedBytes"].(int) <= 0 {
		t.Fatalf("the answer says nothing of what was saved: %v", res["_meta"])
	}
	snap := d.savings.snapshot()
	if snap["savedBytes"].(int64) <= 0 || snap["calls"].(int64) != 1 {
		t.Fatalf("totals: %v", snap)
	}
	// the app is given the same compact answer (it parses JSON, whatever the spaces)
	app := d.callTool(withCaller(context.Background(), caller{session: "zod-app", name: "zod-app"}), "fs_stat", map[string]any{"path": "~"})
	if strings.Contains(answerText(app), "\n") {
		t.Fatal("the app should be spared the indentation too")
	}
}

func TestAFileReadAgainWithoutChangeIsNotSentAgain(t *testing.T) {
	d := observedDaemon(t)
	f := filepath.Join(t.TempDir(), "notes.txt")
	body := strings.Repeat("line of the file\n", 400)
	if err := os.WriteFile(f, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	first := mcpCall(d, "mcp-hhh888", "fs_read", map[string]any{"path": f})
	if !strings.Contains(answerText(first), "line of the file") {
		t.Fatalf("first read: %q", answerText(first))
	}
	second := mcpCall(d, "mcp-hhh888", "fs_read", map[string]any{"path": f})
	if !strings.Contains(answerText(second), `"unchanged":true`) || len(answerText(second)) > 600 {
		t.Fatalf("second read should be a short note: %q", answerText(second))
	}
	// another client has its own view of the file: it gets the content
	other := mcpCall(d, "mcp-iii999", "fs_read", map[string]any{"path": f})
	if !strings.Contains(answerText(other), "line of the file") {
		t.Fatal("a different client must read the file")
	}
	// the client can always ask for it again
	again := mcpCall(d, "mcp-hhh888", "fs_read", map[string]any{"path": f, "fresh": true})
	if !strings.Contains(answerText(again), "line of the file") {
		t.Fatal("fresh:true must send the file")
	}
	// a change is seen at once
	if err := os.WriteFile(f, []byte(body+"one more\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	third := mcpCall(d, "mcp-hhh888", "fs_read", map[string]any{"path": f})
	if !strings.Contains(answerText(third), "one more") {
		t.Fatal("a changed file must be sent")
	}
	// the Zod app is never given a stub: it keeps its own history
	for i := 0; i < 2; i++ {
		app := d.callTool(withCaller(context.Background(), caller{session: "zod-app", name: "zod-app"}), "fs_read", map[string]any{"path": f})
		if !strings.Contains(answerText(app), "one more") {
			t.Fatal("the app must always get the file")
		}
	}
	h := d.sessions.list(5)
	var saved int64
	for _, x := range h {
		if x.ID == "mcp-hhh888" {
			saved = x.SavedBytes
		}
	}
	if saved < 4000 {
		t.Fatalf("the session should show what the stub spared (a 6.8 KB file): %d", saved)
	}
}

func TestSameWebRequestWithinMinuteAndAHalfIsReplayed(t *testing.T) {
	d := observedDaemon(t)
	args := map[string]any{"url": "x"}
	d.savings.init()
	canned := textOut(`{"title":"t","text":"hello"}`, false)
	d.savings.mu.Lock()
	d.savings.cache[argsKey("web_fetch", args)] = replayEntry{at: d.savings.clock(), res: canned, raw: 29}
	d.savings.mu.Unlock()
	res := mcpCall(d, "mcp-jjj000", "web_fetch", args)
	if !strings.Contains(answerText(res), "hello") {
		t.Fatalf("replay: %q", answerText(res))
	}
	if z := d.savings.snapshot(); z["replayed"].(int64) != 1 {
		t.Fatalf("replay not counted: %v", z)
	}
	// fresh:true goes to the web (which refuses an address like "x"): not the stored answer
	fresh := mcpCall(d, "mcp-jjj000", "web_fetch", map[string]any{"url": "x", "fresh": true})
	if strings.Contains(answerText(fresh), "hello") {
		t.Fatal("fresh:true must not replay")
	}
}

func TestAClientThatConnectedBeforeARestartIsStillKnown(t *testing.T) {
	d := observedDaemon(t)
	d.sessions.open("mcp-old123", "Cursor", "0.45", false)
	// a new process: the activity table is empty, the record is on disk
	d2 := newDaemon("admin-token-admin-token-admin-token", func(string, ...any) {})
	req, _ := http.NewRequest("POST", "/mcp", nil)
	req.Header.Set(sessionHeader, "mcp-old123")
	c := d2.callerFor(req)
	if c.session != "mcp-old123" || c.name != "Cursor" || c.version != "0.45" {
		t.Fatalf("caller after a restart: %+v", c)
	}
	if got := d2.mcpClientCount(); got != 1 {
		t.Fatalf("the clients table should know it again: %d", got)
	}
	req.Header.Set(sessionHeader, "mcp-never-seen")
	if c := d2.callerFor(req); c.name != labelMCP {
		t.Fatalf("an unknown id is an unnamed client: %+v", c)
	}
}

func TestTheLiveStreamMayReconnectFromAPage(t *testing.T) {
	_, srv := testDaemon(t)
	req, _ := http.NewRequest("OPTIONS", srv.URL+"/api/daemon/events", nil)
	req.Header.Set("Origin", "https://zodagent.github.io")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(resp.Header.Get("Access-Control-Allow-Headers"), "last-event-id") {
		t.Fatal("the stream cannot reconnect without last-event-id being allowed")
	}
}

func pictureAnswer(data string) map[string]any {
	return map[string]any{"content": []any{
		map[string]any{"type": "text", "text": "The page https://example.com:"},
		map[string]any{"type": "image", "data": data, "mimeType": "image/jpeg"},
	}}
}

func TestAPictureThatComesOutTheSameIsNotSentAgain(t *testing.T) {
	d := observedDaemon(t)
	who := caller{session: "mcp-pic111", name: "Claude Code"}
	big := strings.Repeat("A", 60000)
	args := map[string]any{"tabId": 3}
	first := pictureAnswer(big)
	sv := d.shape(who, "browser_screenshot", args, first)
	if len(first["content"].([]any)) != 2 || sv.How == "unchanged" {
		t.Fatalf("the first picture must be sent whole: %+v", sv)
	}
	second := pictureAnswer(big)
	sv = d.shape(who, "browser_screenshot", args, second)
	c := second["content"].([]any)
	if sv.How != "unchanged" || len(c) != 2 || c[1].(map[string]any)["type"] != "text" || sv.Sent > 400 || sv.Raw < 60000 {
		t.Fatalf("an identical picture must become a short note: %+v %v", sv, c)
	}
	if !strings.Contains(c[1].(map[string]any)["text"].(string), "fresh:true") {
		t.Fatal("the note must say how to get it anyway")
	}
	// a changed picture, another tab, another client, the app, and fresh:true all get the picture
	for name, tc := range map[string]struct {
		who  caller
		args map[string]any
		data string
	}{
		"changed":        {who, args, strings.Repeat("B", 60000)},
		"another tab":    {who, map[string]any{"tabId": 4}, big},
		"another client": {caller{session: "mcp-pic222", name: "x"}, args, big},
		"the app":        {caller{session: "zod-app", name: "zod-app"}, args, big},
		"fresh":          {who, map[string]any{"tabId": 3, "fresh": true}, big},
	} {
		res := pictureAnswer(tc.data)
		if d.shape(tc.who, "browser_screenshot", tc.args, res); len(res["content"].([]any)) != 2 || res["content"].([]any)[1].(map[string]any)["type"] != "image" {
			t.Fatalf("%s must be sent whole", name)
		}
	}
}

func TestAPageReadThatComesOutTheSameIsNotSentAgain(t *testing.T) {
	d := observedDaemon(t)
	who := caller{session: "mcp-snap111", name: "Cursor"}
	page := strings.Repeat(`{"text":"hello","elements":[1,2,3]}`, 200)
	d.shape(who, "browser_snapshot", map[string]any{}, textOut(page, false))
	again := textOut(page, false)
	sv := d.shape(who, "browser_snapshot", map[string]any{}, again)
	txt := answerText(again)
	if sv.How != "unchanged" || strings.Contains(txt, "hello") || !strings.Contains(txt, "reads the same") {
		t.Fatalf("an identical page read must become a note: %q", txt)
	}
	changed := textOut(page+"x", false)
	d.shape(who, "browser_snapshot", map[string]any{}, changed)
	if !strings.Contains(answerText(changed), "hello") {
		t.Fatal("a changed page must be sent")
	}
	if got := withoutFresh("browser_snapshot", map[string]any{"fresh": true, "tabId": 1}); got["fresh"] != nil || got["tabId"] != 1 {
		t.Fatalf("fresh must not go on to the extension: %v", got)
	}
}
