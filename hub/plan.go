package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Plans. A job of three or more separate parts is split into parts, each part is run by the same decision loop (quiet: its words come back to the parent), the parts that do not
// depend on each other run together, and what was asked for is checked against what the parts found. Everything that grades a plan is a closed yes/no question to the decision
// model (that is what it is good at); the chat model is asked to write a plan only when the decision model could not build one from what the job needs. A plan that worked is kept
// and used again for the same job.

const (
	planDepth    = 2
	planNodes    = 12
	planParts    = 6
	planTogether = 3
	planMinChars = 200 // a short request is run step by step: splitting a two-step job into five parts made it worse on the real decision model
	maxRounds    = 3
	yesAt        = 0.5
	neededAt     = 0.6
	sameJobAt    = 0.8
	plansKept    = 30
)

// ── judging with yes/no questions ─────────────────────────────────────────────────────────────────────────────────────────

// Judge puts yes/no questions about things it can read in state to the decision model: { key: probability of yes }, nil when it cannot be asked; a key it does not answer is absent.
func (d *Decider) Judge(ctx context.Context, questions map[string]string, state any) map[string]float64 {
	if len(questions) == 0 {
		return map[string]float64{}
	}
	qs := map[string]any{}
	for k, q := range questions {
		qs[k] = YES_NO(q)
	}
	sb, _ := json.Marshal(state)
	ans, err := d.post(ctx, map[string]any{"model": d.Model, "state": string(sb), "questions": qs})
	if err != nil {
		return nil
	}
	out := map[string]float64{}
	for k := range questions {
		if a := typed(ans, k, "noul"); a != nil {
			out[k] = a.Noul
		}
	}
	return out
}

func squash(s string, n int) string { return clipRunes(reSpace.ReplaceAllString(s, " "), n) }

// ── the parts ───────────────────────────────────────────────────────────────────────────────────────────────────────────

type planNode struct {
	Task     string
	After    []int
	State    string // pending | running | done | failed | skipped
	Attempts int
	OK       bool
	Text     string
	has      bool // a result is in
}

func (n *planNode) finished() bool {
	return n.State == "done" || n.State == "failed" || n.State == "skipped"
}

// parsePlan reads the chat model's JSON as { parts, checks }: 2 to 6 parts (after lists the parts that must finish first) and the separate things the person asked for. Both
// {"parts": [...], "checks": [...]} and a bare list of parts are read. nil when it is not a usable plan.
func parsePlan(text string) ([]*planNode, []string) {
	obj, arr := strings.Index(text, "{"), strings.Index(text, "[")
	useObj := obj >= 0 && (arr < 0 || obj < arr)
	open, closer := "[", "]"
	if useObj {
		open, closer = "{", "}"
	}
	from, to := strings.Index(text, open), strings.LastIndex(text, closer)
	if from < 0 || to <= from {
		return nil, nil
	}
	var doc any
	if json.Unmarshal([]byte(text[from:to+1]), &doc) != nil {
		return nil, nil
	}
	var list []any
	var checks []any
	switch d := doc.(type) {
	case []any:
		list = d
	case map[string]any:
		list, _ = d["parts"].([]any)
		checks, _ = d["checks"].([]any)
	}
	if len(list) < 2 || len(list) > planParts {
		return nil, nil
	}
	nodes := make([]*planNode, len(list))
	for i, x := range list {
		n := &planNode{State: "pending"}
		switch v := x.(type) {
		case string:
			n.Task = v
		case map[string]any:
			n.Task = str(v["task"])
			seen := map[int]bool{}
			for _, a := range asList(v["after"]) {
				j := int(num(a))
				if j >= 0 && j < len(list) && j != i && !seen[j] {
					seen[j] = true
					n.After = append(n.After, j)
				}
			}
		}
		if n.Task = clipRunes(strings.TrimSpace(n.Task), 200); n.Task == "" {
			return nil, nil
		}
		nodes[i] = n
	}
	var cs []string
	for _, c := range checks {
		if s := clipRunes(strings.TrimSpace(str(c)), 160); s != "" && len(cs) < 10 {
			cs = append(cs, s)
		}
	}
	return nodes, cs
}

