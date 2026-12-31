package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
)

// Making room in the model's memory. What is older than the last few messages is cut into pieces, and the decision model says of each piece whether the chat still needs it: what
// it needs is carried on word for word, the rest (small talk, tries that failed, output that was only passed through, things said again later) is set aside. Nothing is rewritten, so
// nothing is made up. With no decision model, or one that does not answer, the chat model writes a summary instead.
//
// A chat that was compacted loses nothing in its file: the messages set aside stay there to be read, marked `aside`, and a message with `compact` (the numbers) and `kept` (what is
// carried on) is added at its end. historyOf gives the model `kept` first, then what is not marked.

const (
	pieceSize    = 1200 // characters; a very long past is cut into larger ones, so that no more than maxPieces are asked about
	maxPieces    = 240
	piecesAtOnce = 24 // in one request to the decision model
	askTogether  = 4
	neededBar    = 0.4  // a piece is kept from this probability on
	personBar    = 0.25 // the person's own words are kept more readily
	compactKeep  = 4    // the latest messages of a chat, always kept whole
	compactAtDef = 80.0
	windowDef    = 128000
)

// piece is a part of an earlier message.
type piece struct {
	at   int // which message it is from
	who  string
	text string
	need float64
}

type pastItem struct{ who, text string }

func tokensIn(s string) int { return (len(s) + 3) / 4 }

// cutUp splits a text into pieces of about `size` characters, at blank lines and otherwise at line ends; a code block is kept together where it can be.
func cutUp(text string, size int) []string {
	var out []string
	var b strings.Builder
	flush := func() {
		if s := strings.Trim(b.String(), "\n"); strings.TrimSpace(s) != "" {
			out = append(out, s)
		}
		b.Reset()
	}
	fence := false
	for _, l := range strings.Split(text, "\n") {
		if strings.HasPrefix(strings.TrimSpace(l), "```") {
			fence = !fence
		}
		blank := strings.TrimSpace(l) == ""
		if n := b.Len(); !fence && (n >= size || blank && n >= size/3) || n >= 3*size {
			flush()
		}
		if r := []rune(l); len(r) > 2*size { // one long line (a result in JSON)
			flush()
			for len(r) > size {
				out = append(out, string(r[:size]))
				r = r[size:]
			}
			l = string(r)
		}
		b.WriteString(l + "\n")
	}
	flush()
	return out
}

