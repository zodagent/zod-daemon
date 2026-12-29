package main

import (
	"context"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"syscall"
	"time"
)

// Web tools: web_fetch reads a page as text, web_search looks something up (DuckDuckGo's plain page, no key). The browser cannot do either itself (CORS).
// Addresses on this computer or its network are refused, so a page cannot be used to reach local services.

var (
	// one expression per tag: RE2 has no back-references, so a combined one would end <head> at the </style> inside it
	reDrop = func() []*regexp.Regexp {
		var out []*regexp.Regexp
		for _, t := range []string{"script", "style", "noscript", "svg", "head", "template"} {
			out = append(out, regexp.MustCompile(`(?is)<`+t+`(\s[^>]*)?>.*?</`+t+`>`))
		}
		return out
	}()
	reBlock  = regexp.MustCompile(`(?i)</?(p|div|br|li|ul|ol|h[1-6]|tr|table|section|article|header|footer|pre|blockquote)[^>]*>`)
	reTag    = regexp.MustCompile(`(?s)<[^>]+>`)
	reSpaces = regexp.MustCompile(`[ \t\r\f\v]+`)
	reLines  = regexp.MustCompile(`\n\s*\n\s*\n+`)
	reTitle  = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`)
	reHit    = regexp.MustCompile(`(?is)<a[^>]+class="result__a"[^>]+href="([^"]+)"[^>]*>(.*?)</a>.*?<a[^>]+class="result__snippet"[^>]*>(.*?)</a>`)
)

func privateIP(ip net.IP) bool {
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified()
}

// safeClient connects only to public addresses (checked at connect time, so a redirect or a DNS answer cannot slip past).
func safeClient() *http.Client {
	dialer := &net.Dialer{Timeout: 10 * time.Second, Control: func(_, address string, _ syscall.RawConn) error {
		host, _, err := net.SplitHostPort(address)
		if err != nil {
			return err
		}
		if ip := net.ParseIP(host); ip != nil && privateIP(ip) {
			return errors.New("that address is on this computer or its network, which web tools do not reach")
		}
		return nil
	}}
	return &http.Client{
		Timeout:   25 * time.Second,
		Transport: &http.Transport{DialContext: dialer.DialContext, Proxy: http.ProxyFromEnvironment},
		CheckRedirect: func(_ *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("too many redirects")
			}
			return nil
		},
	}
}

func textOfHTML(src string) string {
	s := src
	for _, re := range reDrop {
		s = re.ReplaceAllString(s, " ")
	}
	s = reBlock.ReplaceAllString(s, "\n")
	s = reTag.ReplaceAllString(s, "")
	s = html.UnescapeString(s)
	s = reSpaces.ReplaceAllString(s, " ")
	lines := strings.Split(s, "\n")
	for i := range lines {
		lines[i] = strings.TrimSpace(lines[i])
	}
	return strings.TrimSpace(reLines.ReplaceAllString(strings.Join(lines, "\n"), "\n\n"))
}

func webFetch(_ *Daemon, ctx context.Context, a map[string]any) (any, error) {
	raw := argStr(a, "url")
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, errors.New("url must be a full http or https address")
	}
	limit := int64(argNum(a, "maxChars", 20000))
	if limit < 500 {
		limit = 500
	}
	if limit > 200000 {
		limit = 200000
	}
	req, _ := http.NewRequestWithContext(ctx, "GET", u.String(), nil)
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; zod-daemon/"+Version+")")
	req.Header.Set("Accept", "text/html,text/plain,application/json;q=0.9,*/*;q=0.5")
	resp, err := safeClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 3<<20))
	ct := resp.Header.Get("Content-Type")
	text := string(body)
	title := ""
	if strings.Contains(ct, "html") || strings.HasPrefix(strings.TrimSpace(text), "<") {
		if m := reTitle.FindStringSubmatch(text); m != nil {
			title = strings.TrimSpace(html.UnescapeString(m[1]))
		}
		text = textOfHTML(text)
	} else if !(strings.Contains(ct, "text") || strings.Contains(ct, "json") || strings.Contains(ct, "xml")) {
		return nil, fmt.Errorf("that is %s, not text", orStr(ct, "an unknown type"))
	}
	cut := false
	if int64(len(text)) > limit {
		text, cut = text[:limit], true
	}
	return map[string]any{"url": resp.Request.URL.String(), "status": resp.StatusCode, "title": title, "text": text, "truncated": cut}, nil
}

func webSearch(_ *Daemon, ctx context.Context, a map[string]any) (any, error) {
	q := strings.TrimSpace(argStr(a, "query"))
	if q == "" {
		return nil, errors.New("query is needed")
	}
	n := int(argNum(a, "limit", 8))
	if n < 1 || n > 20 {
		n = 8
	}
	req, _ := http.NewRequestWithContext(ctx, "GET", "https://html.duckduckgo.com/html/?q="+url.QueryEscape(q), nil)
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; zod-daemon/"+Version+")")
	resp, err := safeClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	return map[string]any{"query": q, "results": parseSearch(string(body), n)}, nil
}

// parseSearch reads the result list of DuckDuckGo's plain page.
func parseSearch(page string, n int) []map[string]string {
	out := []map[string]string{}
	for _, m := range reHit.FindAllStringSubmatch(page, -1) {
		link := html.UnescapeString(m[1])
		if u, err := url.Parse(link); err == nil && strings.Contains(u.Host, "duckduckgo.com") {
			if real := u.Query().Get("uddg"); real != "" {
				link = real
			}
		}
		out = append(out, map[string]string{
			"title":   strings.TrimSpace(html.UnescapeString(reTag.ReplaceAllString(m[2], ""))),
			"url":     link,
			"snippet": strings.TrimSpace(html.UnescapeString(reTag.ReplaceAllString(m[3], ""))),
		})
		if len(out) >= n {
			break
		}
	}
	return out
}

func init() {
	localTools = append(localTools,
		tool{Name: "web_fetch", Group: "web", Spec: "url:s maxChars:n? fresh:b?", Desc: "Read a web page as plain text (title and text, up to maxChars, default 20000). Public addresses only. The same request within 90 seconds is answered from the first; fresh: true asks the web again.", Local: webFetch},
		tool{Name: "web_search", Group: "web", Spec: "query:s limit:n? fresh:b?", Desc: "Search the web (DuckDuckGo): titles, addresses and snippets. Then use web_fetch on the one that looks right. The same search within 90 seconds is answered from the first; fresh: true asks again.", Local: webSearch},
	)
}
