package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
)

// The tools of a real daemon, by name, with their arguments (generated from the daemon's own table, testdata/tools.json).
func realTools(t *testing.T) []ToolDef {
	t.Helper()
	b, err := os.ReadFile("testdata/tools.json")
	if err != nil {
		t.Fatal(err)
	}
	var l []ToolDef
	if err := json.Unmarshal(b, &l); err != nil {
		t.Fatal(err)
	}
	for _, m := range theTexts().RoutineTools {
		l = append(l, toolDefOf(m))
	}
	return append(l, zodToolDefs()...)
}

// What people really asked, with the tool that does it: it has to be among the choices, and the choices have to stay few.
func TestShortlistHoldsTheToolForTheJob(t *testing.T) {
	d := &Decider{isOwn: isZodTool}
	tools := realTools(t)
	for ask, want := range map[string]string{
		"list what i have here in this dir":                          "fs_list",
		"ok make a browser tool automation check .md file here":      "fs_write",
		"use browser and give cheapest fights to russia on feb 2027": "browser_open",
		"can you see my chrome tabs":                                 "browser_tabs",
		"play this tab":                                              "browser_activate",
		"i meant this a video, switch to that tab":                   "browser_activate",
		"now read old chats and rell me what you can fix now":        "chat_manage",
		"now read old msges from this chat ans tell me what you fix": "chat_manage",
		"connect to github mcp user terminal":                        "connectors_manage",
		"tell me what routines are in zod":                           "relay_list",
		"which relays are on":                                        "relay_list",
		"tell em what seetings i have, the settings":                 "zod_settings",
		"open linked in and tell me what needs my attention":         "browser_snapshot",
		"switch to the dark theme":                                   "theme_make",
		"run npm test in this folder":                                "shell_run",
		"take a screenshot of my desktop":                            "computer_screenshot",
		"what is the latest version of go":                           "web_search",
		"list all you tools":                                         "tools_search",
		"send an email to bob@example.com":                           "gmail_send",
		"rename all pdf files in the folder by date":                 "fs_move",
	} {
		got := d.shortlist(tools, ask, nil, shortN, nil)
		if len(got) > shortN {
			t.Errorf("%q: %d choices", ask, len(got))
		}
		var names []string
		for _, g := range got {
			names = append(names, g.Name)
		}
		if !contains(names, want) {
			t.Errorf("%q: no %s among %v", ask, want, names)
		}
	}
	// a short follow-up is understood from what was asked before
	st := DState{Objective: "fix it", Conversation: []Talk{{"user", "play the video in my tab"}, {"assistant", "It did not play."}}}
	var names []string
	for _, g := range d.shortlist(tools, said(st), nil, shortN, nil) {
		names = append(names, g.Name)
	}
	if !contains(names, "browser_activate") {
		t.Errorf("follow-up: %v", names)
	}
}

// agentLink is a daemon that answers from a table and records the calls.
type agentLink struct {
	fakeLink
	calls  *[]string
	answer func(name string, args map[string]any) CallResult
}

func (l agentLink) Call(_ context.Context, name string, a map[string]any, _ string) CallResult {
	if name == "browser_ultra_snapshot" {
		return l.answer(name, a)
	}
	b, _ := json.Marshal(a)
	*l.calls = append(*l.calls, name+" "+string(b))
	return l.answer(name, a)
}

// pickJev is a decision model that, like Jev, answers choices and yes/no but refuses to extract text. next gives the step for a state; pick the choice for an argument question.
func pickJev(next func(state string) string, pick func(arg string, crit map[string]any) string) func(int, map[string]any, string) map[string]any {
	return func(_ int, qs map[string]any, state string) map[string]any {
		a := map[string]any{}
		if q, ok := qs["next"]; ok {
			n := next(state)
			if _, there := asMap(asMap(q)["criteria"])[n]; !there {
				n = "finish"
			}
			a["next"] = map[string]any{"type": "choice", "choice": n, "probabilities": map[string]any{n: 0.9}}
			for k := range qs {
				if k == "needs_person" { // a model that would love to ask
					a[k] = map[string]any{"type": "noul", "noul": 0.95}
				}
			}
			return a
		}
		for k, q := range qs {
			c := pick(k, asMap(asMap(q)["criteria"]))
			a[k] = map[string]any{"type": "choice", "choice": c, "probabilities": map[string]any{c: 0.95}}
		}
		return a
	}
}