// boardOf is what the finished parts found, one short line each, for a part that is about to start.
func boardOf(nodes []*planNode, except *planNode) string {
	var l []string
	for _, n := range nodes {
		if n != except && n.has {
			l = append(l, "- "+n.Task+": "+squash(n.Text, 240))
		}
	}
	return strings.Join(l, "\n")
}

// schedule runs every node by run(node, index). The nodes whose dependencies are finished are ready; the decision model, asked through apart(ready), names which of them may go
// together (the runtime runs them side by side, up to planTogether, and keeps the dependencies itself). A part whose dependency did not finish is skipped; a cycle is reported
// through onCycle and broken by running the first part left. Finished nodes are left alone, so the same call runs retries and the parts a recovery round added.
func schedule(nodes []*planNode, run func(*planNode, int) (bool, string), apart func([]*planNode) []*planNode, onCycle func(*planNode), onChange func()) {
	var mu sync.Mutex // the parts of a wave finish side by side: their records change one at a time, and a change is told while it holds
	if onChange != nil {
		onChange()
	}
	for {
		var ready []*planNode
		pending := false
		for _, n := range nodes {
			if n.State != "pending" {
				continue
			}
			pending = true
			ok := true
			for _, j := range n.After {
				ok = ok && nodes[j].finished()
			}
			if ok {
				ready = append(ready, n)
			}
		}
		if !pending {
			return
		}
		forced := false
		if len(ready) == 0 { // a cycle: nothing can start; the first part left runs anyway (it is not skipped for what it waits on)
			forced = true
			for _, n := range nodes {
				if n.State == "pending" {
					ready = []*planNode{n}
					break
				}
			}
			if onCycle != nil {
				onCycle(ready[0])
			}
		}
		wave := ready
		if len(wave) > planTogether {
			wave = wave[:planTogether]
		}
		if len(wave) > 1 && apart != nil {
			chosen := apart(wave)
			var keep []*planNode
			for _, n := range chosen {
				for _, w := range wave {
					if w == n {
						keep = append(keep, n)
					}
				}
			}
			if len(keep) == 0 {
				keep = wave[:1]
			}
			wave = keep
		}
		for _, n := range wave {
			n.State = "running"
			for _, j := range n.After {
				if !forced && nodes[j].State != "done" {
					n.State = "skipped"
				}
			}
		}
		if onChange != nil {
			onChange()
		}
		var wg sync.WaitGroup
		for _, n := range wave {
			if n.State != "running" {
				continue
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				mu.Lock()
				n.Attempts++
				mu.Unlock()
				ok, text := run(n, indexOfNode(nodes, n))
				mu.Lock()
				defer mu.Unlock()
				n.OK, n.Text, n.has = ok, text, true
				n.State = "failed"
				if ok {
					n.State = "done"
				}
				if onChange != nil {
					onChange()
				}
			}()
		}
		wg.Wait()
		for _, n := range wave {
			if n.State == "skipped" {
				n.OK, n.Text, n.has = false, "skipped: a part it needed did not finish", true
			}
		}
	}
}

func indexOfNode(nodes []*planNode, n *planNode) int {
	for i, x := range nodes {
		if x == n {
			return i
		}
	}
	return -1
}

// reopen puts a finished part back to be run again (and the parts that were skipped for lack of it).
func reopen(nodes []*planNode, n *planNode) {
	n.State = "pending"
	i := indexOfNode(nodes, n)
	for _, x := range nodes {
		if x.State == "skipped" {
			for _, j := range x.After {
				if j == i {
					x.State = "pending"
				}
			}
		}
	}
}

// ── what the decision model says about a plan ───────────────────────────────────────────────────────────────────────────

func taskList(nodes []*planNode) []string {
	out := make([]string, len(nodes))
	for i, n := range nodes {
		out[i] = fmt.Sprintf("%d. %s", i+1, squash(n.Task, 160))
	}
	return out
}

