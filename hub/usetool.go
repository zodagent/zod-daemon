package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"
)

// lookFiles are the file tools that only look.
var lookFiles = setOf("fs_list", "fs_stat", "fs_read")

var reNonWord = regexp.MustCompile(`\W`)

// ToolRunner is implemented by a writer that keeps tools of its own (the step API): a call to one is handed back to the caller, and the hub's gate does not ask the owner about it
// (it runs in the caller, whose client asks its own person).
type ToolRunner interface {
	Owns(name string) bool
	CallTool(ctx context.Context, c ToolCall) (ok bool, text string, image string)
}

func clipMore(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + fmt.Sprintf("\n[cut: %d more characters]", len(r)-n)
	}
	return s
}

// keepShot: a picture a tool returned (a screenshot) is kept as a file of the hub and shown in the step by its address (the window draws it as a thumbnail that opens full size);
// a client that writes the words is shown it too.
func (r *run) keepShot(id string, extra map[string]any) map[string]any {
	img, _ := extra["image"].(string)
	if !strings.HasPrefix(img, "data:") {
		return extra
	}
	name := reNonWordDash.ReplaceAllString("shot-"+id, "")
	_ = r.h.o.Files.Write("shots/"+name+".txt", img)
	if len(img) < 4_000_000 {
		r.mu.Lock()
		r.shots = append(r.shots, img)
		r.mu.Unlock()
	}
	out := map[string]any{}
	for k, v := range extra {
		out[k] = v
	}
	out["image"] = map[string]any{"url": "/api/shots/" + name, "name": "screenshot"}
	return out
}

var reNonWordDash = regexp.MustCompile(`[^\w-]`)

// Shots takes the pictures tools returned since the last time (a client that writes the words is shown them).
func (r *run) Shots() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := r.shots
	r.shots = nil
	return s
}

