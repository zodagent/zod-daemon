package hub

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"
)

// The decision harness: the loop in which the decision model chooses each step and the chat model only writes words (and the arguments the decision model cannot read off the request).
// Each cycle is one decision; what it leads to is one of four things, each its own small function: call a tool, consult the chat model for one step (the decision model is not sure),
// ask the person, or answer. Without a usable decision model the plain loop runs, in which the chat model calls the tools itself; every call in both passes the same gate.

const (
	maxConsults = 3 // after this many unsure steps in a run, the turn ends with an account of what was done
	sameLimit   = 4 // the same step this many times in a row ends the loop with an account
	maxReroutes = 2
	maxStale    = 3 // browser steps in a row that changed nothing on the page
	emergency   = "emergency fallback: the decision model is not answering"
	rerouteNote = "Going in circles: the next step must be a route not tried yet (another tool of the family, the page of the item itself, or the screen with computer_screenshot and computer_click). Do not repeat a step that has failed or returned the same."
)

func secs(ms int64) string {
	if ms < 1000 {
		return fmt.Sprintf("%d ms", ms)
	}
	if ms < 10000 {
		return fmt.Sprintf("%.1f s", float64(ms)/1000)
	}
	return fmt.Sprintf("%d s", (ms+500)/1000)
}

// decision shows what the decision model did as a row in the reply (the "Decided: …" line the chat already draws).
func (r *run) decision(text0 string, ok bool, ms int64, verb string) {
	text := text0
	if r.label != "" {
		text = "[" + r.label + "] " + text0
	}
	id := rid("d")
	r.mu.Lock()
	at := len(r.text)
	r.mu.Unlock()
	args := map[string]any{"decision": text}
	if verb != "" {
		args["verb"] = verb
	}
	if r.models != nil {
		args["models"] = r.models
	}
	r.start()
	r.emit(map[string]any{"kind": "tool_start", "mid": r.mid, "run": map[string]any{"id": id, "name": "decision", "status": "running", "doing": text, "args": args, "startedAt": time.Now().UnixMilli(), "at": at}})
	status := "error"
	if ok {
		status = "success"
	}
	patch := map[string]any{"status": status, "result": clipRunes(text, 400), "durationMs": ms}
	r.emit(map[string]any{"kind": "tool_end", "mid": r.mid, "rid": id, "patch": patch})
	r.mu.Lock()
	r.toolRuns = append(r.toolRuns, map[string]any{"id": id, "name": "decision", "status": status, "args": args, "result": patch["result"], "at": at})
	r.mu.Unlock()
}

func (r *run) noteTime(kind string, ms int64) {
	r.mu.Lock()
	r.times = append(r.times, turnTime{kind, ms})
	r.mu.Unlock()
}

// turn is one request to the chat model, timed: the row says first word and whole answer.
func (r *run) turn(rq TurnReq, sink Sink) (Turn, error) {
	rq.Note = func(text, verb string, ok bool) { r.decision(text, ok, 0, verb) }
	r.mu.Lock()
	at := len(r.text)
	r.mu.Unlock()
	t, err := r.model.Turn(r.ctx, rq, sink)
	if err != nil {
		return t, err
	}
	r.noteTime("model", t.TotalMS)
	if r.model.Label() == "" && t.TotalMS > 0 {
		r.decisionAt(fmt.Sprintf("%s: first word after %s, whole answer in %s", orDefault(rq.Label, "The chat model"), secs(t.FirstMS), secs(t.TotalMS)), true, t.TotalMS, "Timed", at)
	}
	return t, nil
}

func (r *run) decisionAt(text string, ok bool, ms int64, verb string, at int) {
	r.decision(text, ok, ms, verb)
	r.mu.Lock()
	if n := len(r.toolRuns); n > 0 {
		r.toolRuns[n-1]["at"] = at
	}
	r.mu.Unlock()
}

// printer sends the chat model's words into the reply (not for a quiet part), cleaned of tool-call tags.
type printer struct {
	r     *run
	clean cleaner
	first bool
	said  strings.Builder
}

func (r *run) printer() *printer { return &printer{r: r, first: true} }

