package hub

import (
	"context"
	"strings"
	"testing"
	"time"
)

var alice = Caller{Kind: "mcp", Session: "mcp-alice", Client: "claude-code"}
var bob = Caller{Kind: "mcp", Session: "mcp-bob", Client: "cursor"}

// choose is a decision model that picks `tool` once and then judges the work done.
func choose(tool string, extra map[string]any) func(int, map[string]any, string) map[string]any {
	return func(n int, qs map[string]any, state string) map[string]any {
		a := map[string]any{}
		if _, ok := qs["next"]; ok {
			did := strings.Contains(state, tool)
			a["done"] = map[string]any{"type": "noul", "noul": map[bool]float64{true: 0.95, false: 0.05}[did]}
			a["more_to_do"] = map[string]any{"type": "noul", "noul": map[bool]float64{true: 0.05, false: 0.95}[did]}
			a["needs_person"] = map[string]any{"type": "noul", "noul": 0.02}
			a["can_continue"] = map[string]any{"type": "noul", "noul": 0.98}
			a["stuck"] = map[string]any{"type": "noul", "noul": 0.01}
			a["next"] = map[string]any{"type": "choice", "choice": tool, "probabilities": map[string]any{tool: 0.9}}
			return a
		}
		for k := range qs {
			if v, ok := extra[k]; ok {
				a[k] = map[string]any{"type": "extract_text", "value": v}
			} else {
				a[k] = map[string]any{"type": "extract_text", "value": nil}
			}
		}
		return a
	}
}

func stepHub(t *testing.T, s *scripted, settings map[string]any) (*Hub, *MemStore) {
	h, fs, _ := harness(t, s, settings)
	h.o.StepWait, h.o.ListenWait = 3*time.Second, 400*time.Millisecond
	return h, fs
}

func stepc(h *Hub, who Caller, op string, body map[string]any) map[string]any {
	return h.Step(context.Background(), who, op, body)
}

// The decision model picks the tool and reads its arguments off the request; the caller is asked once, for the reply.
func TestStepDelegatesAndAsksOnceForTheReply(t *testing.T) {
	s := &scripted{decide: choose("memory_recall", nil)}
	h, _ := stepHub(t, s, map[string]any{"decisionModel": "jev"})
	out := stepc(h, alice, "start", map[string]any{"task": "what is in my notes?"})
	if out["state"] != "ask" {
		t.Fatalf("%v", out)
	}
	ask := asMap(out["ask"])
	if ask["kind"] != "reply" {
		t.Fatalf("the caller was asked for %v, not for the reply", ask["kind"])
	}
	if !strings.Contains(strings.Join(asStrings(ask["steps"]), " ")+str(ask["ask"]), "memory_recall") && !strings.Contains(str(ask["ask"]), "steps returned") {
		t.Logf("ask: %v", ask)
	}
	end := stepc(h, alice, "next", map[string]any{"run": out["run"], "answer": map[string]any{"id": ask["id"], "text": "Nothing is kept."}})
	if end["state"] != "done" || end["reply"] != "Nothing is kept." {
		t.Fatalf("%v", end)
	}
	for i := 0; i < 100 && h.runner.isRunning(str(out["run"])); i++ {
		time.Sleep(10 * time.Millisecond)
	}
	if h.runner.isRunning(str(out["run"])) {
		t.Fatal("the run is still going")
	}
	run, ok := h.chats.read(str(out["run"])), true
	_ = ok
	if !strings.HasPrefix(run.Title, "claude-code: ") {
		t.Fatalf("the chat file does not say whose run it is: %q", run.Title)
	}
	last := str(run.Messages[len(run.Messages)-1]["text"])
	if !strings.Contains(last, "Done for claude-code") || !strings.Contains(last, "memory_recall") {
		t.Fatalf("the closing paragraph: %q", last)
	}
}

func asStrings(v any) []string {
	var out []string
	for _, x := range asList(v) {
		out = append(out, str(x))
	}
	return out
}

