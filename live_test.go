package main

import (
	"os"
	"strings"
	"testing"
)

// Run with ZOD_LIVE=1: a real search and a real page, to see the formats still parse.
func TestLiveWeb(t *testing.T) {
	if os.Getenv("ZOD_LIVE") != "1" {
		t.Skip("set ZOD_LIVE=1 to reach the real web")
	}
	r, err := webSearch(nil, t.Context(), map[string]any{"query": "golang http client timeout", "limit": float64(3)})
	if err != nil {
		t.Fatal(err)
	}
	res := r.(map[string]any)["results"].([]map[string]string)
	t.Logf("search results: %d %v", len(res), res)
	if len(res) == 0 {
		t.Fatal("no results parsed: the search page format may have changed")
	}
	p, err := webFetch(nil, t.Context(), map[string]any{"url": "https://example.com"})
	if err != nil {
		t.Fatal(err)
	}
	if m := p.(map[string]any); m["title"] != "Example Domain" || !strings.Contains(m["text"].(string), "documentation examples") {
		t.Fatalf("page text: %v", p)
	}
}
