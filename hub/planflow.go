package hub

import (
	"fmt"
	"regexp"
	"strings"
)

var reLead = regexp.MustCompile(`^\s*(\d+[.)]|[-*•])\s+`)

const planSystem = `Split the job into 2 to 6 parts, each one short sentence a person could do on its own, and list "checks": every separate thing the person asked for, as short phrases (a part can cover several; none may be left out). Reply with only JSON: {"parts": [{"task": "...", "after": [0-based numbers of the parts whose result it needs]}], "checks": ["..."]}.`

// planOf asks the chat model, once, to split a job into parts (used only when the decision model could not build a plan from what the job needs).
func (r *run) planOf(objective string) ([]*planNode, []string) {
	var said strings.Builder
	_, err := r.turn(TurnReq{Messages: []Message{{"role": "system", "content": planSystem}, {"role": "user", "content": clipRunes(objective, 1500)}}, Label: "Planning the parts"},
		Sink{Text: func(t string) { said.WriteString(t) }})
	if err != nil {
		return nil, nil
	}
	return parsePlan(said.String())
}

// obtainPlan is the plan: one that worked before for the same job, else one the decision model builds from what the job needs, else one the chat model writes.
func (r *run) obtainPlan(ls *loopState, depth int) (nodes []*planNode, checks []string, saved *savedPlan) {
	d := r.decider
	if depth == 0 {
		saved = r.h.findPlan(r.ctx, d, ls.objective)
	}
	if saved != nil {
		for _, b := range saved.Nodes {
			nodes = append(nodes, &planNode{Task: b.Task, After: append([]int{}, b.After...), State: "pending"})
		}
		r.decision(fmt.Sprintf("Same job as before: using the plan that worked (used %d time%s), no new plan written", saved.Uses, plur1(saved.Uses)), true, 0, "Plan")
		return nodes, saved.Checks, saved
	}
	if nodes, checks = d.planByDecision(r.ctx, ls.objective, ls.tools); len(nodes) > 0 {
		r.decision(fmt.Sprintf("Built by the decision model from what the job needs: %d parts", len(nodes)), true, 0, "Plan")
		return nodes, checks, nil
	}
	r.decision("The decision model found no parts of its own: consulting the chat model to write them", true, 0, "Consulted")
	nodes, checks = r.planOf(ls.objective)
	return nodes, checks, nil
}

