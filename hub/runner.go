package hub

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Chat runs. A run takes the person's words, lets the decision model choose each step (or, with none, the chat model), runs the tools through the gate, and streams the reply as the
// same events the window has always drawn. The chat is saved as its markdown file after each turn. One run per chat; the events say how it goes.

const (
	resultKeep   = 12000
	approvalWait = 2 * time.Minute // nobody answered: it counts as a no (the card says so), or the run would wait for ever and every message after it would queue behind it
	noDecider    = "no decision model linked, so the chat model chooses the step: Settings › Models"
	maxPlainStep = 12
)

// runExtra is what a start carries besides the words. Only the hub itself sets caller and writer (the step API and listen mode), never a request body.
type runExtra struct {
	model     string
	folder    string
	hasFolder bool
	sub       bool
	persona   string
	only      []string
	ui        string
	caller    *Caller
	writer    ChatModel
	observe   func(ev map[string]any) // the step API sees the run's events (its words, its steps, an approval it waits for, its end)
}

type pendingAsk struct {
	resolve chan bool
	runID   string
	timer   *time.Timer
}

// Runner is every run of a hub.
type Runner struct {
	h       *Hub
	mu      sync.Mutex
	active  map[string]context.CancelFunc
	steps   map[string]context.CancelFunc // the steps being taken, by stepKey: each can be stopped without the rest of its reply
	pending map[string]*pendingAsk
	jmu     sync.Mutex // one journal write at a time: parallel steps lose no line
}

func newRunner(h *Hub) *Runner {
	return &Runner{h: h, active: map[string]context.CancelFunc{}, steps: map[string]context.CancelFunc{}, pending: map[string]*pendingAsk{}}
}

func clock() string { return time.Now().Format("3:04 PM") }

func rid(p string) string { return newID(p) }

// Running is the chats that are answering.
func (rn *Runner) Running() []string {
	rn.mu.Lock()
	defer rn.mu.Unlock()
	out := []string{}
	for id := range rn.active {
		out = append(out, id)
	}
	return out
}

func (rn *Runner) isRunning(id string) bool {
	rn.mu.Lock()
	defer rn.mu.Unlock()
	_, ok := rn.active[id]
	return ok
}

// Stop ends a run and answers its open questions with no.
func (rn *Runner) Stop(id string) bool {
	rn.mu.Lock()
	cancel, ok := rn.active[id]
	var asks []string
	for k, p := range rn.pending {
		if p.runID == id {
			asks = append(asks, k)
		}
	}
	rn.mu.Unlock()
	if ok {
		cancel()
	}
	for _, k := range asks {
		rn.Answer(k, false)
	}
	return ok
}

// Answer is the person's yes or no to a question.
func (rn *Runner) Answer(id string, ok bool) bool {
	rn.mu.Lock()
	p, found := rn.pending[id]
	delete(rn.pending, id)
	rn.mu.Unlock()
	if !found {
		return false
	}
	p.timer.Stop()
	rn.h.Emit(p.runID, map[string]any{"kind": "confirm_resolved", "runId": p.runID, "id": id, "ok": ok, "choice": ""})
	rn.h.notes.op(note{"op": "dismiss", "id": "ask-" + id})
	p.resolve <- ok
	return true
}

var reNumbering = regexp.MustCompile(`^\d+\.\s*`)
var reConsultant = regexp.MustCompile(`(?i)\buse\s+([A-Za-z0-9][A-Za-z0-9._:/ -]{1,80}?)\s+as\s+(?:an?\s+)?(?:llm consultant|consultant llm|llm|model|consultant|ai)\b`)

func consultModel(prompt string) string {
	m := reConsultant.FindStringSubmatch(prompt)
	if len(m) < 2 {
		return ""
	}
	name := strings.TrimSpace(m[1])
	low := strings.ToLower(name)
	switch low {
	case "chatgpt", "chat gpt", "gpt":
		return "openai/gpt-4o"
	case "chatgpt mini", "gpt mini":
		return "openai/gpt-4o-mini"
	case "claude":
		return "anthropic/claude-sonnet-4"
	case "gemini":
		return "google/gemini-2.5-pro"
	}
	if strings.Contains(name, " ") {
		return ""
	}
	return name
}

// headline is the line of a question that the bell shows: its first real line, without the numbering.
func headline(text string) string {
	for _, l := range strings.Split(text, "\n") {
		l = strings.TrimSpace(l)
		l = reNumbering.ReplaceAllString(l, "")
		l = regexp.MustCompile(`(?i)^Run on this computer:\s*`).ReplaceAllString(l, "")
		if l != "" {
			return clipRunes(l, 160)
		}
	}
	return "Zod needs your OK"
}

