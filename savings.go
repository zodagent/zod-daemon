package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
)

// The cost-saving layer. Every tool call that comes in through MCP goes through it, so any client (Claude Code, Cursor, Claude Desktop) is spared tokens and requests, not only the Zod app.
// It does three things and nothing else, each one safe to explain and to check:
//
//  1. compact: an answer that is JSON loses its indentation (json.Compact: the same data, fewer bytes). Every tool, every caller.
//  2. unchanged: a file an MCP client read a moment ago and has not changed since is not sent again: it gets a short note saying so (and how to get it anyway: fresh: true). Per session, fs_read only.
//  3. replay: the same web_fetch or web_search asked again within 90 seconds is answered from the first answer, with no new request to the web.
//
// What it saved is counted in bytes (what the tools answered against what the client was given), per session and in all, and shown in the status and in each answer's _meta.zod. Bytes are not
// tokens and not money: they are the number a client can check. Nothing here decides anything with a model; the decision models still live in the Zod app's hub (see research/full-harness
// in zod-pwa), and a step-by-step controller is not part of this layer.

const (
	unchangedFor = 30 * time.Minute
	replayFor    = 90 * time.Second
	replayMax    = 64      // answers kept for replay
	replayBytes  = 2 << 20 // an answer bigger than this is not kept
	readNotesMax = 4000
)

type readNote struct {
	at    time.Time
	size  int64
	mtime int64
	raw   int // the size of the answer the client was given then
	seq   int
}

// what a client was last shown of a page or a screen: a picture or a page read that comes out the same again is not sent again
type shownNote struct {
	at  time.Time
	sha string
	raw int
}

type replayEntry struct {
	at  time.Time
	res map[string]any
	raw int
}

type toolSaving struct {
	Calls     int64 `json:"calls"`
	RawBytes  int64 `json:"rawBytes"`
	SentBytes int64 `json:"sentBytes"`
	Unchanged int64 `json:"unchanged"`
	Replayed  int64 `json:"replayed"`
}

type savingsLedger struct {
	mu      sync.Mutex
	started time.Time
	calls   int64
	raw     int64
	sent    int64
	notes   int64 // calls that were unchanged stubs
	replays int64
	by      map[string]*toolSaving
	reads   map[string]readNote
	cache   map[string]replayEntry
	readSeq int
	shown   map[string]shownNote
	now     func() time.Time
}

func (l *savingsLedger) clock() time.Time {
	if l.now != nil {
		return l.now()
	}
	return time.Now()
}

func (l *savingsLedger) init() {
	if l.by == nil {
		l.by = map[string]*toolSaving{}
		l.reads = map[string]readNote{}
		l.cache = map[string]replayEntry{}
		l.shown = map[string]shownNote{}
		l.started = l.clock()
	}
}

// textBytes is the size of the text an answer carries (what costs tokens; images are counted as they are).
func textBytes(res map[string]any) int {
	n := 0
	if content, ok := res["content"].([]any); ok {
		for _, c := range content {
			if m, ok := c.(map[string]any); ok {
				if t, ok := m["text"].(string); ok {
					n += len(t)
				} else if t, ok := m["data"].(string); ok {
					n += len(t)
				}
			}
		}
	}
	return n
}

// compactAnswer removes the indentation of every text part of an answer that is JSON, in place.
func compactAnswer(res map[string]any) {
	content, ok := res["content"].([]any)
	if !ok {
		return
	}
	for _, c := range content {
		m, ok := c.(map[string]any)
		if !ok || m["type"] != "text" {
			continue
		}
		t, _ := m["text"].(string)
		s := strings.TrimSpace(t)
		if len(s) < 2 || (s[0] != '{' && s[0] != '[') {
			continue
		}
		var buf bytes.Buffer
		if json.Compact(&buf, []byte(s)) == nil && buf.Len() < len(t) {
			m["text"] = buf.String()
		}
	}
}

func setMeta(res map[string]any, saved int, how string) {
	if how == "" {
		return
	}
	res["_meta"] = map[string]any{"zod": map[string]any{"savedBytes": max(saved, 0), "how": how}}
}

// sameAgain are the tools whose answer is a picture or a page read: asked twice with nothing changed, the second answer is a short note.
var sameAgain = map[string]bool{"browser_screenshot": true, "computer_screenshot": true, "browser_snapshot": true}

