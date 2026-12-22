package main

import (
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestTextOfHTMLDropsScriptsAndKeepsParagraphs(t *testing.T) {
	got := textOfHTML(`<html><head><title>x</title><style>a{}</style><script>var t="</style>"</script></head><body><h1>Hello</h1><script>evil()</script><p>One &amp; two</p><p>Three</p></body></html>`)
	if strings.Contains(got, "evil") || strings.Contains(got, "a{}") || !strings.Contains(got, "Hello") || !strings.Contains(got, "One & two") {
		t.Fatalf("got %q", got)
	}
}

func TestWebFetchRefusesLocalAddressesAndBadUrls(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("secret")) }))
	defer srv.Close()
	if _, err := webFetch(nil, t.Context(), map[string]any{"url": srv.URL}); err == nil || !strings.Contains(err.Error(), "this computer") {
		t.Fatalf("a loopback server must be refused, got %v", err)
	}
	if _, err := webFetch(nil, t.Context(), map[string]any{"url": "file:///etc/passwd"}); err == nil {
		t.Fatal("file: must be refused")
	}
	if !privateIP(net.ParseIP("192.168.1.5")) || !privateIP(net.ParseIP("::1")) || privateIP(net.ParseIP("93.184.216.34")) {
		t.Fatal("privateIP is wrong")
	}
}

func TestParseSearchReadsResultsAndUnwrapsRedirects(t *testing.T) {
	page := `<a rel="nofollow" class="result__a" href="//duckduckgo.com/l/?uddg=https%3A%2F%2Fexample.com%2Fa&rut=x">Example <b>A</b></a><div></div><a class="result__snippet" href="#">The first &amp; best</a>`
	r := parseSearch(page, 5)
	if len(r) != 1 || r[0]["url"] != "https://example.com/a" || r[0]["title"] != "Example A" || r[0]["snippet"] != "The first & best" {
		t.Fatalf("got %v", r)
	}
}