// start begins a run and returns at once.
func (rn *Runner) start(id, prompt string, ex runExtra) map[string]any {
	rn.mu.Lock()
	if _, busy := rn.active[id]; busy {
		rn.mu.Unlock()
		return map[string]any{"ok": false, "error": "this chat is already answering"}
	}
	ctx, cancel := context.WithCancel(context.Background())
	rn.active[id] = cancel
	rn.mu.Unlock()
	rn.h.Emit(id, map[string]any{"kind": "run_state", "runId": id, "active": true})
	go func() {
		defer func() {
			if p := recover(); p != nil {
				rn.h.Emit(id, map[string]any{"kind": "error", "runId": id, "text": fmt.Sprint("the run failed: ", p)})
			}
			cancel()
			rn.mu.Lock()
			delete(rn.active, id)
			rn.mu.Unlock()
			rn.h.Emit(id, map[string]any{"kind": "run_state", "runId": id, "active": false})
		}()
		newRun(rn.h, ctx, id, ex).execute(prompt)
	}()
	return map[string]any{"ok": true}
}

// replyState is what one reply builds up as the model talks; the parts of a plan write into the same reply.
type replyState struct {
	mu       sync.Mutex
	text     string
	started  bool
	toolRuns []map[string]any
	thought  string
	times    []turnTime
	shots    []string
	approved map[string]bool
	halted   map[string]bool // the calls the person stopped, by callKey: not run again in this reply
	pinned   []string
	kept     *results // the long answers of its steps, whole
	planList *PlanList
	planBook struct{ nodes int }

	wantCompact atomic.Bool // the agent asked for this chat to be compacted: done when the reply ends
}

// run is one run's state: what the reply has built up as the model talks, and what the tools need.
type run struct {
	h        *Hub
	ctx      context.Context
	id, mid  string
	ex       runExtra
	settings map[string]any
	attached []string // files and folders the person attached by path: they may be read wherever they are
	provider Provider
	model    ChatModel
	decider  *Decider
	tools    []ToolDef
	screen   string
	label    string // a part of a plan says which
	quiet    bool

	*replyState // what the reply has built up: shared by the run and the parts of its plan, which are copies of the run with their own messages and label

	messages    []Message
	compactedTo int // how large the messages were after they were last compacted, in tokens
	history     []Step
	models      map[string]any
	zod         map[string]toolFn
	lastReq     string

	gateObjective string
	gateHistory   *[]Step
}

type turnTime struct {
	kind string
	ms   int64
}

func newRun(h *Hub, ctx context.Context, id string, ex runExtra) *run {
	r := &run{h: h, ctx: ctx, id: id, mid: rid("a"), ex: ex, replyState: &replyState{approved: map[string]bool{}, halted: map[string]bool{}}}
	r.kept = newResults()
	r.zod = r.zodTools()
	return r
}

func (r *run) emit(ev map[string]any) {
	ev["runId"] = r.id
	r.h.Emit(r.id, ev)
	if r.ex.observe != nil {
		r.ex.observe(ev)
	}
}

func (r *run) bubble() map[string]any {
	m := map[string]any{"mid": r.mid, "role": "assistant", "text": "", "time": clock(), "streaming": true, "toolRuns": []any{}, "senderId": "assistant", "senderName": "Zod"}
	if r.ex.writer != nil && r.ex.writer.Label() != "" {
		m["model"] = r.ex.writer.Label()
	}
	return m
}

// start opens the reply's bubble once.
func (r *run) start() {
	r.mu.Lock()
	first := !r.started
	r.started = true
	r.mu.Unlock()
	if first {
		r.emit(map[string]any{"kind": "msg_start", "msg": r.bubble()})
	}
}

func (r *run) token(t string) {
	if t == "" {
		return
	}
	r.start()
	r.mu.Lock()
	r.text += t
	r.mu.Unlock()
	r.emit(map[string]any{"kind": "token", "mid": r.mid, "text": t})
}

func (r *run) think(t string) {
	r.start()
	r.mu.Lock()
	r.thought = joinThought(r.thought, t)
	r.mu.Unlock()
	r.emit(map[string]any{"kind": "thinking", "mid": r.mid, "text": t})
}

// joinThought puts pieces of thinking together as they came (with their own spaces and line breaks).
func joinThought(have, piece string) string { return have + piece }