// piecesOf is the past in pieces, without what is said again word for word later (a file read twice, the same output): the last time is the one that counts.
func piecesOf(past []pastItem) (ps []piece, repeated int) {
	total := 0
	for _, p := range past {
		total += len(p.text)
	}
	size := max(pieceSize, total/(maxPieces*2/3))
	for i, p := range past {
		for _, t := range cutUp(p.text, size) {
			ps = append(ps, piece{at: i, who: p.who, text: t, need: 0.5})
		}
	}
	seen := map[string]bool{}
	var out []piece
	for i := len(ps) - 1; i >= 0; i-- {
		k := strings.ToLower(squash(ps[i].text, 1<<20))
		if len(k) > 60 && seen[k] {
			repeated++
			continue
		}
		seen[k] = true
		out = append(out, ps[i])
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out, repeated
}

// headTail is a piece as the decision model reads it: its beginning and its end.
func headTail(s string) string {
	r := []rune(reSpace.ReplaceAllString(s, " "))
	if len(r) <= 560 {
		return string(r)
	}
	return string(r[:400]) + " … " + string(r[len(r)-140:])
}

// Needed asks the decision model which pieces the chat still needs, a yes/no question for each, and writes the answers into them. It is false when no question was answered.
func (d *Decider) Needed(ctx context.Context, now string, ps []piece, told func(done, total int)) bool {
	parts := (len(ps) + piecesAtOnce - 1) / piecesAtOnce
	var mu sync.Mutex
	var wg sync.WaitGroup
	room := make(chan struct{}, askTogether)
	done, answered := 0, 0
	for from := 0; from < len(ps); from += piecesAtOnce {
		group := ps[from:min(len(ps), from+piecesAtOnce)]
		wg.Add(1)
		go func() {
			defer wg.Done()
			room <- struct{}{}
			defer func() { <-room }()
			qs, items := map[string]string{}, make([]map[string]any, len(group))
			for i, p := range group {
				items[i] = map[string]any{"id": i, "from": p.who, "text": headTail(p.text)}
				qs[fmt.Sprint("need_", i)] = fmt.Sprintf(`Item %d in "items" is from earlier in this chat. Must it stay in memory for the work to go on? Yes: what the person asked for, prefers or decided; a result, fact, name, path, number or code that later work builds on; something still open. No: small talk, a try that failed, output that was only passed through, a plan already carried out, or something replaced later.`, i)
			}
			got := d.Judge(ctx, qs, map[string]any{"now": now, "items": items})
			mu.Lock()
			defer mu.Unlock()
			for i := range group {
				if v, ok := got[fmt.Sprint("need_", i)]; ok {
					group[i].need = v
					answered++
				}
			}
			done++
			if told != nil {
				told(done, parts)
			}
		}()
	}
	wg.Wait()
	return answered > 0
}

// carried is what was kept, in order, as the chat model is given it.
func carried(ps []piece) string {
	var b strings.Builder
	at := -1
	for _, p := range ps {
		if p.at != at {
			if at = p.at; b.Len() > 0 {
				b.WriteString("\n\n")
			}
			if p.who != "" {
				b.WriteString(p.who + ": ")
			}
		} else {
			b.WriteString("\n\n")
		}
		b.WriteString(p.text)
	}
	return b.String()
}

// distilled is what became of the past.
type distilled struct {
	text        string
	pieces      int // how many there were
	kept        int
	by          string // whose choice: "decision model" or "chat model" (a summary)
	summaryFrom error  // why nothing came of it
}

const summariseAsk = "Summarise this earlier part of a chat in under 300 words: what the person wants, what was decided, what was done (tools used and what they returned), and anything still open. Plain sentences, no preamble."

// distill keeps of the past what the chat still needs, in at most `limit` tokens.
func distill(ctx context.Context, d *Decider, words func(system, text string) (string, error), now string, past []pastItem, limit int, told func(done, total int)) distilled {
	ps, repeated := piecesOf(past)
	out := distilled{pieces: len(ps) + repeated}
	if d != nil && len(ps) > 0 && d.Needed(ctx, now, ps, told) {
		var kept []piece
		for _, p := range ps {
			if p.need >= neededBar || p.who == "Person" && p.need >= personBar {
				kept = append(kept, p)
			}
		}
		// more than fits: the least needed go first, the older of two alike
		order := make([]int, len(kept))
		size := 0
		for i, p := range kept {
			order[i] = i
			size += tokensIn(p.text)
		}
		sort.SliceStable(order, func(a, b int) bool { return kept[order[a]].need < kept[order[b]].need })
		gone := map[int]bool{}
		for _, i := range order {
			if size <= limit {
				break
			}
			gone[i] = true
			size -= tokensIn(kept[i].text)
		}
		var fit []piece
		for i, p := range kept {
			if !gone[i] {
				fit = append(fit, p)
			}
		}
		out.text, out.kept, out.by = carried(fit), len(fit), "decision model"
		return out
	}
	if ctx.Err() != nil {
		out.summaryFrom = ctx.Err()
		return out
	}
	s, err := words(summariseAsk, clipRunes(carried(ps), 60000))
	if s = strings.TrimSpace(s); err == nil && s == "" {
		err = fmt.Errorf("the model gave no summary")
	}
	out.text, out.by, out.summaryFrom = s, "chat model", err
	return out
}

// ── how large the memory is, and when it is due ─────────────────────────────────────────────────────────────────────────

type windowSeen struct {
	at      time.Time
	byModel map[string]int
}

// windowOf is how many tokens the linked model can be given: what Settings says, else what the provider's own list says (OpenRouter's does), else 128,000.
func (h *Hub) windowOf(ctx context.Context, settings map[string]any) int {
	if v, ok := settings["contextWindow"].(float64); ok && v > 0 {
		return int(v)
	}
	p := providerOf(settings, h.key("llmApiKey"))
	h.winMu.Lock()
	defer h.winMu.Unlock()
	seen, ok := h.windows[p.Base]
	if !ok || time.Since(seen.at) > time.Hour {
		seen = windowSeen{at: time.Now(), byModel: map[string]int{}} // a provider that does not say is not asked again for an hour either
		ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
		defer cancel()
		if req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.Base+"/models", nil); err == nil {
			if p.Key != "" {
				req.Header.Set("authorization", "Bearer "+p.Key)
			}
			if res, err := h.o.Fetch(req); err == nil {
				var j struct {
					Data []struct {
						ID     string `json:"id"`
						Length int    `json:"context_length"`
					} `json:"data"`
				}
				if res.StatusCode < 300 && json.NewDecoder(res.Body).Decode(&j) == nil {
					for _, m := range j.Data {
						seen.byModel[m.ID] = m.Length
					}
				}
				res.Body.Close()
			}
		}
		if h.windows == nil {
			h.windows = map[string]windowSeen{}
		}
		h.windows[p.Base] = seen
	}
	if n := seen.byModel[p.Model]; n > 0 {
		return n
	}
	return windowDef
}

