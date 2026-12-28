package main

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestImplicitReturn(t *testing.T) {
	for in, want := range map[string]string{
		"document.title":                      "return document.title",
		"document.title;":                     "return document.title",
		"return 1":                            "return 1",
		"const x = 1; x":                      "const x = 1; x",
		"a(); b()":                            "a(); b()",
		"line1\nline2":                        "line1\nline2",
		"//zod:upload input[type=file] x":     "//zod:upload input[type=file] x",
		"await fetch('/x').then(r=>r.status)": "return await fetch('/x').then(r=>r.status)",
	} {
		if got := implicitReturn(in); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}

func TestCompactResult(t *testing.T) {
	mk := func(changed bool, n int) map[string]any {
		els := make([]any, n)
		for i := range els {
			els[i] = map[string]any{"ref": i}
		}
		b, _ := json.Marshal(map[string]any{"clicked": true, "after": map[string]any{"addressChanged": changed, "elements": els, "text": strings.Repeat("x", 2000), "url": "u"}})
		return map[string]any{"content": []any{map[string]any{"type": "text", "text": string(b)}}}
	}
	parse := func(r map[string]any) map[string]any {
		var v map[string]any
		if err := json.Unmarshal([]byte(r["content"].([]any)[0].(map[string]any)["text"].(string)), &v); err != nil {
			t.Fatal(err)
		}
		return v["after"].(map[string]any)
	}
	a := parse(compactResult(mk(false, 40)))
	if a["elements"] != nil || a["elementCount"] != 40.0 || len([]rune(a["text"].(string))) > 710 || a["url"] != "u" {
		t.Fatalf("a page that did not change is compacted: %v", a)
	}
	if a := parse(compactResult(mk(true, 40))); a["elements"] == nil {
		t.Fatal("a new page keeps its elements: their refs are needed")
	}
	if a := parse(compactResult(mk(false, 5))); a["elements"] == nil {
		t.Fatal("a small page keeps its elements")
	}
	// not JSON, or no "after": untouched
	r := map[string]any{"content": []any{map[string]any{"type": "text", "text": "plain"}}}
	if !reflect.DeepEqual(compactResult(r), r) {
		t.Fatal("plain text is left alone")
	}
}

func TestBatchTool(t *testing.T) {
	for _, c := range []struct{ op, group, want string }{
		{"click", "browser", "browser_click"}, {"click", "computer", "computer_click"}, {"screenshot", "computer", "computer_screenshot"},
		{"wait", "browser", "browser_wait"}, {"wait", "computer", "computer_wait"}, {"computer_key", "browser", "computer_key"}, {"fs_list", "browser", "fs_list"}, {"key", "browser", "computer_key"},
	} {
		got, err := batchTool(c.op, c.group)
		if err != nil || got != c.want {
			t.Errorf("%s in %s: %s %v", c.op, c.group, got, err)
		}
	}
	for _, bad := range []string{"", "nosuch", "browser_batch", "batch"} {
		if _, err := batchTool(bad, "browser"); err == nil {
			t.Errorf("%q must not resolve", bad)
		}
	}
}

func TestWithExtras(t *testing.T) {
	if s := withExtras("browser_click", "ref:n?"); !strings.Contains(s, "then:s?") || !strings.Contains(s, "verbose:b?") {
		t.Fatal(s)
	}
	if s := withExtras("browser_snapshot", "tabId:n?"); strings.Contains(s, "then") || strings.Contains(s, "verbose") {
		t.Fatal(s)
	}
	if s := withExtras("computer_key", "key:s"); !strings.Contains(s, "then:s?") || strings.Contains(s, "verbose") {
		t.Fatal(s)
	}
	// the spec of every tool still turns into a schema with no duplicate or odd entries
	for _, tl := range allTools() {
		sch := schema(tl.Spec)
		if _, ok := sch["properties"].(map[string]any); !ok {
			t.Errorf("%s: %v", tl.Name, sch)
		}
	}
}

func TestFromShot(t *testing.T) {
	lastShot.ok = false
	if _, err := fromShot(map[string]any{"space": "shot", "x": 1.0}); err == nil {
		t.Fatal("no screenshot yet")
	}
	lastShot.ok, lastShot.scale, lastShot.ox, lastShot.oy = true, 0.5, 100, 50
	got, err := fromShot(map[string]any{"space": "shot", "x": 10.0, "y": 20.0, "toX": 30.0})
	if err != nil || got["x"] != 110.0*0+120.0 || got["y"] != 90.0 || got["toX"] != 160.0 || got["space"] != nil {
		t.Fatalf("%v %v", got, err)
	}
	same, _ := fromShot(map[string]any{"x": 10.0})
	if same["x"] != 10.0 {
		t.Fatal("no space: untouched")
	}
	lastShot.ok = false
}

func TestComputerBatchAndThen(t *testing.T) {
	d, f := withFake(t)
	res := d.callTool(context.Background(), "computer_batch", map[string]any{"steps": []any{
		map[string]any{"op": "click", "x": 5.0, "y": 6.0},
		map[string]any{"op": "key", "key": "ctrl+l"},
		map[string]any{"op": "screenshot", "maxWidth": 400.0},
		map[string]any{"op": "click", "x": 99999.0, "y": 1.0}, // fails
		map[string]any{"op": "key", "key": "Return"},          // never runs
	}})
	c := res["content"].([]any)
	if len(c) != 2 || c[1].(map[string]any)["type"] != "image" {
		t.Fatalf("a batch is its text and its pictures: %d parts", len(c))
	}
	var out struct {
		Steps   []map[string]any `json:"steps"`
		Stopped bool             `json:"stopped"`
	}
	if err := json.Unmarshal([]byte(c[0].(map[string]any)["text"].(string)), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Steps) != 4 || !out.Stopped || out.Steps[3]["ok"] != false || out.Steps[2]["image"] != 1.0 || out.Steps[0]["ok"] != true {
		t.Fatalf("%+v", out)
	}
	for _, op := range f.take() {
		if strings.Contains(op, "key enter") {
			t.Fatal("a step after a failure must not run")
		}
	}
	// then: "screenshot" on a single action
	res = d.callTool(context.Background(), "computer_click", map[string]any{"x": 1.0, "y": 1.0, "then": "screenshot"})
	if c := res["content"].([]any); len(c) != 3 || c[2].(map[string]any)["type"] != "image" {
		t.Fatalf("then: screenshot adds a picture: %v", len(c))
	}
	if res := d.callTool(context.Background(), "computer_batch", map[string]any{"steps": []any{map[string]any{"op": "batch"}}}); res["isError"] == true {
		t.Fatal("a bad step is reported inside the batch, not as a failed call")
	}
}

func TestBatchTabRefsAndShotIds(t *testing.T) {
	results := []any{map[string]any{"step": 1, "tabId": 77.0, "result": map[string]any{"url": "u"}}}
	a := map[string]any{"tabId": "$last", "other": "$1.tabId", "u": "$1.url", "plain": "text"}
	substituteRefs(a, results, 55.0)
	if a["tabId"] != 55.0 || a["other"] != 77.0 || a["u"] != "u" || a["plain"] != "text" {
		t.Fatalf("%v", a)
	}
	if !takesTab("browser_click") || takesTab("browser_open") || takesTab("computer_click") || takesTab("browser_tabs") {
		t.Fatal("only tab tools that work in a tab take the previous tab")
	}
	id := rememberShot(shotMap{true, 0.25, 0, 10})
	g, err := fromShot(map[string]any{"space": "shot", "shotId": id, "x": 10.0, "y": 5.0})
	if err != nil || g["x"] != 40.0 || g["y"] != 30.0 || g["shotId"] != nil {
		t.Fatalf("a shotId picks its own screenshot: %v %v", g, err)
	}
	rememberShot(shotMap{true, 1, 0, 0}) // a newer screenshot does not change what the old id means
	if g, _ := fromShot(map[string]any{"space": "shot", "shotId": id, "x": 10.0}); g["x"] != 40.0 {
		t.Fatal("old ids keep their meaning")
	}
	if _, err := fromShot(map[string]any{"space": "shot", "shotId": "nope", "x": 1.0}); err == nil {
		t.Fatal("unknown shotId")
	}
}