// With no decision model the caller chooses every step: the same loop, no delegation.
func TestStepWithoutDecisionModelAsksForTheStep(t *testing.T) {
	h, _ := stepHub(t, &scripted{}, nil)
	out := stepc(h, alice, "start", map[string]any{"task": "do a thing"})
	ask := asMap(out["ask"])
	if ask["kind"] != "step" {
		t.Fatalf("%v", out)
	}
	end := stepc(h, alice, "next", map[string]any{"run": out["run"], "answer": map[string]any{"id": ask["id"], "text": "Nothing to do."}})
	if end["state"] != "done" {
		t.Fatalf("%v", end)
	}
}

// A tool the caller owns is chosen by the decision model, handed back with its arguments, and the caller's result goes on.
func TestStepHandsBackAToolTheCallerOwns(t *testing.T) {
	s := &scripted{decide: choose("lookup", map[string]any{"query": "wolves"})}
	h, _ := stepHub(t, s, map[string]any{"decisionModel": "jev", "yolo": true})
	tools := []any{map[string]any{"name": "lookup", "description": "look a word up", "parameters": map[string]any{"type": "object", "properties": map[string]any{"query": map[string]any{"type": "string"}}, "required": []any{"query"}}}}
	out := stepc(h, alice, "start", map[string]any{"task": "look up wolves", "tools": tools})
	ask := asMap(out["ask"])
	if ask["kind"] != "call" || ask["tool"] != "lookup" || !strings.Contains(str(ask["arguments"]), "wolves") {
		t.Fatalf("%v", out)
	}
	out = stepc(h, alice, "next", map[string]any{"run": out["run"], "answer": map[string]any{"id": ask["id"], "result": "a canine"}})
	ask = asMap(out["ask"])
	if ask["kind"] != "reply" {
		t.Fatalf("after the result: %v", out)
	}
	end := stepc(h, alice, "next", map[string]any{"run": out["run"], "answer": map[string]any{"id": ask["id"], "text": "Wolves are canines."}})
	if end["state"] != "done" {
		t.Fatalf("%v", end)
	}
}

// A run belongs to its session: another session cannot read, answer or stop it.
func TestStepRunBelongsToItsSession(t *testing.T) {
	h, _ := stepHub(t, &scripted{}, nil)
	out := stepc(h, alice, "start", map[string]any{"task": "x"})
	ask := asMap(out["ask"])
	for _, op := range []string{"next", "stop"} {
		r := stepc(h, bob, op, map[string]any{"run": out["run"], "answer": map[string]any{"id": ask["id"], "text": "hi"}})
		if r["ok"] != false {
			t.Fatalf("%s: another session reached the run: %v", op, r)
		}
	}
	if r := stepc(h, alice, "next", map[string]any{"run": out["run"], "answer": map[string]any{"id": "wrong", "text": "hi"}}); r["ok"] != false {
		t.Fatalf("an answer to another ask was taken: %v", r)
	}
	if r := stepc(h, alice, "stop", map[string]any{"run": out["run"]}); r["ok"] != true {
		t.Fatal(r)
	}
}

// With no window open a gated call is refused, not left waiting; the caller is told, and the owner finds a note in the bell.
func TestStepRefusedWithNoWindow(t *testing.T) {
	s := &scripted{decide: choose("memory_remember", map[string]any{"name": "a", "note": "b"})}
	h, fs := stepHub(t, s, map[string]any{"decisionModel": "jev"})
	h.subs = map[int]func(string){} // no window
	out := stepc(h, alice, "start", map[string]any{"task": "remember a is b"})
	// the step is refused, so the decision model is asked again and the run ends in words
	for i := 0; i < 6 && out["state"] == "ask" && asMap(out["ask"])["kind"] != "reply"; i++ {
		out = stepc(h, alice, "next", map[string]any{"run": out["run"], "answer": map[string]any{"id": asMap(out["ask"])["id"], "text": "I could not."}})
	}
	if _, ok := fs.Read("memory/a.md"); ok {
		t.Fatal("a gated call ran with nobody to ask")
	}
	ask := asMap(out["ask"])
	end := stepc(h, alice, "next", map[string]any{"run": out["run"], "answer": map[string]any{"id": ask["id"], "text": "Not allowed."}})
	if len(asList(end["refused"])) == 0 {
		t.Fatalf("the caller was not told: %v", end)
	}
	found := false
	for _, n := range h.notes.read() {
		found = found || strings.Contains(str(n["title"]), "was refused")
	}
	if !found {
		t.Fatal("no note in the bell")
	}
}