// readDependencies adds to each part the earlier parts whose result it needs (the decision model's judgment, on top of what the chat model wrote).
func (d *Decider) readDependencies(ctx context.Context, nodes []*planNode) {
	qs := map[string]string{}
	for i, n := range nodes {
		for j := 0; j < i; j++ {
			qs[fmt.Sprintf("d%d_%d", i, j)] = fmt.Sprintf("Part %d (%q). Part %d (%q). Can part %d only be done properly after seeing what part %d found or made (does it use, depend on or build on its result)?", i+1, squash(n.Task, 120), j+1, squash(nodes[j].Task, 120), i+1, j+1)
		}
	}
	p := d.Judge(ctx, qs, map[string]any{"parts": taskList(nodes)})
	for i, n := range nodes {
		for j := 0; j < i; j++ {
			if p[fmt.Sprintf("d%d_%d", i, j)] >= yesAt && !containsInt(n.After, j) {
				n.After = append(n.After, j)
			}
		}
	}
}

func containsInt(l []int, v int) bool {
	for _, x := range l {
		if x == v {
			return true
		}
	}
	return false
}

// lacking are the checks the decision model answers "no" to (a check it cannot judge is not counted).
func (d *Decider) lacking(ctx context.Context, checks []string, question func(string) string, state any) []string {
	if len(checks) == 0 {
		return nil
	}
	qs := map[string]string{}
	for k, c := range checks {
		qs["c"+strconv.Itoa(k)] = question(squash(c, 140))
	}
	p := d.Judge(ctx, qs, state)
	var out []string
	for k, c := range checks {
		if v, ok := p["c"+strconv.Itoa(k)]; ok && v < yesAt {
			out = append(out, c)
		}
	}
	return out
}

func (d *Decider) uncovered(ctx context.Context, nodes []*planNode, checks []string) []string {
	return d.lacking(ctx, checks, func(c string) string {
		return fmt.Sprintf("Is %q (something the person asked for) done by at least one of the listed parts, or clearly part of one?", c)
	}, map[string]any{"parts": taskList(nodes)})
}

func (d *Decider) unmet(ctx context.Context, nodes []*planNode, checks []string) []string {
	var res []string
	for i, n := range nodes {
		state := "not done"
		if n.OK {
			state = "done"
		}
		res = append(res, fmt.Sprintf("%d. %s -> %s: %s", i+1, squash(n.Task, 100), state, squash(n.Text, 200)))
	}
	return d.lacking(ctx, checks, func(c string) string {
		return fmt.Sprintf("Do the results show that %q was actually done (not only planned or attempted)?", c)
	}, map[string]any{"results": res})
}

// together are the parts that may run side by side: the decision model says, for each ready part, whether it can go while the others do.
func (d *Decider) together(ctx context.Context, wave []*planNode) []*planNode {
	qs := map[string]string{}
	var ready []string
	for i, n := range wave {
		qs["t"+strconv.Itoa(i)] = fmt.Sprintf("Part %d (%q). Can it be done at the same time as the other listed parts, without needing what they produce and without changing the same thing?", i+1, squash(n.Task, 120))
		ready = append(ready, fmt.Sprintf("%d. %s", i+1, squash(n.Task, 160)))
	}
	p := d.Judge(ctx, qs, map[string]any{"ready": ready})
	if p == nil {
		return wave // not asked: the runtime's own dependency order stands
	}
	var yes []*planNode
	for i, n := range wave {
		if v, ok := p["t"+strconv.Itoa(i)]; !ok || v >= yesAt {
			yes = append(yes, n)
		}
	}
	if len(yes) == 0 {
		return wave[:1]
	}
	return yes
}

// recoveryOf says for the parts that did not finish whether it was a passing problem (try again) and whether something only the person can give is missing.
func (d *Decider) recoveryOf(ctx context.Context, nodes []*planNode) (retry, ask []*planNode) {
	var failed []*planNode
	for _, n := range nodes {
		if n.State == "failed" {
			failed = append(failed, n)
		}
	}
	if len(failed) == 0 {
		return
	}
	qs := map[string]string{}
	var names []string
	for i, n := range failed {
		seen := fmt.Sprintf("Part (%q) did not finish: %q.", squash(n.Task, 100), squash(n.Text, 200))
		qs["r"+strconv.Itoa(i)] = seen + " Was this a passing problem (a limit, a timeout, a busy service), so that trying the same part again could work?"
		qs["a"+strconv.Itoa(i)] = seen + " Does it fail because something only the person can give is missing (a name, a choice, a permission)?"
		names = append(names, squash(n.Task, 120))
	}
	p := d.Judge(ctx, qs, map[string]any{"failed": names})
	if p == nil {
		return
	}
	asked := map[*planNode]bool{}
	for i, n := range failed {
		if p["a"+strconv.Itoa(i)] >= yesAt {
			ask = append(ask, n)
			asked[n] = true
		}
	}
	for i, n := range failed {
		if !asked[n] && p["r"+strconv.Itoa(i)] >= yesAt && n.Attempts < 2 {
			retry = append(retry, n)
		}
	}
	return
}

