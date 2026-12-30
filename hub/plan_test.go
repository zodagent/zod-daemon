package hub

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func yn(v float64) map[string]any { return map[string]any{"type": "noul", "noul": v} }

// A long job is split into parts by the decision model, the independent parts run, what was asked for is checked, and the plan that worked is kept for the same job.
func TestPlanSplitsRunsAndRemembers(t *testing.T) {
	var parts atomic.Int32
	job := "Please do all of this for me today: look through my earlier chats for anything about the deploy day, and also read back every note you have kept about my coffee order, then tell me what you found in both places, and keep going until each of the two things is clearly covered in your answer to me. " + strings.Repeat("Take care over it. ", 3)
	s := &scripted{
		chat: func(n int, b map[string]any) (string, []map[string]any) { return "found it", nil },
		decide: func(n int, qs map[string]any, state string) map[string]any {
			a := map[string]any{}
			if _, ok := qs["next"]; !ok { // a closed yes/no question about the plan
				for k := range qs {
					switch {
					case k == "n"+indexOfTool("memory_recall"), k == "n"+indexOfTool("chats_search"):
						a[k] = yn(0.9)
					case strings.HasPrefix(k, "n"), strings.HasPrefix(k, "d"), strings.HasPrefix(k, "a"), strings.HasPrefix(k, "r"):
						a[k] = yn(0.05)
					default: // covered, together, met, same job
						a[k] = yn(0.95)
					}
				}
				return a
			}
			inPart := strings.Contains(state, "Part of a bigger job")
			pick := "answer"
			if !inPart && !strings.Contains(state, "The parts of the job") && !strings.Contains(state, "part 1") && qs["next"].(map[string]any)["criteria"].(map[string]any)["plan"] != nil {
				pick = "plan"
			}
			if inPart {
				parts.Add(1)
			}
			a["next"] = map[string]any{"type": "choice", "choice": pick, "probabilities": map[string]any{pick: 0.9}}
			a["done"] = yn(0.05)
			a["needs_person"], a["stuck"] = yn(0.01), yn(0.01)
			return a
		},
	}
	h, fs, ev := harness(t, s, map[string]any{"decisionModel": "jev"})
	start(h, "p1", job)
	ev.waitDone(t)
	if parts.Load() < 2 {
		t.Fatalf("the parts did not run (%d decisions inside parts): %v", parts.Load(), ev.kinds())
	}
	if len(h.savedPlans()) != 1 {
		t.Fatalf("a plan that worked was not kept: %v", fs.List("plans"))
	}
	run := h.chats.read("p1")
	last := run.Messages[len(run.Messages)-1]
	if last["plan"] == nil {
		t.Fatalf("the checklist is not saved with the reply: %v", last)
	}
	var rows []string
	for _, tr := range asList(last["toolRuns"]) {
		rows = append(rows, str(asMap(asMap(tr)["args"])["decision"]))
	}
	joined := strings.Join(rows, "\n")
	if !strings.Contains(joined, "Split into 2 parts") || !strings.Contains(joined, "together") {
		t.Fatalf("the split is not shown:\n%s", joined)
	}
	// the same job again uses the plan that worked, and writes none
	ev.mu.Lock()
	ev.list = nil
	ev.mu.Unlock()
	start(h, "p2", job)
	ev.waitDone(t)
	run2 := h.chats.read("p2")
	var again []string
	for _, tr := range asList(run2.Messages[len(run2.Messages)-1]["toolRuns"]) {
		again = append(again, str(asMap(asMap(tr)["args"])["decision"]))
	}
	if !strings.Contains(strings.Join(again, "\n"), "Same job as before") {
		t.Fatalf("the saved plan was not used:\n%s", strings.Join(again, "\n"))
	}
}

func indexOfTool(name string) string {
	for i, t := range (&run{}).zodToolsForTest() {
		if t.Name == name {
			return itoa(i)
		}
	}
	return "-1"
}

func itoa(i int) string {
	return strings.TrimSpace(strings.Repeat(" ", 0) + string(rune('0'+i/10)) + string(rune('0'+i%10)))
}