func agentRun(t *testing.T, s *scripted, set map[string]any, prompt string, answer func(string, map[string]any) CallResult) (calls []string, text string, h *Hub) {
	t.Helper()
	unsupportedMu.Lock()
	unsupported["jev-t"] = true
	unsupportedMu.Unlock()
	base := map[string]any{"yolo": true, "decisionModel": "jev-t"}
	for k, v := range set {
		base[k] = v
	}
	h, _, ev := harness(t, s, base)
	b, _ := os.ReadFile("testdata/tools.json")
	var l []ToolDef
	_ = json.Unmarshal(b, &l)
	h.o.Link = agentLink{fakeLink: fakeLink{tools: l}, calls: &calls, answer: answer}
	start(h, "a1", prompt)
	ev.waitDone(t)
	text, _ = replyText(h, "a1")
	return calls, text, h
}

// Looking needs one chat request: the words. Listing a folder used to need two.
func TestLookingCostsNoArgumentRequest(t *testing.T) {
	s := &scripted{
		chat: func(int, map[string]any) (string, []map[string]any) { return "Two files.", nil },
		decide: pickJev(func(st string) string {
			if strings.Contains(st, "fs_list {") {
				return "finish"
			}
			return "fs_list"
		}, func(string, map[string]any) string { return "(none of these)" }),
	}
	calls, text, _ := agentRun(t, s, map[string]any{"workFolder": "/home/x/Downloads"}, "list what i have here in this dir", func(string, map[string]any) CallResult { return CallResult{OK: true, Text: "a.txt b.txt"} })
	if text != "Two files." || s.chats != 1 || len(calls) != 1 || calls[0] != `fs_list {"path":"/home/x/Downloads"}` {
		t.Fatalf("%q, %d chat requests, %v", text, s.chats, calls)
	}
}

// Going to a tab is decided by the decision model alone, from the tabs just listed.
func TestATabIsChosenByTheDecisionModel(t *testing.T) {
	s := &scripted{
		chat: func(int, map[string]any) (string, []map[string]any) { return "There.", nil },
		decide: pickJev(func(st string) string {
			switch {
			case strings.Contains(st, "browser_activate {"):
				return "finish"
			case strings.Contains(st, "browser_tabs {"):
				return "browser_activate"
			}
			return "browser_tabs"
		}, func(arg string, crit map[string]any) string {
			for id, c := range crit {
				if strings.Contains(str(c), "Rain") {
					return id
				}
			}
			return "(none of these)"
		}),
	}
	calls, _, _ := agentRun(t, s, nil, "switch to the rain tab", func(name string, _ map[string]any) CallResult {
		if name == "browser_tabs" {
			return CallResult{OK: true, Text: `[{"id":133868874,"title":"Thunder","url":"https://a"},{"id":133868834,"title":"Rain","url":"https://b"}]`}
		}
		return CallResult{OK: true, Text: "ok"}
	})
	if s.chats != 1 || len(calls) != 2 || calls[1] != `browser_activate {"tabId":133868834}` {
		b, _ := json.Marshal(s.bodies)
		t.Fatalf("%d chat requests, %v\n%s", s.chats, calls, clipRunes(string(b), 6000))
	}
}

