package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestParseSchedule(t *testing.T) {
	cases := map[string]string{
		"weekdays 09:00":                     `{"days":[1,2,3,4,5],"mode":"weekly","time":"09:00"}`,
		"daily 8:00":                         `{"days":[0,1,2,3,4,5,6],"mode":"weekly","time":"08:00"}`,
		"mon,wed 18:30":                      `{"days":[1,3],"mode":"weekly","time":"18:30"}`,
		"every 15 min":                       `{"intervalSec":900,"mode":"interval"}`,
		"every 10 s":                         `{"intervalSec":60,"mode":"interval"}`,
		"monthly on the 15th at 08:00":       `{"dom":15,"mode":"monthly","time":"08:00"}`,
		"first monday of the month at 08:00": `{"mode":"monthly","nth":1,"time":"08:00","weekday":1}`,
		"once 2026-12-01 09:00":              `{"datetime":"2026-12-01T09:00","mode":"once"}`,
		"by hand":                            `{"mode":"manual"}`,
	}
	for in, want := range cases {
		b, _ := json.Marshal(parseSchedule(in))
		if string(b) != want {
			t.Errorf("%q: got %s, want %s", in, b, want)
		}
	}
	for _, bad := range []string{"", "fortnightly 09:00", "mondayish", "whenever"} {
		if parseSchedule(bad) != nil {
			t.Errorf("%q should not be a schedule", bad)
		}
	}
}

func TestRoutineSaveHandsTheTaskToTheDaemon(t *testing.T) {
	h, fs, _ := harness(t, &scripted{}, nil)
	var saved map[string]any
	h.o.Link = fakeLink{api: func(method, path string, body any) (int, map[string]any) {
		if path == "/api/daemon/tasks/save" {
			saved = body.(map[string]any)
			return 200, map[string]any{"ok": true}
		}
		return 404, nil
	}}
	r := h.routines.save(context.Background(), "late-orders", "// weekdays 09:00 — list late orders\nasync (input) => 1\n")
	if r["ok"] != true || r["synced"] != true {
		t.Fatalf("%v", r)
	}
	if saved["name"] != "late-orders" || saved["what"] != "list late orders" || !strings.Contains(str(saved["script"]), "async (input) => 1") {
		t.Fatalf("%v", saved)
	}
	if _, ok := fs.Read("workspace/routines/late-orders.js"); !ok {
		t.Fatal("the routine file is not kept")
	}
	if bad := h.routines.save(context.Background(), "x", "no header\nasync () => 1"); bad["ok"] != false {
		t.Fatal("a routine with no header was kept")
	}
	if l := h.relayList(context.Background()); len(l) != 1 || l[0]["when"] != "weekdays 09:00" {
		t.Fatalf("%v", l)
	}
}

func TestSkillsAgentsAndMentions(t *testing.T) {
	h, _, _ := harness(t, &scripted{}, nil)
	ctx := context.Background()
	if len(h.lib.skills()) != 4 || len(h.lib.agents()) != 3 {
		t.Fatal("the starter skills and agents were not written")
	}
	if ok, _ := h.lib.save("skills", map[string]any{"name": "haiku", "description": "Write a haiku.", "body": "Answer in a haiku."}); !ok {
		t.Fatal("save")
	}
	if ok, _ := h.lib.save("skills", map[string]any{"name": "Bad Name", "body": "x"}); ok {
		t.Fatal("a bad name was saved")
	}
	items := h.lib.mentions(ctx, "hai", "")
	if len(items) == 0 || items[0]["name"] != "haiku" {
		t.Fatalf("%v", items)
	}
	context, persona, only := h.lib.expand(ctx, "use @[haiku] and ask @[reviewer]", "")
	if !strings.Contains(context, "Answer in a haiku.") || !strings.Contains(persona, "You are a reviewer") || len(only) != 2 {
		t.Fatalf("%q %q %v", context, persona, only)
	}
	// the agent's role limits the tools the run is offered
	r := newRun(h, ctx, "z", runExtra{only: only})
	r.settings = h.Settings()
	for _, tl := range r.toolsFor() {
		if tl.Name == "fs_write" {
			t.Fatal("a role got a tool it does not list")
		}
	}
}

