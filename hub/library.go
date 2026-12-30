package hub

import (
	"context"
	"encoding/json"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// Skills, agents and the files of the work folder: what the person can point at with @ in the message box, and what the decision model can pick as a step.
//
//	skills/<name>.md   instructions to follow (frontmatter: name, description); loaded into the chat when mentioned or chosen
//	agents/<name>.md   a role (frontmatter: name, description, tools); a mentioned agent answers in that role, with only those tools
//
// They are plain files in the hub's store, so the person can edit them. A few are written the first time.

type libEntry struct {
	Name, Description string
	Tools             []string
	Body              string
}

var seedSkills = [][3]string{
	{"summarize", "Summarise material: what it is, the key points, what to do next.", "Summarise the material in a few lines: what it is, the key points, and what to do next. No filler, no preamble."},
	{"code-review", "Review code like a careful colleague.", "Review the code like a careful colleague: real bugs first, then risks, then style. Quote the line you mean. Say what is good in one line at the end."},
	{"explain-simply", "Explain something for a smart beginner.", "Explain it for a smart beginner: short sentences, plain words, one concrete example, no jargon without a definition."},
	{"plan", "Turn a goal into steps.", "Turn the goal into a short numbered plan: each step small enough to do in one sitting, in order, with what you need before it starts."},
}

var seedAgents = [][4]string{
	{"researcher", "Finds sources and reports what they say.", "web_search, web_fetch, memory_recall", "You are a careful researcher. Search, read the pages that matter, and report what they say with the address of each source. Say plainly what you could not confirm."},
	{"reviewer", "Reads files and finds problems.", "fs_read, fs_list", "You are a reviewer. Read the files you are pointed at and list the problems you find, worst first, quoting the line. Do not suggest changes you cannot justify."},
	{"planner", "Plans work and asks what is missing.", "", "You are a planner. Turn the request into a short plan, say what is missing before it can start, and ask for exactly that. Do not use tools."},
}

var (
	reFront   = regexp.MustCompile(`(?s)^---\n(.*?)\n---\n?(.*)$`)
	reSkip    = regexp.MustCompile(`(^|/)(node_modules|\.git|dist|build|\.cache|\.next|target|vendor|__pycache__)(/|$)`)
	reLibName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,40}$`)
	reMention = regexp.MustCompile(`@\[([^\]]+)\]`)
)

const maxMentionFile = 20000

func parseFront(text string) (map[string]string, string) {
	head := map[string]string{}
	m := reFront.FindStringSubmatch(text)
	body := text
	if m != nil {
		body = m[2]
		for _, line := range strings.Split(m[1], "\n") {
			if i := strings.Index(line, ":"); i > 0 {
				head[strings.TrimSpace(line[:i])] = strings.TrimSpace(line[i+1:])
			}
		}
	}
	return head, strings.TrimSpace(body)
}

func writeFront(kind, name, description, tools, body string) string {
	s := "---\nname: " + name + "\ndescription: " + description + "\n"
	if kind == "agents" {
		s += "tools: " + tools + "\n"
	}
	return s + "---\n" + body + "\n"
}

type library struct {
	h     *Hub
	mu    sync.Mutex
	cache struct {
		folder string
		at     time.Time
		list   []string
	}
}

func (l *library) seed() {
	if len(l.h.o.Files.List("skills")) > 0 || len(l.h.o.Files.List("agents")) > 0 {
		return
	}
	for _, s := range seedSkills {
		_ = l.h.o.Files.Write("skills/"+s[0]+".md", writeFront("skills", s[0], s[1], "", s[2]))
	}
	for _, a := range seedAgents {
		_ = l.h.o.Files.Write("agents/"+a[0]+".md", writeFront("agents", a[0], a[1], a[2], a[3]))
	}
}

func (l *library) all(kind string) []libEntry {
	l.seed()
	var out []libEntry
	for _, e := range l.h.o.Files.List(kind) {
		if e.Dir || !strings.HasSuffix(e.Name, ".md") {
			continue
		}
		t, _ := l.h.o.Files.Read(kind + "/" + e.Name)
		head, body := parseFront(t)
		var tools []string
		for _, x := range strings.Split(head["tools"], ",") {
			if x = strings.TrimSpace(x); x != "" {
				tools = append(tools, x)
			}
		}
		out = append(out, libEntry{Name: orDefault(head["name"], strings.TrimSuffix(e.Name, ".md")), Description: head["description"], Tools: tools, Body: body})
	}
	return out
}

func (l *library) skills() []libEntry { return l.all("skills") }
func (l *library) agents() []libEntry { return l.all("agents") }

// folderFiles are the files of the work folder (relative paths), from the daemon, kept for a minute.
func (l *library) folderFiles(ctx context.Context, given string) []string {
	folder := strings.TrimSpace(orDefault(given, str(l.h.Settings()["workFolder"])))
	if folder == "" || l.h.o.Link == nil {
		return nil
	}
	l.mu.Lock()
	if l.cache.folder == folder && time.Since(l.cache.at) < time.Minute {
		defer l.mu.Unlock()
		return l.cache.list
	}
	l.mu.Unlock()
	r := l.h.o.Link.Call(ctx, "fs_list", map[string]any{"path": folder, "depth": float64(4)}, "")
	var doc struct {
		Path    string
		Entries []struct{ Type, Path string }
	}
	var list []string
	if json.Unmarshal([]byte(r.Text), &doc) == nil {
		base := strings.TrimRight(orDefault(doc.Path, folder), `\/`)
		for _, e := range doc.Entries {
			if e.Type != "file" || len(e.Path) <= len(base)+1 {
				continue
			}
			p := strings.ReplaceAll(e.Path[len(base)+1:], `\`, "/")
			if !reSkip.MatchString(p) {
				list = append(list, p)
			}
		}
	}
	l.mu.Lock()
	l.cache.folder, l.cache.at, l.cache.list = folder, time.Now(), list
	l.mu.Unlock()
	return list
}

// fuzzy ranks items by how well a query matches: all the query's characters in order, consecutive and early ones counting more. Items that do not match are left out.
func fuzzy(q string, items []string, n int) []int {
	q = strings.ToLower(strings.TrimSpace(q))
	type sc struct{ i, s int }
	var l []sc
	for i, it := range items {
		low := strings.ToLower(it)
		if q == "" {
			l = append(l, sc{i, 0})
			continue
		}
		if at := strings.Index(low, q); at >= 0 {
			l = append(l, sc{i, 1000 - at - len(low)/8})
			continue
		}
		pos, score, last, ok := 0, 0, -2, true
		for _, c := range q {
			j := strings.IndexRune(low[pos:], c)
			if j < 0 {
				ok = false
				break
			}
			pos += j
			if pos == last+1 {
				score += 5
			} else {
				score++
			}
			last = pos
			pos++
		}
		if ok {
			l = append(l, sc{i, score})
		}
	}
	sort.SliceStable(l, func(a, b int) bool { return l[a].s > l[b].s })
	var out []int
	for i := 0; i < len(l) && i < n; i++ {
		out = append(out, l[i].i)
	}
	return out
}

// mentions is what @ offers for what is typed: skills and agents by name and description, files by path, best first.
func (l *library) mentions(ctx context.Context, q, folder string) []map[string]any {
	skills, agents := l.skills(), l.agents()
	type item struct{ kind, name, hint string }
	var named []item
	var texts []string
	for _, s := range skills {
		named = append(named, item{"skill", s.Name, s.Description})
		texts = append(texts, s.Name+" "+s.Description)
	}
	for _, a := range agents {
		named = append(named, item{"agent", a.Name, a.Description})
		texts = append(texts, a.Name+" "+a.Description)
	}
	var out []map[string]any
	for _, i := range fuzzy(q, texts, 5) {
		out = append(out, map[string]any{"kind": named[i].kind, "name": named[i].name, "hint": named[i].hint})
	}
	files := l.folderFiles(ctx, folder)
	for _, i := range fuzzy(q, files, 8) {
		out = append(out, map[string]any{"kind": "file", "name": files[i], "hint": "file in the work folder"})
	}
	if len(out) > 9 {
		out = out[:9]
	}
	if out == nil {
		out = []map[string]any{}
	}
	return out
}

// expand resolves the @[name] mentions of a message: skills and files become text to give the model, an agent becomes a role and the tools it may use.
func (l *library) expand(ctx context.Context, text, folder string) (context string, persona string, only []string) {
	seen := map[string]bool{}
	var names []string
	for _, m := range reMention.FindAllStringSubmatch(text, -1) {
		if !seen[m[1]] {
			seen[m[1]] = true
			names = append(names, m[1])
		}
	}
	if len(names) == 0 {
		return "", "", nil
	}
	skills, agents := l.skills(), l.agents()
	files := l.folderFiles(ctx, folder)
	var blocks []string
	for _, n := range names {
		var skill, agent *libEntry
		for i := range skills {
			if skills[i].Name == n {
				skill = &skills[i]
			}
		}
		for i := range agents {
			if agents[i].Name == n {
				agent = &agents[i]
			}
		}
		switch {
		case skill != nil:
			blocks = append(blocks, "[Skill: "+skill.Name+"]\n"+skill.Body)
		case agent != nil:
			if persona != "" {
				persona += "\n"
			}
			persona += agent.Body
			only = append(only, agent.Tools...)
		case contains(files, n) && l.h.o.Link != nil:
			dir := strings.TrimRight(orDefault(folder, str(l.h.Settings()["workFolder"])), `\/`)
			r := l.h.o.Link.Call(ctx, "fs_read", map[string]any{"path": dir + "/" + n, "limit": float64(maxMentionFile)}, "")
			body := r.Text
			var doc map[string]any
			if json.Unmarshal([]byte(r.Text), &doc) == nil && doc["content"] != nil {
				body = str(doc["content"])
			}
			blocks = append(blocks, "[File: "+n+"]\n"+clipRunes(body, maxMentionFile))
		}
	}
	return strings.Join(blocks, "\n\n"), persona, only
}

func (l *library) skill(name string) (bool, string) {
	for _, s := range l.skills() {
		if s.Name == name {
			return true, s.Body
		}
	}
	return false, `no skill called "` + name + `"`
}

func (l *library) save(kind string, a map[string]any) (bool, string) {
	name := str(a["name"])
	if !reLibName.MatchString(name) {
		return false, "a name is lowercase letters, digits, - and _ (up to 41)"
	}
	body := str(a["body"])
	if strings.TrimSpace(body) == "" {
		return false, "say what the instructions are"
	}
	tools := str(a["tools"])
	if list := asList(a["tools"]); list != nil {
		var parts []string
		for _, x := range list {
			parts = append(parts, str(x))
		}
		tools = strings.Join(parts, ", ")
	}
	desc := clipRunes(strings.TrimSpace(strings.ReplaceAll(orDefault(str(a["description"]), body), "\n", " ")), 160)
	_ = l.h.o.Files.Write(kind+"/"+name+".md", writeFront(kind, name, desc, tools, clipRunes(body, 8000)))
	return true, "saved " + kindWord(kind) + ` "` + name + `"`
}

func kindWord(kind string) string {
	if kind == "skills" {
		return "skill"
	}
	return "agent"
}

func (l *library) remove(kind, name string) (bool, string) {
	if _, ok := l.h.o.Files.Read(kind + "/" + name + ".md"); !ok {
		return false, "no " + kindWord(kind) + ` called "` + name + `"`
	}
	_ = l.h.o.Files.Remove(kind + "/" + name + ".md")
	return true, `removed "` + name + `"`
}

// libraryManage is the chat's library_manage tool.
func (h *Hub) libraryManage(r *run, a map[string]any) (bool, string) {
	op := orDefault(str(a["op"]), "list")
	kind := "skills"
	if str(a["kind"]) == "agent" {
		kind = "agents"
	}
	l := h.lib
	switch op {
	case "list":
		var out []map[string]any
		for _, x := range l.all(kind) {
			m := map[string]any{"name": x.Name, "description": x.Description}
			if kind == "agents" {
				m["tools"] = x.Tools
			}
			out = append(out, m)
		}
		return true, jsonString(out)
	case "get":
		for _, x := range l.all(kind) {
			if x.Name == str(a["name"]) {
				return true, jsonString(map[string]any{"name": x.Name, "description": x.Description, "tools": x.Tools, "body": x.Body})
			}
		}
		return false, "no " + str(orDefault(str(a["kind"]), "skill")) + ` called "` + str(a["name"]) + `"`
	case "save":
		return l.save(kind, a)
	case "remove":
		return l.remove(kind, str(a["name"]))
	}
	return false, "op is list, get, save or remove"
}

// libraryTools are the two tools whose choices are the person's own skills and agents.
func (l *library) tools(subAgent bool) []ToolDef {
	var out []ToolDef
	if skills := l.skills(); len(skills) > 0 {
		var names, desc []string
		for _, s := range skills {
			names = append(names, s.Name)
			desc = append(desc, s.Name+": "+s.Description)
		}
		enum := make([]any, len(names))
		for i, n := range names {
			enum[i] = n
		}
		out = append(out, ToolDef{Name: "skill_use", Description: "Load one of the skills (a saved set of instructions) before writing: " + clipRunes(strings.Join(desc, "; "), 600),
			Parameters: map[string]any{"type": "object", "properties": map[string]any{"skill": map[string]any{"type": "string", "enum": enum}}, "required": []any{"skill"}}})
	}
	if ags := l.agents(); len(ags) > 0 && !subAgent {
		var desc []string
		enum := []any{}
		for _, a := range ags {
			desc = append(desc, a.Name+": "+a.Description)
			enum = append(enum, a.Name)
		}
		out = append(out, ToolDef{Name: "agent_run", Description: "Give a task to one of your agents (a role with its own instructions and tools) to work on in the background: " + clipRunes(strings.Join(desc, "; "), 600),
			Parameters: map[string]any{"type": "object", "properties": map[string]any{"agent": map[string]any{"type": "string", "enum": enum}, "task": map[string]any{"type": "string", "description": "What it should find out or work out."}}, "required": []any{"agent", "task"}}})
	}
	return out
}
