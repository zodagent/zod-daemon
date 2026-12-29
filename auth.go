package main

import (
	"bufio"
	"crypto/pbkdf2"
	crand "crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

// Who may use this daemon. Three things, each small:
//
//   - A password (zod-daemon password set), kept as a PBKDF2-HMAC-SHA256 hash (600,000 rounds, random salt) in a private file. A web app that knows it can pair without a code, which is how
//     a daemon on another computer is reached: nobody there has to run a command. It is never sent anywhere else, never logged, never in the status.
//   - One token per paired browser. Pairing used to hand every browser the one admin token; now each gets its own random token (only its SHA-256 is kept), named, listed
//     (zod-daemon pairings) and revocable one by one. The admin token stays what the CLI and MCP clients on this computer use.
//   - A limit on guessing: failed pairings are counted per address, and after a few the address is refused for a while (longer each time), whatever it sends next.

const (
	pbkdf2Rounds   = 600000
	passwordMin    = 12
	failFree       = 5                // failures an address may make before it is held off
	failHold       = 30 * time.Second // the first hold; it doubles up to failHoldMax
	failHoldMax    = 15 * time.Minute
	failGlobalCap  = 60 // failures from anywhere in a minute before every pairing waits (a guess spread over many addresses)
	pairingsKeep   = 50
	tokenTouchEach = time.Minute
)

type passwordRec struct {
	Salt string `json:"salt"`
	Hash string `json:"hash"`
	Iter int    `json:"iter"`
}

func passwordFile() string { return path("password") }

func hashPassword(pw string, salt []byte, iter int) (string, error) {
	k, err := pbkdf2.Key(sha256.New, pw, salt, iter, 32)
	return hex.EncodeToString(k), err
}

func passwordSet() bool {
	_, err := os.Stat(passwordFile())
	return err == nil
}

func setPassword(pw string) error {
	if len([]rune(pw)) < passwordMin {
		return fmt.Errorf("a password needs at least %d characters", passwordMin)
	}
	salt := make([]byte, 16)
	if _, err := crand.Read(salt); err != nil {
		return err
	}
	h, err := hashPassword(pw, salt, pbkdf2Rounds)
	if err != nil {
		return err
	}
	b, _ := json.Marshal(passwordRec{Salt: hex.EncodeToString(salt), Hash: h, Iter: pbkdf2Rounds})
	if err := ensureDir(); err != nil {
		return err
	}
	return writeAtomic(passwordFile(), b, 0o600)
}

func checkPassword(pw string) bool {
	b, err := os.ReadFile(passwordFile())
	if err != nil || pw == "" {
		return false
	}
	var r passwordRec
	if json.Unmarshal(b, &r) != nil || r.Iter < 100000 {
		return false
	}
	salt, err := hex.DecodeString(r.Salt)
	if err != nil {
		return false
	}
	h, err := hashPassword(pw, salt, r.Iter)
	return err == nil && subtle.ConstantTimeCompare([]byte(h), []byte(r.Hash)) == 1
}

// ── one token per paired browser ─────────────────────────────────────────────────────────────────

type pairingRec struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Hash    string `json:"hash"` // SHA-256 of the token: the token itself is only ever in the browser
	Created int64  `json:"created"`
	Last    int64  `json:"last"`
	How     string `json:"how"` // code | password
}

type pairingStore struct {
	mu     sync.Mutex
	loaded bool
	list   []pairingRec
	touch  map[string]time.Time
}

func pairingsFile() string { return path("pairings.json") }

func (p *pairingStore) load() {
	if p.loaded {
		return
	}
	p.loaded = true
	p.touch = map[string]time.Time{}
	if b, err := os.ReadFile(pairingsFile()); err == nil {
		_ = json.Unmarshal(b, &p.list)
	}
}

func (p *pairingStore) save() {
	b, _ := json.Marshal(p.list)
	_ = ensureDir()
	_ = writeAtomic(pairingsFile(), b, 0o600)
}

