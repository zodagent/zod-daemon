package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

// The Go hub behind the daemon's own store: a chat file written through the hub's route is on the daemon's disk, and the model key stays out of it.
func TestGoHubOnDaemonStore(t *testing.T) {
	t.Setenv("ZOD_HUB_ENGINE", "go")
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