func (p *printer) show(t string) {
	if t == "" {
		return
	}
	p.said.WriteString(t)
	if p.r.quiet {
		return
	}
	out := t
	p.r.mu.Lock()
	sep := p.first && p.r.text != "" && !strings.HasSuffix(p.r.text, " ") && !strings.HasSuffix(p.r.text, "\n")
	p.r.mu.Unlock()
	if sep {
		out = "\n\n" + t
	}
	p.first = false
	p.r.token(out)
}

func (p *printer) sink(silent bool) Sink {
	return Sink{
		Text: func(t string) {
			if !silent {
				p.show(p.clean.push(t))
			}
		},
		Think: func(t string) {
			if !p.r.quiet && !silent {
				p.r.think(t)
			}
		},
	}
}

// speak: the chat model writes words; the reply streams into the bubble (brief says what the decision model wants said).
func (r *run) speak(messages []Message, brief string) (string, error) {
	ask := messages
	if brief != "" {
		ask = append(append([]Message(nil), messages...), Message{"role": "system", "content": brief})
	}
	label := "Writing the reply"
	if r.quiet {
		label = "Writing a sub-task result"
	}
	p := r.printer()
	if _, err := r.turn(TurnReq{Messages: flatten(ask), Label: label}, p.sink(false)); err != nil {
		return "", err
	}
	p.show(p.clean.flush())
	if strings.TrimSpace(p.said.String()) == "" && p.clean.cut {
		p.show("I could not put that into words: please ask again.")
	}
	return p.said.String(), nil
}

// askChat is one request to the chat model for tool calls: its words are shown in the reply unless silent.
func (r *run) askChat(messages []Message, offer []ToolDef, force, label string, silent bool) ([]ToolCall, string, error) {
	p := r.printer()
	t, err := r.turn(TurnReq{Messages: messages, Tools: offer, Force: force, Label: label}, p.sink(silent))
	if err != nil {
		return nil, "", err
	}
	if !silent {
		p.show(p.clean.flush())
	}
	return t.Calls, p.said.String(), nil
}

// flatten is the chat as plain text, so a provider that rejects tool calls without a tool list still takes it when words are asked for.
func flatten(messages []Message) []Message {
	out := make([]Message, len(messages))
	for i, m := range messages {
		switch {
		case m["role"] == "tool":
			out[i] = Message{"role": "user", "content": "[a tool returned]\n" + str(m["content"])}
		case m["tool_calls"] != nil:
			var calls []string
			for _, c := range asList(m["tool_calls"]) {
				f := asMap(asMap(c)["function"])
				calls = append(calls, str(f["name"])+" "+shownArgs(str(f["arguments"])))
			}
			out[i] = Message{"role": "assistant", "content": strings.TrimSpace(str(m["content"]) + "[called " + strings.Join(calls, "; ") + "]")}
		default:
			out[i] = m
		}
	}
	return out
}

// shownArgs is a call's arguments as the writing voice reads them: cut, and said to be cut, or it tells the person that the file it just wrote is incomplete.
func shownArgs(args string) string {
	if n := len([]rune(args)); n > 200 {
		return clipRunes(args, 200) + fmt.Sprintf(" (shortened here only: all %d characters were sent)", n)
	}
	return args
}

// ── the budget: how long one run may go on ────────────────────────────────────────────────────────────────────────────────

type budget struct {
	began                      time.Time
	seconds, calls, stepsLimit int
}

func budgetOf(s map[string]any) *budget {
	within := func(v any, lo, hi, def int) int {
		if f, ok := v.(float64); ok && int(f) >= lo && int(f) <= hi {
			return int(f)
		}
		return def
	}
	seconds, calls, steps := 300, 80, 40
	if truthy(s["yolo"]) { // a job that was handed over may take its time: the checks for going in circles end a hopeless one long before this
		seconds, calls, steps = 1200, 250, 100
	}
	return &budget{began: time.Now(), seconds: within(s["runSeconds"], 20, 3600, seconds), calls: within(s["runModelCalls"], 4, 1000, calls), stepsLimit: within(s["runSteps"], 1, 200, steps)}
}

// over is "" while there is budget left, else what ran out.
func (b *budget) over(r *run, step int) string {
	if step >= b.stepsLimit {
		return fmt.Sprintf("%d steps", b.stepsLimit)
	}
	if time.Since(b.began) >= time.Duration(b.seconds)*time.Second {
		return fmt.Sprintf("%d seconds", b.seconds)
	}
	r.mu.Lock()
	n := len(r.times)
	r.mu.Unlock()
	if n >= b.calls {
		return fmt.Sprintf("%d model calls", b.calls)
	}
	return ""
}