func TestWallpapersFromTheShippedList(t *testing.T) {
	h, fs, _ := harness(t, &scripted{}, nil)
	var items []string
	for i := 0; i < 50; i++ {
		items = append(items, "https://raw.githubusercontent.com/not-ayan/storage/main/main/"+string(rune('a'+i%26))+string(rune('a'+i/26))+".jpg")
	}
	h.o.Fetch = func(req *http.Request) (*http.Response, error) {
		if strings.HasSuffix(req.URL.Path, "/wallpapers/library.json") {
			b, _ := json.Marshal(map[string]any{"items": items})
			return &http.Response{StatusCode: 200, Body: ioNop(string(b))}, nil
		}
		return &http.Response{StatusCode: 503, Body: ioNop("")}, nil
	}
	h.site = "https://site.example"
	rep := h.Handle(context.Background(), Request{Method: "GET", Path: "/api/wallpaper/library", Search: "?offset=0&limit=5"})
	m := rep.JSON.(map[string]any)
	if m["total"] != 50 || len(m["items"].([]map[string]any)) != 5 {
		t.Fatalf("%v", m)
	}
	if !strings.HasPrefix(str(m["items"].([]map[string]any)[0]["thumb"]), "https://wsrv.nl/?url=") {
		t.Fatalf("%v", m["items"])
	}
	// a picture the person adds is kept in the hub's files and served back
	up := h.Handle(context.Background(), Request{Method: "POST", Path: "/api/wallpaper/save", Body: `{"dataUrl":"data:image/png;base64,AAAA"}`})
	u := str(up.JSON.(map[string]any)["url"])
	if got := h.Handle(context.Background(), Request{Method: "GET", Path: u}); got.DataURL != "data:image/png;base64,AAAA" {
		t.Fatalf("%v", got)
	}
	if bad := h.Handle(context.Background(), Request{Method: "POST", Path: "/api/wallpaper/save", Body: `{"dataUrl":"javascript:1"}`}); bad.JSON.(map[string]any)["ok"] != false {
		t.Fatal("a non-picture was kept")
	}
	_ = fs
	_ = time.Now
}

func TestI18nTranslatesOnlyWhatIsMissing(t *testing.T) {
	asked := 0
	s := &scripted{chat: nil}
	h, fs, _ := harness(t, s, nil)
	base := h.o.Fetch
	h.o.Fetch = func(req *http.Request) (*http.Response, error) {
		if strings.HasSuffix(req.URL.Path, "/chat/completions") {
			asked++
			return &http.Response{StatusCode: 200, Body: ioNop(`{"choices":[{"message":{"content":"{\"Save\":\"Speichern\",\"Cancel\":\"x\\ny\"}"}}]}`)}, nil
		}
		return base(req)
	}
	r := h.Handle(context.Background(), Request{Method: "POST", Path: "/api/i18n", Body: `{"lang":"de","name":"German","strings":["Save","Cancel"]}`})
	d := r.JSON.(map[string]any)["dict"].(map[string]any)
	if d["Save"] != "Speichern" || d["Cancel"] != nil {
		t.Fatalf("a translation with a line break must be dropped: %v", d)
	}
	h.Handle(context.Background(), Request{Method: "POST", Path: "/api/i18n", Body: `{"lang":"de","name":"German","strings":["Save"]}`})
	if asked != 1 {
		t.Fatalf("a label already translated was asked for again (%d requests)", asked)
	}
	if _, ok := fs.Read("state/i18n/de.json"); !ok {
		t.Fatal("not kept")
	}
}

