package hub

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func newTestHub() (*Hub, *MemStore, *[]string) {
	fs := NewMemStore()
	var events []string
	h := New(Options{Files: fs, Secrets: NewMemSecrets(), Version: "1.2.3", Origin: "http://x"})
	h.Subscribe(func(s string) { events = append(events, s) })
	return h, fs, &events
}

func call(h *Hub, method, path, body string) Reply {
	return h.Handle(context.Background(), Request{Method: method, Path: path, Body: body, Caller: Caller{Kind: "owner"}})
}

func TestMarkdownRoundTrip(t *testing.T) {
	run := &Run{ID: "c1", Title: "A → chat", Type: "direct", CreatedAt: 1700000000000, Folder: "/home/x/proj", Project: "proj", Messages: []map[string]any{
		{"role": "user", "text": "hello\n## not a turn"},
		{"role": "assistant", "text": "hi", "thought": "line\ntwo", "toolRuns": []any{
			map[string]any{"id": "t1", "name": "fs_read", "status": "ok", "args": map[string]any{"path": "/a"}, "result": "done", "by": map[string]any{"chose": "jev", "wrote": "m x"}},
		}},
	}}
	got := FromMarkdown(ToMarkdown(run))
	if got == nil || got.ID != "c1" || got.Title != "A -> chat" && got.Title != "A → chat" || len(got.Messages) != 2 {
		t.Fatalf("round trip lost the chat: %+v", got)
	}
	if got.Messages[0]["text"] != "hello\n## not a turn" {
		t.Fatalf("a line that looks like a turn was not kept: %q", got.Messages[0]["text"])
	}
	tr := got.Messages[1]["toolRuns"].([]any)[0].(map[string]any)
	if tr["name"] != "fs_read" || tr["by"].(map[string]any)["wrote"] != "m x" || got.Messages[1]["thought"] != "line\ntwo" {
		t.Fatalf("tool run or thought lost: %+v", got.Messages[1])
	}
}

func TestFilesAndSettingsRoutes(t *testing.T) {
	h, fs, events := newTestHub()
	if r := call(h, "PUT", "/api/files/workspace/settings.json", `{"llmModel":"m"}`); r.Status != 200 {
		t.Fatal(r)
	}
	if h.Settings()["llmModel"] != "m" {
		t.Fatal("settings not refreshed")
	}
	r := call(h, "GET", "/api/files/workspace/settings.json", "")
	if r.Text == nil || !strings.Contains(*r.Text, `"m"`) {
		t.Fatal(r)
	}
	if r := call(h, "GET", "/api/files/nope.md", ""); r.Status != 404 {
		t.Fatal("a missing file is 404")
	}
	// a key goes to the secrets, never to the settings file
	call(h, "POST", "/api/state", `{"settings":{"llmApiKey":"sk-secret","llmModel":"m2"}}`)
	if h.o.Secrets.Get("llmApiKey") != "sk-secret" {
		t.Fatal("the key was not kept")
	}
	if txt, _ := fs.Read("workspace/settings.json"); strings.Contains(txt, "sk-secret") {
		t.Fatal("the key leaked into the settings file")
	}
	// the setup screen may set only models and the look
	call(h, "POST", "/api/settings/patch", `{"patch":{"llmModel":"m3","yolo":true,"appearance":"light","wallUrl":"javascript:x"}}`)
	s := h.Settings()
	if s["llmModel"] != "m3" || s["appearance"] != "light" || s["yolo"] != nil || s["wallUrl"] != nil {
		t.Fatalf("the patch let through what it must not: %v", s)
	}
	if len(*events) == 0 {
		t.Fatal("the window was not told")
	}
	u := call(h, "GET", "/api/unified", "").JSON.(map[string]any)
	if u["model"].(map[string]any)["hasKey"] != true || u["version"] != "1.2.3" {
		t.Fatalf("unified: %v", u)
	}
}

func TestChatOpsAndNotes(t *testing.T) {
	h, fs, _ := newTestHub()
	id := h.chats.create("First", "/work/proj")["id"].(string)
	l := call(h, "GET", "/flow/zod/chats", "").JSON.(map[string]any)["chats"].([]chatInfo)
	if len(l) != 1 || l[0].Folder != "/work/proj" {
		t.Fatalf("list: %+v", l)
	}
	call(h, "POST", "/flow/zod/chats", `{"op":"rename","id":"`+id+`","title":"Second"}`)
	if r := h.chats.read(id); r.Title != "Second" {
		t.Fatal("not renamed")
	}
	_ = fs.Write("journal/"+id+".md", "x")
	call(h, "POST", "/flow/zod/chats", `{"op":"delete","id":"`+id+`"}`)
	if _, ok := fs.Read("journal/" + id + ".md"); ok || len(h.chats.list()) != 0 {
		t.Fatal("delete left files")
	}
	// the same note twice is one note with a count
	for i := 0; i < 2; i++ {
		call(h, "POST", "/api/notifications/op", `{"op":"add","item":{"title":"Same","body":"b","at":1000000}}`)
	}
	_ = json.Marshal
	if n := h.notes.read(); len(n) != 1 {
		t.Fatalf("notes: %v", n)
	}
}

func TestPickFolderRoute(t *testing.T) {
	h, _, _ := newTestHub()
	body := func(r Reply) map[string]any {
		b, _ := json.Marshal(r.JSON)
		var m map[string]any
		_ = json.Unmarshal(b, &m)
		return m
	}
	if m := body(call(h, "POST", "/api/workspace/pick", "{}")); m["ok"] != false || m["error"] == "" {
		t.Fatalf("with no window to open: %v", m)
	}
	path, asked := "/home/me/Work", ""
	var fail error
	h.o.PickFolder = func(_ context.Context, _, start string) (string, error) { asked = start; return path, fail }
	if m := body(call(h, "POST", "/api/workspace/pick", `{"start":"~/Downloads"}`)); m["ok"] != true || m["path"] != path || asked != "~/Downloads" {
		t.Fatalf("chosen: %v (start %q)", m, asked)
	}
	path = ""
	if m := body(call(h, "POST", "/api/workspace/pick", "{}")); m["ok"] != false || m["cancelled"] != true {
		t.Fatalf("closed: %v", m)
	}
	fail = &hubErr{"no desktop"}
	if m := body(call(h, "POST", "/api/workspace/pick", "{}")); m["error"] != "no desktop" {
		t.Fatalf("failed: %v", m)
	}
	if r := call(h, "GET", "/api/workspace/pick", ""); r.Status != 404 {
		t.Fatal("a read must not open a window")
	}
}
