package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"
)

// The writer seam (hub contract 3a, 3c). A caller that brings its own model (an MCP client such as Claude Code) does not give the hub a key: the hub's decision models choose every
// step that needs no words, and wherever a step does need words (the reply, the arguments of a call, a consulted step, a plan, a summary) the run waits here, and the caller's model is
// asked. A Writer is a ChatModel whose answers come from a person-less caller instead of a provider; the loop never knows the difference. One ask at a time, answered by the caller's
// next call. The ask is compact on purpose: the caller pays for every token it reads, and the decision model has already done the thinking.

// Ask is what the caller is asked, and Answer is what it says back.
type Ask = map[string]any

type Answer struct {
	ID    string `json:"id"`
	Text  string `json:"text"`
	Calls []struct {
		ID        string `json:"id"`
		Name      string `json:"name"`
		Arguments any    `json:"arguments"`
	} `json:"calls"`
	Result any   `json:"result"`
	OK     *bool `json:"ok"`
}

// ParseAnswer reads an answer sent by a caller (a map from JSON).
func ParseAnswer(v any) (Answer, bool) {
	b, err := json.Marshal(v)
	var a Answer
	if err != nil || json.Unmarshal(b, &a) != nil || a.ID == "" {
		return a, false
	}
	return a, true
}

// WriterOptions says how a writer behaves.
type WriterOptions struct {
	Owned         []ToolDef
	IDPrefix      string
	Label         string
	History       bool // a chat of the person's goes on over turns: the listener has not seen the earlier ones
	AnswerTimeout time.Duration
	OnAsk         func(Ask)
}

type Writer struct {
	o         WriterOptions
	owned     map[string]ToolDef
	mu        sync.Mutex
	seq       int
	chain     sync.Mutex // one ask at a time: parts of a plan that run together queue up here (the caller is one model)
	waiting   map[string]chan Answer
	pending   Ask
	asks      int
	byKind    map[string]int
	calls     int
	shots     func() []string
	cancelWhy string
}

func NewWriter(o WriterOptions) *Writer {
	if o.AnswerTimeout == 0 {
		o.AnswerTimeout = 10 * time.Minute
	}
	w := &Writer{o: o, owned: map[string]ToolDef{}, waiting: map[string]chan Answer{}, byKind: map[string]int{}}
	for _, t := range o.Owned {
		w.owned[t.Name] = t
	}
	return w
}

func (w *Writer) Label() string { return w.o.Label }
func (w *Writer) OwnedTools() []ToolDef {
	var out []ToolDef
	for _, t := range w.o.Owned {
		out = append(out, t)
	}
	return out
}
func (w *Writer) Owns(name string) bool { _, ok := w.owned[name]; return ok }

// Pending is the ask that is out now (the caller has not answered it), or nil.
func (w *Writer) Pending() Ask {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.pending
}

// Stats says in one clause what the caller's model was asked.
func (w *Writer) Stats() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	var kinds []string
	for _, k := range []string{"reply", "args", "step", "plan", "summarise", "write", "call"} {
		if n := w.byKind[k]; n > 0 {
			kinds = append(kinds, fmt.Sprintf("%d %s", n, k))
		}
	}
	if len(kinds) == 0 {
		return "the client's model was not asked for anything"
	}
	return fmt.Sprintf("the client's model was asked %d time%s (%s)", w.asks, plur(w.asks), strings.Join(kinds, ", "))
}

var errCancelled = errors.New("aborted")

// Answer is the caller's answer to an ask; false when there is no such ask.
func (w *Writer) Answer(a Answer) bool {
	w.mu.Lock()
	ch, ok := w.waiting[a.ID]
	if ok {
		delete(w.waiting, a.ID) // the ask is answered from this moment: whoever looks next sees no ask out
		if w.pending != nil && w.pending["id"] == a.ID {
			w.pending = nil
		}
	}
	w.mu.Unlock()
	if !ok {
		return false
	}
	select {
	case ch <- a:
	default:
	}
	return true
}

// Cancel ends whatever is out (the run was stopped, or the caller went away).
func (w *Writer) Cancel(why string) {
	w.mu.Lock()
	chs := make([]chan Answer, 0, len(w.waiting))
	for id, c := range w.waiting {
		chs = append(chs, c)
		delete(w.waiting, id) // closed once
	}
	w.cancelWhy = why
	w.mu.Unlock()
	for _, c := range chs {
		close(c)
	}
}

