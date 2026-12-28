package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestSubstituteVars(t *testing.T) {
	vars := map[string]any{"a": map[string]any{"tabId": 5.0, "url": "u"}, "n": 3.0}
	args := map[string]any{"x": "$a.tabId", "y": "$n", "z": "$a", "w": "$missing", "p": "plain"}
	substituteVars(args, vars)
	if args["x"] != 5.0 || args["y"] != 3.0 || args["w"] != "$missing" || args["p"] != "plain" {
		t.Fatalf("%v", args)
	}
	if _, ok := args["z"].(map[string]any); !ok {
		t.Fatalf("%v", args["z"])
	}
}

func TestBatchRetryOnErrorSetAndLastScreenshot(t *testing.T) {
	d, f := withFake(t)
	res := d.callTool(context.Background(), "computer_batch", map[string]any{"steps": []any{
		map[string]any{"op": "screenshot", "maxWidth": 300.0},
		map[string]any{"op": "click", "x": 99999.0, "y": 1.0, "onError": "continue"}, // fails, batch goes on
		map[string]any{"op": "move", "x": 5.0, "y": 6.0, "set": "m"},
		map[string]any{"op": "click", "x": "$m.x", "y": "$m.y"},
		map[string]any{"op": "screenshot", "maxWidth": 300.0},
	}})
	c := res["content"].([]any)
	if len(c) != 2 {
		t.Fatalf("only the last screenshot comes back by default: %d parts", len(c))
	}
	var out struct {
		Steps   []map[string]any `json:"steps"`
		Stopped bool             `json:"stopped"`
	}
	if err := json.Unmarshal([]byte(c[0].(map[string]any)["text"].(string)), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Steps) != 5 || out.Stopped || out.Steps[1]["ok"] != false || out.Steps[3]["ok"] != true || out.Steps[0]["screenshot"] == nil || out.Steps[4]["image"] == nil {
		t.Fatalf("%+v", out)
	}
	ops := strings.Join(f.take(), "|")
	if !strings.Contains(ops, "move 5 6|move 5 6|button 1 true") {
		t.Fatalf("$m.x and $m.y were used: %s", ops)
	}
	// every picture on request
	res = d.callTool(context.Background(), "computer_batch", map[string]any{"screenshots": "all", "steps": []any{
		map[string]any{"op": "screenshot", "maxWidth": 200.0}, map[string]any{"op": "screenshot", "maxWidth": 200.0}}})
	if len(res["content"].([]any)) != 3 {
		t.Fatal("screenshots: all returns every picture")
	}
}

func TestThenMapAndNativeDialogEvents(t *testing.T) {
	d, f := withFakeWins(t)
	d.callTool(context.Background(), "computer_click", map[string]any{"x": 1.0, "y": 1.0, "then": map[string]any{"screenshot": true}})
	f.take()
	res := d.callTool(context.Background(), "computer_click", map[string]any{"x": 1.0, "y": 1.0, "then": map[string]any{"screenshot": true}})
	if c := res["content"].([]any); len(c) != 3 {
		t.Fatalf("then: {screenshot: true} shows a picture: %d parts", len(c))
	}
	// a click that opens a window: it shows up in events
	before := d.windowSet(context.Background())
	f.wins = append(f.wins, winInfo{ID: "9", App: "nautilus", Title: "Open Files", Role: "dialog", W: 300, H: 200})
	ev := d.newWindows(context.Background(), before)
	if len(ev) != 1 || ev[0].(map[string]any)["type"] != "fileChooserOpened" {
		t.Fatalf("%v", ev)
	}
	if ev := d.newWindows(context.Background(), d.windowSet(context.Background())); len(ev) != 0 {
		t.Fatal("no new window, no event")
	}
}

func TestHonestFocus(t *testing.T) {
	d, f := withFakeWins(t)
	mk := func(n int) map[string]any {
		l := make([]map[string]any, n)
		for i := range l {
			l[i] = map[string]any{"id": i, "focused": true}
		}
		b, _ := json.Marshal(l)
		return map[string]any{"content": []any{map[string]any{"type": "text", "text": string(b)}}}
	}
	read := func(r map[string]any) []map[string]any {
		var l []map[string]any
		_ = json.Unmarshal([]byte(resultText(r)), &l)
		return l
	}
	r := mk(2)
	d.honestFocus(context.Background(), r)
	if l := read(r); l[0]["focused"] != false || l[1]["focused"] != false {
		t.Fatalf("the Claude app has the focus: no Chrome window does: %v", l)
	}
	f.grabFocus(context.Background(), f.wins[1]) // Chrome
	r = mk(2)
	d.honestFocus(context.Background(), r)
	if l := read(r); l[0]["focused"] != nil {
		t.Fatalf("Chrome has the focus but which window is not told: %v", l)
	}
	r = mk(1)
	d.honestFocus(context.Background(), r)
	if l := read(r); l[0]["focused"] != true {
		t.Fatalf("%v", l)
	}
}

func TestRecipeFilesAndSchemas(t *testing.T) {
	if _, err := recipeFiles([]any{"/no/such/file.pdf"}); err == nil {
		t.Fatal("a missing attachment is refused before anything is opened")
	}
	if fs, err := recipeFiles(nil); err != nil || len(fs) != 0 {
		t.Fatal("no attachments is fine")
	}
	sch := schema("to:s attachments:t? send:b?")
	items := sch["properties"].(map[string]any)["attachments"].(map[string]any)["items"].(map[string]any)
	if items["type"] != "string" {
		t.Fatalf("a list of file names is a list of strings: %v", items)
	}
	for _, n := range []string{"gmail_send", "instagram_dm", "whatsapp_send", "linkedin_message", "browser_batch"} {
		if _, ok := toolByName(n); !ok {
			t.Errorf("%s is not a tool", n)
		}
	}
}
