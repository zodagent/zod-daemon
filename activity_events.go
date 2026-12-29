package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"time"
)

// GET /api/daemon/events: the activity feed as Server-Sent Events, so the app learns of a call as it finishes instead of asking again and again.
//
//	event: activity   data: one activityItem (id: its seq)
//	event: status     data: the status JSON (/api/daemon/status), when paused, paired or the extension's connection changes (and once when the stream opens)
//	: ping            a comment, every 20 s, so a quiet stream is not taken for a dead one
//
// A reconnecting client sends Last-Event-ID (or ?since=N) and is sent what it missed (up to what the ring still holds); a new one with neither is sent only what happens from now on.
// Each stream costs one goroutine (the request's own) and one wake-up channel, both freed when the client goes away or the daemon quits.

var (
	ssePingEvery  = 20 * time.Second
	sseCheckEvery = 500 * time.Millisecond // how often the status is looked at for a change; cheap, and no hooks needed in every place that changes it
	sseWriteLimit = 10 * time.Second       // a client that does not read for this long is dropped
)

// statusSignature is what a status event is sent for: paused, how many pages have paired, whether the extension is connected (and which).
func (d *Daemon) statusSignature() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	ext := "-"
	if d.current != nil && d.current.hello {
		ext = d.current.name + "/" + d.current.ver
	}
	return fmt.Sprintf("%v|%d|%s|%d", d.paused.Load(), d.pairings.Load(), ext, d.sessions.shape.Load())
}

func (d *Daemon) eventsAPI(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, 405, map[string]any{"ok": false, "error": "use GET"})
		return
	}
	rc := http.NewResponseController(w)
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no")
	send := func(format string, a ...any) bool {
		_ = rc.SetWriteDeadline(time.Now().Add(sseWriteLimit))
		if _, err := fmt.Fprintf(w, format, a...); err != nil {
			return false
		}
		return rc.Flush() == nil
	}

	wake := d.activity.subscribe()
	defer d.activity.unsubscribe(wake)

	last := d.activity.latest()
	if v := r.Header.Get("Last-Event-ID"); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil {
			last = min(n, last)
		}
	}
	if r.URL.Query().Get("since") != "" {
		last = min(max(queryInt(r, "since", 0), 0), last)
	}

	sig := d.statusSignature()
	status := func() bool {
		b, _ := json.Marshal(d.status())
		return send("event: status\ndata: %s\n\n", b)
	}
	if !send(": open\n\n") || !status() {
		return
	}
	storeRev := int64(0)
	_, storeRev = d.hub.changesSince(1 << 62) // a new stream is told of changes from now on; a client that reconnects reads the index again
	flushStore := func() bool {
		changes, latest := d.hub.changesSince(storeRev)
		for _, c := range changes {
			b, _ := json.Marshal(c)
			if !send("event: store\ndata: %s\n\n", b) {
				return false
			}
		}
		storeRev = latest
		return true
	}
	flush := func() bool {
		for {
			_, items := d.activity.since(last, 100)
			if len(items) == 0 {
				return true
			}
			for _, it := range items {
				b, _ := json.Marshal(it)
				if !send("event: activity\nid: %d\ndata: %s\n\n", it.Seq, b) {
					return false
				}
				last = it.Seq
			}
		}
	}
	if !flush() {
		return
	}
	scans := 0
	check := time.NewTicker(sseCheckEvery)
	defer check.Stop()
	ping := time.NewTicker(ssePingEvery)
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-d.quit:
			return
		case <-wake:
			if !flush() {
				return
			}
		case <-check.C:
			if scans++; scans%10 == 0 { // every 5 s: a file changed outside this program (an editor, a sync tool) becomes a store event
				d.hub.index()
			}
			if !flushStore() {
				return
			}
			if s := d.statusSignature(); s != sig {
				sig = s
				if !status() {
					return
				}
			}
		case <-ping.C:
			if !send(": ping\n\n") {
				return
			}
		}
	}
}
