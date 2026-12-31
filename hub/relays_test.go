package hub

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

// relayHub is a hub whose daemon has GitHub connected, Slack switched off, and one scheduled run of "new-issues" the hub has not seen.
func relayHub(t *testing.T) (*Hub, *MemStore, *[]string) {
	h, fs, _ := harness(t, &scripted{}, nil)
	calls := &[]string{}
	doc := func(s string) (int, map[string]any) {
		var m map[string]any
		if err := json.Unmarshal([]byte(s), &m); err != nil {
			t.Fatal(err)
		}
		return 200, m
	}
	h.o.Link = fakeLink{api: func(method, path string, body any) (int, map[string]any) {
		b, _ := json.Marshal(body)
		*calls = append(*calls, path+" "+string(b))
		switch {
		case path == "/api/daemon/connectors":
			return doc(`{"ok":true,"servers":[{"id":"github","name":"GitHub","status":"connected","tools":[{"name":"create_issue"}]}],"known":[{"id":"slack","name":"Slack"}],"catalog":[{"id":"memory","name":"Memory","added":false}]}`)
		case path == "/api/daemon/tasks":
			return doc(`{"ok":true,"runtime":{"installed":true},"tasks":[{"name":"new-issues","nextRun":"2027-01-01T08:00:00Z","lastRun":"2026-12-31T13:00:00+05:00"}]}`)
		case strings.HasPrefix(path, "/api/daemon/tasks/log?name=new-issues"):
			return doc(`{"ok":true,"last":"# head\n3 new","runs":[{"trigger":"schedule","status":"ok","started":"2026-12-31T13:00:00+05:00","ms":1000}]}`)
		}
		return 200, map[string]any{"ok": true}
	}}
	_ = fs.Write("workspace/routines/new-issues.js", "// daily 08:00 — send me new issues\nasync () => { const l = await zod.call('github__list_issues', {}); await zod.gmail.send({ text: l }) }\n")
	_ = fs.Write("workspace/routines/post.js", "// by hand — post to slack\nasync () => zod.call(\"slack__post\", { css: 'block__name' })\n")
	_ = fs.Write("workspace/routines/gone.js", "// by hand — use an app nobody has\nasync () => zod.call('acme__go')\n")
	_ = fs.Write("workspace/routines/gone.off", "")
	_ = fs.Write("workspace/routines/odd.js", "async () => 1\n")
	return h, fs, calls
}

func ask(h *Hub, method, path, body string) (int, map[string]any) {
	r := h.Handle(context.Background(), Request{Method: method, Path: path, Body: body, Caller: Caller{Kind: "owner"}})
	b, _ := json.Marshal(r.JSON)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	return r.Status, m
}

func TestRelaysJoinRoutinesAndConnectors(t *testing.T) {
	h, fs, _ := relayHub(t)
	// a run by hand after the scheduled one that is not brought in yet: it stays the last one
	_ = fs.Write("state/routines/new-issues.json", `{"runs":[{"startedAt":"2026-12-31T07:00:00.000Z","status":"error","result":"x"}]}`)
	_, all := ask(h, "GET", "/api/relays", "")
	by := map[string]map[string]any{}
	for _, x := range asList(all["relays"]) {
		by[str(asMap(x)["id"])] = asMap(x)
	}
	n := by["new-issues"]
	if n["title"] != "New issues" || n["when"] != "daily 08:00" || n["state"] != "ok" || n["on"] != true || n["nextRun"] == "" || asMap(n["last"])["result"] != "3 new" {
		t.Fatalf("%v", n)
	}
	if a := asList(n["apps"]); len(a) != 2 || asMap(a[0])["name"] != "GitHub" || asMap(a[0])["status"] != "connected" || asMap(a[1])["name"] != "Gmail" || asMap(a[1])["kind"] != "builtin" {
		t.Fatalf("%v", n["apps"])
	}
	if p := by["post"]; p["problem"] != "Slack needs reconnecting" || p["state"] != "needs_app" || len(asList(p["apps"])) != 1 {
		t.Fatalf("%v", p)
	}
	if g := by["gone"]; g["on"] != false || g["problem"] != "acme is not connected" {
		t.Fatalf("%v", g)
	}
	if by["odd"]["state"] != "broken" {
		t.Fatalf("%v", by["odd"])
	}
	if c, _ := json.Marshal(all["counts"]); string(c) != `{"apps":2,"attention":2,"connected":1,"on":3,"relays":4}` {
		t.Fatalf("%s", c)
	}
	if a := asMap(asList(all["apps"])[0]); a["id"] != "github" || asList(a["relays"])[0] != "new-issues" {
		t.Fatalf("%v", a)
	}
	_, one := ask(h, "GET", "/api/relays/new-issues", "")
	if len(asList(one["runs"])) != 2 || !strings.Contains(str(one["source"]), "github__") {
		t.Fatalf("%v", one)
	}
	if st, _ := ask(h, "GET", "/api/relays/nope", ""); st != 404 {
		t.Fatal(st)
	}
}

func TestRelayOps(t *testing.T) {
	h, fs, calls := relayHub(t)
	_, r := ask(h, "POST", "/api/relays/op", `{"op":"set","id":"post","on":false}`)
	if _, off := fs.Read("workspace/routines/post.off"); r["ok"] != true || !off || asMap(r["relay"])["on"] != false {
		t.Fatalf("%v", r)
	}
	// edited while off, it stays off; its words stay on one line
	_, r = ask(h, "POST", "/api/relays/op", `{"op":"save","id":"post","when":"daily 08:00","what":"post\nit","script":"async () => 1"}`)
	if c := asMap(r["relay"]); c["on"] != false || c["what"] != "post it" || c["when"] != "daily 08:00" {
		t.Fatalf("%v", r)
	}
	if _, r = ask(h, "POST", "/api/relays/op", `{"op":"toggle","id":"post"}`); asMap(r["relay"])["on"] != true {
		t.Fatalf("%v", r)
	}
	for _, bad := range []string{`{"op":"run","id":"nope"}`, `{"op":"remove","id":"../x"}`, `{"op":"set","id":"post"}`, `{"op":"save","id":"y","source":"no header"}`} {
		if _, r := ask(h, "POST", "/api/relays/op", bad); r["ok"] != false || str(r["error"]) == "" {
			t.Fatalf("%s: %v", bad, r)
		}
	}
	ask(h, "POST", "/api/relays/apps/slack/connect", `{}`)
	if l := (*calls)[len(*calls)-1]; l != `/api/daemon/connectors/connect {"id":"slack"}` {
		t.Fatal(l)
	}
	if _, r = ask(h, "POST", "/api/relays/op", `{"op":"remove","id":"post"}`); r["ok"] != true {
		t.Fatalf("%v", r)
	}
	if _, r = ask(h, "POST", "/api/schedules/op", `{"op":"toggle","ref":"gone"}`); r["enabled"] != true { // the old route
		t.Fatalf("%v", r)
	}
}

func TestOldRoutineToolNamesStillWork(t *testing.T) {
	h, _, _ := relayHub(t)
	r := newRun(h, context.Background(), "z", runExtra{})
	for _, name := range []string{"routine_list", "relay_list"} {
		if out := r.useTool(ToolCall{ID: name, Name: name, Args: "{}"}); !strings.Contains(out, "new-issues") || !strings.Contains(out, "GitHub") {
			t.Fatalf("%s: %s", name, out)
		}
	}
	if p := openPage("Relays"); p["page"] != "Routines" || p["tab"] != "relays" {
		t.Fatalf("%v", p)
	}
}