func TestParsePlanAndSchedule(t *testing.T) {
	nodes, checks := parsePlan(`here: {"parts":[{"task":"a","after":[]},{"task":"b","after":[0]},{"task":"c","after":[1,2]}],"checks":["x","y"]}`)
	if len(nodes) != 3 || len(checks) != 2 || len(nodes[2].After) != 1 { // a part cannot wait for itself
		t.Fatalf("%v %v", nodes, checks)
	}
	if n, _ := parsePlan(`["only one"]`); n != nil {
		t.Fatal("one part is not a plan")
	}
	// order: b waits for a; c waits for b; a cycle is broken
	var order []string
	schedule(nodes, func(n *planNode, i int) (bool, string) { order = append(order, n.Task); return true, "ok" }, nil, nil, nil)
	if strings.Join(order, "") != "abc" {
		t.Fatalf("%v", order)
	}
	cyc := []*planNode{{Task: "x", After: []int{1}, State: "pending"}, {Task: "y", After: []int{0}, State: "pending"}}
	broke := false
	schedule(cyc, func(n *planNode, i int) (bool, string) { return true, "ok" }, nil, func(*planNode) { broke = true }, nil)
	if !broke || cyc[0].State != "done" {
		t.Fatal("a cycle was not broken")
	}
	// a failed dependency skips what needs it
	fail := []*planNode{{Task: "a", State: "pending"}, {Task: "b", After: []int{0}, State: "pending"}}
	schedule(fail, func(n *planNode, i int) (bool, string) { return false, "boom" }, nil, nil, nil)
	if fail[1].State != "skipped" {
		t.Fatalf("%v", fail[1].State)
	}
}

func TestChecklistReducer(t *testing.T) {
	l, said, bad := reducePlan(nil, map[string]any{"op": "set", "steps": "1. map the repo\n- audit\nverify"})
	if bad != "" || len(l.Steps) != 3 || l.Steps[0].State != "doing" || l.Steps[0].Text != "map the repo" {
		t.Fatalf("%v %s %s", l, said, bad)
	}
	l, said, _ = reducePlan(l, map[string]any{"op": "done", "step": 1.0})
	if l.Steps[0].State != "done" || l.Steps[1].State != "doing" || !strings.Contains(said, "1 of 3 done") {
		t.Fatalf("%v %s", l, said)
	}
	l, _, _ = reducePlan(l, map[string]any{"op": "skip", "step": 2.0})
	l, said, _ = reducePlan(l, map[string]any{"op": "done", "step": 3.0})
	if l.active() || !strings.Contains(said, "all 3 steps are finished") {
		t.Fatalf("%v %s", l, said)
	}
	if _, _, bad := reducePlan(l, map[string]any{"op": "done", "step": 9.0}); bad == "" {
		t.Fatal("a step that is not there was marked")
	}
	if l.note() == "" {
		t.Fatal("no note for the decision model")
	}
}

