package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// scripted is a model provider and a decision model in one: the chat model's answers come from `chat`, the decision model's from `decide`. It records what it was asked.
type scripted struct {
	mu      sync.Mutex
	chat    func(n int, body map[string]any) (text string, calls []map[string]any)
	decide  func(n int, questions map[string]any, state string) map[string]any
	chats   int
	decides int
	bodies  []map[string]any
	dstates []string
}

func (s *scripted) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	var body map[string]any
	_ = json.Unmarshal(b, &body)
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case strings.HasSuffix(r.URL.Path, "/decisions"):
		s.decides++
		st, _ := body["state"].(string)
		s.dstates = append(s.dstates, st)
		_ = json.NewEncoder(w).Encode(map[string]any{"answers": s.decide(s.decides, asMap(body["questions"]), st)})
	case strings.HasSuffix(r.URL.Path, "/chat/completions"):
		s.chats++
		s.bodies = append(s.bodies, body)
		text, calls := "(no script)", []map[string]any(nil)
		if s.chat != nil {
			text, calls = s.chat(s.chats, body)
		}
		if body["stream"] == false { // a plain answer (a summary, a label, a consulted step)
			_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": text}}}})
			return
		}
		w.Header().Set("content-type", "text/event-stream")
		if text != "" {
			c, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"content": text}}}})
			fmt.Fprintf(w, "data: %s\n\n", c)
		}
		for i, tc := range calls {
			c, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"tool_calls": []any{map[string]any{"index": i, "id": fmt.Sprint("c", i), "function": tc}}}}}})
			fmt.Fprintf(w, "data: %s\n\n", c)
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	default:
		http.NotFound(w, r)
	}
}

func harness(t *testing.T, s *scripted, settings map[string]any) (*Hub, *MemStore, *events) {
	t.Helper()
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	fs := NewMemStore()
	base := map[string]any{"llmBaseUrl": srv.URL, "llmModel": "chat-m"}
	for k, v := range settings {
		base[k] = v
	}
	if v, ok := base["decisionModel"]; ok && v != "" {
		base["decisionBaseUrl"] = srv.URL
	}
	sb, _ := json.Marshal(base)
	_ = fs.Write("workspace/settings.json", string(sb))
	h := New(Options{Files: fs, Secrets: NewMemSecrets(), ApprovalWait: 5 * time.Second})
	ev := &events{}
	h.Subscribe(ev.add)
	return h, fs, ev
}

type events struct {
	mu   sync.Mutex
	list []map[string]any
	auto func(ev map[string]any)
}

func (e *events) add(s string) {
	var m map[string]any
	_ = json.Unmarshal([]byte(s), &m)
	ev := asMap(m["event"])
	e.mu.Lock()
	e.list = append(e.list, ev)
	f := e.auto
	e.mu.Unlock()
	if f != nil {
		go f(ev)
	}
}

func (e *events) kinds() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	var k []string
	for _, ev := range e.list {
		k = append(k, str(ev["kind"]))
	}
	return k
}