func (r *run) aborted() bool { return r.ctx.Err() != nil }

// say is a plain message from Zod that is not the model's reply.
func (r *run) say(run *Run, text string) {
	mid := rid("a")
	b := r.bubble()
	b["mid"] = mid
	r.emit(map[string]any{"kind": "msg_start", "msg": b})
	r.emit(map[string]any{"kind": "token", "mid": mid, "text": text})
	r.emit(map[string]any{"kind": "msg_end", "mid": mid})
	run.Messages = append(run.Messages, Message{"mid": mid, "role": "assistant", "text": text, "time": clock(), "senderId": "assistant", "senderName": "Zod"})
}

// ── approvals ───────────────────────────────────────────────────────────────────────────────────────────────────────────

// approve asks the person and waits for Allow or Deny (POST /api/confirm). Approvals are the owner's: a third party's run asks the owner's window, and with no window open it is
// refused at once (and left as a note in the bell). The caller's own answer is never an approval.
func (r *run) approve(text string) bool {
	h := r.h
	if r.aborted() {
		return false
	}
	id := rid("c")
	if r.ex.caller != nil && h.Windows() == 0 {
		// nobody to ask: the safe answer. The owner is told in the bell and on the desktop, so a refusal is not silent.
		h.notes.Add(note{"id": "refused-" + id, "kind": "approval", "tone": "warn", "title": orDefault(r.ex.caller.Client, "A client") + " was refused", "body": clipRunes(text, 200) + " (open Zod to allow such things)", "runId": r.id})
		if r.ex.observe != nil {
			r.ex.observe(map[string]any{"kind": "refused", "text": clipRunes(text, 200)})
		}
		return false
	}
	h.notes.Add(note{"id": "ask-" + id, "kind": "approval", "tone": "warn", "title": headline(text), "body": text, "runId": r.id, "sessionId": r.id})
	p := &pendingAsk{resolve: make(chan bool, 1), runID: r.id}
	wait := h.o.ApprovalWait
	if wait == 0 {
		wait = approvalWait
	}
	p.timer = time.AfterFunc(wait, func() { h.runner.Answer(id, false) })
	h.runner.mu.Lock()
	h.runner.pending[id] = p
	h.runner.mu.Unlock()
	r.emit(map[string]any{"kind": "confirm", "mid": r.mid, "id": id, "text": text})
	select {
	case ok := <-p.resolve:
		return ok
	case <-r.ctx.Done():
		h.runner.Answer(id, false)
		return false
	}
}

// ── the journal: one line per step, so a later turn (and the decision model) knows what was already tried ────────────────

func (r *run) journal(line string) {
	rn := r.h.runner
	rn.jmu.Lock()
	defer rn.jmu.Unlock()
	path := "journal/" + r.id + ".md"
	old, _ := r.h.o.Files.Read(path)
	entry := time.Now().UTC().Format("2006-01-02T15:04:05") + " " + reSpaceLine.ReplaceAllString(line, " ") + "\n"
	all := old + entry
	if len(all) > 20000 {
		all = all[len(all)-20000:]
	}
	_ = r.h.o.Files.Write(path, all)
}

var reSpaceLine = regexp.MustCompile(`\s*\n\s*`)

func (r *run) journalOf() []Step {
	t, _ := r.h.o.Files.Read("journal/" + r.id + ".md")
	var lines []string
	for _, l := range strings.Split(t, "\n") {
		if l != "" {
			lines = append(lines, l)
		}
	}
	if len(lines) > 6 {
		lines = lines[len(lines)-6:]
	}
	out := []Step{}
	for _, l := range lines {
		if len(l) > 20 {
			out = append(out, Step{Gist: l[20:]})
		}
	}
	return out
}

// ── one run ─────────────────────────────────────────────────────────────────────────────────────────────────────────────

func (r *run) load(prompt string) *Run {
	l := r.h.compacting(r.id)
	l.Lock() // a compaction under way is waited for
	defer l.Unlock()
	run := r.h.chats.read(r.id)
	if run == nil {
		run = &Run{ID: r.id, Type: "direct", CreatedAt: time.Now().UnixMilli()}
	}
	hasUser := false
	for _, m := range run.Messages {
		if m["role"] == "user" {
			hasUser = true
		}
	}
	if !hasUser && isDefaultTitle(run.Title) {
		run.Title = titleFromPrompt(prompt)
	}
	return run
}

func isDefaultTitle(t string) bool {
	t = strings.TrimSpace(t)
	return t == "" || strings.EqualFold(t, "new chat") || strings.EqualFold(t, "untitled")
}