// planByDecision builds a plan the decision model can: it cannot write text, but it can answer "does this job need that?" about each thing Zod can do. Each yes becomes a part,
// described from the tool it stands for. nil when fewer than two things are needed.
func (d *Decider) planByDecision(ctx context.Context, objective string, tools []ToolDef) ([]*planNode, []string) {
	qs := map[string]string{}
	for i, t := range tools {
		first := squash(strings.FieldsFunc(orDefault(t.Description, t.Name), func(r rune) bool { return strings.ContainsRune(".;:\n", r) })[0], 90)
		qs["n"+strconv.Itoa(i)] = fmt.Sprintf("Does the job need %q (%s) as a step of its own?", t.Name, first)
	}
	p := d.Judge(ctx, qs, map[string]any{"job": squash(objective, 600)})
	if p == nil {
		return nil, nil
	}
	type pick struct {
		t ToolDef
		p float64
	}
	var chosen []pick
	for i, t := range tools {
		if v, ok := p["n"+strconv.Itoa(i)]; ok && v >= neededAt {
			chosen = append(chosen, pick{t, v})
		}
	}
	sort.SliceStable(chosen, func(a, b int) bool { return chosen[a].p > chosen[b].p })
	if len(chosen) > planParts {
		chosen = chosen[:planParts]
	}
	if len(chosen) < 2 {
		return nil, nil
	}
	var nodes []*planNode
	var checks []string
	for _, c := range chosen {
		first := squash(strings.FieldsFunc(orDefault(c.t.Description, c.t.Name), func(r rune) bool { return strings.ContainsRune(".;:\n", r) })[0], 90)
		task := "The part of the job that needs " + first
		nodes = append(nodes, &planNode{Task: task, State: "pending"})
		checks = append(checks, task)
	}
	return nodes, checks
}

// ── plans that worked ───────────────────────────────────────────────────────────────────────────────────────────────────

type savedPlan struct {
	ID      string     `json:"id"`
	Request string     `json:"request"`
	Nodes   []savedBit `json:"nodes"`
	Checks  []string   `json:"checks"`
	Uses    int        `json:"uses"`
	At      int64      `json:"at"`
}

type savedBit struct {
	Task  string `json:"task"`
	After []int  `json:"after"`
}

func planID(request string) string {
	var h uint32 = 5381
	for _, c := range strings.TrimSpace(reSpace.ReplaceAllString(strings.ToLower(request), " ")) {
		h = h*33 + uint32(c)
	}
	return strconv.FormatUint(uint64(h), 36)
}

func jaccard(a, b string) float64 {
	x, y := wordsOf(a), wordsOf(b)
	both := 0
	for w := range x {
		if y[w] {
			both++
		}
	}
	return float64(both) / float64(max(1, len(x)+len(y)-both))
}

func (h *Hub) savedPlans() []savedPlan {
	var out []savedPlan
	for _, e := range h.o.Files.List("plans") {
		if e.Dir || !strings.HasSuffix(e.Name, ".json") {
			continue
		}
		t, _ := h.o.Files.Read("plans/" + e.Name)
		var p savedPlan
		if json.Unmarshal([]byte(t), &p) == nil && p.ID != "" && len(p.Nodes) > 0 {
			out = append(out, p)
		}
	}
	return out
}