// compactShare is how full the memory may get, in percent, before it is compacted on its own (the slider on the memory bar): 50 to 99, and off at 100.
func compactShare(settings map[string]any) (percent float64, off bool) {
	v, ok := settings["autoCompactAt"].(float64)
	if !ok || v <= 0 {
		v = compactAtDef
	}
	return max(50, min(100, v)), v >= 100
}

// carries is what every message to the model carries besides the chat, in tokens: the standing instructions, and the tool list when the chat model is the one that chooses.
func (h *Hub) carries(settings map[string]any) (prompt, tools int) {
	r := newRun(h, context.Background(), "", runExtra{})
	r.settings = settings
	r.decider = h.deciderFor(settings)
	if r.decider == nil {
		b, _ := json.Marshal(r.toolsFor())
		tools = tokensIn(string(b))
	}
	return tokensIn(r.systemPrompt()), tools
}

// ── a chat ──────────────────────────────────────────────────────────────────────────────────────────────────────────────

const carriedHead = "[Earlier in this chat, only what is still needed]\n"

// carriedOf is what an earlier compaction of the chat carries on ("" when there was none).
func carriedOf(chat *Run) string {
	for i := len(chat.Messages) - 1; i >= 0; i-- {
		if m := chat.Messages[i]; m["compact"] != nil {
			return str(m["kept"])
		}
	}
	return ""
}

// inMemory is true for a message the model is still given.
func inMemory(m map[string]any) bool {
	role := str(m["role"])
	return (role == "user" || role == "assistant") && strings.TrimSpace(str(m["text"])) != "" && !truthy(m["error"]) && !truthy(m["aside"]) && m["compact"] == nil
}

func (h *Hub) usage(chat *Run, used, window int) {
	chat.Context = float64(used)
	h.Emit(chat.ID, map[string]any{"kind": "usage", "runId": chat.ID, "used": used, "window": window})
}