// fingerprint is a short hash of what an answer shows: its picture(s), else its text.
func fingerprint(res map[string]any) (string, bool) {
	content, _ := res["content"].([]any)
	h := sha256.New()
	pics := 0
	for _, c := range content {
		if m, ok := c.(map[string]any); ok && m["type"] == "image" {
			d, _ := m["data"].(string)
			h.Write([]byte(d))
			pics++
		}
	}
	if pics == 0 {
		for _, c := range content {
			if m, ok := c.(map[string]any); ok && m["type"] == "text" {
				t, _ := m["text"].(string)
				h.Write([]byte(t))
			}
		}
	}
	return hex.EncodeToString(h.Sum(nil)[:12]), pics > 0
}

// dropRepeat replaces an answer that came out the same as the one this session was last given with a short note: the picture is taken out, or the page text.
func dropRepeat(res map[string]any, name string, hadPic bool, at time.Time) {
	content, _ := res["content"].([]any)
	var keep []any
	for _, c := range content {
		m, ok := c.(map[string]any)
		switch {
		case !ok:
			keep = append(keep, c)
		case m["type"] == "image":
		case m["type"] == "text" && !hadPic && sameAgain[name]:
		default:
			keep = append(keep, c)
		}
	}
	what := "the page reads the same"
	if hadPic {
		what = "the picture is identical"
	}
	b, _ := json.Marshal(map[string]any{"unchanged": true, "note": "Not sent again: " + what + " as at your " + name + " at " + at.Format("15:04:05") + ". Pass fresh:true to get it anyway."})
	res["content"] = append(keep, map[string]any{"type": "text", "text": string(b)})
}

func replayable(name string) bool { return name == "web_fetch" || name == "web_search" }

func argsKey(name string, args map[string]any) string {
	cp := make(map[string]any, len(args))
	for k, v := range args {
		if k != "fresh" {
			cp[k] = v
		}
	}
	b, _ := json.Marshal(cp) // map keys are sorted: the same arguments give the same key
	return name + "|" + string(b)
}