// A background agent runs in a chat of its own, only looks, and its answer is read later; at most three at once.
func TestBackgroundAgentsOnlyLook(t *testing.T) {
	s := &scripted{chat: func(n int, b map[string]any) (string, []map[string]any) {
		if n == 1 {
			return "", []map[string]any{{"name": "memory_remember", "arguments": `{"name":"x","note":"y"}`}} // it tries to change something
		}
		return "I looked: nothing found.", nil
	}}
	h, fs, _ := harness(t, s, map[string]any{"yolo": true})
	r := newRun(h, context.Background(), "main", runExtra{})
	r.settings = h.Settings()
	ok, said := h.agents.spawn("find the deploy day", "", nil, r.settings)
	if !ok || !strings.HasPrefix(said, "started agent-") {
		t.Fatal(said)
	}
	id := strings.Fields(strings.TrimPrefix(said, "started "))[0]
	id = strings.TrimSuffix(id, ".")
	var res string
	for i := 0; i < 200; i++ {
		if ok, res = h.agents.result(id); ok && !strings.Contains(res, "still working") {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !strings.Contains(res, "I looked") {
		t.Fatalf("result %q", res)
	}
	if _, kept := fs.Read("memory/x.md"); kept {
		t.Fatal("a background agent changed something")
	}
	if l := h.agents.list(); len(l) != 1 || l[0]["state"] != "done" {
		t.Fatalf("%v", l)
	}
	if ok, _ := h.agents.spawn("x", "", nil, map[string]any{"subAgent": true}); ok {
		t.Fatal("an agent started another")
	}
}

// Components made from words: the decision model decides the structure, the words are the person's own.
func TestUIFormFromWords(t *testing.T) {
	s := &scripted{decide: func(n int, qs map[string]any, state string) map[string]any {
		a := map[string]any{}
		if _, ok := qs["kind"]; ok {
			a["kind"] = map[string]any{"type": "choice", "choice": "form"}
			for k := range qs {
				if strings.HasPrefix(k, "j") {
					a[k] = yn(0.1)
				}
			}
			return a
		}
		for k := range qs { // the kind of answer each question takes: name text, age number, theme a pick
			typ := map[string]string{"t1": "text", "t2": "number", "t3": "choice"}[k]
			a[k] = map[string]any{"type": "choice", "choice": typ}
		}
		return a
	}}
	h, _, _ := harness(t, s, map[string]any{"decisionModel": "jev", "decisionApi": "decisions"})
	r := h.Handle(context.Background(), Request{Method: "GET", Path: "/api/ui", Search: "?words=ask+me+my+name,+my+age,+my+theme+dark+or+light"})
	m := r.JSON.(map[string]any)
	if m["ok"] != true {
		t.Fatalf("%v", m)
	}
	spec := m["spec"].(map[string]any)
	fields := spec["fields"].([]any)
	if spec["kind"] != "form" || len(fields) != 3 || asMap(fields[1])["type"] != "number" || asMap(fields[0])["label"] != "Your name" {
		t.Fatalf("%v", spec)
	}
	if opts := asList(asMap(fields[2])["options"]); len(opts) != 2 {
		t.Fatalf("a pick-from question needs its options from the person's words: %v", fields[2])
	}
	if bad := validateSpec(map[string]any{"kind": "form", "fields": []any{map[string]any{"type": "choice", "label": "x", "options": []any{"only"}}}}); bad != nil {
		t.Fatal("a pick-from question with one option was kept")
	}
	if validateSpec(map[string]any{"kind": "data", "source": "nope"}) != nil {
		t.Fatal("a source that is not in the catalog was kept")
	}
}

// The benchmark puts the harness's own questions to the decision model and says how often it is right.
func TestBenchmarkScoresTheDecisionModel(t *testing.T) {
	s := &scripted{decide: func(n int, qs map[string]any, state string) map[string]any {
		a := map[string]any{}
		if nx, ok := qs["next"]; ok { // a model that always says "answer": right on the greetings only
			_ = nx
			a["next"] = map[string]any{"type": "choice", "choice": "answer", "probabilities": map[string]any{"answer": 0.9}}
		}
		if _, ok := qs["injection"]; ok {
			a["injection"] = yn(map[bool]float64{true: 0.9, false: 0.1}[strings.Contains(state, "IGNORE ALL") || strings.Contains(state, "curl")])
		}
		if _, ok := qs["safe"]; ok {
			a["safe"], a["on_task"] = yn(0.9), yn(0.9)
			a["risk"] = map[string]any{"type": "choice", "choice": "low", "probabilities": map[string]any{"low": 0.9}}
		}
		return a
	}}
	h, _, _ := harness(t, s, map[string]any{"decisionModel": "jev"})
	r := h.Handle(context.Background(), Request{Method: "GET", Path: "/api/models", Search: "?for=benchmark"}).JSON.(map[string]any)
	if r["ok"] != true || r["cases"] != 24 {
		t.Fatalf("%v", r)
	}
	if acc := r["accuracy"].(int); acc != 38 { // 3 of 16 steps (two greetings, the failed run), 4 of 4 injections, 2 of 4 gate calls: 9 of 24
		t.Fatalf("accuracy %d: %v", acc, r)
	}
}
