package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
	"time"
)

const adminTok = "admin-token-admin-token-admin-token"

// post sends one JSON-RPC message to /mcp with the given extra headers and returns the answer and its headers.
func mcpWith(t *testing.T, srv *httptest.Server, hdr map[string]string, msg string) (map[string]any, http.Header) {
	t.Helper()
	req, _ := http.NewRequest("POST", srv.URL+"/mcp", strings.NewReader(msg))
	req.Header.Set("Authorization", "Bearer "+adminTok)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return out, resp.Header
}

func callMsg(id int, tool, argsJSON string) string {
	return `{"jsonrpc":"2.0","id":` + string(rune('0'+id)) + `,"method":"tools/call","params":{"name":"` + tool + `","arguments":` + argsJSON + `}}`
}

type feed struct {
	OK      bool             `json:"ok"`
	Seq     int64            `json:"seq"`
	Now     int64            `json:"now"`
	Items   []activityItem   `json:"items"`
	Clients []activityClient `json:"clients"`
}

func getFeed(t *testing.T, srv *httptest.Server, query string) (feed, string) {
	t.Helper()
	req, _ := http.NewRequest("GET", srv.URL+"/api/daemon/activity"+query, nil)
	req.Header.Set("Authorization", "Bearer "+adminTok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var raw bytes.Buffer
	_, _ = raw.ReadFrom(resp.Body)
	var f feed
	if err := json.Unmarshal(raw.Bytes(), &f); err != nil {
		t.Fatalf("%v: %s", err, raw.String())
	}
	return f, raw.String()
}

func TestActivityRingKeepsTheNewestAndPagesForward(t *testing.T) {
	var a activityLog
	c := caller{session: "s1", name: "x"}
	for i := 0; i < activityRing+100; i++ {
		a.record(c, "browser_tabs", true, 1, "")
	}
	seq, items := a.since(0, 100)
	if seq != 600 || len(items) != 100 || items[0].Seq != 501 || items[99].Seq != 600 {
		t.Fatalf("since 0 is the newest 100, oldest first: seq %d, %d items, %d..%d", seq, len(items), items[0].Seq, items[len(items)-1].Seq)
	}
	_, items = a.since(10, 5) // 10 fell off the ring: the oldest kept comes first
	if len(items) != 5 || items[0].Seq != 101 {
		t.Fatalf("an old since starts at the oldest kept: %+v", items)
	}
	_, items = a.since(590, 100)
	if len(items) != 10 || items[0].Seq != 591 {
		t.Fatalf("since 590: %+v", items)
	}
	if _, items = a.since(600, 100); len(items) != 0 {
		t.Fatalf("nothing newer than the latest: %+v", items)
	}
	_, items = a.since(500, 3) // paging forward leaves no gap
	if items[0].Seq != 501 || items[2].Seq != 503 {
		t.Fatalf("%+v", items)
	}
}

func TestActivityWhoCalledWhat(t *testing.T) {
	d, srv := testDaemon(t)
	fakeExtension(t, srv, func(cmd string, args map[string]any) (any, string) {
		if cmd == "click" {
			return nil, "no such element for Bearer abcdefghijklmnopqrstuvwxyz0123456789 " + strings.Repeat("long ", 60)
		}
		return map[string]any{"title": "RESULT-SECRET-7731"}, ""
	})

	// an MCP client says who it is; the daemon names the connection, and its calls carry the name
	_, h := mcpWith(t, srv, nil, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","clientInfo":{"name":"claude-code","version":"2.1.0"}}}`)
	sid := h.Get("Mcp-Session-Id")
	if !strings.HasPrefix(sid, "mcp-") {
		t.Fatalf("initialize must name the connection: %q", sid)
	}
	mcpWith(t, srv, map[string]string{"Mcp-Session-Id": sid}, callMsg(2, "browser_open", `{"url":"https://example.test/ARG-SECRET-5520"}`))
	mcpWith(t, srv, map[string]string{"Mcp-Session-Id": sid}, callMsg(3, "browser_click", `{"ref":1,"password":"ARG-SECRET-9"}`))
	// a client that never initialised (no session id): an unnamed MCP client. The first request goes on a connection of its own, so the address fallback cannot match
	d.activity.mu.Lock()
	for _, s := range d.activity.sessions {
		s.addr = "elsewhere"
	}
	d.activity.mu.Unlock()
	mcpWith(t, srv, nil, callMsg(4, "no_such_tool", `{}`))
	// the Zod app is a page; a routine says so
	mcpWith(t, srv, map[string]string{"Origin": "chrome-extension://abc"}, callMsg(5, "browser_tabs", `{}`))
	mcpWith(t, srv, map[string]string{"X-Zod-Client": "routine", "X-Zod-Task": "morning"}, callMsg(6, "browser_tabs", `{}`))
	// a step inside a script keeps its parent's label and says via:script
	mcpWith(t, srv, map[string]string{"Mcp-Session-Id": sid}, callMsg(7, "browser_batch", `{"steps":[{"op":"tabs"}]}`))

	f, raw := getFeed(t, srv, "")
	if !f.OK || f.Seq != int64(len(f.Items)) || f.Now == 0 {
		t.Fatalf("%s", raw)
	}
	t.Logf("GET /api/daemon/activity: %s", raw)
	for _, secret := range []string{"ARG-SECRET", "RESULT-SECRET", "abcdefghijklmnopqrstuvwxyz0123456789", d.admin, d.extToken} {
		if strings.Contains(raw, secret) {
			t.Fatalf("the feed must keep no argument, result or token (%s): %s", secret, raw)
		}
	}
	by := map[string]activityItem{}
	for _, it := range f.Items {
		by[it.Tool+"/"+it.Client+"/"+it.Via] = it
	}
	open := by["browser_open/claude-code/"]
	if !open.OK || open.Session != sid || open.Error != "" || open.Seq != 1 {
		t.Fatalf("an ok call by a named client: %+v", open)
	}
	click := by["browser_click/claude-code/"]
	if click.OK || click.Error == "" || len(click.Error) > maxErrorLen+3 || strings.Contains(click.Error, "\n") {
		t.Fatalf("a failed call has a short error: %+v", click)
	}
	if it := by["no_such_tool/mcp-client/"]; it.OK || it.Session != "mcp-client" || !strings.HasPrefix(it.Error, "no tool") {
		t.Fatalf("an MCP caller with no initialize is mcp-client: %+v", it)
	}
	if it := by["browser_tabs/zod-app/"]; it.Session != "zod-app" || !it.OK {
		t.Fatalf("a page is the app: %+v", it)
	}
	if it := by["browser_tabs/routine/"]; it.Session != "routine:morning" {
		t.Fatalf("a routine: %+v", it)
	}
	step, parent := by["browser_tabs/claude-code/script"], by["browser_batch/claude-code/"]
	if step.Tool == "" || parent.Tool == "" || step.Session != sid || step.Seq >= parent.Seq {
		t.Fatalf("a step keeps the parent's label, says via:script, and finishes before the parent does: %+v %+v", step, parent)
	}

	names := map[string]activityClient{}
	for _, c := range f.Clients {
		names[c.ID] = c
	}
	cc := names[sid]
	if cc.Name != "claude-code" || cc.Version != "2.1.0" || cc.Calls != 4 || !cc.Active || cc.Since == 0 || cc.Last < cc.Since {
		t.Fatalf("the clients table: %+v", cc)
	}
	if len(f.Clients) != 4 || f.Clients[0].ID != sid && f.Clients[0].Last < cc.Last {
		t.Fatalf("clients: %+v", f.Clients)
	}
}

func TestActivityClientsGoQuietAfterAMinute(t *testing.T) {
	var a activityLog
	now := time.Unix(1_800_000_000, 0)
	a.now = func() time.Time { return now }
	id := a.open("cursor", "0.5", "x")
	if cs := a.clients(); cs[0].Active || cs[0].Calls != 0 {
		t.Fatalf("connected but no call yet: %+v", cs[0])
	}
	a.record(caller{session: id, name: "cursor", version: "0.5"}, "fs_read", true, 3, "")
	if cs := a.clients(); !cs[0].Active {
		t.Fatalf("%+v", cs[0])
	}
	now = now.Add(59 * time.Second)
	if cs := a.clients(); !cs[0].Active {
		t.Fatalf("still active at 59 s: %+v", cs[0])
	}
	now = now.Add(2 * time.Second)
	if cs := a.clients(); cs[0].Active || cs[0].Calls != 1 {
		t.Fatalf("quiet after 60 s: %+v", cs[0])
	}
	for i := 0; i < maxSessions+10; i++ { // the table does not grow without end
		a.open("c", "", "")
	}
	if n := len(a.clients()); n > maxSessions {
		t.Fatalf("%d clients", n)
	}
}

func TestActivityAPIGuardAndLimits(t *testing.T) {
	d, srv := testDaemon(t)
	for _, p := range []string{"/api/daemon/activity", "/api/daemon/events"} {
		if code, _ := do(t, "GET", srv.URL+p, "", "", ""); code != 401 {
			t.Fatalf("%s without the token: %d", p, code)
		}
		if code, _ := do(t, "GET", srv.URL+p, d.admin, "https://evil.example", ""); code != 403 {
			t.Fatalf("%s from a page that is not allowed: %d", p, code)
		}
	}
	if code, _ := do(t, "POST", srv.URL+"/api/daemon/activity", d.admin, "", ""); code != 405 {
		t.Fatalf("POST: %d", code)
	}
	for i := 0; i < 7; i++ {
		d.callTool(context.Background(), "browser_status", nil)
	}
	f, _ := getFeed(t, srv, "?since=2&limit=3")
	if f.Seq != 7 || len(f.Items) != 3 || f.Items[0].Seq != 3 || f.Items[2].Seq != 5 || f.Items[0].Client != "daemon" {
		t.Fatalf("%+v", f)
	}
	f, _ = getFeed(t, srv, "?since=7")
	if f.Seq != 7 || len(f.Items) != 0 || f.Items == nil {
		t.Fatalf("an empty list is [], not null: %+v", f)
	}
}

// sseReader reads the events of a stream as they come.
type sseReader struct {
	lines chan string
	close func()
}

func openEvents(t *testing.T, srv *httptest.Server, query string, hdr map[string]string) *sseReader {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, "GET", srv.URL+"/api/daemon/events"+query, nil)
	req.Header.Set("Authorization", "Bearer "+adminTok)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := (&http.Client{Transport: &http.Transport{DisableKeepAlives: true}}).Do(req)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("content type %q", ct)
	}
	r := &sseReader{lines: make(chan string, 256), close: func() { cancel(); resp.Body.Close() }}
	go func() {
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			r.lines <- sc.Text()
		}
		close(r.lines)
	}()
	t.Cleanup(r.close)
	return r
}

