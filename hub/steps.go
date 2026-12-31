package hub

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"
)

// The step API: a third party (an MCP client such as Claude Code) uses the hub's loop without giving it a model. Start begins a run with the caller's task; the run goes on by itself, the
// decision models choosing every step that needs no words, and whenever words are needed it stops and says what it needs (an "ask"). The caller answers the ask with Next, which returns
// the run's next ask or its end. A run belongs to the session that started it, and no other session can read, answer or stop it. The approval of a gated call is the owner's, in a
// window; with none open the call is refused, not left waiting (the caller's own answer is never an approval).

const (
	runsMax     = 24
	perSession  = 3
	keepRuns    = 30 * time.Minute
	defaultWait = 20 * time.Second
	runningNote = "Still working: call zod_next { run } again."
)

type stepRow struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	Result string `json:"result,omitempty"`
}

type stepRun struct {
	id, session, client string
	w                   *Writer
	mu                  sync.Mutex
	text                string
	order               []string
	rows                map[string]*stepRow
	refused             []string
	waiting             string
	done                bool
	err                 string
	endedAt             time.Time
	sig                 chan struct{}
}

func (r *stepRun) wake() {
	select {
	case r.sig <- struct{}{}:
	default:
	}
}

type Steps struct {
	h    *Hub
	mu   sync.Mutex
	runs map[string]*stepRun
	n    int
}

func newSteps(h *Hub) *Steps { return &Steps{h: h, runs: map[string]*stepRun{}} }

func (r *stepRun) onEvent(h *Hub, e map[string]any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	switch e["kind"] {
	case "token":
		r.text += str(e["text"])
	case "tool_start":
		if run := asMap(e["run"]); run["name"] != "decision" {
			id := str(run["id"])
			r.order = append(r.order, id)
			r.rows[id] = &stepRow{Name: str(run["name"]), Status: "running"}
		}
	case "tool_end":
		if row := r.rows[str(e["rid"])]; row != nil {
			p := asMap(e["patch"])
			row.Status, row.Result = str(p["status"]), clipRunes(str(p["result"]), 160)
		}
	case "confirm":
		r.waiting = clipRunes(str(e["text"]), 200)
	case "confirm_resolved":
		r.waiting = ""
	case "refused":
		r.refused = append(r.refused, str(e["text"]))
	case "error":
		r.err = orDefault(str(e["text"]), "the run failed")
		r.wake()
	case "done":
		r.done = true
		r.wake()
	}
}

func (s *Steps) sweep() {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	for id, r := range s.runs {
		if r.done && now.Sub(r.endedAt) > keepRuns {
			delete(s.runs, id)
		}
	}
	for len(s.runs) > runsMax {
		var old *stepRun
		for _, r := range s.runs {
			if r.done && (old == nil || r.endedAt.Before(old.endedAt)) {
				old = r
			}
		}
		if old == nil {
			break
		}
		delete(s.runs, old.id)
	}
}

func (s *Steps) mine(session, id string) *stepRun {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r := s.runs[id]; r != nil && r.session == session {
		return r
	}
	return nil
}