func tokenHash(t string) string { s := sha256.Sum256([]byte(t)); return hex.EncodeToString(s[:]) }

// issue makes a token for a newly paired browser. The oldest pairings beyond the limit are dropped.
func (p *pairingStore) issue(name, how string) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.load()
	tok := randomHex(32)
	now := time.Now().UnixMilli()
	p.list = append(p.list, pairingRec{ID: randomHex(4), Name: clipLabel(name), Hash: tokenHash(tok), Created: now, Last: now, How: how})
	if len(p.list) > pairingsKeep {
		p.list = p.list[len(p.list)-pairingsKeep:]
	}
	p.save()
	return tok
}

// valid says whether a token is one a paired browser holds (and notes when it was last used, at most once a minute).
func (p *pairingStore) valid(tok string) bool {
	if len(tok) < 32 {
		return false
	}
	h := tokenHash(tok)
	p.mu.Lock()
	defer p.mu.Unlock()
	p.load()
	for i := range p.list {
		if subtle.ConstantTimeCompare([]byte(p.list[i].Hash), []byte(h)) == 1 {
			if time.Since(p.touch[p.list[i].ID]) > tokenTouchEach {
				p.touch[p.list[i].ID] = time.Now()
				p.list[i].Last = time.Now().UnixMilli()
				p.save()
			}
			return true
		}
	}
	return false
}

func (p *pairingStore) all() []pairingRec {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.load()
	out := append([]pairingRec(nil), p.list...)
	sort.Slice(out, func(i, j int) bool { return out[i].Last > out[j].Last })
	for i := range out {
		out[i].Hash = "" // never listed
	}
	return out
}

func (p *pairingStore) revoke(id string, all bool) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.load()
	var keep []pairingRec
	n := 0
	for _, r := range p.list {
		if all || r.ID == id {
			n++
			continue
		}
		keep = append(keep, r)
	}
	p.list = keep
	if n > 0 {
		p.save()
	}
	return n
}

// ── a limit on guessing ─────────────────────────────────────────────────────────────────────

type failState struct {
	n     int
	until time.Time
	hold  time.Duration
}

type guessLimiter struct {
	mu     sync.Mutex
	by     map[string]*failState
	recent []time.Time
	now    func() time.Time
}

func (g *guessLimiter) clock() time.Time {
	if g.now != nil {
		return g.now()
	}
	return time.Now()
}

func addrOf(r *http.Request) string {
	h, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return h
}

// wait is how long an address must wait before a pairing attempt is looked at (0: go ahead).
func (g *guessLimiter) wait(addr string) time.Duration {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.clock()
	if s := g.by[addr]; s != nil && now.Before(s.until) {
		return s.until.Sub(now)
	}
	keep := g.recent[:0]
	for _, t := range g.recent {
		if now.Sub(t) < time.Minute {
			keep = append(keep, t)
		}
	}
	g.recent = keep
	if len(g.recent) >= failGlobalCap {
		return 10 * time.Second
	}
	return 0
}

func (g *guessLimiter) failed(addr string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.by == nil {
		g.by = map[string]*failState{}
	}
	now := g.clock()
	g.recent = append(g.recent, now)
	s := g.by[addr]
	if s == nil {
		if len(g.by) > 1000 { // an attacker with many addresses must not grow this without end
			g.by = map[string]*failState{}
		}
		s = &failState{}
		g.by[addr] = s
	}
	s.n++
	if s.n >= failFree {
		if s.hold == 0 {
			s.hold = failHold
		} else {
			s.hold = min(s.hold*2, failHoldMax)
		}
		s.until = now.Add(s.hold)
		s.n = 0
	}
}

func (g *guessLimiter) ok(addr string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.by, addr)
}

// ── pairing ─────────────────────────────────────────────────────────────────────────────────

