package hub

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

// stuckLink is a daemon whose shell_run goes on until it is stopped.
type stuckLink struct {
	fakeLink
	calls chan string
}

func (l stuckLink) Call(ctx context.Context, name string, _ map[string]any, _ string) CallResult {
	l.calls <- name
	if name != "shell_run" {
		return CallResult{OK: true, Text: "fine"}
	}
	<-ctx.Done()
	return CallResult{OK: true, Text: "half of it"}
}

func stopStepHub(t *testing.T, settings map[string]any, chat func(n int, body map[string]any) (string, []map[string]any)) (*Hub, *events, chan string) {
	h, _, ev := harness(t, &scripted{chat: chat}, settings)
	calls := make(chan string, 9)
	h.o.Link = stuckLink{fakeLink{tools: []ToolDef{{Name: "shell_run", Parameters: map[string]any{"type": "object", "properties": map[string]any{"command": map[string]any{"type": "string"}}}}}}, calls}
	return h, ev, calls
}

func TestStopOneStepAndTheReplyGoesOn(t *testing.T) {
	run := []map[string]any{{"name": "shell_run", "arguments": `{"command":"sleep 900"}`}}
	told := ""
	h, ev, calls := stopStepHub(t, map[string]any{"yolo": true}, func(n int, body map[string]any) (string, []map[string]any) {
		if n <= 2 { // it tries the very same command again: that one is not run
			return "", run
		}
		told = fmt.Sprint(body["messages"])
		return "I left it.", nil
	})
	ev.auto = func(e map[string]any) {
		if e["kind"] == "tool_start" && asMap(e["run"])["name"] == "shell_run" {
			go func() {
				time.Sleep(50 * time.Millisecond)
				call(h, "POST", "/api/stop-step", fmt.Sprintf(`{"runId":"s1","step":%q}`, str(asMap(e["run"])["id"])))
			}()
		}
	}
	start(h, "s1", "run it")
	ev.waitDone(t)
	text, _ := replyText(h, "s1")
	if !strings.Contains(text, "I left it.") || len(calls) != 1 {
		t.Fatalf("%q, ran %d times", text, len(calls))
	}
	if !strings.Contains(told, "Stopped by the person") || !strings.Contains(told, "half of it") || !strings.Contains(told, "not run: the person stopped") {
		t.Fatalf("the model was told: %s", told)
	}
	stopped := 0
	for _, e := range ev.list {
		if e["kind"] == "tool_end" && asMap(e["patch"])["stopped"] == true {
			stopped++
		}
	}
	if stopped != 1 {
		t.Fatalf("%d steps marked stopped", stopped)
	}
	if h.runner.StopStep("s1", "c0") {
		t.Fatal("a step that is over is not running")
	}
}

func TestStopAStepThatWaitsForAnOK(t *testing.T) {
	h, ev, calls := stopStepHub(t, map[string]any{"yolo": false}, func(n int, _ map[string]any) (string, []map[string]any) {
		if n == 1 {
			return "", []map[string]any{{"name": "shell_run", "arguments": `{"command":"rm -rf build"}`}}
		}
		return "Not done then.", nil
	})
	ev.auto = func(e map[string]any) {
		if e["kind"] == "confirm" {
			h.runner.StopStep("s2", "c0")
		}
	}
	start(h, "s2", "clean up")
	ev.waitDone(t)
	if text, _ := replyText(h, "s2"); !strings.Contains(text, "Not done then.") || len(calls) != 0 || !contains(ev.kinds(), "confirm_resolved") {
		t.Fatalf("%q, ran %d times: %v", text, len(calls), ev.kinds())
	}
}

// A model that says nothing after its steps: the reply says so and how the last tool went, not a line of the decision log.
func TestAReplyWithNoWordsSaysHowTheLastToolWent(t *testing.T) {
	h, ev, _ := stopStepHub(t, map[string]any{"yolo": true}, func(n int, _ map[string]any) (string, []map[string]any) {
		if n == 1 {
			return "", []map[string]any{{"name": "fs_stat", "arguments": `{"path":"a"}`}}
		}
		return "", nil
	})
	start(h, "s3", "look")
	ev.waitDone(t)
	if text, _ := replyText(h, "s3"); !strings.Contains(text, "worked, but the model wrote no answer. It returned: fine") {
		t.Fatalf("%q", text)
	}
}