// In Auto mode the decision model is not even offered "ask", a missing detail is not a reason to stop, and the chat model is told so.
func TestAutoModeNeverAsks(t *testing.T) {
	s := &scripted{
		chat: func(_ int, b map[string]any) (string, []map[string]any) {
			if len(asList(b["tools"])) > 0 {
				return "", []map[string]any{{"name": "web_search", "arguments": `{"query":"flights Lahore Moscow February 2027","limit":null}`}}
			}
			return "From 410 dollars on 9 February.", nil
		},
		decide: pickJev(func(st string) string {
			if strings.Contains(st, "web_search {") {
				return "finish"
			}
			return "web_search"
		}, func(string, map[string]any) string { return "(none of these)" }),
	}
	calls, text, _ := agentRun(t, s, nil, "give cheapest flights to russia on feb 2027", func(string, map[string]any) CallResult { return CallResult{OK: true, Text: "410 USD"} })
	if len(calls) != 1 || !strings.Contains(calls[0], "February 2027") || strings.Contains(calls[0], "limit") || !strings.HasPrefix(text, "From 410") {
		t.Fatalf("%v %q", calls, text)
	}
	b, _ := json.Marshal(s.bodies)
	if !strings.Contains(string(b), "Auto mode is on") || !strings.Contains(string(b), "Now: ") {
		t.Fatal("the chat model was not told")
	}
	q := (&Decider{Th: defaultThresholds}).questions(nil, qflags{Auto: true})
	if _, ok := q["needs_person"]; ok || asMap(asMap(q["next"])["criteria"])["ask"] != nil {
		t.Fatal("Auto mode still offers to ask")
	}
	if q := (&Decider{Th: defaultThresholds}).questions(nil, qflags{}); q["needs_person"] == nil || asMap(asMap(q["next"])["criteria"])["ask"] == nil {
		t.Fatal("Ask mode lost its question")
	}
}

// Steps of earlier turns do not count as going in circles: a chat whose last four steps were the same used to answer every later message without doing anything.
func TestEarlierTurnsDoNotLockTheChat(t *testing.T) {
	s := &scripted{
		chat: func(int, map[string]any) (string, []map[string]any) { return "ok", nil },
		decide: pickJev(func(st string) string {
			var v struct{ History []Step }
			_ = json.Unmarshal([]byte(st), &v)
			if len(v.History) > 0 {
				return "finish"
			}
			return "browser_tabs"
		}, func(string, map[string]any) string { return "(none of these)" }),
	}
	var calls []string
	h, fs, ev := harness(t, s, map[string]any{"yolo": true, "decisionModel": "jev-t"})
	h.o.Link = agentLink{fakeLink: fakeLink{tools: []ToolDef{{Name: "browser_tabs", Parameters: map[string]any{}}}}, calls: &calls, answer: func(string, map[string]any) CallResult { return CallResult{OK: true, Text: "[]"} }}
	_ = fs.Write("journal/a1.md", strings.Repeat("2026-12-30T22:00:00 ok shell_run {} -> done\n", 6))
	start(h, "a1", "what tabs are open")
	ev.waitDone(t)
	if len(calls) != 1 {
		t.Fatalf("the chat is locked: %v", calls)
	}
}

// The same call with the same answer rests that tool, so the next choice is another one.
func TestARepeatedCallRestsItsTool(t *testing.T) {
	s := &scripted{
		chat: func(int, map[string]any) (string, []map[string]any) { return "done", nil },
		decide: pickJev(func(st string) string {
			if strings.Contains(st, "browser_snapshot {") {
				return "finish"
			}
			return "browser_tabs"
		}, func(string, map[string]any) string { return "(none of these)" }),
	}
	next := s.decide
	s.decide = func(n int, qs map[string]any, st string) map[string]any {
		if q, ok := qs["next"]; ok && asMap(asMap(q)["criteria"])["browser_tabs"] == nil {
			return map[string]any{"next": map[string]any{"type": "choice", "choice": "browser_snapshot", "probabilities": map[string]any{"browser_snapshot": 0.9}}}
		}
		return next(n, qs, st)
	}
	calls, _, _ := agentRun(t, s, nil, "look at my tab", func(string, map[string]any) CallResult { return CallResult{OK: true, Text: "[]"} })
	if len(calls) < 3 || !strings.HasPrefix(calls[0], "browser_tabs") || !strings.HasPrefix(calls[1], "browser_tabs") || !strings.HasPrefix(calls[2], "browser_snapshot") {
		t.Fatalf("%v", calls)
	}
}