// ── the loops ─────────────────────────────────────────────────────────────────────────────────────────────────────────────

func (r *run) converse() error {
	if r.decider != nil {
		r.models = map[string]any{"chat": r.chatName(), "decision": r.decider.Model}
		b := budgetOf(r.settings)
		if done, err := r.ultraRun(b, r.tools); done {
			return err
		}
		_, err := r.decided(r.messages, r.tools, 0, b)
		return err
	}
	return r.plain(noDecider, budgetOf(r.settings), 0)
}

func (r *run) chatName() string {
	if r.model != nil && r.model.Label() != "" {
		return r.model.Label()
	}
	return r.provider.Model
}

func (r *run) objective() string {
	for i := len(r.messages) - 1; i >= 0; i-- {
		if r.messages[i]["role"] == "user" {
			return str(r.messages[i]["content"])
		}
	}
	return ""
}

// plain is the loop without a decision model: ask, stream the answer, run the tools it asks for, and go round again until it answers in words (at most maxPlainStep times).
func (r *run) plain(why string, b *budget, from int) error {
	for n := 0; n < maxPlainStep; n++ {
		step := from + n
		if over := b.over(r, step); over != "" {
			r.stopped("the limit of " + over)
			return nil
		}
		if r.aborted() {
			return r.ctx.Err()
		}
		r.compact()
		p := r.printer()
		later := n > 0
		first := true
		sink := p.sink(false)
		inner := sink.Text
		sink.Text = func(t string) {
			if first && later {
				r.mu.Lock()
				sep := r.text != "" && !strings.HasSuffix(r.text, " ") && !strings.HasSuffix(r.text, "\n")
				r.mu.Unlock()
				if sep {
					t = "\n\n" + t
				}
			}
			first = false
			inner(t)
		}
		t, err := r.turn(TurnReq{Messages: r.messages, Tools: r.tools, Label: "The chat model"}, sink)
		if err != nil {
			return err
		}
		p.show(p.clean.flush())
		if len(t.Calls) == 0 {
			return nil
		}
		calls := make([]ToolCall, len(t.Calls))
		var names []string
		for i, c := range t.Calls {
			calls[i] = c
			if c.ID == "" {
				calls[i].ID = fmt.Sprintf("call_%d_%d", step, i)
			}
			names = append(names, c.Name)
		}
		r.decision(fmt.Sprintf("Chose %s (%s)", strings.Join(names, ", "), why), true, 0, "")
		for i := range calls {
			calls[i] = r.withContent(calls[i])
		}
		tc := []any{}
		for _, c := range calls {
			tc = append(tc, map[string]any{"id": c.ID, "type": "function", "function": map[string]any{"name": c.Name, "arguments": orDefault(c.Args, "{}")}})
		}
		var content any
		if t.Text != "" {
			content = t.Text
		}
		r.messages = append(r.messages, Message{"role": "assistant", "content": content, "tool_calls": tc})
		for _, c := range calls {
			r.messages = append(r.messages, Message{"role": "tool", "tool_call_id": c.ID, "content": r.useTool(c)})
			if r.aborted() {
				return r.ctx.Err()
			}
		}
		r.ageResults(r.messages)
		if n == maxPlainStep-1 {
			r.stopped("several steps")
		}
	}
	return nil
}

func (r *run) stopped(what string) {
	r.token("\n\n(I stopped at " + what + ". Tell me to go on if you want me to continue.)")
}

// loopState is what one decided loop keeps between cycles.
type loopState struct {
	b                  *budget
	tools              []ToolDef
	history            []Step
	before             int
	conversation       []Talk
	last               *Last
	outputs            []string
	recalled           bool
	consults, reroutes int
	reroutedAt         int
	mode, objective    string
	planned            bool
	messages           []Message
	tabs               []tabRef          // the browser's tabs as last listed
	files              []string          // the files last listed
	page               *pageView         // the page as last read
	stale              int               // browser steps in a row that left the page as it was
	seen               map[string]string // what each call (tool and arguments) returned last
	rested             map[string]int    // tools that led nowhere, and the step from which they are offered again
	unformed           int               // calls whose arguments nobody could write
	lastTool           string
}