func (w *Writer) ask(ctx context.Context, kind string, payload map[string]any) (Answer, error) {
	w.chain.Lock()
	defer w.chain.Unlock()
	w.mu.Lock()
	w.seq++
	id := fmt.Sprintf("%sa%d", w.o.IDPrefix, w.seq)
	a := Ask{"id": id, "kind": kind}
	for k, v := range payload {
		a[k] = v
	}
	ch := make(chan Answer, 1)
	w.waiting[id] = ch
	w.pending = a
	w.asks++
	w.byKind[kind]++
	w.cancelWhy = ""
	w.mu.Unlock()
	defer func() {
		w.mu.Lock()
		delete(w.waiting, id)
		w.pending = nil
		w.mu.Unlock()
	}()
	if w.o.OnAsk != nil {
		w.o.OnAsk(a)
	}
	timer := time.NewTimer(w.o.AnswerTimeout)
	defer timer.Stop()
	select {
	case ans, ok := <-ch:
		if !ok {
			w.mu.Lock()
			why := w.cancelWhy
			w.mu.Unlock()
			if why != "" {
				return Answer{}, errors.New(why)
			}
			return Answer{}, errCancelled
		}
		return ans, nil
	case <-ctx.Done():
		return Answer{}, ctx.Err()
	case <-timer.C:
		return Answer{}, errors.New("the caller did not answer in time")
	}
}

// ── what is asked ───────────────────────────────────────────────────────────────────────────────────────────────────────

var (
	reWritingReply = regexp.MustCompile(`^Writing (the reply|a sub-task)`)
	instructions   = map[string]string{
		"reply": "Write the reply to the person now, in plain words.",
		"args":  "Call the tool below with its arguments filled in from the request.",
		"step":  "Choose the next step: call one of the tools below, or answer in words if nothing more is needed.",
		"plan":  "Answer with only the JSON asked for.",
	}
)

// kindOf is what each request of the harness is, as an ask kind.
func kindOf(rq TurnReq) string {
	switch {
	case rq.Force != "":
		return "args"
	case strings.HasPrefix(rq.Label, "Planning"):
		return "plan"
	case strings.HasPrefix(rq.Label, "Consulting"):
		return "step"
	case reWritingReply.MatchString(rq.Label):
		return "reply"
	case len(rq.Tools) > 0:
		return "step"
	}
	return "reply"
}

const returned = "[a tool returned]"

func isResult(m Message) bool {
	return m["role"] == "tool" || (m["role"] == "user" && strings.HasPrefix(str(m["content"]), returned))
}
func isSteps(m Message) bool {
	return isResult(m) || (m["role"] == "user" && strings.HasPrefix(str(m["content"]), "[The parts of the job"))
}

// compactAsk is the part of a harness conversation a caller needs: the request, what the steps returned, and what the harness asks now. Not Zod's own system prompt, not the earlier chat.
func compactAsk(messages []Message) map[string]any {
	const max = 600
	at := -1
	for i, m := range messages {
		if m["role"] == "user" && !isSteps(m) {
			at = i
		}
	}
	request := ""
	if at >= 0 {
		request = str(messages[at]["content"])
	}
	after := messages[at+1:]
	var asks []string
	for _, m := range after {
		if m["role"] == "system" {
			asks = append(asks, str(m["content"]))
		}
	}
	askText := strings.Join(asks, "\n")
	var steps []string
	if !strings.Contains(askText, "What the steps returned") { // a brief for a reply already lists them; only a request that does not (a step to choose) needs them said
		for _, m := range after {
			if isSteps(m) {
				steps = append(steps, clipRunes(strings.TrimSpace(reSpace.ReplaceAllString(strings.Replace(str(m["content"]), returned, "", 1), " ")), 400))
			}
		}
		if len(steps) > 6 {
			steps = steps[len(steps)-6:]
		}
	}
	own := ""
	if len(messages) > 0 && messages[0]["role"] == "system" && at == 1 { // an ask for words that is not about a chat (a plan) carries its own system text: that is the instruction
		if s := str(messages[0]["content"]); len(s) < 1500 && !strings.HasPrefix(strings.ToLower(s), "you are zod") {
			own = s
		}
	}
	out := map[string]any{"request": clipRunes(request, max*3), "ask": clipRunes(strings.Join(nonEmpty(own, askText), "\n"), max*3)}
	if len(steps) > 0 {
		out["steps"] = steps
	}
	return out
}

