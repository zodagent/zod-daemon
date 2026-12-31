package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The Go hub behind the daemon's own store: a chat file written through the hub's route is on the daemon's disk, and the model key stays out of it.
func TestGoHubOnDaemonStore(t *testing.T) {
	d, _ := testDaemon(t)
	ctx := context.Background()
	owner := map[string]any{"kind": "owner"}
	rep, err := d.hubCall(ctx, map[string]any{"caller": owner, "method": "PUT", "path": "/api/files/chats/c1.md", "body": "# T\n\n- id: c1\n- kind: direct\n"})
	if err != nil || rep.Status != 200 {
		t.Fatal(rep, err)
	}
	if txt, _, err := d.hub.get("chats/c1.md"); err != nil || !strings.Contains(txt, "id: c1") {
		t.Fatalf("not on the daemon's disk: %v", err)
	}
	rep, _ = d.hubCall(ctx, map[string]any{"caller": owner, "method": "POST", "path": "/api/state", "body": `{"settings":{"llmApiKey":"sk-x","llmModel":"m"}}`})
	if v := readHubSecrets()["llmApiKey"]; v != "sk-x" {
		t.Fatalf("the key is not in the daemon's secrets: %q", v)
	}
	if txt, _, _ := d.hub.get("workspace/settings.json"); strings.Contains(txt, "sk-x") {
		t.Fatal("the key is in the settings file")
	}
	rep, _ = d.hubCall(ctx, map[string]any{"caller": owner, "method": "GET", "path": "/flow/zod/chats"})
	var j struct{ Chats []struct{ ID string } }
	_ = json.Unmarshal(rep.JSON, &j)
	if len(j.Chats) != 1 || j.Chats[0].ID != "c1" {
		t.Fatalf("chats: %s", rep.JSON)
	}
}

// A chat run through the Go hub uses the daemon's own tools in process (no token, no HTTP), shows each call as a step and saves the chat on the daemon's disk.
func TestGoHubRunUsesDaemonTools(t *testing.T) {
	d, _ := testDaemon(t)
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "hello.txt"), []byte("hi"), 0o600)
	n := 0
	prov := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("content-type", "text/event-stream")
		n++
		if n == 1 {
			args, _ := json.Marshal(map[string]any{"path": dir})
			c, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"tool_calls": []any{map[string]any{"index": 0, "id": "c0", "function": map[string]any{"name": "fs_list", "arguments": string(args)}}}}}}})
			fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", c)
			return
		}
		fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"It holds hello.txt."}}]}`+"\n\ndata: [DONE]\n\n")
	}))
	defer prov.Close()
	ctx := context.Background()
	owner := map[string]any{"caller": map[string]any{"kind": "owner"}}
	set, _ := json.Marshal(map[string]any{"settings": map[string]any{"llmBaseUrl": prov.URL, "llmModel": "m", "yolo": true}})
	d.hubCall(ctx, map[string]any{"caller": owner["caller"], "method": "POST", "path": "/api/state", "body": string(set)})
	rep, _ := d.hubCall(ctx, map[string]any{"caller": owner["caller"], "method": "POST", "path": "/api/chat", "body": `{"runId":"r1","prompt":"list the folder"}`})
	if rep.Status != 200 {
		t.Fatal(rep)
	}
	for i := 0; i < 200; i++ {
		if txt, _, err := d.hub.get("chats/r1.md"); err == nil && strings.Contains(txt, "hello.txt.") {
			if !strings.Contains(txt, "tool fs_list") {
				t.Fatalf("the step is not in the chat file:\n%s", txt)
			}
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	txt, _, _ := d.hub.get("chats/r1.md")
	t.Fatalf("the run did not finish:\n%s", txt)
}

// An MCP client reaches the Go hub through zod_start / zod_next, as the sidecar's tools did: its session names the caller, and another session cannot touch its run.
func TestGoHubStepToolsOverMCP(t *testing.T) {
	t.Setenv("ZOD_HUB_WAIT_MS", "600")
	d, _ := testDaemon(t)
	text := func(res map[string]any) map[string]any {
		var out map[string]any
		if err := json.Unmarshal([]byte(res["content"].([]any)[0].(map[string]any)["text"].(string)), &out); err != nil {
			t.Fatalf("%v", res)
		}
		return out
	}
	a := text(d.callTool(mcpCtx("mcp-a"), "zod_start", map[string]any{"task": "say hello"}))
	ask, _ := a["ask"].(map[string]any)
	if a["state"] != "ask" || ask == nil {
		t.Fatalf("%v", a)
	}
	other := text(d.callTool(mcpCtx("mcp-b"), "zod_next", map[string]any{"run": a["run"], "answer": map[string]any{"id": ask["id"], "text": "hi"}}))
	if other["ok"] != false {
		t.Fatalf("another session reached the run: %v", other)
	}
	end := text(d.callTool(mcpCtx("mcp-a"), "zod_next", map[string]any{"run": a["run"], "answer": map[string]any{"id": ask["id"], "text": "Hello."}}))
	if end["state"] != "done" || end["reply"] != "Hello." {
		t.Fatalf("%v", end)
	}
	if r := text(d.callTool(withCaller(context.Background(), caller{session: labelApp, name: labelApp}), "zod_start", map[string]any{"task": "x"})); r["ok"] == true {
		t.Fatal("the app's own window is not a third party")
	}
}

// Stopping a step ends its command with everything it started, at once.
func TestStoppedShellRunEndsItsProcesses(t *testing.T) {
	d := localDaemon(t)
	mark := filepath.Join(t.TempDir(), "still-alive")
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(300*time.Millisecond, cancel)
	start := time.Now()
	hubLink{d}.Call(ctx, "shell_run", map[string]any{"command": "(sleep 2; touch '" + mark + "') & sleep 30"}, "")
	if took := time.Since(start); took > 2*time.Second {
		t.Fatalf("the stop took %s", took)
	}
	time.Sleep(2200 * time.Millisecond)
	if _, err := os.Stat(mark); err == nil {
		t.Fatal("what the command had started went on")
	}
}