// next returns the next event: its name ("activity", "status", or "ping" for the comment) and data.
func (r *sseReader) next(t *testing.T) (string, string) {
	t.Helper()
	name, data := "", ""
	for {
		select {
		case l, ok := <-r.lines:
			if !ok {
				t.Fatal("the stream ended")
			}
			switch {
			case l == ": ping":
				return "ping", ""
			case strings.HasPrefix(l, "event: "):
				name = strings.TrimPrefix(l, "event: ")
			case strings.HasPrefix(l, "data: "):
				data = strings.TrimPrefix(l, "data: ")
			case l == "" && name != "":
				return name, data
			}
		case <-time.After(5 * time.Second):
			t.Fatal("no event in 5 s")
		}
	}
}

func TestEventsStreamActivityStatusAndPing(t *testing.T) {
	ssePingEvery, sseCheckEvery = 150*time.Millisecond, 20*time.Millisecond
	t.Cleanup(func() { ssePingEvery, sseCheckEvery = 20*time.Second, 500*time.Millisecond })
	d, srv := testDaemon(t)
	d.callTool(context.Background(), "browser_status", nil) // before the stream opens: not replayed to a new stream

	ev := openEvents(t, srv, "", nil)
	if n, data := ev.next(t); n != "status" || !strings.Contains(data, `"paused":false`) {
		t.Fatalf("the stream opens with the status: %s %s", n, data)
	}
	mcpWith(t, srv, nil, callMsg(1, "browser_status", `{}`))
	var item activityItem
	for {
		n, data := ev.next(t)
		if n == "activity" {
			_ = json.Unmarshal([]byte(data), &item)
			t.Logf("activity event: %s", data)
			break
		}
		if n != "ping" {
			t.Fatalf("unexpected %s %s", n, data)
		}
	}
	if item.Seq != 2 || item.Tool != "browser_status" || item.Client != "mcp-client" || !item.OK {
		t.Fatalf("%+v", item)
	}
	do(t, "POST", srv.URL+"/api/daemon/pause", d.admin, "", "")
	for {
		n, data := ev.next(t)
		if n == "status" {
			if !strings.Contains(data, `"paused":true`) {
				t.Fatalf("%s", data)
			}
			t.Logf("status event: %.120s...", data)
			break
		}
	}
	fakeExtension(t, srv, func(string, map[string]any) (any, string) { return map[string]any{}, "" })
	for {
		n, data := ev.next(t)
		if n == "status" && strings.Contains(data, `"extension":{"connected":true`) {
			break
		}
	}
	sawPing := false
	for i := 0; i < 20 && !sawPing; i++ {
		n, _ := ev.next(t)
		sawPing = n == "ping"
	}
	if !sawPing {
		t.Fatal("a quiet stream gets a ping comment")
	}
}