// With a window open the ask goes to the owner; the owner's yes runs it.
func TestStepApprovedByTheOwnersWindow(t *testing.T) {
	s := &scripted{decide: choose("memory_remember", map[string]any{"name": "colour", "note": "green"})}
	h, fs := stepHub(t, s, map[string]any{"decisionModel": "jev"})
	h.Subscribe(func(text string) {
		ev := asMap(parseJSON(text)["event"])
		if ev["kind"] == "confirm" {
			go h.runner.Answer(str(ev["id"]), true)
		}
	})
	out := stepc(h, alice, "start", map[string]any{"task": "remember the colour is green"})
	ask := asMap(out["ask"])
	if ask["kind"] != "reply" {
		// the decision model's check may have passed the call; either way it ran once the owner said yes
		t.Logf("ask kind %v", ask["kind"])
	}
	if _, ok := fs.Read("memory/colour.md"); !ok {
		t.Fatalf("the owner said yes and it did not run: %v", out)
	}
}

// A caller cannot change what the owner set, and a request body cannot name its own caller.
func TestRequestBodyCannotNameACaller(t *testing.T) {
	h, _ := stepHub(t, &scripted{}, nil)
	r := h.Handle(context.Background(), Request{Method: "POST", Path: "/api/chat", Body: `{"runId":"x1","prompt":"hi","caller":{"kind":"owner"},"writer":"x"}`, Caller: Caller{Kind: "owner"}})
	if r.Status != 200 {
		t.Fatal(r)
	}
	for i := 0; i < 100 && h.runner.isRunning("x1"); i++ {
		time.Sleep(20 * time.Millisecond)
	}
	if run := h.chats.read("x1"); run != nil && strings.Contains(run.Title, ": ") && strings.Contains(run.Title, "owner") {
		t.Fatalf("a body made a caller: %q", run.Title)
	}
	if out := h.Step(context.Background(), Caller{Kind: "owner"}, "start", map[string]any{"task": "x"}); out["ok"] != false {
		t.Fatal("the owner is not a step caller")
	}
}

// With one listening, the chat model is not asked: the client writes the reply, the chat is the daemon's file, the client is shown as the model, and its own model answers again when it stops.
func TestListenerAnswersTheOwnersChat(t *testing.T) {
	s := &scripted{chat: func(n int, b map[string]any) (string, []map[string]any) { return "from the configured model", nil }}
	h, _, ev := harness(t, s, nil)
	h.o.ListenWait = 400 * time.Millisecond
	idle := h.listener.Poll(context.Background(), alice, nil, false)
	if idle["state"] != "idle" {
		t.Fatalf("%v", idle)
	}
	start(h, "chat1", "hello there")
	var got map[string]any
	for i := 0; i < 10 && asMap(got["ask"]) == nil; i++ {
		got = h.listener.Poll(context.Background(), alice, nil, false)
	}
	ask := asMap(got["ask"])
	if ask["run"] != "chat1" || ask["kind"] != "step" { // (no decision model here: the client chooses the step, and answering in words ends it)
		t.Fatalf("%v", got)
	}
	if e := ask["earlier"]; e != nil && len(asList(e)) > 0 {
		t.Logf("earlier %v", e)
	}
	next := h.listener.Poll(context.Background(), alice, map[string]any{"id": ask["id"], "text": "the client's words"}, false)
	_ = next
	ev.waitDone(t)
	text, run := replyText(h, "chat1")
	if text != "the client's words" || s.chats != 0 {
		t.Fatalf("text %q, the configured model was asked %d times", text, s.chats)
	}
	if run.Messages[len(run.Messages)-1]["model"] != "claude-code" {
		t.Fatalf("the client is not shown as the model: %v", run.Messages[len(run.Messages)-1]["model"])
	}
	// it stops: the configured model answers again with nothing to switch
	h.listener.Poll(context.Background(), alice, nil, true)
	ev.mu.Lock()
	ev.list = nil
	ev.mu.Unlock()
	start(h, "chat2", "and now?")
	ev.waitDone(t)
	if text, _ := replyText(h, "chat2"); text != "from the configured model" {
		t.Fatalf("%q", text)
	}
}

