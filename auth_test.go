package main

import (
	"os"
	"strings"
	"testing"
	"time"
)

func pairWith(t *testing.T, url, body string) (int, map[string]any) {
	t.Helper()
	return do(t, "POST", url+"/api/pair", "", "", body)
}

func TestAPasswordIsKeptHashedAndChecked(t *testing.T) {
	t.Setenv("ZOD_DAEMON_DIR", t.TempDir())
	if err := setPassword("short"); err == nil {
		t.Fatal("a short password must be refused")
	}
	if checkPassword("anything at all") {
		t.Fatal("no password set: nothing matches")
	}
	if err := setPassword("correct horse battery staple"); err != nil {
		t.Fatal(err)
	}
	if !passwordSet() || !checkPassword("correct horse battery staple") || checkPassword("correct horse battery stapl") || checkPassword("") {
		t.Fatal("check")
	}
	b := readFileString(t, passwordFile())
	if strings.Contains(b, "horse") || !strings.Contains(b, `"iter":600000`) {
		t.Fatalf("the file must hold a salted hash, never the password: %s", b)
	}
}

func readFileString(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestEachBrowserGetsItsOwnTokenAndCanBeRevoked(t *testing.T) {
	d, srv := testDaemon(t)
	if err := setPassword("correct horse battery staple"); err != nil {
		t.Fatal(err)
	}
	// the code route
	code := d.newPairCode()
	c1, a := pairWith(t, srv.URL, `{"code":"`+code+`"}`)
	tok1, _ := a["token"].(string)
	if c1 != 200 || tok1 == "" || tok1 == d.admin {
		t.Fatalf("by code: %d %v (a browser must never be handed the admin token)", c1, a)
	}
	// the password route, in either field
	_, b := pairWith(t, srv.URL, `{"password":"correct horse battery staple","name":"Laptop"}`)
	_, c := pairWith(t, srv.URL, `{"code":"correct horse battery staple"}`)
	tok2, _ := b["token"].(string)
	tok3, _ := c["token"].(string)
	if tok2 == "" || tok3 == "" || tok2 == tok1 || tok3 == tok2 {
		t.Fatalf("each pairing is its own token: %v %v", b, c)
	}
	for _, tok := range []string{tok1, tok2, tok3} {
		if code, _ := do(t, "GET", srv.URL+"/api/daemon/status", tok, "", ""); code != 200 {
			t.Fatalf("a paired token must work: %d", code)
		}
	}
	// the list never shows a token or a hash
	_, l := do(t, "GET", srv.URL+"/api/daemon/pairings", d.admin, "", "")
	ps, _ := l["pairings"].([]any)
	if len(ps) != 3 || l["password"] != true {
		t.Fatalf("list: %v", l)
	}
	for _, p := range ps {
		for _, v := range p.(map[string]any) {
			if s, ok := v.(string); ok && (s == tok1 || s == tokenHash(tok1)) {
				t.Fatal("the list shows a secret")
			}
		}
	}
	// revoke one: only that one stops working
	id := ps[0].(map[string]any)["id"].(string)
	var gone string
	for _, tok := range []string{tok1, tok2, tok3} {
		_ = tok
	}
	_, r := do(t, "POST", srv.URL+"/api/daemon/pairings/revoke", d.admin, "", `{"id":"`+id+`"}`)
	if r["revoked"] != float64(1) {
		t.Fatalf("revoke: %v", r)
	}
	alive := 0
	for _, tok := range []string{tok1, tok2, tok3} {
		if code, _ := do(t, "GET", srv.URL+"/api/daemon/status", tok, "", ""); code == 200 {
			alive++
		} else {
			gone = tok
		}
	}
	if alive != 2 || gone == "" {
		t.Fatalf("one revoked: alive %d", alive)
	}
	do(t, "POST", srv.URL+"/api/daemon/pairings/revoke", d.admin, "", `{"all":true}`)
	if code, _ := do(t, "GET", srv.URL+"/api/daemon/status", tok2, "", ""); code != 401 {
		t.Fatalf("all revoked: %d", code)
	}
	if code, _ := do(t, "GET", srv.URL+"/api/daemon/status", d.admin, "", ""); code != 200 {
		t.Fatal("the admin token is not a pairing")
	}
	// a restarted daemon still knows who is paired
	d2 := newDaemon(d.admin, func(string, ...any) {})
	if d2.tokens.valid(tok2) {
		t.Fatal("a revoked token must stay revoked after a restart")
	}
	_, e := pairWith(t, srv.URL, `{"password":"correct horse battery staple"}`)
	d3 := newDaemon(d.admin, func(string, ...any) {})
	if !d3.tokens.valid(e["token"].(string)) {
		t.Fatal("a paired token must survive a restart")
	}
}

func TestGuessingIsHeldOff(t *testing.T) {
	d, srv := testDaemon(t)
	if err := setPassword("correct horse battery staple"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < failFree; i++ {
		if code, _ := pairWith(t, srv.URL, `{"password":"wrong guess number `+string(rune('a'+i))+`"}`); code != 403 {
			t.Fatalf("try %d: %d", i, code)
		}
	}
	code, out := pairWith(t, srv.URL, `{"password":"correct horse battery staple"}`)
	if code != 429 || out["retryAfter"] == nil {
		t.Fatalf("after %d wrong tries even the right password waits: %d %v", failFree, code, out)
	}
	// the hold grows, and ends
	g := &guessLimiter{}
	now := time.Now()
	g.now = func() time.Time { return now }
	for i := 0; i < failFree; i++ {
		g.failed("1.2.3.4")
	}
	if w := g.wait("1.2.3.4"); w != failHold || g.wait("5.6.7.8") != 0 {
		t.Fatalf("first hold %v", w)
	}
	now = now.Add(failHold + time.Second)
	if g.wait("1.2.3.4") != 0 {
		t.Fatal("the hold must end")
	}
	for i := 0; i < failFree; i++ {
		g.failed("1.2.3.4")
	}
	if w := g.wait("1.2.3.4"); w != 2*failHold {
		t.Fatalf("second hold doubles: %v", w)
	}
	_ = d
}

func TestPasswordIsNotAcceptedWhenNoneIsSet(t *testing.T) {
	_, srv := testDaemon(t)
	if code, _ := pairWith(t, srv.URL, `{"password":"","code":""}`); code != 403 {
		t.Fatalf("empty must never pair: %d", code)
	}
	if code, _ := pairWith(t, srv.URL, `{"password":"anything long enough here"}`); code != 403 {
		t.Fatalf("no password set: %d", code)
	}
}

func TestThePasswordCanBeSetFromAPairedPage(t *testing.T) {
	d, srv := testDaemon(t)
	if code, _ := do(t, "POST", srv.URL+"/api/daemon/password", "", "", `{"password":"correct horse battery staple"}`); code != 401 {
		t.Fatalf("it needs a token: %d", code)
	}
	// a browser paired with the one-time code (no password yet) sets one
	_, p := pairWith(t, srv.URL, `{"code":"`+d.newPairCode()+`"}`)
	tok := p["token"].(string)
	if code, _ := do(t, "POST", srv.URL+"/api/daemon/password", tok, "", `{"password":"short"}`); code != 400 {
		t.Fatalf("too short: %d", code)
	}
	if code, out := do(t, "POST", srv.URL+"/api/daemon/password", tok, "", `{"password":"correct horse battery staple"}`); code != 200 || out["ok"] != true {
		t.Fatalf("set: %d %v", code, out)
	}
	_, hello := do(t, "GET", srv.URL+"/api/browser/hello", "", "", "")
	if hello["password"] != true {
		t.Fatalf("hello must say a password is set: %v", hello)
	}
	// changing it needs the current one, and wrong guesses are counted
	if code, _ := do(t, "POST", srv.URL+"/api/daemon/password", tok, "", `{"password":"another long password here"}`); code != 403 {
		t.Fatalf("no current password: %d", code)
	}
	if code, _ := do(t, "POST", srv.URL+"/api/daemon/password", tok, "", `{"password":"another long password here","current":"correct horse battery staple"}`); code != 200 {
		t.Fatalf("change: %d", code)
	}
	if !checkPassword("another long password here") || checkPassword("correct horse battery staple") {
		t.Fatal("the new password must be the one that works")
	}
	for i := 0; i < failFree; i++ {
		do(t, "POST", srv.URL+"/api/daemon/password", tok, "", `{"password":"yet another long password","current":"wrong`+string(rune('a'+i))+`"}`)
	}
	if code, _ := do(t, "POST", srv.URL+"/api/daemon/password", tok, "", `{"password":"yet another long password","current":"another long password here"}`); code != 429 {
		t.Fatalf("guessing the current password must be held off: %d", code)
	}
}