// findPlan is a saved plan that is the same job as request: the very same words, or (only on a clear yes of the decision model) one that reads alike.
func (h *Hub) findPlan(ctx context.Context, d *Decider, request string) *savedPlan {
	if h.Settings()["planReuse"] == false {
		return nil
	}
	saved := h.savedPlans()
	for i := range saved {
		if saved[i].ID == planID(request) {
			return &saved[i]
		}
	}
	type near struct {
		p *savedPlan
		s float64
	}
	var ns []near
	for i := range saved {
		if s := jaccard(request, saved[i].Request); s >= 0.35 {
			ns = append(ns, near{&saved[i], s})
		}
	}
	sort.SliceStable(ns, func(a, b int) bool { return ns[a].s > ns[b].s })
	if len(ns) > 3 {
		ns = ns[:3]
	}
	if len(ns) == 0 {
		return nil
	}
	qs := map[string]string{}
	var list []string
	for i, n := range ns {
		qs["p"+strconv.Itoa(i)] = fmt.Sprintf("Is the new request asking for exactly the same job as saved request %d: the same things to do, with the same names and details, so that its plan fits as it is?", i+1)
		list = append(list, fmt.Sprintf("%d. %s", i+1, clipRunes(n.p.Request, 400)))
	}
	p := d.Judge(ctx, qs, map[string]any{"newRequest": clipRunes(request, 400), "saved": list})
	var best *savedPlan
	bp := 0.0
	for i, n := range ns {
		if v := p["p"+strconv.Itoa(i)]; v > bp {
			bp, best = v, n.p
		}
	}
	if bp >= sameJobAt {
		return best
	}
	return nil
}

func (h *Hub) rememberPlan(request string, nodes []*planNode, checks []string) {
	id := planID(request)
	old := savedPlan{}
	if t, ok := h.o.Files.Read("plans/" + id + ".json"); ok {
		_ = json.Unmarshal([]byte(t), &old)
	}
	p := savedPlan{ID: id, Request: clipRunes(request, 600), Checks: checks, Uses: old.Uses, At: time.Now().UnixMilli()}
	for _, n := range nodes {
		p.Nodes = append(p.Nodes, savedBit{n.Task, append([]int{}, n.After...)})
	}
	b, _ := json.Marshal(p)
	_ = h.o.Files.Write("plans/"+id+".json", string(b))
	all := h.savedPlans()
	sort.SliceStable(all, func(i, j int) bool { return all[i].At > all[j].At })
	for i := plansKept; i < len(all); i++ {
		_ = h.o.Files.Remove("plans/" + all[i].ID + ".json")
	}
}

func (h *Hub) usedPlan(id string) {
	if t, ok := h.o.Files.Read("plans/" + id + ".json"); ok {
		var p savedPlan
		if json.Unmarshal([]byte(t), &p) == nil {
			p.Uses++
			b, _ := json.Marshal(p)
			_ = h.o.Files.Write("plans/"+id+".json", string(b))
		}
	}
}

// ── the checklist of a reply ────────────────────────────────────────────────────────────────────────────────────────────

// PlanList is the checklist the window draws: the steps Zod is going to take, each todo, doing, done, skipped or failed. Two things write it: the agent itself (plan_update) and the
// harness when it splits a job into parts.
type PlanList struct {
	Steps []PlanStep `json:"steps"`
}

type PlanStep struct {
	Text  string `json:"text"`
	State string `json:"state"`
}

const planSteps, planText = 12, 90

func (p *PlanList) active() bool {
	if p == nil {
		return false
	}
	for _, s := range p.Steps {
		if s.State == "todo" || s.State == "doing" {
			return true
		}
	}
	return false
}

// note is the plan as the decision model sees it, one short line.
func (p *PlanList) note() string {
	if p == nil || len(p.Steps) == 0 {
		return ""
	}
	var parts []string
	for _, k := range [][2]string{{"done", "done"}, {"doing", "doing"}, {"to do", "todo"}, {"skipped", "skipped"}, {"failed", "failed"}} {
		var l []string
		for _, s := range p.Steps {
			if s.State == k[1] {
				l = append(l, s.Text)
			}
		}
		if len(l) > 0 {
			parts = append(parts, k[0]+": "+strings.Join(l, "; "))
		}
	}
	return strings.Join(parts, " · ")
}

func stepText(s string) string {
	s = strings.TrimSpace(reLead.ReplaceAllString(s, ""))
	return clipRunes(reSpace.ReplaceAllString(s, " "), planText)
}