// The splash's colours: the decision model's shares become stripes that add up to one, only colours on the list are kept, and the roles come from its choices.
func TestColoursFromTheDecisionModel(t *testing.T) {
	s := &scripted{decide: func(n int, qs map[string]any, state string) map[string]any {
		return map[string]any{
			"colour": map[string]any{"type": "choice", "choice": "red", "probabilities": map[string]any{"red": 0.6, "crimson": 0.2, "not-a-colour": 0.2}},
			"mode":   map[string]any{"type": "choice", "choice": "light"},
			"main":   map[string]any{"type": "choice", "choice": "red"},
			"second": map[string]any{"type": "choice", "choice": "made-up"},
			"accent": map[string]any{"type": "choice", "choice": "crimson"},
		}
	}}
	h, _, _ := harness(t, s, map[string]any{"decisionModel": "jev", "decisionApi": "decisions"})
	r := h.Handle(context.Background(), Request{Method: "GET", Path: "/api/colors", Search: "?words=sunset"})
	m := r.JSON.(map[string]any)
	if m["ok"] != true || m["mode"] != "light" {
		t.Fatalf("%v", m)
	}
	st := m["stripes"].([]stripe)
	if len(st) != 2 || st[0].Name != "red" || st[0].P < 0.74 || st[0].P > 0.76 {
		t.Fatalf("%v", st)
	}
	roles := m["roles"].(map[string]any)
	if roles["second"] != "" || roles["accent"] != "crimson" {
		t.Fatalf("%v", roles)
	}
	if bad := h.Handle(context.Background(), Request{Method: "GET", Path: "/api/colors"}); bad.JSON.(map[string]any)["ok"] != false {
		t.Fatal("no words asked for")
	}
}

// An agent can change every setting the window draws from, the ones the app lists and the look's own, and the window is told; a secret is not a setting.
func TestAgentCanChangeTheWindowsOwnSettings(t *testing.T) {
	h, _, ev := harness(t, &scripted{}, nil)
	r := newRun(h, context.Background(), "s1", runExtra{})
	r.settings = h.Settings()
	for key, val := range map[string]string{"uiFont": "Inter", "wallFavs": `["https://x/a.jpg"]`, "customTheme": `{"main":"#ff0000"}`, "sound": "off"} {
		if ok, said := h.zodSettings(r, map[string]any{"op": "set", "key": key, "value": val}); !ok {
			t.Fatalf("%s: %s", key, said)
		}
	}
	s := h.Settings()
	if s["uiFont"] != "Inter" || s["sound"] != false || asMap(s["customTheme"])["main"] != "#ff0000" || len(asList(s["wallFavs"])) != 1 {
		t.Fatalf("%v", s)
	}
	if !contains(ev.kinds(), "state_patch") {
		t.Fatal("the window was not told")
	}
	if ok, _ := h.zodSettings(r, map[string]any{"op": "set", "key": "llmApiKey", "value": "sk-x"}); ok {
		t.Fatal("a key is not a setting an agent can set through zod_settings")
	}
}

// Backup writes one readable file into the chosen folder (through the daemon's file tools), leaves out what holds a key, and restores from the newest.
func TestBackupAndRestore(t *testing.T) {
	h, fs, _ := harness(t, &scripted{}, map[string]any{"backupFolder": "/b"})
	files := map[string]string{}
	h.o.Link = writeLink{files: files}
	_ = fs.Write("chats/a.md", "# a\n\n- id: a\n")
	_ = fs.Write("notes.md", "my key is sk-abcdefghijklmnopqrstuvwxyz123456")
	_ = fs.Write("journal/a.md", "skipped")
	r := h.backup(context.Background(), "/api/backup/run", map[string]any{})
	if r["ok"] != true || r["skipped"] != 1 {
		t.Fatalf("%v", r)
	}
	var wrote string
	for p, c := range files {
		wrote = p
		if strings.Contains(c, "sk-abcdef") || strings.Contains(c, "journal/a.md") {
			t.Fatalf("a key or a skipped file left: %s", p)
		}
	}
	_ = fs.Remove("chats/a.md")
	rs := h.backup(context.Background(), "/api/backup/restore", map[string]any{})
	if rs["ok"] != true {
		t.Fatalf("%v (wrote %s)", rs, wrote)
	}
	if _, ok := fs.Read("chats/a.md"); !ok {
		t.Fatal("not restored")
	}
}

type writeLink struct {
	fakeLink
	files map[string]string
}

func (w writeLink) Call(_ context.Context, name string, args map[string]any, _ string) CallResult {
	switch name {
	case "fs_write":
		w.files[str(args["path"])] = str(args["content"])
		return CallResult{OK: true, Text: "ok"}
	case "fs_list":
		var es []any
		for p := range w.files {
			es = append(es, map[string]any{"type": "file", "name": p[strings.LastIndex(p, "/")+1:]})
		}
		return CallResult{OK: true, Text: jsonString(map[string]any{"entries": es})}
	case "fs_read":
		return CallResult{OK: true, Text: w.files[str(args["path"])]}
	}
	return CallResult{}
}