// rest keeps a tool off the list for the next few steps: it repeated itself or failed twice, so another route is due.
func (ls *loopState) rest(tool string) {
	if tool != "" && tool != "fs_read" {
		ls.rested[tool] = len(ls.history) + 3
	}
}

// decided runs the loop; the value is the words it ended with (a part's report), and the error ends the run.
func (r *run) decided(messages []Message, tools []ToolDef, depth int, b *budget) (string, error) {
	r.messages = messages // (a part of a plan reads its own small context)
	ls := &loopState{b: b, tools: tools, messages: messages, objective: r.objective(), reroutedAt: -1, seen: map[string]string{}, rested: map[string]int{}}
	ls.history = r.journalOf() // what earlier turns of this chat already did
	ls.before = len(ls.history)
	ls.conversation = conversationOf(messages)
	ls.mode = "ask first"
	if truthy(r.settings["yolo"]) {
		ls.mode = "auto: the job is handed over; nothing is asked, a missing detail is chosen"
	}
	r.gateObjective, r.gateHistory = ls.objective, &ls.history
	for step := 0; ; step++ {
		if r.aborted() {
			return "", r.ctx.Err()
		}
		if over := b.over(r, step); over != "" {
			r.decision("Stopped at the limit of "+over+`: say "go on" to continue`, false, 0, "")
			return r.speak(ls.messages, withEvidence(fmt.Sprintf("You stopped at the limit of %s. Say what was done and what is left, and that the person can tell you to go on.", over), ls.history[ls.before:]))
		}
		r.messages = ls.messages // (the results of a plan's parts are in the loop's own list)
		r.compact()              // results pile up: what the job no longer needs is set aside before the next decision
		ls.messages = r.messages
		st := DState{Objective: ls.objective, Conversation: ls.conversation, History: ls.history[ls.before:], Earlier: ls.history[:ls.before], Tabs: ls.tabs, Files: ls.files, Page: ls.page, Auto: r.auto(), Last: ls.last, Did: len(ls.history) > ls.before, Mode: ls.mode, Recalled: ls.recalled,
			Rerouted: len(ls.history) == ls.reroutedAt, Screen: r.screen, Pinned: append(append([]string(nil), r.pinned...), ls.page.pageTools()...),
			CanPlan:   !ls.planned && depth < planDepth && r.planBook.nodes+2 <= planNodes && len([]rune(ls.objective)) >= planMinChars,
			Checklist: r.planList.note()}
		choices := ls.rideOut(decisionChoices(tools, ls.history[ls.before:]))
		first := r.decideStep(st, choices)
		if first == nil {
			if r.quiet {
				return "", nil
			}
			r.decision(emergency, false, 0, "Emergency")
			return "", r.plain(emergency, b, step)
		}
		d := r.lookAgain(st, choices, first)
		end, val, err := r.dispatch(ls, d, step, depth)
		if err != nil || end {
			return val, err
		}
	}
}

// decisionChoices are the tools the decision model chooses among: not the checklist (the chat model's own aid), and one tool search a run (asked again and again, it never got to a tool).
func decisionChoices(tools []ToolDef, mine []Step) []ToolDef {
	searched := false
	for _, h := range mine {
		if strings.HasPrefix(h.Gist, "tools_search") {
			searched = true
		}
	}
	var out []ToolDef
	for _, t := range tools {
		if t.Name == "plan_update" || (searched && t.Name == "tools_search") {
			continue
		}
		out = append(out, t)
	}
	return out
}

// rideOut leaves out the tools that are resting.
func (ls *loopState) rideOut(tools []ToolDef) []ToolDef {
	var out []ToolDef
	for _, t := range tools {
		if ls.rested[t.Name] <= len(ls.history) {
			out = append(out, t)
		}
	}
	if len(out) == 0 {
		return tools
	}
	return out
}

func conversationOf(messages []Message) []Talk {
	var talk []Talk
	for _, m := range messages {
		if s, ok := m["content"].(string); ok && strings.TrimSpace(s) != "" && (m["role"] == "user" || m["role"] == "assistant") {
			talk = append(talk, Talk{str(m["role"]), s})
		}
	}
	if len(talk) > 0 {
		talk = talk[:len(talk)-1]
	}
	return talk
}

func withEvidence(brief string, steps []Step) string {
	if len(steps) == 0 {
		return brief
	}
	var l []string
	for _, s := range steps {
		l = append(l, "- "+s.Gist)
	}
	return brief + "\nWhat the steps returned (use it, do not invent more, and do not quote tool names):\n" + strings.Join(l, "\n")
}