func TestScriptFailed(t *testing.T) {
	for text, bad := range map[string]bool{
		`{"return":"no file written","steps":null,"stopped":false}`:                         true,
		`{"steps":[{"error":"no tool \"x\"","ok":false,"op":"x","step":1}],"stopped":true}`: true,
		`{"steps":[{"ok":true,"op":"browser_click","step":1}],"stopped":false}`:             false,
	} {
		if got := scriptFailed("run_script", text) != ""; got != bad {
			t.Errorf("%s: %v", text, got)
		}
	}
	if scriptFailed("fs_read", `{"steps":null}`) != "" {
		t.Error("only scripts are judged")
	}
}

// A long result is shown in part, kept whole, and shortened once newer ones are in.
func TestLongResultsStayOutOfTheContext(t *testing.T) {
	r := &run{replyState: &replyState{}}
	r.kept = newResults()
	var msgs []Message
	for i := 0; i < 4; i++ {
		id := fmt.Sprint("c", i)
		msgs = append(msgs, Message{"role": "tool", "tool_call_id": id, "content": r.keep(id, strings.Repeat("x", 20000)+"NEEDLE here")})
	}
	if n := len(str(msgs[3]["content"])); n > freshKeep+300 {
		t.Fatalf("%d characters shown", n)
	}
	r.ageResults(msgs)
	if a, b := len(str(msgs[0]["content"])), len(str(msgs[3]["content"])); a > oldKeep+300 || b < freshKeep {
		t.Fatalf("old %d, new %d", a, b)
	}
	if ok, s := r.resultRead(map[string]any{"id": "r1", "find": "needle"}); !ok || !strings.Contains(s, "NEEDLE") {
		t.Fatalf("%v %q", ok, s)
	}
	if ok, s := r.resultRead(map[string]any{"id": "r1", "offset": 19990.0}); !ok || !strings.HasSuffix(s, "NEEDLE here") {
		t.Fatalf("%v %q", ok, s)
	}
	r.keep("log", `{"content":"`+strings.Repeat(`line ok\n`, 2000)+`ERROR disk full\nline ok"}`)
	if ok, s := r.resultRead(map[string]any{"id": "r5", "find": "error"}); !ok || !strings.HasPrefix(s, "Found on 1 lines: ERROR disk full\n") {
		t.Fatalf("the line that was looked for comes first: %q", clipRunes(s, 200))
	}
	if s := str(flatten([]Message{{"role": "assistant", "tool_calls": []any{map[string]any{"function": map[string]any{"name": "fs_write", "arguments": strings.Repeat("y", 900)}}}}})[0]["content"]); !strings.Contains(s, "all 900 characters were sent") {
		t.Fatalf("a shortened call says so: %q", s)
	}
	if !contains(r.pinned, "result_read") {
		t.Fatal("result_read is not on offer")
	}
}

func TestReadingEarlierChats(t *testing.T) {
	h, _, _ := harness(t, &scripted{}, nil)
	for i, ask := range []string{"book the Lahore train", "fix the login page"} {
		_ = h.chats.save(&Run{ID: fmt.Sprint("n", i), Title: ask, Messages: []Message{{"mid": "u", "role": "user", "text": ask}, {"mid": "a", "role": "assistant", "text": "It is done: seat 12."}}})
	}
	r := newRun(h, context.Background(), "me", runExtra{})
	r.settings = h.Settings()
	if ok, s := h.chatManage(r, map[string]any{"op": "recent"}); !ok || !strings.Contains(s, "asked: book the Lahore train") || !strings.Contains(s, "seat 12") {
		t.Fatalf("%v %s", ok, s)
	}
	if ok, s := h.chatManage(r, map[string]any{"op": "read", "id": "n1"}); !ok || !strings.Contains(s, "user: fix the login page") {
		t.Fatalf("%v %s", ok, s)
	}
	if ok, s := h.searchChats("train lahore"); !ok || !strings.Contains(s, "n0") || strings.Contains(s, "n1 ") {
		t.Fatalf("%v %s", ok, s)
	}
}