func plur1(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

// runPart is one part of a plan, run by the same decision loop on its own small context; quiet (its words come back to the parent, they are not shown).
func (r *run) runPart(ls *loopState, nodes []*planNode, n *planNode, i, depth int) (bool, string) {
	sub := *r // the reply is shared; the part has its own messages, label and quiet voice
	sub.quiet, sub.label = true, fmt.Sprintf("Part %d", i+1)
	board := boardOf(nodes, n)
	ask := fmt.Sprintf("Part of a bigger job: %q\nYour part: %s", clipRunes(ls.objective, 300), n.Task)
	if board != "" {
		ask += "\nWhat the other parts found so far:\n" + board
	}
	ask += "\nDo this part, then report in a few sentences."
	msgs := []Message{ls.messages[0], {"role": "user", "content": ask}}
	text, err := sub.decided(msgs, ls.tools, depth+1, ls.b)
	if err != nil {
		if r.aborted() {
			return false, "stopped"
		}
		return false, err.Error()
	}
	return strings.TrimSpace(text) != "", text
}

// splitAndRun: the chat model (or the decision model) makes the plan, the decision model checks it (what depends on what; whether every thing asked for is covered), the parts run
// (the independent ones together), and what was asked for is checked against the results, with recovery rounds for what is not shown done.
func (r *run) splitAndRun(ls *loopState, depth int) {
	d := r.decider
	nodes, checks, saved := r.obtainPlan(ls, depth)
	if len(nodes) == 0 {
		return
	}
	room := func() int { return max(0, planNodes-r.planBook.nodes-len(nodes)) }
	missed := d.uncovered(r.ctx, nodes, checks)
	if len(missed) > room() {
		missed = missed[:room()]
	}
	for _, task := range missed { // something asked for that no part covers becomes a part of its own
		nodes = append(nodes, &planNode{Task: task, State: "pending"})
	}
	d.readDependencies(r.ctx, nodes)
	r.mu.Lock()
	r.planBook.nodes += len(nodes)
	r.mu.Unlock()
	left := ""
	if len(missed) > 0 {
		left = fmt.Sprintf(" (%d added: the plan had left them out)", len(missed))
	}
	r.decision(fmt.Sprintf("Split into %d parts%s: %s", len(nodes), left, strings.Join(taskList(nodes), " · ")), true, 0, "")
	run := func() {
		schedule(nodes, func(n *planNode, i int) (bool, string) { return r.runPart(ls, nodes, n, i, depth) },
			func(wave []*planNode) []*planNode {
				chosen := d.together(r.ctx, wave)
				var ready, tog []string
				for _, n := range wave {
					ready = append(ready, fmt.Sprint(indexOfNode(nodes, n)+1))
				}
				for _, n := range chosen {
					tog = append(tog, fmt.Sprint(indexOfNode(nodes, n)+1))
				}
				r.decision(fmt.Sprintf("Ready: %s · together: %s", strings.Join(ready, ", "), strings.Join(tog, ", ")), true, 0, "Scheduled")
				return chosen
			},
			func(n *planNode) {
				r.decision(fmt.Sprintf("Parts wait for each other: starting part %d to break the cycle", indexOfNode(nodes, n)+1), false, 0, "")
			},
			func() { r.publishNodes(nodes) })
	}
	run()
	open := r.recoverPlan(nodes, checks, run)
	allOK := true
	for _, n := range nodes {
		allOK = allOK && n.OK
	}
	if allOK && len(open) == 0 && depth == 0 {
		r.h.rememberPlan(ls.objective, nodes, checks)
		if saved != nil {
			r.h.usedPlan(saved.ID)
		}
	}
	var lines []string
	for i, n := range nodes {
		res := "not done"
		if n.OK {
			res = "done"
		}
		lines = append(lines, fmt.Sprintf("part %d %q: %s: %s", i+1, n.Task, res, clipRunes(n.Text, 240)))
	}
	for _, l := range lines {
		ls.history = append(ls.history, Step{Gist: l})
	}
	var b strings.Builder
	for _, l := range lines {
		b.WriteString("- " + l + "\n")
	}
	ls.messages = append(ls.messages, Message{"role": "user", "content": "[The parts of the job have finished:\n" + strings.TrimRight(b.String(), "\n") + "]"})
}

// recoverPlan is recovery after the parts have run, as rounds the decision model steers (at most maxRounds, inside the plan limit): a part that failed for a passing reason is run
// again; one that needs the person is left and said so; what was asked for and is not shown done becomes a new part. A round that changes nothing ends it. It returns the checks
// still not shown done.
func (r *run) recoverPlan(nodes []*planNode, checks []string, run func()) []string {
	d := r.decider
	open := d.unmet(r.ctx, nodes, checks)
	for round := 1; round <= maxRounds && !r.aborted(); round++ {
		retry, ask := d.recoveryOf(r.ctx, nodes)
		for _, n := range ask {
			n.Text = "needs you: " + n.Text
		}
		if len(ask) > 0 {
			var t []string
			for _, n := range ask {
				t = append(t, n.Task)
			}
			r.decision("Needs you, not retried: "+strings.Join(t, " · "), false, 0, "Recovery")
		}
		var more []string
		if len(retry) == 0 {
			rm := max(0, planNodes-r.planBook.nodes)
			more = open
			if len(more) > rm {
				more = more[:rm]
			}
		}
		if len(retry) == 0 && len(more) == 0 {
			break
		}
		for _, n := range retry {
			reopen(nodes, n)
		}
		for _, t := range more {
			nodes = append(nodes, &planNode{Task: t, State: "pending"})
		}
		r.mu.Lock()
		r.planBook.nodes += len(more)
		r.mu.Unlock()
		what := "doing what is not shown done: " + strings.Join(more, " · ")
		if len(retry) > 0 {
			var t []string
			for _, n := range retry {
				t = append(t, n.Task)
			}
			what = "trying again " + strings.Join(t, " · ")
		}
		r.decision(fmt.Sprintf("Round %d: %s", round, what), true, 0, "Recovery")
		run()
		open = d.unmet(r.ctx, nodes, checks)
	}
	return open
}
