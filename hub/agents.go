package hub

import (
	"regexp"
	"strings"
	"sync"
)

var reBackground = regexp.MustCompile(`^Background task[^:]*:\s*`)

// Background agents: a run of its own (its own chat, agent-…) that the decision model starts for a task and reads the answer of later. They run beside the chat and may only look:
// reading, searching and browsing are allowed, anything that changes something is refused (the gate enforces it, see permission). An agent cannot start another.

const maxAgents = 3

type agents struct {
	h       *Hub
	mu      sync.Mutex
	started map[string]bool // just started: counted even before the chat file is listed
}

func (a *agents) ids() []string {
	var out []string
	for _, e := range a.h.o.Files.List("chats") {
		if !e.Dir && strings.HasPrefix(e.Name, "agent-") && strings.HasSuffix(e.Name, ".md") {
			out = append(out, strings.TrimSuffix(e.Name, ".md"))
		}
	}
	return out
}

func lastAnswer(run *Run) string {
	if run == nil {
		return ""
	}
	for i := len(run.Messages) - 1; i >= 0; i-- {
		if m := run.Messages[i]; m["role"] == "assistant" && strings.TrimSpace(str(m["text"])) != "" {
			return str(m["text"])
		}
	}
	return ""
}

// spawn starts one (at most three at a time; an agent cannot start another).
func (a *agents) spawn(task, persona string, only []string, settings map[string]any) (bool, string) {
	text := strings.TrimSpace(task)
	if text == "" {
		return false, "say what the agent should do"
	}
	if truthy(settings["subAgent"]) {
		return false, "a background agent cannot start another"
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.started == nil {
		a.started = map[string]bool{}
	}
	all := map[string]bool{}
	for _, id := range a.ids() {
		all[id] = true
	}
	for id := range a.started {
		if !a.h.runner.isRunning(id) {
			delete(a.started, id)
		} else {
			all[id] = true
		}
	}
	live := 0
	for id := range all {
		if a.h.runner.isRunning(id) {
			live++
		}
	}
	if live >= maxAgents {
		return false, "3 background agents are already working: read one with agent_result first"
	}
	id := "agent-" + newID("")[1:]
	a.started[id] = true // in the same step as the check above, so agents started together cannot all pass it
	res := a.h.runner.start(id, "Background task (look only, change nothing): "+text, runExtra{sub: true, persona: persona, only: only, folder: str(settings["workFolder"]), hasFolder: true})
	if res["ok"] != true {
		delete(a.started, id)
		return false, str(res["error"])
	}
	return true, "started " + id + ". It works in the background and only looks. Read what it finds with agent_result."
}

func (a *agents) list() []map[string]any {
	rows := []map[string]any{}
	for _, id := range a.ids() {
		run := a.h.chats.read(id)
		task := ""
		if run != nil {
			task = str(run.Title)
			if len(run.Messages) > 0 {
				task = str(run.Messages[0]["text"])
			}
		}
		task = clipRunes(strings.TrimSpace(reBackground.ReplaceAllString(task, "")), 100)
		state := "stopped"
		switch {
		case a.h.runner.isRunning(id):
			state = "working"
		case lastAnswer(run) != "":
			state = "done"
		}
		rows = append(rows, map[string]any{"id": id, "task": task, "state": state})
	}
	return rows
}

func (a *agents) result(id string) (bool, string) {
	run := a.h.chats.read(id)
	if run == nil {
		return false, "no background agent " + id
	}
	if a.h.runner.isRunning(id) {
		return true, "it is still working: ask again in a moment"
	}
	if t := lastAnswer(run); t != "" {
		return true, clipRunes(t, 6000)
	}
	return true, "it stopped without an answer"
}

// agentRun gives a task to one of the person's own agents (a role with its own instructions and tools).
func (h *Hub) agentRun(r *run, a map[string]any) (bool, string) {
	for _, ag := range h.lib.agents() {
		if ag.Name == str(a["agent"]) {
			return h.agents.spawn(str(a["task"]), ag.Body, ag.Tools, r.settings)
		}
	}
	return false, `no agent called "` + str(a["agent"]) + `"`
}
