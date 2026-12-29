package main

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/zodagent/zod-daemon/observe"
)

// The daemon's own refusals. They are spelled once, here, so that the note kept of a refusal (observe.Why) is read from the same words the person is shown, and a test fails if the two
// ever drift apart.
const (
	msgPaused         = "the Zod daemon is paused: tools are off (zod-daemon resume)"
	msgNoToolPrefix   = "no tool "
	msgGroupOffPrefix = "access to "
	msgGroupOffMiddle = " is switched off on this daemon"
)

func msgGroupOff(group string) string {
	return msgGroupOffPrefix + group + msgGroupOffMiddle + " (on this computer: zod-daemon access " + group + " on)"
}

// callTool is the one door a tool call goes through (MCP, the control API, the steps of a script, the steps of browser_act): it runs the call (callToolShaped) and notes how it came out
// in d.observed. The note is shadow-only (see package observe): nothing reads it to act. A step inside run_script or browser_act counts as a call of its own, next to the call that started it.
func (d *Daemon) callTool(ctx context.Context, name string, args map[string]any) map[string]any {
	start := time.Now()
	who := callerOf(ctx)
	inner := who
	inner.nested = true // a call made while this one runs (a step of a script, of a batch, of browser_act) is a step of it
	var res map[string]any
	var sv saved
	if !who.nested { // the cost-saving layer (savings.go) works on what a client asked for, not on the steps a script runs inside it
		res, sv = d.shortcut(who, name, args)
	}
	if res == nil {
		res = d.callToolShaped(withCaller(ctx, inner), name, withoutFresh(name, args))
		if !who.nested {
			sv = d.shape(who, name, args, res)
		}
	}
	o, why := outcomeOf(res)
	ms := time.Since(start).Milliseconds()
	d.observed.Record(o, why, ms)
	ok, errText := o == observe.OK, ""
	if !ok {
		errText = d.errorTextOf(res)
	}
	d.activity.record(who, name, ok, ms, errText) // who, which tool, how it came out: never the arguments or the answer
	if !who.nested {
		d.savings.count(name, sv)
		d.sessions.record(who, callRecord{T: time.Now().UnixMilli(), Tool: name, Args: keptArgs(args), Result: d.keptResult(res), OK: ok, Ms: ms, Error: errText, Raw: sv.Raw, Sent: sv.Sent, How: sv.How}, d.exposed)
	}
	return res
}

// outcomeOf reads how a finished call came out from its answer: no error is ok; an error that is one of the daemon's own refusals is refused, with why; any other error is a failure of the
// tool. It looks at nothing else in the answer and keeps nothing of it.
func outcomeOf(res map[string]any) (observe.Outcome, observe.Why) {
	if isErr, _ := res["isError"].(bool); !isErr {
		return observe.OK, observe.WhyNone
	}
	var msg string
	if content, ok := res["content"].([]any); ok && len(content) > 0 {
		if first, ok := content[0].(map[string]any); ok {
			var body struct {
				Error string `json:"error"`
			}
			if text, _ := first["text"].(string); json.Unmarshal([]byte(text), &body) == nil {
				msg = body.Error
			}
		}
	}
	switch {
	case msg == msgPaused:
		return observe.Refused, observe.WhyPaused
	case strings.HasPrefix(msg, msgGroupOffPrefix) && strings.Contains(msg, msgGroupOffMiddle):
		return observe.Refused, observe.WhyGroupOff
	case strings.HasPrefix(msg, msgNoToolPrefix):
		return observe.Refused, observe.WhyUnknownTool
	}
	return observe.Failed, observe.WhyNone
}

// acquireSlot waits for one of the routine slots (at most maxParallel routines run at once) and says whether it got one. While it has to wait, the routine counts as backlog in d.observed;
// a free slot is taken at once and counts as nothing. It gives up, without a slot, when ctx ends.
func (d *Daemon) acquireSlot(ctx context.Context) bool {
	select {
	case slots <- struct{}{}:
		return true
	default:
	}
	done := d.observed.Wait()
	defer done()
	select {
	case slots <- struct{}{}:
		return true
	case <-ctx.Done():
		return false
	}
}

// withoutFresh is the arguments without `fresh`, for the tools that go on to the Chrome extension (it is for this daemon's saving layer, not for the page).
func withoutFresh(name string, args map[string]any) map[string]any {
	if _, has := args["fresh"]; !has || !sameAgain[name] {
		return args
	}
	cp := make(map[string]any, len(args))
	for k, v := range args {
		if k != "fresh" {
			cp[k] = v
		}
	}
	return cp
}