// Seen with the real models: "find the error in big.log" opened guide.md, because the chat model was free to choose. The listed file the request names is read, with no model asked.
func TestTheNamedFileIsTheOneRead(t *testing.T) {
	s := &scripted{
		chat: func(int, map[string]any) (string, []map[string]any) { return "Disk full.", nil },
		decide: pickJev(func(st string) string {
			if strings.Contains(st, "fs_read {") {
				return "finish"
			}
			if strings.Contains(st, "fs_list {") {
				return "fs_read"
			}
			return "fs_list"
		}, func(string, map[string]any) string { return "(none of these)" }),
	}
	calls, _, _ := agentRun(t, s, nil, "find the error in Big.log and tell me what it says", func(name string, _ map[string]any) CallResult {
		if name == "fs_list" {
			return CallResult{OK: true, Text: `{"entries":[{"type":"file","path":"/w/guide.md"},{"type":"file","path":"/w/Big.log"},{"type":"dir","path":"/w/d"}]}`}
		}
		return CallResult{OK: true, Text: "ERROR disk full"}
	})
	if s.chats != 1 || len(calls) != 2 || calls[1] != `fs_read {"path":"/w/Big.log"}` {
		t.Fatalf("%d chat requests, %v", s.chats, calls)
	}
	if f := fileNamed("compare a.md and b.md", []string{"/w/a.md", "/w/b.md"}, nil); f != "" {
		t.Fatalf("two are named, %s was taken", f)
	}
	if f := fileNamed("compare a.md and b.md", []string{"/w/a.md", "/w/b.md"}, []Step{{Gist: `fs_read {"path":"/w/a.md"} -> ok: x`}}); f != "/w/b.md" {
		t.Fatalf("the second one: %q", f)
	}
	if f := fileNamed("open xa.md", []string{"/w/a.md"}, nil); f != "" {
		t.Fatal("part of a longer name")
	}
}

// Also seen: the decision model chose to finish while judging the job 26% done, and the file was never written. In Auto mode the next step is taken instead.
func TestAutoModeDoesNotEndHalfDone(t *testing.T) {
	wrote := false
	s := &scripted{}
	s.chat = func(_ int, b map[string]any) (string, []map[string]any) {
		if len(asList(b["tools"])) > 0 && !wrote {
			return "", []map[string]any{{"name": "fs_write", "arguments": `{"path":"/w/check.js","content":"1"}`}}
		}
		return "Written.", nil
	}
	pick := pickJev(func(st string) string {
		if strings.Contains(st, "fs_list {") {
			return "finish"
		}
		return "fs_list"
	}, func(string, map[string]any) string { return "(none of these)" })
	s.decide = func(n int, qs map[string]any, st string) map[string]any {
		a := pick(n, qs, st)
		if _, ok := qs["done"]; ok {
			v := 0.26
			if wrote {
				v = 0.97
			}
			a["done"] = map[string]any{"type": "noul", "noul": v}
		}
		return a
	}
	calls, text, _ := agentRun(t, s, nil, "make a check for the .md files here", func(name string, _ map[string]any) CallResult {
		wrote = wrote || name == "fs_write"
		return CallResult{OK: true, Text: "ok"}
	})
	if !wrote || text != "Written." || s.chats != 2 || len(calls) != 2 {
		t.Fatalf("%v %q, %d chat requests", calls, text, s.chats)
	}
}

