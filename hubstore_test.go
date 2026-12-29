package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func hubPost(t *testing.T, srvURL, tok, op, body string) map[string]any {
	t.Helper()
	_, out := do(t, "POST", srvURL+"/api/daemon/hub/"+op, tok, "", body)
	return out
}

func TestHubStoreKeepsFilesAtomicallyAndTellsWhatChanged(t *testing.T) {
	d, srv := testDaemon(t)
	if code, _ := do(t, "GET", srv.URL+"/api/daemon/hub/index", "", "", ""); code != 401 {
		t.Fatalf("the store needs the token: %d", code)
	}
	put := hubPost(t, srv.URL, d.admin, "put", `{"path":"chats/a.md","text":"# hello ✓"}`)
	if put["ok"] != true || put["sha"] != shaOf([]byte("# hello ✓")) {
		t.Fatalf("put: %v", put)
	}
	hubPost(t, srv.URL, d.admin, "put", `{"path":"workspace/settings.json","text":"{}"}`)
	_, idx := do(t, "GET", srv.URL+"/api/daemon/hub/index", d.admin, "", "")
	files, _ := idx["files"].([]any)
	if len(files) != 2 || idx["id"] == "" || files[0].(map[string]any)["path"] != "chats/a.md" {
		t.Fatalf("index: %v", idx)
	}
	_, f := do(t, "GET", srv.URL+"/api/daemon/hub/file?path=chats/a.md", d.admin, "", "")
	if f["text"] != "# hello ✓" {
		t.Fatalf("file: %v", f)
	}
	if code, _ := do(t, "GET", srv.URL+"/api/daemon/hub/file?path=chats/none.md", d.admin, "", ""); code != 404 {
		t.Fatalf("missing: %d", code)
	}
	for _, bad := range []string{"../x", "a/../../b", "a//b", ".tmp-1", "", "a/./b"} {
		if _, _, err := hubPath(bad); err == nil {
			t.Fatalf("path %q must be refused", bad)
		}
	}
	if abs, rel, err := hubPath("/etc/passwd"); err != nil || rel != "etc/passwd" || !strings.HasPrefix(abs, hubFilesDir()) {
		t.Fatalf("a leading slash is only trimmed, inside the folder: %q %v", abs, err)
	}
	// a change is told as an event with a rising rev
	ch, latest := d.hub.changesSince(0)
	if len(ch) != 2 || latest != 2 || ch[0].Op != "put" {
		t.Fatalf("changes: %+v %d", ch, latest)
	}
	if out := hubPost(t, srv.URL, d.admin, "remove", `{"path":"chats"}`); out["removed"] != float64(1) {
		t.Fatalf("remove folder: %v", out)
	}
	ch, _ = d.hub.changesSince(2)
	if len(ch) != 1 || ch[0].Op != "del" || ch[0].Path != "chats/a.md" {
		t.Fatalf("delete change: %+v", ch)
	}
	if _, err := os.Stat(filepath.Join(hubFilesDir(), "chats")); err == nil {
		t.Fatal("the folder must be gone")
	}
}

func TestHubStoreKeepsACopyOfWhatSyncOverwrites(t *testing.T) {
	d, srv := testDaemon(t)
	hubPost(t, srv.URL, d.admin, "put", `{"path":"chats/a.md","text":"old"}`)
	hubPost(t, srv.URL, d.admin, "put", `{"path":"chats/a.md","text":"new","keep":true}`)
	var kept []string
	_ = filepath.Walk(filepath.Join(hubDir(), "trash"), func(p string, fi os.FileInfo, err error) error {
		if err == nil && !fi.IsDir() {
			b, _ := os.ReadFile(p)
			kept = append(kept, string(b))
		}
		return nil
	})
	if len(kept) != 1 || kept[0] != "old" {
		t.Fatalf("the replaced file must be kept: %v", kept)
	}
}

func TestHubStoreNoticesAFileChangedOutside(t *testing.T) {
	d, srv := testDaemon(t)
	hubPost(t, srv.URL, d.admin, "put", `{"path":"memory/m.md","text":"one"}`)
	_, rev := d.hub.changesSince(1 << 62)
	abs, _, _ := hubPath("memory/m.md")
	if err := os.WriteFile(abs, []byte("two (edited in an editor)"), 0o600); err != nil {
		t.Fatal(err)
	}
	d.hub.index()
	ch, _ := d.hub.changesSince(rev)
	if len(ch) != 1 || ch[0].Op != "put" || ch[0].SHA != shaOf([]byte("two (edited in an editor)")) {
		t.Fatalf("outside edit: %+v", ch)
	}
	_ = os.Remove(abs)
	d.hub.index()
	ch, _ = d.hub.changesSince(rev + 1)
	if len(ch) != 1 || ch[0].Op != "del" {
		t.Fatalf("outside delete: %+v", ch)
	}
}

func TestHubSecretsSurviveAndNeverShowTheirValueInTheList(t *testing.T) {
	d, srv := testDaemon(t)
	hubPost(t, srv.URL, d.admin, "secret", `{"name":"llmApiKey","value":"sk-test-123"}`)
	_, names := do(t, "GET", srv.URL+"/api/daemon/hub/secrets", d.admin, "", "")
	if b, _ := names["names"].([]any); len(b) != 1 || strings.Contains(strings.Join([]string{names["names"].([]any)[0].(string)}, ""), "sk-") {
		t.Fatalf("names: %v", names)
	}
	_, v := do(t, "GET", srv.URL+"/api/daemon/hub/secret?name=llmApiKey", d.admin, "", "")
	if v["value"] != "sk-test-123" {
		t.Fatalf("value: %v", v)
	}
	if info, err := os.Stat(hubSecretsFile()); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("the secrets file must be private: %v", err)
	}
	if out := hubPost(t, srv.URL, d.admin, "secret", `{"name":"../x","value":"v"}`); out["ok"] == true {
		t.Fatal("a bad name was accepted")
	}
	hubPost(t, srv.URL, d.admin, "secret", `{"name":"llmApiKey","value":""}`)
	if code, _ := do(t, "GET", srv.URL+"/api/daemon/hub/secret?name=llmApiKey", d.admin, "", ""); code != 404 {
		t.Fatalf("a removed secret: %d", code)
	}
}

func TestAnEmptyStoreSaysSoWithAnEmptyList(t *testing.T) {
	d, srv := testDaemon(t)
	_, idx := do(t, "GET", srv.URL+"/api/daemon/hub/index", d.admin, "", "")
	if files, ok := idx["files"].([]any); !ok || len(files) != 0 {
		t.Fatalf("an empty store must answer files: [], not %v", idx["files"])
	}
}