func titleFromPrompt(p string) string {
	t := strings.TrimSpace(reSpace.ReplaceAllString(saidWords(p), " "))
	if t == "" {
		return "New chat"
	}
	return clipRunes(t, 60)
}

func (r *run) save(run *Run) { _ = r.h.chats.save(run) }

func (r *run) execute(prompt string) {
	h, ex := r.h, r.ex
	began := time.Now()
	chat := r.load(prompt)
	if ex.caller != nil {
		chat.Title = callerTitle(ex.caller, prompt) // the chat file of a third party's run says whose it is
	}
	if ex.hasFolder && !ex.sub {
		chat.Folder, chat.Project = "", ""
		if ex.folder != "" {
			chat.Folder, chat.Project = folderMeta(ex.folder)
		}
	}
	r.settings = h.Settings()
	if ex.model != "" {
		r.settings["llmModel"] = ex.model
	} else if m := consultModel(prompt); m != "" {
		r.settings["llmModel"] = m
	}
	if ex.hasFolder {
		r.settings["workFolder"] = ex.folder // the folder this chat works in, sent with each message
	}
	if ex.sub {
		r.settings["subAgent"], r.settings["yolo"], r.settings["planMode"] = true, false, false
	}
	r.provider = providerOf(r.settings, h.key("llmApiKey"))
	user := Message{"mid": rid("u"), "role": "user", "text": prompt, "time": clock(), "senderId": "human", "senderName": "You"}
	r.emit(map[string]any{"kind": "user_msg", "msg": user})
	chat.Messages = append(chat.Messages, user)
	r.save(chat)
	r.attached = attachedPaths(chat.Messages)

	r.model = ex.writer // a caller or a listening client writes the words, else the configured model does
	if r.model == nil && !ex.sub {
		if w := h.listener.writerFor(r.id); w != nil {
			r.model, r.ex.writer = w, w
		}
	}
	if w, ok := r.model.(*Writer); ok {
		w.shots = r.Shots
	}
	if r.model == nil {
		if !r.provider.Ready {
			why := ""
			if r.provider.Model != "" {
				why = ": there is no key for it"
			}
			r.say(chat, "No model is linked"+why+". [Link one in Settings › Models](#zod-search=in%3Amodel) (a free OpenRouter key works, or any OpenAI-compatible address such as Ollama or LM Studio) and send this again.")
			r.finish(chat)
			return
		}
		r.model = h.provided()
	}

	var mentionCtx string
	if ex.caller == nil { // a third party's run reads nothing of the person's skills or files
		var persona string
		var only []string
		mentionCtx, persona, only = h.lib.expand(r.ctx, prompt, str(r.settings["workFolder"]))
		if ex.persona == "" {
			r.ex.persona = persona
		}
		if r.ex.only == nil && only != nil {
			r.ex.only = only
		}
	}
	r.tools = r.toolsFor()
	r.decider = nil
	if len(r.tools) > 0 {
		r.decider = h.deciderFor(r.settings)
	}
	if s := strings.TrimSpace(ex.ui); s != "" {
		r.screen = s
	}
	talk := historyOf(chat)
	if mentionCtx != "" && len(talk) > 0 && talk[len(talk)-1]["role"] == "user" {
		talk[len(talk)-1]["content"] = str(talk[len(talk)-1]["content"]) + "\n\n" + mentionCtx
	}
	r.messages = []Message{{"role": "system", "content": r.systemPrompt() + attachedNote(r.attached) + screenNote(ex.ui)}}
	r.messages = append(r.messages, talk...)
	r.compact()

	r.respond(chat)
	r.totalRow(began)
	if ex.caller != nil {
		chat.Messages = append(chat.Messages, Message{"mid": rid("a"), "role": "assistant", "text": callerNote(ex.caller, r), "time": clock(), "senderId": "assistant", "senderName": "Zod"})
	}
	if ex.caller == nil && !ex.sub {
		if n := finishedNote(chat, saidWords(prompt), r.id); n != nil {
			h.notes.Add(n)
		}
	}
	r.finish(chat)
}

func (r *run) finish(chat *Run) {
	r.settle(chat)
	r.save(chat)
	r.emit(map[string]any{"kind": "done"})
}

