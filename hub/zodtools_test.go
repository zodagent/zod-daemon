package hub

import (
	"context"
	"testing"
)

// Every tool of Zod's own that a model is offered can be run: plan_update, theme_make and the agent tools were offered and then answered "not available in the daemon's hub yet".
func TestEveryOfferedZodToolRuns(t *testing.T) {
	h, _, _ := harness(t, &scripted{}, nil)
	r := newRun(h, context.Background(), "z", runExtra{})
	for _, d := range append(zodToolDefs(), h.lib.tools(false)...) {
		if r.zod[d.Name] == nil {
			t.Errorf("%s is offered but nothing runs it", d.Name)
		}
	}
}

// The model keeps the checklist with plan_update: the window hears of each change and the reply keeps the list.
func TestPlanUpdateInARun(t *testing.T) {
	calls := []map[string]any{
		{"name": "plan_update", "arguments": `{"op":"set","steps":"Map the repo\nVerify"}`},
		{"name": "plan_update", "arguments": `{"op":"done","step":1}`},
	}
	h, _, ev := harness(t, &scripted{chat: func(n int, _ map[string]any) (string, []map[string]any) {
		if n <= len(calls) {
			return "", calls[n-1 : n]
		}
		return "Done.", nil
	}}, map[string]any{"yolo": true})
	start(h, "p1", "map the repo and verify it")
	ev.waitDone(t)
	msgs := h.chats.read("p1").Messages
	last := msgs[len(msgs)-1]
	steps := asList(asMap(last["plan"])["steps"])
	if len(steps) != 2 || asMap(steps[0])["state"] != "done" || asMap(steps[1])["state"] != "doing" {
		t.Fatalf("the reply kept %v (%v)", last["plan"], last["toolRuns"])
	}
	n := 0
	for _, k := range ev.kinds() {
		if k == "plan" {
			n++
		}
	}
	if n != 2 {
		t.Fatalf("the window heard of the plan %d times", n)
	}
}