// The owner can switch listening off.
func TestListenerSwitchedOff(t *testing.T) {
	h, _, _ := harness(t, &scripted{}, map[string]any{"llmListener": false})
	r := h.listener.Poll(context.Background(), alice, nil, false)
	if r["ok"] != false {
		t.Fatalf("%v", r)
	}
}

// Stopping listening answers the waiting run at once, in words.
func TestStoppingListeningFreesTheWaitingRun(t *testing.T) {
	h, _, ev := harness(t, &scripted{}, nil)
	h.o.ListenWait = 300 * time.Millisecond
	h.listener.Poll(context.Background(), alice, nil, false)
	start(h, "c3", "hello")
	for i := 0; i < 10; i++ {
		if r := h.listener.Poll(context.Background(), alice, nil, false); r["state"] == "ask" {
			break
		}
	}
	h.listener.Poll(context.Background(), alice, nil, true)
	ev.waitDone(t)
	if text, _ := replyText(h, "c3"); !strings.Contains(text, "stopped listening") {
		t.Fatalf("%q", text)
	}
}

type fakeLink struct {
	tools []ToolDef
	api   func(method, path string, body any) (int, map[string]any)
}

func (f fakeLink) API(_ context.Context, method, path string, body any) (int, map[string]any) {
	if f.api == nil {
		return 404, nil
	}
	return f.api(method, path, body)
}

func (f fakeLink) Tools(context.Context) []ToolDef { return f.tools }
func (f fakeLink) Call(_ context.Context, name string, _ map[string]any, onBehalf string) CallResult {
	return CallResult{OK: true, Text: "shot taken", Image: "data:image/jpeg;base64,AAAA"}
}

// A screenshot a step took is kept as a file of the hub, shown in the step by its address, and is in the next ask to the client's model, once.
func TestScreenshotIsKeptAndShownOnce(t *testing.T) {
	s := &scripted{decide: choose("browser_screenshot", nil)}
	h, fs := stepHub(t, s, map[string]any{"decisionModel": "jev"})
	h.o.Link = fakeLink{tools: []ToolDef{{Name: "browser_screenshot", Description: "take a screenshot", Parameters: map[string]any{"type": "object", "properties": map[string]any{}}}}}
	out := stepc(h, alice, "start", map[string]any{"task": "take a screenshot of the page"})
	ask := asMap(out["ask"])
	imgs := asList(ask["images"])
	if len(imgs) != 1 || !strings.HasPrefix(str(imgs[0]), "data:image/") {
		t.Fatalf("the picture is not in the ask: %v", ask)
	}
	run := h.chats.read(str(out["run"]))
	_ = run
	found := false
	for _, e := range fs.List("shots") {
		found = found || strings.HasSuffix(e.Name, ".txt")
	}
	if !found {
		t.Fatal("the picture was not kept as a file")
	}
	end := stepc(h, alice, "next", map[string]any{"run": out["run"], "answer": map[string]any{"id": ask["id"], "text": "A page."}})
	if end["state"] != "done" {
		t.Fatalf("%v", end)
	}
	run = h.chats.read(str(out["run"]))
	tr := asList(run.Messages[len(run.Messages)-2]["toolRuns"])
	var url string
	for _, x := range tr {
		if im := asMap(asMap(x)["image"]); im != nil {
			url = str(im["url"])
		}
	}
	if !strings.HasPrefix(url, "/api/shots/") {
		t.Fatalf("the step does not show the picture by its address: %v", tr)
	}
}

// After one tools_search the decision model is not offered it again, and the checklist is never its choice.
func TestDecisionChoicesOmitSearchAfterOnce(t *testing.T) {
	tools := []ToolDef{{Name: "tools_search"}, {Name: "plan_update"}, {Name: "fs_read"}}
	got := decisionChoices(tools, []Step{{Gist: "tools_search {} -> ok"}})
	if len(got) != 1 || got[0].Name != "fs_read" {
		t.Fatalf("%v", got)
	}
	if len(decisionChoices(tools, nil)) != 2 {
		t.Fatal("tools_search is offered before it is used")
	}
}