// readsOnly: whether a tool only looks and needs no arguments, so it may run beside another.
func (r *run) readsOnly(tools []ToolDef) func(string) bool {
	return func(name string) bool {
		for _, t := range tools {
			if t.Name == name {
				return riskOf(name, nil) == "safe" && len(asList(t.Parameters["required"])) == 0
			}
		}
		return false
	}
}

// decideStep is the decision model's choice for this cycle; nil when it gave none (twice). One more try before the emergency path: a passing failure should not cost it the loop.
func (r *run) decideStep(st DState, tools []ToolDef) *Decision {
	var d *Decision
	t0 := time.Now()
	for attempt := 0; attempt < 2 && d == nil; attempt++ {
		var err error
		d, err = r.decider.Decide(r.ctx, st, tools, r.readsOnly(tools))
		r.noteTime("decision", time.Since(t0).Milliseconds())
		if err != nil && r.aborted() {
			return nil
		}
	}
	if d == nil {
		return nil
	}
	d.MS = time.Since(t0).Milliseconds()
	if sameRun(st.History) >= sameLimit && d.Op == "call" { // the same step succeeded again and again: plain code, not a model
		return &Decision{Op: "answer", Why: "the same step four times", Brief: "The same step succeeded several times. Say what it returned and what is left."}
	}
	return d
}

// sameRun is how many times in a row the last step's gist repeats at the end of the history.
func sameRun(h []Step) int {
	n := 0
	for i := len(h) - 1; i >= 0 && h[i].Gist == h[len(h)-1].Gist; i-- {
		n++
	}
	return n
}

// lookAgain: an unsure decision gets one more look from the decision model, with only its own best candidates on offer (a choice among three is easier than among twenty-four).
func (r *run) lookAgain(st DState, tools []ToolDef, d *Decision) *Decision {
	if d.Op != "defer" || len(d.Candidates) < 2 {
		return d
	}
	r.decision(fmt.Sprintf("Not sure (%s): looking again at %s", d.Why, strings.Join(d.Candidates, ", ")), true, d.MS, "")
	var some []ToolDef
	for _, t := range tools {
		if contains(d.Candidates, t.Name) {
			some = append(some, t)
		}
	}
	if again := r.decideStep(st, some); again != nil && again.Op != "defer" {
		return again
	}
	return d
}

func (r *run) showChoice(d *Decision) {
	text := "Chose to answer"
	switch d.Op {
	case "call":
		text = "Chose " + d.Name
	case "ask":
		text = "Chose to ask you"
	case "plan":
		text = "Chose to split the job into parts"
	}
	if d.Why != "" {
		text += ": " + d.Why
	}
	parts := []string{text}
	if d.Scores != "" {
		parts = append(parts, d.Scores)
	}
	parts = append(parts, secs(d.MS))
	r.decision(strings.Join(parts, " · "), true, d.MS, "")
}