// pair swaps a one-time code (from `zod-daemon pair`) or the daemon's password for this browser's own token. Only an allowed origin may ask, and guessing is limited.
func (d *Daemon) pair(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, 405, map[string]any{"ok": false, "error": "use POST"})
		return
	}
	addr := addrOf(r)
	if wait := d.guesses.wait(addr); wait > 0 {
		w.Header().Set("Retry-After", fmt.Sprint(int(wait.Seconds())+1))
		writeJSON(w, 429, map[string]any{"ok": false, "error": fmt.Sprintf("too many wrong tries: wait %d seconds", int(wait.Seconds())+1), "retryAfter": int(wait.Seconds()) + 1})
		return
	}
	var body struct {
		Code     string `json:"code"`
		Password string `json:"password"`
		Name     string `json:"name"`
	}
	_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body)
	how := ""
	d.pairMu.Lock()
	if d.pairCode != "" && time.Now().Before(d.pairExp) && subtle.ConstantTimeCompare([]byte(strings.ToUpper(strings.TrimSpace(body.Code))), []byte(d.pairCode)) == 1 {
		d.pairCode = ""
		how = "code"
	}
	d.pairMu.Unlock()
	if how == "" && passwordSet() {
		// the field "code" is also tried as the password, so one input box on the app serves both
		if checkPassword(body.Password) || checkPassword(body.Code) {
			how = "password"
		}
	}
	if how == "" {
		d.guesses.failed(addr)
		d.logf("a pairing was refused (from %s)", addr)
		msg := "wrong or expired code: run zod-daemon pair for a new one"
		if passwordSet() {
			msg = "wrong password or code (zod-daemon pair prints a new code)"
		}
		writeJSON(w, 403, map[string]any{"ok": false, "error": msg})
		return
	}
	d.guesses.ok(addr)
	name := clipLabel(orStr(body.Name, strings.TrimPrefix(strings.TrimPrefix(r.Header.Get("Origin"), "https://"), "http://")))
	d.pairings.Add(1)
	d.logf("a page paired (%s, by %s)", orStr(name, "no origin"), how)
	writeJSON(w, 200, map[string]any{"ok": true, "token": d.tokens.issue(orStr(name, "a browser"), how)})
}

// POST /api/daemon/password { password, current? }: sets the password from the web app. It needs a token (an admin or a paired browser's), so on a fresh daemon the browser is first paired
// with the one-time code; changing an existing password also needs the current one, and wrong guesses of it are held off like wrong pairings. It can not remove the password: that is
// zod-daemon password clear, on the computer itself.
func (d *Daemon) passwordAPI(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, 405, map[string]any{"ok": false, "error": "use POST"})
		return
	}
	var b struct {
		Password string `json:"password"`
		Current  string `json:"current"`
	}
	_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&b)
	addr := addrOf(r)
	if passwordSet() {
		if wait := d.guesses.wait(addr); wait > 0 {
			writeJSON(w, 429, map[string]any{"ok": false, "error": fmt.Sprintf("too many wrong tries: wait %d seconds", int(wait.Seconds())+1)})
			return
		}
		if !checkPassword(b.Current) {
			d.guesses.failed(addr)
			writeJSON(w, 403, map[string]any{"ok": false, "error": "the current password is wrong"})
			return
		}
		d.guesses.ok(addr)
	}
	if err := setPassword(b.Password); err != nil {
		writeJSON(w, 400, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	d.logf("the password was set from a paired page")
	writeJSON(w, 200, map[string]any{"ok": true})
}

// GET /api/daemon/pairings, POST /api/daemon/pairings/revoke {id} | {all:true}
func (d *Daemon) pairingsAPI(w http.ResponseWriter, r *http.Request) {
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/daemon/pairings"), "/")
	switch {
	case rest == "" && r.Method == http.MethodGet:
		writeJSON(w, 200, map[string]any{"ok": true, "pairings": d.tokens.all(), "password": passwordSet()})
	case rest == "revoke" && r.Method == http.MethodPost:
		var b struct {
			ID  string `json:"id"`
			All bool   `json:"all"`
		}
		_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&b)
		if b.ID == "" && !b.All {
			writeJSON(w, 400, map[string]any{"ok": false, "error": "which one? send {\"id\": ...} or {\"all\": true}"})
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "revoked": d.tokens.revoke(b.ID, b.All)})
	default:
		writeJSON(w, 405, map[string]any{"ok": false, "error": "GET the list; POST revoke"})
	}
}

