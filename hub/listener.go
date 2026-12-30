package hub

import (
	"context"
	"sync"
	"time"
)

// Listen mode. The person tells an MCP client (Claude Code, say) to listen to Zod: it calls zod_listen in a loop, and while it does, the model part of the person's own chats is answered by
// it instead of by the model the person configured. Every chat run of the owner is the same decision harness as ever; where it needs words the run waits for the listener, the next
// zod_listen returns the ask, and the client's answer goes back into the run. Chats, runs and settings stay in the daemon's folder and the window follows them live. When the client stops
// listening (no call for a minute, or stop), the owner's own configured model answers again with nothing to switch. The client chooses nothing for the owner beyond words: the gate,
// the settings, Auto mode and the owner's approvals work as they always did.

const (
	listenActive = time.Minute
	listenAnswer = 3 * time.Minute
	listenWait   = 25 * time.Second
)

type listenerT struct {
	h        *Hub
	mu       sync.Mutex
	who      *Caller
	lastPoll time.Time
	queue    []Ask
	writers  map[string]*Writer
	wake     chan struct{}
}

func newListener(h *Hub) *listenerT {
	return &listenerT{h: h, writers: map[string]*Writer{}, wake: make(chan struct{}, 1)}
}

func (l *listenerT) outstandingLocked() bool {
	for _, a := range l.queue {
		if w := l.writers[str(a["id"])]; w != nil && w.Pending() != nil && w.Pending()["id"] == a["id"] {
			return true
		}
	}
	return false
}

func (l *listenerT) activeLocked() bool {
	if l.h.Settings()["llmListener"] == false || l.who == nil {
		return false
	}
	return time.Since(l.lastPoll) < listenActive || l.outstandingLocked()
}

func (l *listenerT) Active() bool { l.mu.Lock(); defer l.mu.Unlock(); return l.activeLocked() }

// Status is who listens, for the window.
func (l *listenerT) Status() map[string]any {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := map[string]any{"active": l.activeLocked(), "client": "", "session": ""}
	if l.who != nil {
		out["client"], out["session"] = l.who.Client, l.who.Session
	}
	return out
}

func (l *listenerT) changed() {
	l.h.Emit("", map[string]any{"kind": "state_patch", "patch": map[string]any{"listener": l.Status()}})
}

func (l *listenerT) say(text string) {
	l.h.notes.Add(note{"id": "listen-" + newID(""), "kind": "info", "title": text})
}

// writerFor is a writer for a chat run of the owner while a client is listening; nil when none is (the run uses the configured model).
func (l *listenerT) writerFor(runID string) *Writer {
	l.mu.Lock()
	if !l.activeLocked() {
		l.mu.Unlock()
		return nil
	}
	label := orDefault(l.who.Client, "listener")
	l.mu.Unlock()
	var w *Writer
	w = NewWriter(WriterOptions{IDPrefix: runID + ":", History: true, Label: label, AnswerTimeout: listenAnswer, OnAsk: func(a Ask) {
		l.mu.Lock()
		l.writers[str(a["id"])] = w
		ask := Ask{"run": runID}
		for k, v := range a {
			ask[k] = v
		}
		l.queue = append(l.queue, ask)
		l.mu.Unlock()
		select {
		case l.wake <- struct{}{}:
		default:
		}
	}})
	return w
}

// take is the oldest ask that is still out (one whose run ended or gave up is dropped), or nil.
func (l *listenerT) take() Ask {
	for i := 0; i < len(l.queue); i++ {
		a := l.queue[i]
		if w := l.writers[str(a["id"])]; w != nil && w.Pending() != nil && w.Pending()["id"] == a["id"] {
			l.queue = append(l.queue[:i], l.queue[i+1:]...)
			return a
		}
		l.queue = append(l.queue[:i], l.queue[i+1:]...)
		i--
	}
	return nil
}

func (l *listenerT) release(who Caller) map[string]any {
	l.mu.Lock()
	was := l.who != nil && l.who.Session == who.Session
	var ws []*Writer
	if was {
		l.who = nil
		seen := map[*Writer]bool{}
		for _, w := range l.writers {
			if !seen[w] {
				seen[w] = true
				ws = append(ws, w)
			}
		}
	}
	l.mu.Unlock()
	if was {
		for _, w := range ws {
			w.Cancel(orDefault(who.Client, "the listening client") + " stopped listening: send it again and your own model answers") // a run waiting for its answer does not wait for ever
		}
		l.say(orDefault(who.Client, "The client") + " stopped listening: your own model answers again.")
		l.changed()
	}
	return map[string]any{"ok": true, "state": "stopped"}
}

// Poll is one zod_listen call: take the answer (if any) into its run, then wait for the next ask.
func (l *listenerT) Poll(ctx context.Context, who Caller, answer any, stop bool) map[string]any {
	if stop {
		return l.release(who)
	}
	l.h.Refresh() // the owner may have switched listening off since
	l.mu.Lock()
	l.lastPoll = time.Now()
	attached := l.who != nil && l.who.Session == who.Session
	if !attached {
		if l.h.Settings()["llmListener"] == false {
			l.mu.Unlock()
			return map[string]any{"ok": false, "error": "the person has switched listening off in Zod (Settings > Models)"}
		}
		c := who
		l.who = &c
	}
	l.mu.Unlock()
	if !attached {
		l.say(orDefault(who.Client, "A client") + " is listening: it answers for your chats while it does.")
		l.changed()
	}
	if answer != nil {
		a, ok := ParseAnswer(answer)
		l.mu.Lock()
		w := l.writers[a.ID]
		l.mu.Unlock()
		if !ok || w == nil || !w.Answer(a) {
			return map[string]any{"ok": false, "error": "that answer is not for an ask that is out (answer.id)"}
		}
		l.mu.Lock()
		delete(l.writers, a.ID)
		l.mu.Unlock()
	}
	wait := l.h.o.ListenWait
	if wait == 0 {
		wait = listenWait
	}
	l.mu.Lock()
	a := l.take()
	l.mu.Unlock()
	if a == nil {
		select {
		case <-l.wake:
		case <-time.After(wait):
		case <-ctx.Done():
		}
		l.mu.Lock()
		l.lastPoll = time.Now()
		a = l.take()
		l.mu.Unlock()
	}
	if a != nil {
		return map[string]any{"ok": true, "state": "ask", "ask": a}
	}
	return map[string]any{"ok": true, "state": "idle", "note": "Nothing asked yet: call zod_listen again."}
}