// dispatch is what the decision leads to. It reports whether the loop is over, and the words if so.
func (r *run) dispatch(ls *loopState, d *Decision, step, depth int) (bool, string, error) {
	if d.Stuck && ls.reroutes < maxReroutes { // going in circles: take another route before ending
		ls.reroutes++
		ls.rest(ls.lastTool)
		ls.history = append(ls.history, Step{Gist: rerouteNote})
		ls.reroutedAt = len(ls.history)
		r.decision(fmt.Sprintf("Going in circles (%s): taking a route not tried yet, %d of %d", d.Why, ls.reroutes, maxReroutes), false, d.MS, "")
		return false, "", nil
	}
	if ls.stale >= maxStale && d.Op == "call" && strings.HasPrefix(d.Name, "browser_") { // the page has not moved for several steps: the chat model, which reads all of it, takes one step or answers
		ls.stale = 0
		if ls.consults < maxConsults {
			return r.consult(ls, &Decision{Op: "defer", Unfinished: true, Why: "the page has not changed for several steps", Candidates: d.Candidates})
		}
		text, err := r.speak(ls.messages, withEvidence("The page stopped changing. Answer the person now from what it shows: what was found or done, and what is left if anything.", ls.history[ls.before:]))
		return true, text, err
	}
	if d.Op == "plan" { // a plan is tried once per run: the parts run, and the decision model then decides what is next
		ls.planned = true
		r.showChoice(d)
		r.splitAndRun(ls, depth)
		return false, "", r.ctxErr()
	}
	if d.Op == "answer" && !r.quiet && len(ls.history) > ls.before && ls.consults < maxConsults {
		if left := notYetUsed(ls.objective, ls.history[ls.before:]); len(left) > 0 { // not finished: one more step, chosen by the chat model
			return r.consult(ls, &Decision{Op: "defer", Why: "the request also names " + strings.Join(left, ", ") + ", which no step has used"})
		}
	}
	if d.Unfinished && r.auto() && ls.consults < maxConsults { // it would end with the job half done: the chat model takes the next step, or its words are the answer
		return r.consult(ls, &Decision{Op: "defer", Unfinished: true, Why: "the job is not judged done yet", Scores: d.Scores, MS: d.MS, Candidates: d.Candidates})
	}
	if d.Op == "defer" && ls.consults < maxConsults {
		return r.consult(ls, d)
	}
	if d.Op != "call" {
		r.showChoice(d)
		brief := d.Brief
		if brief == "" && len(ls.history) > ls.before {
			brief = "Answer the person now: what was done, and what is left if anything."
		}
		if r.quiet && d.Op == "answer" && len(ls.outputs) > 0 && len(strings.Join(ls.outputs, "\n")) <= 500 {
			return true, strings.Join(ls.outputs, "\n"), nil
		}
		text, err := r.speak(ls.messages, withEvidence(brief, ls.history[ls.before:]))
		return true, text, err
	}
	r.showChoice(d)
	calls, say := r.callsOf(ls, d, step)
	if say != "" && r.auto() && ls.unformed < 2 { // nobody to ask: another route
		ls.unformed++
		ls.rest(d.Name)
		ls.history = append(ls.history, Step{Gist: d.Name + " -> failed: its arguments are not known yet; find them with another tool first"})
		return false, "", r.ctxErr()
	}
	if say != "" {
		text, err := r.speak(ls.messages, say)
		return true, text, err
	}
	r.took(ls, calls)
	return false, "", r.ctxErr()
}

func (r *run) ctxErr() error {
	if r.aborted() {
		return r.ctx.Err()
	}
	return nil
}

func (r *run) consulted(text string, d *Decision) {
	parts := []string{text}
	if d.Why != "" {
		parts = append(parts, d.Why)
	}
	if d.Scores != "" {
		parts = append(parts, d.Scores)
	}
	if d.MS > 0 {
		parts = append(parts, secs(d.MS))
	}
	r.decision(strings.Join(parts, " · "), true, d.MS, "Consulted")
}

// consult: the decision model is not sure after its second look: it consults the chat model for ONE step among its best candidates. A tool call it returns goes through the gate like
// any other and the loop goes on with the decision model; words it returns end the turn. The chat model never owns the loop.
func (r *run) consult(ls *loopState, d *Decision) (bool, string, error) {
	ls.consults++
	r.consulted("Not sure, so consulting the chat model for one step", d)
	// the whole short list, not only the three the decision model could not choose between: when it is unsure, the right tool is often not among them
	offer := ls.rideOut(ls.tools)
	if r.decider != nil {
		offer = r.decider.shortlist(offer, said(DState{Objective: ls.objective, Conversation: ls.conversation}), ls.history[ls.before:], shortN, append(append([]string(nil), r.pinned...), d.Candidates...))
	}
	ask := ls.messages
	if d.Unfinished {
		ask = append(append([]Message(nil), ask...), Message{"role": "system", "content": unfinished})
	}
	calls, words, err := r.askChat(ask, offer, "", "Consulting the chat model for one step", false)
	if err != nil {
		return true, "", err
	}
	var picked []ToolCall
	for i, c := range calls {
		for _, t := range offer {
			if t.Name == c.Name {
				picked = append(picked, ToolCall{fmt.Sprintf("%sconsult_%d_%d", labelID(r.label), ls.consults, i), c.Name, orDefault(c.Args, "{}")})
				break
			}
		}
	}
	if len(picked) == 0 {
		return true, words, nil
	}
	r.took(ls, picked)
	return false, "", r.ctxErr()
}

func labelID(l string) string { return reNonWord.ReplaceAllString(l, "") }