func (r *run) systemPrompt() string {
	p := chatPrompt(r.decider != nil, r.h.o.Link != nil, truthy(r.settings["planMode"]), truthy(r.settings["subAgent"]), str(r.settings["workFolder"]))
	if r.ex.persona != "" {
		p += "\n\nYour role in this chat:\n" + r.ex.persona
	}
	p += "\n\n" + nowLine()
	if truthy(r.settings["yolo"]) && !truthy(r.settings["planMode"]) {
		p += autoVoice
	}
	return p
}

// screenNote is what the page shows in this chat that is not in the history (settings, notifications, update cards and what was pressed): the person sees it, so questions about it are about it.
func screenNote(ui string) string {
	ui = strings.TrimSpace(ui)
	if ui == "" {
		return ""
	}
	return "\n\nOn the person's screen in this chat, besides the messages below, newest last. Cards are drawn by Zod, not by you, and \"this\", \"it\", \"that\" or \"the last version\" may mean them. The text after \"It shows:\" is what a card lists: answer from it first, plainly and at once (count, compare and pick from it yourself), and ask the person only when it truly lacks what is needed. Where a card says what you can do, do it with that tool instead of telling the person to. Never ask \"which project\" when a card answers it:\n" + clipRunes(ui, 3000)
}

func historyOf(chat *Run) []Message {
	var out []Message
	if s := carriedOf(chat); s != "" { // the chat was compacted: what was kept of the older part goes first
		out = append(out, Message{"role": "user", "content": carriedHead + s})
	}
	for _, m := range chat.Messages {
		if inMemory(m) {
			out = append(out, Message{"role": str(m["role"]), "content": str(m["text"])})
		}
	}
	return out
}

func (r *run) replyOf() Message {
	r.mu.Lock()
	defer r.mu.Unlock()
	model := r.provider.Model
	if r.ex.writer != nil && r.ex.writer.Label() != "" {
		model = r.ex.writer.Label()
	} else if r.model != nil && r.model.Label() != "" {
		model = r.model.Label()
	}
	m := Message{"mid": r.mid, "role": "assistant", "text": r.text, "time": clock(), "senderId": "assistant", "senderName": "Zod", "model": model}
	if len(r.toolRuns) > 0 {
		m["toolRuns"] = append([]any(nil), toAny(r.toolRuns)...)
	}
	if r.thought != "" {
		m["thought"] = r.thought
	}
	if r.planList != nil {
		m["plan"] = r.planList // the checklist of the reply stays with it
	}
	return m
}

func toAny(l []map[string]any) []any {
	out := make([]any, len(l))
	for i, m := range l {
		out[i] = m
	}
	return out
}

// respond is the model's turn: its reply (with the steps it took) goes into the chat; a failure is said in words.
func (r *run) respond(chat *Run) {
	err := r.converse()
	r.mu.Lock()
	empty := strings.TrimSpace(r.text) == "" && len(r.toolRuns) == 0
	noWords := strings.TrimSpace(r.text) == ""
	r.mu.Unlock()
	if err == nil && empty {
		err = fmt.Errorf("the model returned an empty answer")
	}
	if err == nil {
		if noWords {
			r.afterTools() // it worked but said nothing: say what the last step came to, not an empty reply
		}
		r.start()
		r.emit(map[string]any{"kind": "msg_end", "mid": r.mid})
		chat.Messages = append(chat.Messages, r.replyOf())
		return
	}
	r.mu.Lock()
	started := r.started
	has := strings.TrimSpace(r.text) != "" || len(r.toolRuns) > 0
	r.mu.Unlock()
	if started {
		r.emit(map[string]any{"kind": "msg_end", "mid": r.mid})
	}
	if has {
		chat.Messages = append(chat.Messages, r.replyOf())
	}
	if !r.aborted() {
		r.say(chat, "The model did not answer: "+whyFailed(err, r.provider.Base)+". Send it again in a moment, or pick another model in the box under the message.")
	}
}

func whyFailed(e error, base string) string {
	m := e.Error()
	switch {
	case strings.Contains(m, "context canceled"):
		return "it was stopped"
	case regexp.MustCompile(`connection refused|no such host|EOF`).MatchString(m):
		return "the provider could not be reached (is " + orDefault(base, "its address") + " up?)"
	}
	if s := regexp.MustCompile(`^HTTP (\d{3})`).FindStringSubmatch(m); s != nil {
		switch s[1] {
		case "401", "403":
			return "the provider refused the key"
		case "402":
			return "the provider account is out of credits"
		case "404":
			return "the provider does not know that model or address"
		case "429":
			why := clipRunes(regexp.MustCompile(`^HTTP 429:?\s*`).ReplaceAllString(m, ""), 140)
			if why != "" {
				why = " (" + why + ")"
			}
			return "the provider is rate limited" + why
		}
	}
	return orDefault(clipRunes(regexp.MustCompile(`^HTTP \d{3}:?\s*`).ReplaceAllString(m, ""), 160), "an unknown error")
}