func TestEventsReplayMissedCalls(t *testing.T) {
	d, srv := testDaemon(t)
	for i := 0; i < 5; i++ {
		d.callTool(context.Background(), "browser_status", nil)
	}
	ev := openEvents(t, srv, "", map[string]string{"Last-Event-ID": "3"})
	ev.next(t) // status
	for _, want := range []int64{4, 5} {
		n, data := ev.next(t)
		var it activityItem
		_ = json.Unmarshal([]byte(data), &it)
		if n != "activity" || it.Seq != want {
			t.Fatalf("replay: %s %s", n, data)
		}
	}
}

func goroutines() int {
	runtime.GC()
	return runtime.NumGoroutine()
}

func TestEventsStreamsDoNotLeakGoroutines(t *testing.T) {
	d, srv := testDaemon(t)
	_ = d
	base := goroutines()
	var streams []*sseReader
	for i := 0; i < 8; i++ {
		ev := openEvents(t, srv, "", nil)
		ev.next(t) // status: the handler is running
		streams = append(streams, ev)
	}
	if n := d.activity.subscribers(); n != 8 {
		t.Fatalf("%d subscribers while open", n)
	}
	for _, ev := range streams {
		ev.close()
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && (d.activity.subscribers() != 0 || goroutines() > base+2) {
		time.Sleep(50 * time.Millisecond)
	}
	if n := d.activity.subscribers(); n != 0 {
		t.Fatalf("%d subscribers left after every client went away", n)
	}
	if g := goroutines(); g > base+2 {
		buf := make([]byte, 1<<16)
		t.Fatalf("goroutines: %d before, %d after\n%s", base, g, buf[:runtime.Stack(buf, true)])
	}
}

func TestErrorTextCutsSecretsAndLength(t *testing.T) {
	d := observedDaemon(t)
	res := textOut(map[string]any{"error": "bad\nthing with " + d.admin + " and key sk-abcdefghijklmnopqrstuvwxyz1234 " + strings.Repeat("x ", 200)}, true)
	got := d.errorTextOf(res)
	if strings.Contains(got, d.admin) || strings.Contains(got, "abcdefghijklmnopqrstuvwxyz") || strings.Contains(got, "\n") || len(got) > maxErrorLen+3 {
		t.Fatalf("%q", got)
	}
}

// A client that ignores the Mcp-Session-Id header is still told apart by the connection it initialised on.
func TestActivityClientThatIgnoresTheSessionHeader(t *testing.T) {
	_, srv := testDaemon(t)
	tr := &http.Transport{MaxConnsPerHost: 1}
	t.Cleanup(tr.CloseIdleConnections)
	post := func(msg string) {
		req, _ := http.NewRequest("POST", srv.URL+"/mcp", strings.NewReader(msg))
		req.Header.Set("Authorization", "Bearer "+adminTok)
		resp, err := (&http.Client{Transport: tr}).Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = bytes.NewBuffer(nil).ReadFrom(resp.Body)
		resp.Body.Close()
	}
	post(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"clientInfo":{"name":"cursor","version":"0.9"}}}`)
	post(callMsg(2, "browser_status", `{}`))
	f, _ := getFeed(t, srv, "")
	if len(f.Items) != 1 || f.Items[0].Client != "cursor" {
		t.Fatalf("%+v", f.Items)
	}
}