// took runs the calls of a step and keeps what they returned for the part's result.
func (r *run) took(ls *loopState, calls []ToolCall) {
	r.messages = ls.messages
	for i, c := range calls {
		if c.Name == "memory_recall" {
			ls.recalled = true
		}
		calls[i] = r.withContent(c)
	}
	// one cycle's tool calls, side by side (the looking ones need no approval)
	tc := []any{}
	for _, c := range calls {
		tc = append(tc, map[string]any{"id": c.ID, "type": "function", "function": map[string]any{"name": c.Name, "arguments": c.Args}})
	}
	ls.messages = append(ls.messages, Message{"role": "assistant", "content": nil, "tool_calls": tc})
	outs := make([]string, len(calls))
	var wg sync.WaitGroup
	for i, c := range calls {
		wg.Add(1)
		go func() { defer wg.Done(); outs[i] = r.useTool(c) }()
	}
	wg.Wait()
	for i, c := range calls {
		ls.messages = append(ls.messages, Message{"role": "tool", "tool_call_id": c.ID, "content": outs[i]})
		ok := !strings.HasPrefix(outs[i], "Error: ")
		if ok && c.Name == "browser_tabs" {
			ls.tabs = tabsIn(outs[i])
		}
		if ok && c.Name == "fs_list" {
			ls.files = filesIn(outs[i])
		}
		if was, again := ls.seen[c.Name+c.Args]; again && was == outs[i] || !ok && ls.lastTool == c.Name && ls.last != nil && !ls.last.OK {
			ls.rest(c.Name) // the same call with the same answer, or a second failure in a row: something else is next
		}
		ls.seen[c.Name+c.Args], ls.lastTool = outs[i], c.Name
		seen, room := outs[i], 100
		if p := pageOf(c.Name, outs[i], ls.page); ok && p != nil {
			if p.same(ls.page) {
				ls.stale++
			} else {
				ls.stale = 0
			}
			ls.page, seen, room = p, p.says(), 220
		}
		res := "failed"
		if ok {
			res = "ok"
		}
		ls.history = append(ls.history, Step{Gist: fmt.Sprintf("%s %s -> %s: %s", c.Name, clipRunes(c.Args, 80), res, clipRunes(reSpace.ReplaceAllString(seen, " "), room))})
		ls.last = &Last{OK: ok, Text: clipRunes(seen, lastLen), Outside: ok && fromOutside(c.Name)} // a failure is the tool's own words, not a page's: only content that was read counts as outside
		ls.outputs = append(ls.outputs, c.Name+": "+clipRunes(outs[i], 300))
	}
	r.ageResults(ls.messages)
	r.messages = ls.messages
}

// callsOf is the calls of one decision: its tool with arguments (the decision model's or the chat model's) and the looks beside it. A string means the arguments could not be formed.
func (r *run) callsOf(ls *loopState, d *Decision, step int) ([]ToolCall, string) {
	var tool *ToolDef
	for i := range ls.tools {
		if ls.tools[i].Name == d.Name {
			tool = &ls.tools[i]
		}
	}
	args := d.Args
	if d.Name == "tools_search" { // looking for a tool: the request is the query, no model has to rewrite it
		args, d.Missing = map[string]any{"query": clipRunes(said(DState{Objective: ls.objective, Conversation: ls.conversation}), 400)}, nil
	}
	if args == nil || len(d.Missing) > 0 || (tool != nil && wantsWords(*tool, args)) {
		text := "Consulting the chat model for the arguments of " + d.Name
		if len(d.Missing) > 0 {
			text += ": " + strings.Join(d.Missing, ", ")
		}
		r.consulted(text, &Decision{})
		if tool != nil {
			if w := r.writeArgs(ls.messages, *tool, d.Args, d.Missing); w != nil {
				args = w
				for k, v := range d.Args {
					args[k] = v
				}
			} else {
				args = nil
			}
		}
	}
	if args == nil {
		return nil, "You could not form the arguments for " + d.Name + ". Say what you need to know, and ask the person for it."
	}
	var calls []ToolCall
	b, _ := json.Marshal(args)
	calls = append(calls, ToolCall{fmt.Sprintf("%scall_%d_0", labelID(r.label), step), d.Name, string(b)})
	for i, n := range d.Also {
		calls = append(calls, ToolCall{fmt.Sprintf("%scall_%d_%d", labelID(r.label), step, i+1), n, "{}"})
	}
	return calls, ""
}

