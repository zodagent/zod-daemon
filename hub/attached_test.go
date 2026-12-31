package hub

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
)

type pictureLink struct {
	fakeLink
	data map[string]string
}

func (l pictureLink) Call(_ context.Context, _ string, a map[string]any, _ string) CallResult {
	b, _ := json.Marshal(map[string]any{"content": base64.StdEncoding.EncodeToString([]byte(l.data[str(a["path"])]))})
	return CallResult{OK: true, Text: string(b)}
}

const attachedText = "compare these\n\nAttached (by path, read when needed):\n- file: /home/me/my news.md\n- folder: /home/me/Work\n- skill: @[haiku]"

func TestAttachedPathsMayBeRead(t *testing.T) {
	got := attachedPaths([]Message{
		{"role": "user", "text": attachedText},
		{"role": "assistant", "text": strings.ReplaceAll(attachedText, "/home/me", "/etc")},
	})
	if len(got) != 2 || got[0] != "/home/me/my news.md" || got[1] != "/home/me/Work" {
		t.Fatalf("%q", got)
	}
	if a, b := titleFromPrompt(attachedText), titleFromPrompt(strings.TrimPrefix(attachedText, "compare these\n\n")); a != "compare these" || b != "my news.md, Work, haiku" {
		t.Fatalf("titles %q, %q", a, b)
	}
	for p, want := range map[string]bool{
		"/home/me/my news.md": true, "/home/me/Work": true, "/home/me/Work/a/b.txt": true,
		"/home/me/Work/../secret": false, "/home/me/Workshop/x": false, "/home/me/other.md": false, "my news.md": false,
	} {
		if underAttached(got, p) != want {
			t.Errorf("%s: want %v", p, want)
		}
	}
}

func TestPictureIsOnlyAPicture(t *testing.T) {
	h, _, _ := newTestHub()
	png := "\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR"
	h.o.Link = pictureLink{data: map[string]string{"/a b.png": png, "/fake.png": "a secret"}}
	get := func(p string) Reply {
		return h.Handle(context.Background(), Request{Method: "GET", Path: "/api/workspace/picture", Search: "?path=" + p, Caller: Caller{Kind: "owner"}})
	}
	if r := get("%2Fa%20b.png"); !strings.HasPrefix(r.DataURL, "data:image/png;base64,") {
		t.Fatalf("%+v", r)
	}
	for _, p := range []string{"/fake.png", "/gone.png", "/notes.txt"} {
		if r := get(p); r.Status != 404 {
			t.Fatalf("%s: %+v", p, r)
		}
	}
}

func TestPickFilesRoute(t *testing.T) {
	h, _, _ := newTestHub()
	h.o.PickFiles = func(context.Context, string, string) ([]string, error) { return []string{"/a", "/b"}, nil }
	b, _ := json.Marshal(call(h, "POST", "/api/workspace/pick-files", "{}").JSON)
	if string(b) != `{"ok":true,"paths":["/a","/b"]}` {
		t.Fatal(string(b))
	}
	if call(h, "GET", "/api/workspace/pick-files", "").Status != 404 {
		t.Fatal("a read must not open a window")
	}
}

func TestPastePictureIsSavedOnlyWhenItIsOne(t *testing.T) {
	h, _, _ := newTestHub()
	saved := ""
	h.o.SavePicture = func(data []byte, ext string) (string, error) {
		saved = string(data)
		return "/kept/pasted" + ext, nil
	}
	paste := func(data string) map[string]any {
		b, _ := json.Marshal(map[string]any{"data": base64.StdEncoding.EncodeToString([]byte(data))})
		return asMap(call(h, "POST", "/api/workspace/paste-picture", string(b)).JSON)
	}
	png := "\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR"
	if r := paste(png); r["ok"] != true || r["path"] != "/kept/pasted.png" || saved != png {
		t.Fatalf("%v", r)
	}
	saved = ""
	for _, bad := range []string{"", "a script", png + strings.Repeat("x", maxPicture)} {
		if r := paste(bad); r["ok"] != false || r["error"] == "" || saved != "" {
			t.Fatalf("%v", r)
		}
	}
	if call(h, "GET", "/api/workspace/paste-picture", "").Status != 404 {
		t.Fatal("only a POST saves")
	}
}
