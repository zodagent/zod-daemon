package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func runScriptT(t *testing.T, d *Daemon, steps []any, extra map[string]any) (map[string]any, []map[string]any) {
	t.Helper()
	args := map[string]any{"steps": steps}
	for k, v := range extra {
		args[k] = v
	}
	res := d.callTool(context.Background(), "computer_batch", args)
	var out map[string]any
	if err := json.Unmarshal([]byte(resultText(res)), &out); err != nil {
		t.Fatalf("%v: %s", err, resultText(res))
	}
	var steps2 []map[string]any
	for _, s := range out["steps"].([]any) {
		steps2 = append(steps2, s.(map[string]any))
	}
	return out, steps2
}

func ops(f *fakeDesk) string { return strings.Join(f.take(), "|") }

func TestScriptControlFlow(t *testing.T) {
	d, f := withFake(t)
	m := func(x, y float64) map[string]any { return map[string]any{"op": "move", "x": x, "y": y} }
	// repeat with $i, inc, set/${}, if/else on a variable, while with a counter
	out, _ := runScriptT(t, d, []any{
		map[string]any{"set": "n", "value": 0.0},
		map[string]any{"repeat": 3.0, "do": []any{map[string]any{"op": "move", "x": "$i", "y": 5.0}, map[string]any{"inc": "n"}}},
		map[string]any{"if": map[string]any{"var": "n", "equals": 3.0}, "do": []any{m(100, 1)}, "else": []any{m(200, 1)}},
		map[string]any{"if": map[string]any{"var": "n", "gt": 5.0}, "do": []any{m(300, 1)}, "else": []any{m(400, 1)}},
		map[string]any{"set": "k", "value": 0.0},
		map[string]any{"while": map[string]any{"var": "k", "lt": 2.0}, "do": []any{m(50, 2), map[string]any{"inc": "k"}}, "max": 10.0},
		map[string]any{"return": "n=${n} k=${k}"},
	}, nil)
	if got := ops(f); got != "move 1 5|move 2 5|move 3 5|move 100 1|move 400 1|move 50 2|move 50 2" {
		t.Fatalf("%s", got)
	}
	if out["return"] != "n=3 k=2" || out["stopped"] != false {
		t.Fatalf("%v", out)
	}
}

func TestScriptWaitTryAndFail(t *testing.T) {
	d, f := withFake(t)
	// wait for something that is true at once, and for something that never is (continue)
	out, st := runScriptT(t, d, []any{
		map[string]any{"set": "ready", "value": true},
		map[string]any{"wait": map[string]any{"var": "ready"}, "timeoutSec": 2.0},
		map[string]any{"wait": map[string]any{"var": "never", "exists": true}, "timeoutSec": 1.0, "pollMs": 100.0, "onTimeout": "continue"},
		map[string]any{"op": "move", "x": 1.0, "y": 1.0},
	}, nil)
	if out["stopped"] != false || st[len(st)-1]["op"] != "computer_move" || ops(f) != "move 1 1" {
		t.Fatalf("%v", out)
	}
	// a failure inside try runs catch, with $error; the script goes on
	out, _ = runScriptT(t, d, []any{
		map[string]any{"try": []any{map[string]any{"op": "move", "x": 99999.0, "y": 1.0}, map[string]any{"op": "move", "x": 7.0, "y": 7.0}},
			"catch": []any{map[string]any{"op": "move", "x": 9.0, "y": 9.0}}},
		map[string]any{"return": map[string]any{"error": "$error"}},
	}, nil)
	if got := ops(f); got != "move 9 9" {
		t.Fatalf("the step after the failure in try must not run, catch must: %s", got)
	}
	if r, _ := out["return"].(map[string]any); r == nil || !strings.Contains(fmtAny(r["error"]), "outside the screen") {
		t.Fatalf("%v", out)
	}
	// fail stops the script; a wait that times out fails it
	out, st = runScriptT(t, d, []any{map[string]any{"fail": "no good"}, map[string]any{"op": "move", "x": 1.0, "y": 1.0}}, nil)
	if out["stopped"] != true || len(st) != 1 || st[0]["error"] != "no good" || ops(f) != "" {
		t.Fatalf("%v", out)
	}
	out, st = runScriptT(t, d, []any{map[string]any{"wait": map[string]any{"var": "zz", "exists": true}, "timeoutSec": 1.0, "pollMs": 100.0}, map[string]any{"op": "move", "x": 1.0, "y": 1.0}}, nil)
	if out["stopped"] != true || ops(f) != "" || !strings.Contains(fmtAny(st[0]["error"]), "still not true") {
		t.Fatalf("%v", out)
	}
}

func fmtAny(v any) string { b, _ := json.Marshal(v); return string(b) }