// ── the command line ─────────────────────────────────────────────────────────────────────────

// readSecretLine reads a line without showing it (where the system lets a program do that).
func readSecretLine(prompt string) (string, error) {
	fmt.Fprint(os.Stderr, prompt)
	hide := runtime.GOOS != "windows"
	if hide {
		c := exec.Command("stty", "-echo")
		c.Stdin = os.Stdin
		if c.Run() != nil {
			hide = false
		} else {
			defer func() {
				c := exec.Command("stty", "echo")
				c.Stdin = os.Stdin
				_ = c.Run()
				fmt.Fprintln(os.Stderr)
			}()
		}
	}
	s, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil && s == "" {
		return "", err
	}
	return strings.TrimRight(s, "\r\n"), nil
}

// zod-daemon password set | clear | status;  zod-daemon pairings [list|revoke <id>|revoke --all]
func cliPassword(a []string) error {
	sub := "status"
	if len(a) > 0 {
		sub = a[0]
	}
	switch sub {
	case "status":
		if passwordSet() {
			fmt.Println("a password is set (the web app can pair with it, from this computer or another)")
		} else {
			fmt.Println("no password: the web app pairs with a one-time code from zod-daemon pair. Set one with: zod-daemon password set")
		}
	case "set":
		pw := os.Getenv("ZOD_DAEMON_NEW_PASSWORD")
		if pw == "" {
			p1, err := readSecretLine("New password (at least 12 characters): ")
			if err != nil {
				return err
			}
			p2, err := readSecretLine("Again: ")
			if err != nil {
				return err
			}
			if p1 != p2 {
				return errors.New("the two did not match; nothing was changed")
			}
			pw = p1
		}
		if err := setPassword(pw); err != nil {
			return err
		}
		fmt.Println("password set. Browsers already paired stay paired; revoke any with: zod-daemon pairings revoke <id>")
	case "clear":
		if err := os.Remove(passwordFile()); err != nil && !os.IsNotExist(err) {
			return err
		}
		fmt.Println("password removed")
	default:
		return errors.New("usage: zod-daemon password set|clear|status")
	}
	return nil
}

func cliPairings(a []string) error {
	sub := "list"
	if len(a) > 0 {
		sub = a[0]
	}
	switch sub {
	case "list":
		out, err := api("GET", "/api/daemon/pairings", nil)
		if err != nil {
			return err
		}
		list, _ := out["pairings"].([]any)
		if len(list) == 0 {
			fmt.Println("no browser is paired")
		}
		for _, x := range list {
			p, _ := x.(map[string]any)
			fmt.Printf("%-10s %-34s paired %s  last used %s  (by %v)\n", p["id"], p["name"], time.UnixMilli(int64(num(p["created"]))).Format("2006-01-02 15:04"), time.UnixMilli(int64(num(p["last"]))).Format("2006-01-02 15:04"), p["how"])
		}
	case "revoke":
		body := map[string]any{}
		if len(a) > 1 && a[1] == "--all" {
			body["all"] = true
		} else if len(a) > 1 {
			body["id"] = a[1]
		} else {
			return errors.New("usage: zod-daemon pairings revoke <id>|--all")
		}
		b, _ := json.Marshal(body)
		out, err := api("POST", "/api/daemon/pairings/revoke", b)
		if err != nil {
			return err
		}
		fmt.Printf("revoked %.0f\n", num(out["revoked"]))
	default:
		return errors.New("usage: zod-daemon pairings [list|revoke <id>|revoke --all]")
	}
	return nil
}