// useTool is one tool call: shown as a step, asked about when it changes something, run, and its result handed back as words for the model.
func (r *run) useTool(call ToolCall) string {
	if o, ok := r.model.(ToolRunner); !ok || !o.Owns(call.Name) {
		call.Name = relayTool(call.Name)
	}
	args := parseArgs(call.Args)
	id := call.ID
	if id == "" {
		id = rid("t")
	}
	shown := args
	if env, ok := args["env"].(map[string]any); ok { // a connector's secrets are never shown or kept
		shown = map[string]any{}
		for k, v := range args {
			shown[k] = v
		}
		masked := map[string]any{}
		for k := range env {
			masked[k] = "•••"
		}
		shown["env"] = masked
	}
	r.mu.Lock()
	at := len(r.text)
	r.mu.Unlock()
	row := map[string]any{"id": id, "name": call.Name, "status": "running", "args": shown, "startedAt": time.Now().UnixMilli(), "at": at}
	if r.models != nil {
		by := map[string]any{"wrote": r.models["chat"]}
		if r.decider != nil {
			by = map[string]any{"chose": r.models["decision"], "wrote": r.models["chat"]} // which models made this call: kept apart from the args, which the person reads
		}
		row["by"] = by
	} else {
		row["by"] = map[string]any{"wrote": r.provider.Model}
	}
	r.start()
	step, closeStep := r.openStep(id) // before the window hears of it, so a stop pressed at once finds it
	defer closeStep()
	ran := false
	r.emit(map[string]any{"kind": "tool_start", "mid": r.mid, "run": copyMap(row)})
	started := time.Now()
	end := func(ok bool, said string, extra map[string]any) string {
		if extra == nil {
			extra = map[string]any{}
		}
		if step.aborted() && !r.aborted() {
			r.halt(call.Name, args)
			ok, said, extra["stopped"] = false, haltedSaid(said, ran), true
		}
		extra = r.keepShot(id, extra)
		status := "error"
		if ok {
			status = "success"
		}
		patch := map[string]any{"status": status, "result": clipMore(said, 400), "durationMs": time.Since(started).Milliseconds()}
		if len([]rune(said)) > 400 {
			patch["detail"] = clipMore(said, resultKeep)
		}
		for k, v := range extra {
			patch[k] = v
		}
		r.emit(map[string]any{"kind": "tool_end", "mid": r.mid, "rid": id, "patch": patch})
		done := copyMap(row)
		done["status"], done["result"] = status, patch["result"]
		if im, ok := patch["image"]; ok {
			done["image"] = im
		}
		r.mu.Lock()
		r.toolRuns = append(r.toolRuns, done)
		r.mu.Unlock()
		verb := "failed"
		if ok {
			verb = "ok"
		}
		sj, _ := json.Marshal(shown)
		r.journal(fmt.Sprintf("%s %s %s -> %s", verb, call.Name, clipMore(string(sj), 100), clipMore(reSpace.ReplaceAllString(said, " "), 120)))
		if ok {
			return r.keep(id, said)
		}
		return "Error: " + clipMore(said, resultKeep)
	}
	if r.wasHalted(call.Name, args) {
		return end(false, "not run: the person stopped this same step a moment ago. Go on without it, or ask them what they want", nil)
	}
	owner, owned := r.model.(ToolRunner)
	if owned {
		owned = owner.Owns(call.Name) // a tool the caller runs itself: the caller's own client asks its own person, nothing here changes
	}
	if !owned {
		if blocked := step.gate(call, args); blocked != "" {
			return end(false, blocked, nil)
		}
	}
	if step.aborted() {
		return end(false, "the run was stopped", nil)
	}
	ran = true
	if owned {
		ok, text, image := owner.CallTool(step.ctx, call)
		x := map[string]any{}
		if image != "" {
			x["image"] = image
		}
		return end(ok, text, x)
	}
	if fn, ok := r.zod[call.Name]; ok {
		okk, words := fn(step, args)
		return end(okk, words, nil)
	}
	if strings.HasPrefix(call.Name, "relay_") {
		okk, words := r.h.routines.tool(step.ctx, call.Name, args)
		return end(okk, words, nil)
	}
	if isZodTool(call.Name) {
		return end(false, call.Name+" is not available in the daemon's hub yet", nil)
	}
	if gone := r.lacking(call.Name, args); len(gone) > 0 {
		return end(false, "nothing was run: "+strings.Join(gone, " and ")+" is needed and was not given", nil)
	}
	scoped, bad := scopeCall(call.Name, args, str(r.settings["workFolder"]))
	if p := str(args["path"]); bad != "" && truthy(r.settings["yolo"]) && lookFiles[call.Name] && (reAbs.MatchString(p) || strings.HasPrefix(p, "~")) {
		scoped, bad = args, "" // Auto mode: looking at a place named in full is not held to the folder; writing, moving and deleting are
	}
	if bad != "" && lookFiles[call.Name] && underAttached(r.attached, str(args["path"])) {
		scoped, bad = args, "" // the person attached it, so it may be read where it is, in any mode
	}
	if bad != "" {
		return end(false, bad, nil)
	}
	if r.h.o.Link == nil {
		return end(false, "no daemon: this needs the daemon's tools", nil)
	}
	onBehalf := ""
	if r.ex.caller != nil {
		onBehalf = r.ex.caller.Session // a third party's step is on that client's own record in the daemon
	}
	res := untilStopped(step.ctx, func() CallResult { return r.h.o.Link.Call(step.ctx, call.Name, scoped, onBehalf) })
	x := map[string]any{}
	if res.Image != "" {
		x["image"] = res.Image
	}
	if why := scriptFailed(call.Name, res.Text); res.OK && why != "" {
		return end(false, why+"\n"+clipRunes(res.Text, 1500), x)
	}
	return end(res.OK, helpful(call.Name, res), x)
}