var reExit = regexp.MustCompile(`"exitCode":\s*(-?\d+)`)

// afterTools closes a reply whose model said nothing after its steps: it says so, and how the last tool went (never a line of the decision log).
func (r *run) afterTools() {
	r.mu.Lock()
	var last map[string]any
	for i := len(r.toolRuns) - 1; i >= 0 && last == nil; i-- {
		if r.toolRuns[i]["name"] != "decision" {
			last = r.toolRuns[i]
		}
	}
	r.mu.Unlock()
	if last == nil {
		r.token("The model gave no answer. Send it again, or pick another model.")
		return
	}
	said := strings.TrimSpace(str(last["result"]))
	ok := last["status"] == "success"
	exit := 0
	if strings.HasPrefix(said, "{") || strings.HasPrefix(said, "[") { // raw data: the step itself shows it, only its error is worth words
		if m := reExit.FindStringSubmatch(said); m != nil {
			exit, _ = strconv.Atoi(m[1])
		}
		said = str(parseArgs(said)["error"])
	}
	switch {
	case ok && exit != 0:
		r.token(fmt.Sprintf("The last command ended with exit code %d, and the model wrote no answer. Open the step to see why, or ask me to try again.", exit))
	case ok && said == "":
		r.token("The last step worked, but the model wrote no answer. Open the step to see its result, or ask me to go on.")
	case ok:
		r.token("The last step worked, but the model wrote no answer. It returned: " + clipRunes(said, 300))
	case strings.HasPrefix(said, haltedLead):
		r.token("You stopped the last step, and the model wrote nothing after it. Tell me how to go on.")
	case said == "":
		r.token("The last step failed, and the model wrote no answer. Open the step to see why, or ask me to try again.")
	default:
		r.token("The last step failed, and the model wrote no answer. It said: " + clipRunes(said, 300))
	}
}

// finishedNote is work that used tools: a line in the bell that opens its chat (the answer's first words under it); nil when nothing was done.
func finishedNote(chat *Run, prompt, runID string) note {
	lastUser := -1
	for i, m := range chat.Messages {
		if m["role"] == "user" {
			lastUser = i
		}
	}
	used := false
	body := ""
	for i := lastUser + 1; i < len(chat.Messages); i++ {
		if len(asList(chat.Messages[i]["toolRuns"])) > 0 {
			used = true
		}
	}
	if !used {
		return nil
	}
	for i := len(chat.Messages) - 1; i >= 0; i-- {
		if chat.Messages[i]["role"] == "assistant" {
			body = clipRunes(strings.TrimSpace(reSpace.ReplaceAllString(str(chat.Messages[i]["text"]), " ")), 140)
			break
		}
	}
	return note{"title": orDefault(clipRunes(strings.TrimSpace(reSpace.ReplaceAllString(prompt, " ")), 60), "Work finished"), "body": body, "tone": "success", "sessionId": runID}
}

func callerTitle(c *Caller, prompt string) string {
	return clipRunes(orDefault(c.Client, "MCP client"), 24) + ": " + clipRunes(strings.TrimSpace(reSpace.ReplaceAllString(prompt, " ")), 60)
}

// callerNote is one paragraph for the chat file: who asked, what the decision models did and what the client's model was asked.
func callerNote(c *Caller, r *run) string {
	steps, names := 0, []string{}
	seen := map[string]bool{}
	for _, t := range r.toolRuns {
		if t["name"] != "decision" {
			steps++
			if n := str(t["name"]); !seen[n] {
				seen[n] = true
				names = append(names, n)
			}
		}
	}
	decisions := 0
	for _, t := range r.times {
		if t.kind == "decision" {
			decisions++
		}
	}
	s := fmt.Sprintf("Done for %s (session %s): %d tool call", orDefault(c.Client, "an MCP client"), c.Session, steps)
	if steps != 1 {
		s += "s"
	}
	if steps > 0 {
		s += " (" + strings.Join(names, ", ") + ")"
	}
	s += fmt.Sprintf(", %d decision-model request", decisions)
	if decisions != 1 {
		s += "s"
	}
	if w, ok := r.ex.writer.(interface{ Stats() string }); ok {
		s += "; " + w.Stats()
	}
	return s + "."
}
