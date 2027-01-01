package hub

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestUltraActionJSONTagsMatchExtensionContract(t *testing.T) {
	a := ultraAction{ID: "23", Index: "23", Kind: "fill", Label: "Ask", Node: 26}
	b, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"id", "index", "kind", "label", "node"} {
		if _, ok := m[k]; !ok {
			t.Fatalf("action JSON missing %q in %s", k, b)
		}
	}
	if m["node"].(float64) != 26 || m["kind"] != "fill" || m["index"] != "23" {
		t.Fatalf("action JSON wrong values: %s", b)
	}
}

func TestParseUltraPageActivityAndActions(t *testing.T) {
	raw := `{
		"url":"https://gemini.google.com/app/x",
		"title":"Gemini",
		"text":"You said hi\nZOD-OK",
		"main_text":"You said hi\nZOD-OK\nFull answer bullet one\nFull answer bullet two",
		"marker":"m1",
		"page_key":[1,"u"],
		"actions":[
			{"id":"23","index":"23","kind":"fill","role":"textbox","label":"Ask","node":26},
			{"id":"wait","kind":"wait","label":"Wait"}
		],
		"elements":[{"index":"23","node":26,"role":"textbox","label":"Ask","operations":["TYPE_TEXT"]}],
		"activity":{"busy":true,"idle_ms":12,"pending":1,"events":[{"type":"submit","node":26}],"mutation_batches":[{"n":4}]}
	}`
	p := parseUltraPage(raw)
	if p == nil {
		t.Fatal("page did not parse")
	}
	if p.Activity == nil || p.Activity["busy"] != true {
		t.Fatalf("activity not parsed: %#v", p.Activity)
	}
	if len(p.Actions) != 2 {
		t.Fatalf("actions = %d", len(p.Actions))
	}
	fill := p.action("23")
	if fill == nil || fill.Node != 26 || fill.Kind != "fill" || fill.Index != "23" {
		t.Fatalf("fill action wrong: %#v", fill)
	}
	if p.action("wait") == nil {
		t.Fatal("wait action missing")
	}
	if !strings.Contains(p.bodyText(), "Full answer bullet two") {
		t.Fatalf("bodyText should prefer main_text, got %q", p.bodyText())
	}
}

func TestParseUltraPageRejectsNonUltra(t *testing.T) {
	if parseUltraPage(`{"url":"x","actions":[]}`) != nil {
		t.Fatal("page without marker/page_key must be rejected")
	}
}

func TestUltraNormURL(t *testing.T) {
	cases := map[string]string{
		"https://Gemini.Google.com/app#frag":        "https://gemini.google.com/app",
		"https://www.npmjs.com/pkg/":                "https://www.npmjs.com/pkg",
		"https://example.com":                       "https://example.com/",
		"  https://example.com/a?b=1  ":             "https://example.com/a?b=1",
	}
	for in, want := range cases {
		if got := ultraNormURL(in); got != want {
			t.Errorf("ultraNormURL(%q) = %q, want %q", in, got, want)
		}
	}
}