func TestScriptLimitsAndConditions(t *testing.T) {
	d, _ := withFake(t)
	out, st := runScriptT(t, d, []any{map[string]any{"while": true, "max": 100.0, "do": []any{map[string]any{"repeat": 100.0, "do": []any{map[string]any{"op": "move", "x": 1.0, "y": 1.0}}}}}}, nil)
	if out["stopped"] != true || !strings.Contains(fmtAny(st[len(st)-1]["error"]), "at most 400 steps") {
		t.Fatalf("a runaway script is stopped: %v", out)
	}
	e := &scriptEnv{d: d, ctx: context.Background(), vars: map[string]any{"a": 1.0, "o": map[string]any{"f": "hello"}}, lastOK: true}
	for cond, want := range map[string]bool{
		`{"var":"a","equals":1}`: true, `{"var":"o.f","contains":"ell"}`: true, `{"not":{"var":"zz","exists":true}}`: true,
		`{"all":[{"var":"a","gt":0},{"var":"a","lt":2}]}`: true, `{"any":[{"var":"a","gt":5},{"var":"a","lt":0}]}`: false, `{"lastOk":true}`: true,
	} {
		var c any
		_ = json.Unmarshal([]byte(cond), &c)
		if got, err := e.cond(c); err != nil || got != want {
			t.Errorf("%s: %v %v", cond, got, err)
		}
	}
	if _, err := e.cond(map[string]any{"bogus": 1.0}); err == nil {
		t.Error("an unknown condition is an error")
	}
	if got := interpString("x=${a} y=${o.f} z=${none}!", e.vars); got != "x=1 y=hello z=!" {
		t.Errorf("%q", got)
	}
}

func TestScriptWindowConditions(t *testing.T) {
	d, f := withFakeWins(t)
	e := &scriptEnv{d: d, ctx: context.Background(), vars: map[string]any{}, lastOK: true}
	if ok, _ := e.cond(map[string]any{"window": "Open Files"}); !ok {
		t.Error("the dialog exists")
	}
	if ok, _ := e.cond(map[string]any{"focused": "Chrome"}); ok {
		t.Error("the focus is on the Claude app")
	}
	f.grabFocus(context.Background(), f.wins[1])
	if ok, _ := e.cond(map[string]any{"focused": "chrome"}); !ok {
		t.Error("the focus moved to Chrome")
	}
	if tl, ok := toolByName("run_script"); !ok || !strings.Contains(tl.Desc, "if: COND") {
		t.Error("run_script describes the script language")
	}
}

func TestMCPPromptsAndInstructions(t *testing.T) {
	d, _ := withFake(t)
	ins := d.instructions()
	for _, want := range []string{"run_script", "SCRIPTS", "if: COND", "computer_pick_file", "window:\"Chrome\"", "MIXING", "SAFETY", "gmail_send", "browser_upload"} {
		if !strings.Contains(ins, want) {
			t.Errorf("the instructions do not mention %q", want)
		}
	}
	init := d.handleRPC(context.Background(), rpcRequest{ID: json.RawMessage("1"), Method: "initialize"})
	caps := init["result"].(map[string]any)["capabilities"].(map[string]any)
	if caps["prompts"] == nil || caps["tools"] == nil {
		t.Fatalf("%v", caps)
	}
	l := d.handleRPC(context.Background(), rpcRequest{ID: json.RawMessage("2"), Method: "prompts/list"})
	ps := l["result"].(map[string]any)["prompts"].([]any)
	names := map[string]bool{}
	for _, p := range ps {
		names[p.(map[string]any)["name"].(string)] = true
	}
	for _, n := range []string{"zod-playbook", "send-email-with-attachment", "fill-form-and-upload", "handle-native-dialog", "desktop-task"} {
		if !names[n] {
			t.Errorf("no prompt %s", n)
		}
	}
	g := d.handleRPC(context.Background(), rpcRequest{ID: json.RawMessage("3"), Method: "prompts/get", Params: json.RawMessage(`{"name":"handle-native-dialog","arguments":{"path":"/tmp/a.pdf","title":"Open Files"}}`)})
	txt := g["result"].(map[string]any)["messages"].([]any)[0].(map[string]any)["content"].(map[string]any)["text"].(string)
	if !strings.Contains(txt, "/tmp/a.pdf") || !strings.Contains(txt, "Open Files") {
		t.Fatalf("%s", txt)
	}
	if bad := d.handleRPC(context.Background(), rpcRequest{ID: json.RawMessage("4"), Method: "prompts/get", Params: json.RawMessage(`{"name":"nope"}`)}); bad["error"] == nil {
		t.Fatal("an unknown prompt is an error")
	}
	// every tool the prompts and instructions name exists
	for _, n := range []string{"run_script", "browser_batch", "computer_batch", "gmail_send", "browser_upload", "computer_pick_file", "computer_focus", "computer_windows", "browser_settle", "browser_act"} {
		if _, ok := toolByName(n); !ok {
			t.Errorf("%s is named in the instructions but is not a tool", n)
		}
	}
}

func TestPlaybookMentionsActAndDates(t *testing.T) {
	d, _ := withFake(t)
	g := d.handleRPC(context.Background(), rpcRequest{ID: json.RawMessage("1"), Method: "prompts/get", Params: json.RawMessage(`{"name":"zod-playbook"}`)})
	txt := g["result"].(map[string]any)["messages"].([]any)[0].(map[string]any)["content"].(map[string]any)["text"].(string)
	for _, want := range []string{"browser_act", "not configured", "allowSend", "datetime-local", "verified"} {
		if !strings.Contains(txt, want) {
			t.Errorf("the playbook does not mention %q", want)
		}
	}
}