// reducePlan is what a plan_update call does: ops set (steps: the whole list, the first becomes doing), done (step: its number from 1; the next becomes doing), add (text), skip (step).
// There is never more than one step doing, and never more than planSteps steps.
func reducePlan(p *PlanList, a map[string]any) (*PlanList, string, string) {
	var steps []PlanStep
	if p != nil {
		steps = append(steps, p.Steps...)
	}
	op := str(a["op"])
	at := int(num(orDefault(str(a["step"]), str(a["index"]))))
	pick := -1
	if at >= 1 && at <= len(steps) {
		pick = at - 1
	}
	bad := func(s string) (*PlanList, string, string) { return p, "", s }
	switch op {
	case "set":
		var raw []string
		if l := asList(a["steps"]); l != nil {
			for _, x := range l {
				raw = append(raw, orDefault(str(asMap(x)["text"]), str(x)))
			}
		} else {
			raw = regexpSplit(str(a["steps"]))
		}
		steps = nil
		for _, r := range raw {
			if t := stepText(r); t != "" && len(steps) < planSteps {
				steps = append(steps, PlanStep{t, "todo"})
			}
		}
		if len(steps) == 0 {
			return bad("set needs steps: a list of short sentences, one per step")
		}
	case "add":
		t := stepText(orDefault(str(a["text"]), str(a["step"])))
		if t == "" {
			return bad("add needs the text of the new step")
		}
		if len(steps) >= planSteps {
			return bad(fmt.Sprintf("a plan has at most %d steps: finish or skip some first", planSteps))
		}
		steps = append(steps, PlanStep{t, "todo"})
	case "done", "skip":
		if pick < 0 {
			return bad(fmt.Sprintf("%s needs the number of a step (from 1 to %d)", op, len(steps)))
		}
		steps[pick].State = map[string]string{"done": "done", "skip": "skipped"}[op]
	default:
		return bad("op is set, done, add or skip")
	}
	doing := false
	for _, s := range steps {
		doing = doing || s.State == "doing"
	}
	if !doing {
		for i := range steps {
			if steps[i].State == "todo" {
				steps[i].State = "doing"
				break
			}
		}
	}
	list := &PlanList{Steps: steps}
	done, now, text := 0, 0, ""
	for i, s := range steps {
		if s.State != "todo" && s.State != "doing" {
			done++
		}
		if s.State == "doing" && now == 0 {
			now, text = i+1, s.Text
		}
	}
	said := fmt.Sprintf("all %d steps are finished", len(steps))
	if list.active() {
		said = fmt.Sprintf("%d of %d done; now: step %d, %s", done, len(steps), now, text)
	}
	return list, said, ""
}

func regexpSplit(s string) []string {
	var out []string
	for _, p := range strings.FieldsFunc(s, func(r rune) bool { return r == '\n' || r == ';' }) {
		out = append(out, p)
	}
	return out
}

// planTool is the plan_update tool: reads and writes the plan of the reply, and tells the window.
func (r *run) planTool(a map[string]any) (bool, string) {
	r.mu.Lock()
	cur := r.planList
	r.mu.Unlock()
	list, said, bad := reducePlan(cur, a)
	if bad != "" {
		return false, bad
	}
	r.mu.Lock()
	r.planList = list
	r.mu.Unlock()
	r.emit(map[string]any{"kind": "plan", "mid": r.mid, "plan": list})
	return true, said
}

// publishNodes tells the window the plan the harness made from its parts, and keeps it on the run so the reply saves it.
func (r *run) publishNodes(nodes []*planNode) {
	state := map[string]string{"pending": "todo", "running": "doing", "done": "done", "failed": "failed", "skipped": "skipped"}
	list := &PlanList{}
	for i, n := range nodes {
		if i >= planSteps {
			break
		}
		list.Steps = append(list.Steps, PlanStep{stepText(n.Task), orDefault(state[n.State], "todo")})
	}
	r.mu.Lock()
	r.planList = list
	r.mu.Unlock()
	r.emit(map[string]any{"kind": "plan", "mid": r.mid, "plan": list})
}

// zodToolsForTest lists the tools a run offers without the daemon (tests).
func (r *run) zodToolsForTest() []ToolDef { return zodToolDefs() }