func (e *events) waitDone(t *testing.T) {
	t.Helper()
	for i := 0; i < 400; i++ {
		if contains(e.kinds(), "done") {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("the run did not finish: %v", e.kinds())
}

func start(h *Hub, id, prompt string) {
	h.Handle(context.Background(), Request{Method: "POST", Path: "/api/chat", Body: fmt.Sprintf(`{"runId":%q,"prompt":%q}`, id, prompt), Caller: Caller{Kind: "owner"}})
}

func replyText(h *Hub, id string) (string, *Run) {
	r := h.chats.read(id)
	for i := len(r.Messages) - 1; i >= 0; i-- {
		if r.Messages[i]["role"] == "assistant" {
			return str(r.Messages[i]["text"]), r
		}
	}
	return "", r
}

// With no decision model the chat model chooses the steps itself; a call that changes something asks the person first, and a no is respected.
func TestPlainLoopAsksBeforeAChange(t *testing.T) {
	s := &scripted{chat: func(n int, body map[string]any) (string, []map[string]any) {
		if n == 1 {
			return "", []map[string]any{{"name": "memory_remember", "arguments": `{"name":"colour","note":"likes green"}`}}
		}
		return "I could not keep that.", nil
	}}
	h, fs, ev := harness(t, s, nil)
	asked := false
	ev.auto = func(e map[string]any) {
		if e["kind"] == "confirm" {
			asked = true
			h.runner.Answer(str(e["id"]), false)
		}
	}
	start(h, "c1", "remember that I like green")
	ev.waitDone(t)
	if !asked {
		t.Fatal("a change was not asked about")
	}
	if _, ok := fs.Read("memory/colour.md"); ok {
		t.Fatal("it ran after a no")
	}
	text, run := replyText(h, "c1")
	if !strings.Contains(text, "could not keep") {
		t.Fatalf("reply: %q", text)
	}
	tr := asList(run.Messages[len(run.Messages)-1]["toolRuns"])
	if len(tr) < 2 || asMap(tr[len(tr)-1])["status"] != "error" && asMap(tr[len(tr)-2])["status"] != "error" {
		t.Fatalf("the refused call is not on the record: %v", tr)
	}
}

// Auto mode runs without asking, on purpose.
func TestAutoModeRunsWithoutAsking(t *testing.T) {
	s := &scripted{chat: func(n int, body map[string]any) (string, []map[string]any) {
		if n == 1 {
			return "", []map[string]any{{"name": "memory_remember", "arguments": `{"name":"colour","note":"likes green"}`}}
		}
		return "Kept.", nil
	}}
	h, fs, ev := harness(t, s, map[string]any{"yolo": true})
	start(h, "c1", "remember that I like green")
	ev.waitDone(t)
	if contains(ev.kinds(), "confirm") {
		t.Fatal("Auto mode asked")
	}
	if _, ok := fs.Read("memory/colour.md"); !ok {
		t.Fatal("the note was not kept")
	}
}

// With a decision model: it chooses the step, reads the arguments off the request, and the chat model writes only the words. The tool search is offered once.
func TestDecisionLoopDelegatesTheSteps(t *testing.T) {
	s := &scripted{
		chat: func(n int, body map[string]any) (string, []map[string]any) {
			return "Nothing has been kept yet.", nil
		},
		decide: func(n int, qs map[string]any, state string) map[string]any {
			a := map[string]any{}
			if _, ok := qs["next"]; ok {
				did := strings.Contains(state, "memory_recall")
				a["done"] = map[string]any{"type": "noul", "noul": map[bool]float64{true: 0.95, false: 0.05}[did]}
				a["more_to_do"] = map[string]any{"type": "noul", "noul": map[bool]float64{true: 0.05, false: 0.95}[did]}
				a["needs_person"] = map[string]any{"type": "noul", "noul": 0.02}
				a["can_continue"] = map[string]any{"type": "noul", "noul": 0.98}
				a["stuck"] = map[string]any{"type": "noul", "noul": 0.01}
				a["next"] = map[string]any{"type": "choice", "choice": "memory_recall", "probabilities": map[string]any{"memory_recall": 0.9, "answer": 0.05}}
				return a
			}
			for k := range qs { // an argument question: the request names none
				a[k] = map[string]any{"type": "extract_text", "value": nil}
			}
			return a
		},
	}
	h, _, ev := harness(t, s, map[string]any{"decisionModel": "jev"})
	start(h, "c2", "what have you kept in memory?")
	ev.waitDone(t)
	text, run := replyText(h, "c2")
	if !strings.Contains(text, "Nothing has been kept") {
		t.Fatalf("reply %q events %v", text, ev.kinds())
	}
	// one chat request for the words; the step itself was the decision model's
	if s.chats != 1 {
		t.Fatalf("the chat model was asked %d times; the decision model should have chosen the step", s.chats)
	}
	var called bool
	for _, tr := range asList(run.Messages[len(run.Messages)-1]["toolRuns"]) {
		if asMap(tr)["name"] == "memory_recall" {
			called = true
			if asMap(asMap(tr)["by"])["chose"] != "jev" {
				t.Fatalf("who chose the step is not recorded: %v", tr)
			}
		}
	}
	if !called {
		t.Fatal("the chosen tool did not run")
	}
}

// A secret file always asks, before any model, but not in Auto mode (that is the owner's choice).
func TestRuleFlagWinsExceptInAuto(t *testing.T) {
	if ruleFlag("fs_read", map[string]any{"path": "/home/x/.ssh/id_rsa"}) == "" {
		t.Fatal("a key file was not flagged")
	}
	if ruleFlag("shell_run", map[string]any{"command": "rm -rf /"}) == "" {
		t.Fatal("rm -rf / was not flagged")
	}
	if ruleFlag("fs_read", map[string]any{"path": "/home/x/notes.txt"}) != "" {
		t.Fatal("a plain file was flagged")
	}
}

func TestScopeRefusesOutsideTheFolder(t *testing.T) {
	if _, bad := scopeCall("fs_read", map[string]any{"path": "../secret"}, "/work/proj"); bad == "" {
		t.Fatal("a path outside the folder was allowed")
	}
	a, bad := scopeCall("fs_read", map[string]any{"path": "src/a.go"}, "/work/proj")
	if bad != "" || a["path"] != "/work/proj/src/a.go" {
		t.Fatalf("%v %v", a, bad)
	}
}

func TestNamedThingsAndRepeats(t *testing.T) {
	got := namedThings(`open https://example.com/a, read ~/notes/todo.md and "the plan"`)
	if len(got) != 3 {
		t.Fatalf("%v", got)
	}
	if left := notYetUsed("read ~/notes/todo.md", []Step{{Gist: "fs_read ~/notes/todo.md -> ok"}}); len(left) != 0 {
		t.Fatalf("%v", left)
	}
}

func parseJSON(s string) map[string]any {
	var m map[string]any
	_ = json.Unmarshal([]byte(s), &m)
	return m
}

type nopCloser struct{ *strings.Reader }

func (nopCloser) Close() error { return nil }

func ioNop(s string) io.ReadCloser { return nopCloser{strings.NewReader(s)} }