// lookers need nothing said to be useful, though they are not on the list of tools that never ask.
var lookers = setOf("computer_screenshot", "computer_controls", "computer_windows", "computer_screen_size", "browser_settle", "browser_eval")

// sidelines only tune how a call is made: their defaults are right, and never worth a chat request.
var sidelines = setOf("then", "encoding", "button", "modifiers", "shotId", "space", "screenshots", "cwd", "env", "shell", "format")

// wantsWords: whether a call that has all it needs should still go to the chat model: it changes something and takes words nobody has read off the request yet. A tool that only looks
// runs with its defaults, at no cost.
func wantsWords(t ToolDef, args map[string]any) bool {
	if riskOf(t.Name, args) == "safe" || lookers[t.Name] {
		return false
	}
	props, _ := propsOf(t)
	if _, aimed := args["ref"]; aimed && t.Name == "browser_click" {
		return false // it knows what to click
	}
	for _, p := range props {
		if _, have := args[p.name]; !have && !sidelines[p.name] && !isEnum(p.def) && contains([]string{"string", "array", "object"}, str(p.def["type"])) {
			return true
		}
	}
	return false
}

// writeArgs are the arguments of a tool the decision model chose that it could not read off the request, written by the chat model (made to call exactly that tool); nil when it cannot.
func (r *run) writeArgs(messages []Message, tool ToolDef, known map[string]any, missing []string) map[string]any {
	set := ""
	if len(known) > 0 {
		kb, _ := json.Marshal(known)
		set = "These arguments are already set, keep them: " + string(kb) + "."
		if len(missing) > 0 {
			set += " Give the missing ones: " + strings.Join(missing, ", ") + "."
		}
		set += " "
	}
	rule := theTexts().ArgRule
	if r.auto() {
		rule = strings.TrimSpace(autoArgs)
	}
	ask := append(r.argMessages(messages), Message{"role": "system", "content": set + rule + contentRule(tool.Name)})
	calls, _, err := r.askChat(ask, []ToolDef{tool}, tool.Name, "Writing the arguments of "+tool.Name, true)
	if err != nil {
		return nil
	}
	for _, c := range calls {
		if c.Name == tool.Name {
			args := parseArgs(c.Args)
			if gaps := unsaid(args, tool.Name); len(gaps) > 0 {
				_, required := propsOf(tool)
				for _, g := range gaps {
					if !r.auto() || required[g] {
						return nil // something the person never gave: not a call, a question
					}
					delete(args, g) // (nobody to ask, and the tool does without it)
				}
			}
			return args
		}
	}
	return map[string]any{}
}

var filled = map[string][]string{"chat_manage": {"id"}, "zod_open": {"chat"}, "fs_write": {"content"}} // (the text of a file is Zod's to write: withContent fills it)

// unsaid are the names of the arguments written as null (not given): a value the person never gave must be asked for, not made up.
func unsaid(args map[string]any, tool string) []string {
	var out []string
	for k, v := range args {
		if isGap(v) && !contains(filled[tool], k) {
			out = append(out, k)
		}
	}
	return out
}

func parseArgs(text string) map[string]any {
	var v map[string]any
	if json.Unmarshal([]byte(orDefault(text, "{}")), &v) != nil || v == nil {
		return map[string]any{}
	}
	return v
}

func (r *run) totalRow(began time.Time) {
	r.mu.Lock()
	times := append([]turnTime(nil), r.times...)
	r.mu.Unlock()
	if len(times) < 2 {
		return
	}
	var dn, mn int
	var ds, ms int64
	for _, t := range times {
		if t.kind == "decision" {
			dn++
			ds += t.ms
		} else {
			mn++
			ms += t.ms
		}
	}
	var said []string
	if dn > 0 {
		said = append(said, fmt.Sprintf("%d decision%s %s", dn, plur(dn), secs(ds)))
	}
	if mn > 0 {
		said = append(said, fmt.Sprintf("%d chat model request%s %s", mn, plur(mn), secs(ms)))
	}
	r.decision(fmt.Sprintf("The whole reply took %s: %s, the rest tools and waiting", secs(time.Since(began).Milliseconds()), strings.Join(said, ", ")), true, 0, "")
}

func plur(n int) string {
	if n > 1 {
		return "s"
	}
	return ""
}
