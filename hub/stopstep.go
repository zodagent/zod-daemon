package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
)

// Stopping one step of a reply (POST /api/stop-step { runId, step }): the step ends, with every process its command started, and the reply goes on. The model is told that the person
// stopped it, and the same call is not run again in that reply.

// stopGrace is how long a stopped tool has to hand back what it had; one that does not listen is left behind, so the reply never waits for it.
const stopGrace = 3 * time.Second

func stepKey(runID, step string) string { return runID + "\x00" + step }

// openStep is a copy of the run whose context ends when this step alone is stopped, and what to call when the step is over.
func (r *run) openStep(id string) (*run, func()) {
	step := *r // the reply (replyState) is shared; only the context is the step's own
	ctx, cancel := context.WithCancel(r.ctx)
	step.ctx = ctx
	rn, key := r.h.runner, stepKey(r.id, id)
	rn.mu.Lock()
	rn.steps[key] = cancel
	rn.mu.Unlock()
	return &step, func() {
		rn.mu.Lock()
		delete(rn.steps, key)
		rn.mu.Unlock()
		cancel()
	}
}

// StopStep stops one step of a running reply; false when it is not running (any more).
func (rn *Runner) StopStep(runID, step string) bool {
	rn.mu.Lock()
	cancel, ok := rn.steps[stepKey(runID, step)]
	rn.mu.Unlock()
	if ok {
		cancel()
	}
	return ok
}

func callKey(name string, args map[string]any) string {
	b, _ := json.Marshal(args) // (a map's keys come out sorted)
	return name + string(b)
}

func (r *run) halt(name string, args map[string]any) {
	r.mu.Lock()
	r.halted[callKey(name, args)] = true
	r.mu.Unlock()
}

func (r *run) wasHalted(name string, args map[string]any) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.halted[callKey(name, args)]
}

const haltedLead = "Stopped by the person."

// haltedSaid is a stopped step's result. The window knows a stopped step in a saved chat by its first words (toolStop.js of the app).
func haltedSaid(said string, ran bool) string {
	out := haltedLead + " Do not run it again unless they ask."
	if ran && said != "" {
		out += " What it had returned by then:\n" + said
	}
	return out
}

// untilStopped waits for a tool, and after a stop only stopGrace more.
func untilStopped(ctx context.Context, call func() CallResult) CallResult {
	done := make(chan CallResult, 1)
	go func() {
		defer func() {
			if p := recover(); p != nil {
				done <- CallResult{Text: fmt.Sprint("the tool failed: ", p)}
			}
		}()
		done <- call()
	}()
	select {
	case res := <-done:
		return res
	case <-ctx.Done():
	}
	select {
	case res := <-done:
		return res
	case <-time.After(stopGrace):
		return CallResult{Text: "it did not answer the stop, so it was left behind"}
	}
}