func nonEmpty(l ...string) []string {
	var out []string
	for _, s := range l {
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}

// earlierOf is the talk before the request of a chat (the last few turns), for a listener that has no context of its own.
func earlierOf(messages []Message) []string {
	var talk []Message
	for _, m := range messages {
		if s, ok := m["content"].(string); ok && strings.TrimSpace(s) != "" && (m["role"] == "user" || m["role"] == "assistant") && !isSteps(m) {
			talk = append(talk, m)
		}
	}
	if len(talk) > 0 {
		talk = talk[:len(talk)-1]
	}
	if len(talk) > 6 {
		talk = talk[len(talk)-6:]
	}
	var out []string
	for _, m := range talk {
		out = append(out, str(m["role"])+": "+clipRunes(reSpace.ReplaceAllString(str(m["content"]), " "), 300))
	}
	return out
}

// Turn: the caller's model writes. Its text goes to the sink in one piece; its tool calls come back as calls.
func (w *Writer) Turn(ctx context.Context, rq TurnReq, sink Sink) (Turn, error) {
	kind := kindOf(rq)
	offered := rq.Tools
	if rq.Force != "" {
		offered = nil
		for _, t := range rq.Tools {
			if t.Name == rq.Force {
				offered = append(offered, t)
			}
		}
	}
	t0 := time.Now()
	p := compactAsk(rq.Messages)
	p["instruction"] = orDefault(instructions[kind], instructions["reply"])
	if w.shots != nil {
		if s := w.shots(); len(s) > 0 {
			if len(s) > 3 {
				s = s[len(s)-3:]
			}
			p["images"] = s // what the steps showed (a screenshot): the client's model looks at it
		}
	}
	if w.o.History {
		if e := earlierOf(rq.Messages); len(e) > 0 {
			p["earlier"] = e
		}
	}
	if len(offered) > 0 { // names only: the caller has their definitions (the daemon's own tool list, and the tools it gave)
		var names []string
		if len(offered) > 12 {
			for k := range w.owned {
				names = append(names, k)
			}
			names = append(names, "(any tool of the daemon)")
		} else {
			for _, t := range offered {
				names = append(names, t.Name)
			}
		}
		p["tools"] = names
	}
	if rq.Force != "" {
		p["must"] = rq.Force
	}
	got, err := w.ask(ctx, kind, p)
	if err != nil {
		return Turn{}, err
	}
	t := Turn{Text: got.Text, TotalMS: time.Since(t0).Milliseconds()}
	for i, c := range got.Calls {
		args := ""
		switch a := c.Arguments.(type) {
		case string:
			args = a
		case nil:
			args = "{}"
		default:
			b, _ := json.Marshal(a)
			args = string(b)
		}
		t.Calls = append(t.Calls, ToolCall{ID: orDefault(c.ID, fmt.Sprintf("caller_%d", i)), Name: c.Name, Args: args})
	}
	if t.Text != "" && sink.Text != nil {
		sink.Text(t.Text)
	}
	return t, nil
}

// Words: text the caller writes for the summary of a long chat or a tool that writes (llm_write).
func (w *Writer) Words(ctx context.Context, kind, system, text string) (string, error) {
	got, err := w.ask(ctx, kind, map[string]any{"instruction": clipRunes(system, 600), "request": clipRunes(text, 2400)})
	return got.Text, err
}

// CallTool: a tool the caller owns. The call is handed back, and its result is what comes back from the caller's next call.
func (w *Writer) CallTool(ctx context.Context, c ToolCall) (bool, string, string) {
	w.mu.Lock()
	w.calls++
	w.mu.Unlock()
	got, err := w.ask(ctx, "call", map[string]any{"tool": c.Name, "arguments": orDefault(c.Args, "{}")})
	if err != nil {
		return false, err.Error(), ""
	}
	res := ""
	if got.Result != nil {
		res = str(got.Result)
	} else {
		res = got.Text
	}
	return got.OK == nil || *got.OK, res, ""
}