// report is what the caller is told now: its next ask, the end, or "still running" after a wait.
func (s *Steps) report(ctx context.Context, r *stepRun) map[string]any {
	wait := s.h.o.StepWait
	if wait == 0 {
		wait = defaultWait
	}
	idle := func() bool {
		r.mu.Lock()
		defer r.mu.Unlock()
		return !r.done && r.err == "" && r.w.Pending() == nil
	}
	late := time.NewTimer(wait)
	defer late.Stop()
	for over := false; !over && idle(); { // (a signal may be left from the ask just answered: it is not news)
		select {
		case <-r.sig:
		case <-late.C:
			over = true
		case <-ctx.Done():
			over = true
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.done && r.endedAt.IsZero() {
		r.endedAt = time.Now()
	}
	out := map[string]any{"run": r.id}
	switch a := r.w.Pending(); {
	case a != nil && !r.done:
		out["state"], out["ask"] = "ask", a
	case r.err != "":
		out["state"], out["error"] = "error", r.err
		out["did"] = rowsOf(r)
	case r.done:
		out["state"], out["reply"], out["did"] = "done", strings.TrimSpace(r.text), rowsOf(r)
		if len(r.refused) > 0 {
			out["refused"] = r.refused
		}
	default:
		out["state"], out["note"] = "running", runningNote
		if r.waiting != "" {
			out["waitingFor"] = "the person's approval: " + r.waiting
		}
	}
	return out
}

func rowsOf(r *stepRun) []stepRow {
	ids := r.order
	if len(ids) > 12 {
		ids = ids[len(ids)-12:]
	}
	out := []stepRow{}
	for _, id := range ids {
		out = append(out, *r.rows[id])
	}
	return out
}

var reOwnedName = regexp.MustCompile(`^[A-Za-z][\w.-]{0,63}$`)

// Start begins a run for a caller's session.
func (s *Steps) Start(ctx context.Context, who Caller, task string, tools []any) map[string]any {
	s.sweep()
	text := strings.TrimSpace(task)
	if text == "" {
		return map[string]any{"ok": false, "error": "say what to do: task"}
	}
	s.mu.Lock()
	live := 0
	for _, r := range s.runs {
		if r.session == who.Session && !r.done {
			live++
		}
	}
	if live >= perSession {
		s.mu.Unlock()
		return map[string]any{"ok": false, "error": fmt.Sprintf("this session already has %d runs going: finish or stop one", live)}
	}
	if len(s.runs) >= runsMax {
		free := false
		for _, r := range s.runs {
			free = free || r.done
		}
		if !free {
			s.mu.Unlock()
			return map[string]any{"ok": false, "error": "too many runs going"}
		}
	}
	var owned []ToolDef
	for _, t := range tools {
		m := asMap(t)
		if m != nil && reOwnedName.MatchString(str(m["name"])) && len(owned) < 40 {
			owned = append(owned, ToolDef{Name: str(m["name"]), Description: str(m["description"]), Parameters: asMap(m["parameters"])})
		}
	}
	s.n++
	r := &stepRun{id: fmt.Sprintf("agent-%d%s", s.n, newID("")[8:]), session: who.Session, client: who.Client, rows: map[string]*stepRow{}, sig: make(chan struct{}, 1)}
	r.w = NewWriter(WriterOptions{Owned: owned, OnAsk: func(Ask) { r.wake() }})
	s.runs[r.id] = r
	s.mu.Unlock()
	s.h.Refresh()
	c := who
	c.Kind = "mcp"
	go_ := s.h.runner.start(r.id, text, runExtra{caller: &c, writer: r.w, observe: func(e map[string]any) { r.onEvent(s.h, e) }})
	if go_["ok"] != true {
		s.mu.Lock()
		delete(s.runs, r.id)
		s.mu.Unlock()
		return map[string]any{"ok": false, "error": go_["error"]}
	}
	out := s.report(ctx, r)
	out["ok"] = true
	return out
}

// Next answers the ask that is out and returns the next ask or the end.
func (s *Steps) Next(ctx context.Context, who Caller, run string, answer any) map[string]any {
	r := s.mine(who.Session, run)
	if r == nil {
		return map[string]any{"ok": false, "error": "no such run in this session"}
	}
	if answer != nil {
		a, ok := ParseAnswer(answer)
		p := r.w.Pending()
		if !ok || p == nil || p["id"] != a.ID {
			return map[string]any{"ok": false, "error": "that answer is not for the ask that is out (answer.id)"}
		}
		r.w.Answer(a)
	}
	out := s.report(ctx, r)
	out["ok"] = true
	return out
}

// Stop ends a run of the caller's session.
func (s *Steps) Stop(who Caller, run string) map[string]any {
	r := s.mine(who.Session, run)
	if r == nil {
		return map[string]any{"ok": false, "error": "no such run in this session"}
	}
	s.h.runner.Stop(r.id)
	r.w.Cancel("")
	r.mu.Lock()
	done := r.done
	r.mu.Unlock()
	return map[string]any{"ok": true, "stopped": !done}
}

// Runs is how many runs are kept.
func (s *Steps) Runs() int { s.mu.Lock(); defer s.mu.Unlock(); return len(s.runs) }