// compactChat makes room in a chat, in place: the caller saves it. Its answer has the numbers the window shows.
func (h *Hub) compactChat(ctx context.Context, chat *Run, settings map[string]any, auto bool) map[string]any {
	var live []int
	for i, m := range chat.Messages {
		if inMemory(m) {
			live = append(live, i)
		}
	}
	keep := compactKeep
	if len(live) <= keep+1 {
		keep = 2 // a short chat can be a full one: only its last exchange is kept whole
	}
	if len(live) <= keep {
		return map[string]any{"ok": false, "reason": "Nothing to compact yet: the last messages are always kept whole"}
	}
	tail := live[len(live)-keep]
	window := h.windowOf(ctx, settings)
	prompt, tools := h.carries(settings)
	before := prompt + tools + tokensOf(historyOf(chat))
	tell := func(state string, more map[string]any) {
		ev := map[string]any{"kind": "compact", "runId": chat.ID, "state": state, "auto": auto}
		for k, v := range more {
			ev[k] = v
		}
		h.Emit(chat.ID, ev)
	}
	tell("start", nil)
	fail := func(why string) map[string]any {
		tell("failed", map[string]any{"reason": why})
		return map[string]any{"ok": false, "reason": why}
	}

	var past []pastItem
	if s := carriedOf(chat); s != "" {
		past = append(past, pastItem{"", s})
	}
	var old []int
	for _, i := range live {
		if i >= tail {
			break
		}
		old = append(old, i)
		who := "Zod"
		if chat.Messages[i]["role"] == "user" {
			who = "Person"
		}
		past = append(past, pastItem{who, str(chat.Messages[i]["text"])})
	}
	var now []string
	for _, i := range live[len(live)-keep:] {
		now = append(now, str(chat.Messages[i]["role"])+": "+headTail(str(chat.Messages[i]["text"])))
	}
	percent, _ := compactShare(settings)
	limit := int(float64(window) * percent / 200) // half of what makes it due, so it is not due again at once
	got := distill(ctx, h.deciderFor(settings), func(system, text string) (string, error) { return h.complete(ctx, text, system) },
		strings.Join(now, "\n"), past, limit, func(done, total int) { tell("step", map[string]any{"done": done, "total": total}) })
	if got.summaryFrom != nil {
		return fail("Could not compact: " + clipRunes(got.summaryFrom.Error(), 120))
	}

	trial := &Run{ID: chat.ID}
	gone := map[int]bool{}
	for _, i := range old {
		gone[i] = true
	}
	for i, m := range chat.Messages {
		if !gone[i] && m["compact"] == nil {
			trial.Messages = append(trial.Messages, m)
		}
	}
	numbers := map[string]any{"by": got.by, "auto": auto}
	note := Message{"mid": rid("a"), "role": "assistant", "time": clock(), "senderId": "assistant", "senderName": "Zod", "compact": numbers, "kept": got.text}
	trial.Messages = append(trial.Messages, note)
	after := prompt + tools + tokensOf(historyOf(trial))
	if before-after < 20 {
		return fail("Everything in this chat is still needed, so nothing was removed")
	}
	numbers["before"], numbers["after"], numbers["window"], numbers["pieces"], numbers["kept"] = before, after, window, got.pieces, got.kept
	text := fmt.Sprintf("**Memory compacted.** Freed %s tokens: %s is now %s.", kTokens(before-after), kTokens(before), kTokens(after))
	if got.by == "decision model" {
		text += fmt.Sprintf(" The decision model kept %d of %d earlier pieces and set aside what this chat no longer needs.", got.kept, got.pieces)
	} else {
		text += " The decision model could not be asked, so the chat model wrote a summary of the earlier part."
	}
	note["text"] = text + " The messages above stay here for you to read."
	for _, i := range old {
		chat.Messages[i]["aside"] = true
	}
	for _, m := range chat.Messages {
		delete(m, "kept") // an earlier compaction's: what it carried is in the new one
	}
	chat.Messages = append(chat.Messages, note)
	h.usage(chat, after, window)
	res := map[string]any{"ok": true, "before": before, "after": after, "freed": before - after, "window": window, "pieces": got.pieces, "kept": got.kept, "by": got.by, "tail": keep, "text": note["text"], "mid": note["mid"]}
	tell("done", res)
	return res
}

func kTokens(n int) string {
	if n < 1000 {
		return fmt.Sprint(n)
	}
	return strings.TrimSuffix(fmt.Sprintf("%.1f", float64(n)/1000), ".0") + "k"
}

// compact is Compact now: a chat that is not being answered is made room in and saved.
func (h *Hub) compact(ctx context.Context, id string) map[string]any {
	l := h.compacting(id)
	l.Lock() // a message sent meanwhile waits for it (load), so neither writes over the other
	defer l.Unlock()
	if h.runner.isRunning(id) {
		return map[string]any{"ok": false, "reason": "This chat is being answered: compact it when the reply has ended"}
	}
	chat := h.chats.read(id)
	if chat == nil {
		return map[string]any{"ok": false, "reason": "Nothing to compact yet"}
	}
	res := h.compactChat(ctx, chat, h.Settings(), false)
	if res["ok"] == true {
		if err := h.chats.save(chat); err != nil {
			return map[string]any{"ok": false, "reason": "Could not save the chat: " + clipRunes(err.Error(), 120)}
		}
		h.Emit("", map[string]any{"kind": "ui_command", "action": "refresh_chats"})
	}
	return res
}

func (h *Hub) compacting(id string) *sync.Mutex {
	l, _ := h.compacts.LoadOrStore(id, &sync.Mutex{})
	return l.(*sync.Mutex)
}