func copyMap(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// ── the gate ──────────────────────────────────────────────────────────────────────────────────────────────────────────────

// permission is { allow | ask | deny, warn }: what settings and rules say, then (in Ask mode) the decision model's doubt about a change.
func (r *run) permission(call ToolCall, args map[string]any) (string, string) {
	flagged := ruleFlag(call.Name, args)
	risk := riskOf(call.Name, args)
	if strings.HasPrefix(call.Name, "relay_") {
		risk = "change"
		if call.Name == "relay_list" {
			risk = "safe"
		}
	}
	if flagged != "" && risk == "safe" {
		risk = "change"
	}
	if truthy(r.settings["subAgent"]) && risk == "change" {
		return "deny", "a background agent only looks: say what you would change instead"
	}
	perm := permissionFor(risk, r.settings)
	if perm != "allow" {
		return perm, flagged
	}
	if truthy(r.settings["yolo"]) {
		return "allow", "" // Auto runs on its own, on purpose: no rule and no second check asks (they ask in Ask mode)
	}
	if flagged != "" {
		return "ask", flagged
	}
	if risk == "change" && r.decider != nil {
		if w := r.doubt(call, args); w != "" {
			return "ask", w
		}
	}
	return "allow", ""
}

// doubt: why the decision model doubts a change ("" when it is clearly fine).
func (r *run) doubt(call ToolCall, args map[string]any) string {
	t0 := time.Now()
	hist := []Step{}
	if r.gateHistory != nil {
		hist = *r.gateHistory
	}
	ask, why, scores, err := r.decider.Gate(r.ctx, call.Name, args, r.gateObjective, hist)
	if err != nil {
		return ""
	}
	ms := time.Since(t0).Milliseconds()
	r.noteTime("decision", ms)
	said := "fine to run without asking"
	if ask {
		said = "asks you (" + why + ")"
	}
	parts := []string{call.Name + ": " + said}
	if scores != "" {
		parts = append(parts, scores)
	}
	parts = append(parts, secs(ms))
	r.decision(strings.Join(parts, " · "), true, ms, "Checked")
	if ask {
		return why
	}
	return ""
}

// gate: whether a call may go ahead. "" to go on, or the reason it may not (blocked in Settings, or the person said no). A call that touches secrets or can destroy data always asks
// (rules, before any model), except in Auto mode, which is the owner's choice to run without asking.
func (r *run) gate(call ToolCall, args map[string]any) string {
	perm, warn := r.permission(call, args)
	switch perm {
	case "deny":
		return orDefault(warn, "this kind of action is blocked in Settings > Chat and agent")
	case "ask":
		text := "Allow " + describeCall(call.Name, args) + "?"
		if warn != "" {
			text += " (" + warn + ")"
		}
		if !r.approve(text) {
			if r.aborted() {
				return "the run was stopped"
			}
			return "the person did not allow it"
		}
		r.mu.Lock()
		r.approved[call.ID] = true // said yes to this very call: the tool does not ask again
		r.mu.Unlock()
	}
	return ""
}

// ── tools on offer, the decision model, the chat model ───────────────────────────────────────────────────────────────────

// toolsFor are the daemon's tools plus Zod's own, unless the person is in Plan mode. A background agent only looks.
func (r *run) toolsFor() []ToolDef {
	if truthy(r.settings["planMode"]) {
		return nil
	}
	var own []ToolDef
	for _, t := range zodToolDefs() {
		if truthy(r.settings["subAgent"]) && subBlocked[t.Name] {
			continue
		}
		own = append(own, t)
	}
	tools := append(own, r.h.lib.tools(truthy(r.settings["subAgent"]))...)
	if r.h.o.Link != nil {
		for _, rt := range theTexts().RoutineTools {
			if !truthy(r.settings["subAgent"]) {
				tools = append(tools, toolDefOf(rt))
			}
		}
		var mcp []ToolDef
		for _, t := range r.h.o.Link.Tools(r.ctx) {
			if !hubDoors.MatchString(t.Name) {
				t.Description = clipRunes(t.Description, 900)
				mcp = append(mcp, t)
			}
		}
		tools = append(mcp, tools...)
	}
	if o, ok := r.ex.writer.(ToolOwner); ok {
		own := o.OwnedTools()
		tools = append(tools, own...)
		r.mu.Lock()
		for i := 0; i < len(own) && i < 12; i++ { // what the caller brought along is always on offer
			r.pinned = append(r.pinned, own[i].Name)
		}
		r.mu.Unlock()
	}
	if r.ex.only != nil {
		var keep []ToolDef
		for _, t := range tools {
			if contains(r.ex.only, t.Name) || contains(r.ex.only, strings.Replace(t.Name, "relay_", "routine_", 1)) || roleKeeps[t.Name] {
				keep = append(keep, t)
			}
		}
		tools = keep
	}
	return tools
}

var roleKeeps = setOf("zod_status", "memory_recall", "chats_search", "tools_search", "llm_write", "skill_use")

// deciderFor is the decision model of Settings (or the linked one, when it is on OpenRouter's default), ready to decide steps; nil when none is set.
func (h *Hub) deciderFor(s map[string]any) *Decider {
	d := decisionOf(s, h.key)
	if d == nil || !d.Ready || !(str(s["decisionModel"]) != "" || d.IsDefault) {
		return nil
	}
	extract := true
	if v, ok := s["decisionExtract"].(bool); ok {
		extract = v
	}
	spec, _ := specOf(s["decisionLoop"]) // a loop spec is this run's loop; nil, or one that does not validate, is the general loop, the default
	return &Decider{Base: d.Base, Model: d.Model, Key: d.Key, Th: defaultThresholds.with(asMap(s["decisionThresholds"])), Spec: spec, Extract: extract, fetch: h.o.Fetch, isOwn: isZodTool}
}

// provided is the configured model as the chat model.
func (h *Hub) provided() ChatModel {
	return &h.model
}

func (h *Hub) initModel() {
	h.model = httpModel{
		fetch:    h.o.Fetch,
		provider: func() Provider { return providerOf(h.Settings(), h.key("llmApiKey")) },
		fallback: func() string { return str(h.Settings()["llmFallbackModel"]) },
		retry:    1500 * time.Millisecond,
	}
	if h.o.RetryWait > 0 {
		h.model.retry = h.o.RetryWait
	}
}

// llmWrite is the chat model as a tool: text written from the request and what the steps returned, handed back as the tool's result.
func (r *run) llmWrite(style string) (bool, string) {
	styles := map[string]string{
		"answer":    "Answer the person's latest request in full, using what the steps returned.",
		"summarise": "Summarise what the steps returned for the request, in a few lines.",
		"draft":     "Write the draft the request asks for.",
		"explain":   "Explain what the steps returned for the request, in plain words.",
		"translate": "Translate what the request asks to be translated; keep names and numbers.",
	}
	system, ok := styles[style]
	if !ok {
		system = styles["answer"]
	}
	var material []string
	for _, m := range r.messages {
		if m["role"] == "tool" {
			material = append(material, str(m["content"]))
		}
	}
	if len(material) > 4 {
		material = material[len(material)-4:]
	}
	mat := clipRunes(strings.Join(material, "\n---\n"), 8000)
	if mat == "" {
		mat = "(nothing yet)"
	}
	text, err := r.model.Words(r.ctx, "write", system, "Request:\n"+r.objective()+"\n\nWhat the steps returned:\n"+mat)
	if err != nil {
		return false, "the model could not write it: " + clipRunes(err.Error(), 120)
	}
	if text = strings.TrimSpace(text); text == "" {
		return false, "the model wrote nothing"
	}
	return true, text
}

// ── the length of the chat ──────────────────────────────────────────────────────────────────────────────────────────────

const keepTail = 6

func tokensOf(ms []Message) int {
	n := 0
	for _, m := range ms {
		b, _ := json.Marshal(m["content"])
		tc, _ := json.Marshal(m["tool_calls"])
		n += len(b) + len(tc)
	}
	return (n + 3) / 4
}

// compact: when what is about to be sent is more than about 70% of the model's window, everything but the last few messages is summarised by the chat model into one note that goes
// first. The tool-call/result pairs in the kept tail stay whole, so a provider never sees a result without its call.
func (r *run) compact(first bool) {
	window := 128000
	if v, ok := r.settings["contextWindow"].(float64); ok && v > 0 {
		window = int(v)
	} else if r.ex.writer != nil {
		window = 32000
	}
	ms := r.messages
	if tokensOf(ms) < window*7/10 || len(ms) <= keepTail+2 {
		return
	}
	cut := max(1, len(ms)-keepTail)
	for cut > 1 && ms[cut]["role"] == "tool" {
		cut--
	}
	old := ms[1:cut]
	if len(old) == 0 {
		return
	}
	var lines []string
	for _, m := range old {
		c := m["content"]
		if c == nil {
			c = m["tool_calls"]
		}
		cs, _ := c.(string)
		if cs == "" {
			cb, _ := json.Marshal(c)
			cs = string(cb)
		}
		lines = append(lines, str(m["role"])+": "+cs)
	}
	summary, err := r.model.Words(r.ctx, "summarise", "Summarise this earlier part of a chat in under 300 words: what the person wants, what was decided, what was done (tools used and what they returned), and anything still open. Plain sentences, no preamble.", clipRunes(strings.Join(lines, "\n"), 60000))
	if err != nil || strings.TrimSpace(summary) == "" {
		return // could not summarise: send it as it is rather than lose it
	}
	r.messages = append([]Message{ms[0], {"role": "user", "content": "[Earlier in this chat, summarised]\n" + strings.TrimSpace(summary)}}, ms[cut:]...)
}

// providerModels lists the models the linked provider offers (its own /models list).
func (h *Hub) providerModels(ctx context.Context, decision bool) ([]string, error) {
	s := h.Settings()
	cfg := providerOf(s, h.key("llmApiKey"))
	if decision {
		if d := decisionOf(s, h.key); d != nil {
			cfg = *d
		}
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, cfg.Base+"/models", nil)
	if cfg.Key != "" {
		req.Header.Set("authorization", "Bearer "+cfg.Key)
	}
	res, err := h.o.Fetch(req)
	if err != nil {
		return nil, fmt.Errorf("the provider could not be reached")
	}
	defer res.Body.Close()
	if res.StatusCode >= 300 {
		return nil, fmt.Errorf("the provider answered %d", res.StatusCode)
	}
	var j struct {
		Data   []any `json:"data"`
		Models []any `json:"models"`
	}
	if json.NewDecoder(res.Body).Decode(&j) != nil {
		return nil, fmt.Errorf("the provider's list could not be read")
	}
	list := j.Data
	if list == nil {
		list = j.Models
	}
	var out []string
	for _, m := range list {
		id := str(m)
		if mm := asMap(m); mm != nil {
			id = orDefault(str(mm["id"]), str(mm["name"]))
		}
		if id != "" {
			out = append(out, id)
		}
	}
	return out, nil
}

// lacking are the arguments a browser tool cannot do without and did not get: typing no text was reported as done.
func (r *run) lacking(name string, args map[string]any) []string {
	if !strings.HasPrefix(name, "browser_") {
		return nil
	}
	var out []string
	for _, t := range r.tools {
		if t.Name == name {
			for _, k := range asList(t.Parameters["required"]) {
				if v, ok := args[str(k)]; !ok || v == nil {
					out = append(out, str(k))
				}
			}
			break
		}
	}
	return out
}