// Seen with the real models: the prices were on the page, but the decision model was shown only the first characters of the answer, which are the fields, and went on for 35 steps.
func TestTheDecisionModelSeesWhatIsNewOnAPage(t *testing.T) {
	form := func(text string) string {
		b, _ := json.Marshal(map[string]any{"after": map[string]any{"title": "SkyFind", "url": "http://f", "text": text, "elements": []any{
			map[string]any{"ref": 1, "tag": "input", "type": "text", "label": "From", "value": "Lahore"},
			map[string]any{"ref": 3, "tag": "select", "label": "Month", "value": "February 2027"},
			map[string]any{"ref": 4, "tag": "button", "label": "Search flights"}, map[string]any{"ref": 5, "tag": "a", "label": "Help"}}}})
		return string(b)
	}
	saw := ""
	s := &scripted{
		chat: func(int, map[string]any) (string, []map[string]any) { return "flydubai, $412.", nil },
		decide: pickJev(func(st string) string {
			if strings.Contains(st, "New on the page: 11 Feb flydubai $412") {
				saw = st
				return "finish"
			}
			if strings.Contains(st, "browser_snapshot {") {
				return "browser_click"
			}
			return "browser_snapshot"
		}, func(_ string, crit map[string]any) string {
			for id, c := range crit {
				if c == "button: Search flights" {
					return id
				}
			}
			return "(none of these)"
		}),
	}
	calls, _, _ := agentRun(t, s, nil, "find the cheapest flight in feb on this page", func(name string, _ map[string]any) CallResult {
		if name == "browser_click" {
			return CallResult{OK: true, Text: form("Find a flight\n11 Feb flydubai $412")}
		}
		return CallResult{OK: true, Text: form("Find a flight")}
	})
	if saw == "" || len(calls) != 2 || calls[1] != `browser_click {"ref":4}` || s.chats != 1 {
		t.Fatalf("%v, %d chat requests", calls, s.chats)
	}
	if p := pageOf("browser_click", form("x"), nil); !contains(p.pageTools(), "browser_select") || !contains(p.pageTools(), "browser_fill") || !strings.Contains(p.says(), `Month (list) = "February 2027"`) {
		t.Fatal(p.says(), p.pageTools())
	}
}

// A page that no longer changes is not clicked for ever: after three such steps the chat model reads it and answers.
func TestAPageThatDoesNotMoveEndsTheClicking(t *testing.T) {
	s := &scripted{
		chat: func(_ int, b map[string]any) (string, []map[string]any) {
			if b["tool_choice"] != nil && str(asMap(asMap(b["tool_choice"])["function"])["name"]) == "browser_scroll" {
				return "", []map[string]any{{"name": "browser_scroll", "arguments": `{"direction":"down"}`}}
			}
			return "Nothing more on it.", nil
		},
		decide: pickJev(func(string) string { return "browser_snapshot" }, func(string, map[string]any) string { return "(none of these)" }),
	}
	n := 0
	calls, text, _ := agentRun(t, s, nil, "read this page", func(string, map[string]any) CallResult {
		n++
		return CallResult{OK: true, Text: fmt.Sprintf(`{"title":"T","url":"http://f","text":"same","at":%d}`, n)}
	})
	if len(calls) > 5 || !strings.Contains(text, "Nothing more") {
		t.Fatalf("%v %q", calls, text)
	}
}

func TestTypingNothingIsNotDone(t *testing.T) {
	r := &run{replyState: &replyState{}}
	r.tools = []ToolDef{{Name: "browser_type", Parameters: map[string]any{"required": []any{"text"}}}}
	if l := r.lacking("browser_type", map[string]any{"tabId": 1.0}); len(l) != 1 || l[0] != "text" {
		t.Fatal(l)
	}
	if l := r.lacking("browser_type", map[string]any{"text": ""}); len(l) != 0 {
		t.Fatal("clearing a field is allowed")
	}
}