// shortcut answers a call without running it, when it can: an unchanged file for an MCP client, or a recent identical web answer. nil means "run it".
func (d *Daemon) shortcut(who caller, name string, args map[string]any) (map[string]any, saved) {
	l := &d.savings
	if argBool(args, "fresh", false) || who.hub {
		return nil, saved{}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.init()
	now := l.clock()
	if replayable(name) {
		e, ok := l.cache[argsKey(name, args)]
		if !ok || now.Sub(e.at) > replayFor {
			return nil, saved{}
		}
		res := make(map[string]any, len(e.res)+1)
		for k, v := range e.res {
			res[k] = v
		}
		setMeta(res, 0, "replay")
		return res, saved{How: "replay", Raw: e.raw, Sent: e.raw}
	}
	if name == "fs_read" && strings.HasPrefix(who.session, "mcp-") {
		p, err := expand(argStr(args, "path"))
		if err != nil {
			return nil, saved{}
		}
		fi, err := os.Stat(p)
		if err != nil || fi.IsDir() {
			return nil, saved{}
		}
		n, ok := l.reads[readKey(who.session, p, args)]
		if !ok || now.Sub(n.at) > unchangedFor || n.size != fi.Size() || n.mtime != fi.ModTime().UnixNano() {
			return nil, saved{}
		}
		stub := map[string]any{
			"unchanged": true,
			"path":      p,
			"note":      fmt.Sprintf("Not sent again: this file has not changed since your read at %s (same size and modified time). Use what you read then, or pass fresh:true to get it again.", n.at.Format("15:04:05")),
		}
		b, _ := json.Marshal(stub)
		res := textOut(string(b), false)
		setMeta(res, max(n.raw-len(b), 0), "unchanged")
		return res, saved{How: "unchanged", Raw: n.raw, Sent: len(b)}
	}
	return nil, saved{}
}

func readKey(session, p string, args map[string]any) string {
	return fmt.Sprintf("%s|%s|%d|%d|%s", session, p, int64(argNum(args, "offset", 0)), int64(argNum(args, "limit", 0)), argStr(args, "encoding"))
}

// saved is what the layer did to one call.
type saved struct {
	How       string
	Raw, Sent int
}

// shape trims an answer that was run: compacts it, and remembers what a later call can be spared. It returns what it did.
func (d *Daemon) shape(who caller, name string, args map[string]any, res map[string]any) saved {
	l := &d.savings
	raw := textBytes(res)
	compactAnswer(res)
	sent := textBytes(res)
	sv := saved{Raw: raw, Sent: sent}
	if sent < raw {
		sv.How = "compact"
		setMeta(res, raw-sent, "compact")
	}
	if isErr, _ := res["isError"].(bool); isErr {
		return sv
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.init()
	now := l.clock()
	if sameAgain[name] && strings.HasPrefix(who.session, "mcp-") && !argBool(args, "fresh", false) {
		fp, hadPic := fingerprint(res)
		key := argsKey(name, args) + "|" + who.session
		if n, ok := l.shown[key]; ok && n.sha == fp && now.Sub(n.at) < unchangedFor {
			dropRepeat(res, name, hadPic, n.at)
			sv.Sent = textBytes(res)
			sv.How = "unchanged"
			setMeta(res, raw-sv.Sent, "unchanged")
			return sv
		}
		if len(l.shown) >= readNotesMax {
			l.shown = map[string]shownNote{}
		}
		l.shown[key] = shownNote{at: now, sha: fp, raw: sent}
	}
	if replayable(name) && sent <= replayBytes {
		if len(l.cache) >= replayMax {
			for k, e := range l.cache {
				if now.Sub(e.at) > replayFor {
					delete(l.cache, k)
				}
			}
			if len(l.cache) >= replayMax { // all still fresh: drop the oldest
				var ok string
				var oa time.Time
				for k, e := range l.cache {
					if ok == "" || e.at.Before(oa) {
						ok, oa = k, e.at
					}
				}
				delete(l.cache, ok)
			}
		}
		l.cache[argsKey(name, args)] = replayEntry{at: now, res: res, raw: sent}
	}
	if name == "fs_read" && strings.HasPrefix(who.session, "mcp-") {
		if p, err := expand(argStr(args, "path")); err == nil {
			if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
				if len(l.reads) >= readNotesMax {
					l.reads = map[string]readNote{}
				}
				l.readSeq++
				l.reads[readKey(who.session, p, args)] = readNote{at: now, size: fi.Size(), mtime: fi.ModTime().UnixNano(), raw: sent, seq: l.readSeq}
			}
		}
	}
	return sv
}

// count adds one call to the totals.
func (l *savingsLedger) count(name string, sv saved) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.init()
	t := l.by[name]
	if t == nil {
		t = &toolSaving{}
		l.by[name] = t
	}
	l.calls++
	t.Calls++
	l.raw += int64(sv.Raw)
	l.sent += int64(sv.Sent)
	t.RawBytes += int64(sv.Raw)
	t.SentBytes += int64(sv.Sent)
	switch sv.How {
	case "unchanged":
		l.notes++
		t.Unchanged++
	case "replay":
		l.replays++
		t.Replayed++
	}
}

// snapshot is the numbers for the status and for GET /api/daemon/savings.
func (l *savingsLedger) snapshot() map[string]any {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.init()
	spared := max(l.raw-l.sent, 0)
	return map[string]any{
		"since": l.started.UnixMilli(), "calls": l.calls, "rawBytes": l.raw, "sentBytes": l.sent, "savedBytes": spared,
		"unchanged": l.notes, "replayed": l.replays,
		"percent": percent(spared, l.raw),
	}
}

func percent(a, b int64) float64 {
	if b <= 0 {
		return 0
	}
	return float64(int(float64(a)/float64(b)*1000+0.5)) / 10
}

func (l *savingsLedger) byTool() map[string]toolSaving {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make(map[string]toolSaving, len(l.by))
	for k, v := range l.by {
		out[k] = *v
	}
	return out
}

// GET /api/daemon/savings: the totals, and each tool's.
func (d *Daemon) savingsAPI(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, 405, map[string]any{"ok": false, "error": "use GET"})
		return
	}
	by := d.savings.byTool()
	names := make([]string, 0, len(by))
	for n := range by {
		names = append(names, n)
	}
	sort.Strings(names)
	rows := make([]any, 0, len(names))
	for _, n := range names {
		t := by[n]
		rows = append(rows, map[string]any{"tool": n, "calls": t.Calls, "rawBytes": t.RawBytes, "sentBytes": t.SentBytes, "unchanged": t.Unchanged, "replayed": t.Replayed})
	}
	writeJSON(w, 200, map[string]any{"ok": true, "totals": d.savings.snapshot(), "tools": rows,
		"how": "bytes, not tokens: what the tools answered against what the client was given; compact (JSON without indentation), unchanged (a file read again with no change) and replay (the same web request again within 90 s)"})
}