// settle ends a reply: the window is told how full the memory is now, and a chat past the share the person set (or asked to be compacted in this reply) is made room in.
func (r *run) settle(chat *Run) {
	if r.model == nil || r.ex.sub || r.ex.caller != nil || r.aborted() {
		return
	}
	prompt, tools := r.h.carries(r.settings)
	used := prompt + tools + tokensOf(historyOf(chat))
	window := windowDef
	if used > 3000 || r.wantCompact.Load() { // a chat this short is not due in any window: the provider is not asked for its size
		window = r.h.windowOf(r.ctx, r.settings)
	}
	r.h.usage(chat, used, window)
	percent, off := compactShare(r.settings)
	if r.wantCompact.Load() || !off && float64(used)*100 >= float64(window)*percent {
		r.save(chat) // whatever happens next, the reply is kept
		r.h.compactChat(r.ctx, chat, r.settings, !r.wantCompact.Load())
	}
}

// ── one run ─────────────────────────────────────────────────────────────────────────────────────────────────────────────

const keepTail = 6

func tokensOf(ms []Message) int {
	n := 0
	for _, m := range ms {
		b, _ := json.Marshal(m["content"])
		n += len(b)
		if m["tool_calls"] != nil {
			tc, _ := json.Marshal(m["tool_calls"])
			n += len(tc)
		}
	}
	return (n + 3) / 4
}

// compact: when what is about to be sent fills the share of the model's window that the person set, what is older than the last few messages is reduced to what the request still needs
// and goes first, as one note. The request itself and the tool-call/result pairs in the kept tail stay whole, so a provider never sees a result without its call.
func (r *run) compact() {
	ms := r.messages
	used := tokensOf(ms)
	if used < 2000 || len(ms) <= keepTail+2 || used < r.compactedTo*5/4 { // just compacted, and hardly grown since: asking again would free nothing
		return
	}
	window := 32000
	if r.ex.writer == nil {
		window = r.h.windowOf(r.ctx, r.settings)
	} else if v, ok := r.settings["contextWindow"].(float64); ok && v > 0 {
		window = int(v)
	}
	percent, off := compactShare(r.settings)
	if off {
		percent = 95 // never on its own, but a request that does not fit would not be answered at all
	}
	due := int(float64(window) * percent / 100)
	if used < due {
		return
	}
	cut := max(1, len(ms)-keepTail)
	for cut > 1 && ms[cut]["role"] == "tool" {
		cut--
	}
	request := -1
	for i := len(ms) - 1; i > 0; i-- {
		if ms[i]["role"] == "user" {
			request = i
			break
		}
	}
	var past []pastItem
	calls := map[string]string{} // call id -> what was called
	for i := 1; i < cut; i++ {
		m := ms[i]
		for _, c := range asList(m["tool_calls"]) {
			f := asMap(asMap(c)["function"])
			calls[str(asMap(c)["id"])] = str(f["name"]) + " " + clipRunes(str(f["arguments"]), 200)
		}
		who := map[string]string{"user": "Person", "tool": "Result of " + calls[str(m["tool_call_id"])], "assistant": "Zod"}[str(m["role"])]
		if t := strings.TrimPrefix(str(m["content"]), carriedHead); i != request && strings.TrimSpace(t) != "" {
			if t != str(m["content"]) {
				who = ""
			}
			past = append(past, pastItem{who, t})
		}
	}
	if len(past) == 0 {
		return
	}
	began := time.Now()
	got := distill(r.ctx, r.decider, func(system, text string) (string, error) { return r.model.Words(r.ctx, "summarise", system, text) }, headTail(r.objective()), past, due/2, nil)
	if got.summaryFrom != nil {
		return // send it as it is rather than lose it
	}
	out := []Message{ms[0]}
	if got.text != "" {
		out = append(out, Message{"role": "user", "content": carriedHead + got.text})
	}
	if request > 0 && request < cut {
		out = append(out, ms[request])
	}
	r.messages = append(out, ms[cut:]...)
	r.compactedTo = tokensOf(r.messages)
	what := fmt.Sprintf("kept %d of %d earlier pieces", got.kept, got.pieces)
	if got.by != "decision model" {
		what = "the earlier part is summarised"
	}
	r.decision(fmt.Sprintf("Made room in the memory: %s tokens is now %s, %s", kTokens(used), kTokens(r.compactedTo), what), true, time.Since(began).Milliseconds(), "Compacted")
	if !r.quiet {
		r.emit(map[string]any{"kind": "usage", "used": r.compactedTo, "window": window})
	}
}
