package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// The tools of a run. One table says, for each tool, what it is (as the models are told), how risky a call is, how a call reads when the person is asked, and what runs.
// (In the JS hub these were four files.) Three kinds: the daemon's own tools (through Link), Zod's own tools (this package) and tools a caller keeps (step API).

// CallResult is what a daemon tool gave back.
type CallResult struct {
	OK    bool
	Text  string
	Image string // a data address
}

// Link is the daemon's tools, in process.
type Link interface {
	Tools(ctx context.Context) []ToolDef
	Call(ctx context.Context, name string, args map[string]any, onBehalf string) CallResult
	// API is the daemon's own HTTP API (connectors, tasks, sessions ...) called in process with its own authority.
	API(ctx context.Context, method, path string, body any) (status int, out map[string]any)
}

// ── risk, wording and permission ────────────────────────────────────────────────────────────────────────────────────────

// reading and looking: nothing changes
var safeTools = setOf("browser_status", "browser_tabs", "browser_snapshot", "browser_ultra_snapshot", "browser_find", "browser_screenshot", "browser_wait", "browser_wait_for", "browser_hover",
	"fs_list", "fs_stat", "fs_read", "shell_read", "shell_list", "relay_list", "zod_status", "web_fetch", "web_search", "memory_recall", "tools_search", "skill_use", "llm_write",
	"agent_list", "agent_result", "result_read", "chats_search", "plan_update", "zod_open", "models_list")

// the operations of Zod's own tools that only look: the one used when none is given, and the ones that change nothing
var lookingOps = map[string]struct {
	def  string
	safe []string
}{
	"wallpaper_manage":     {"list", []string{"list"}},
	"notifications_manage": {"list", []string{"list"}},
	"update_manage":        {"status", []string{"status", "check"}},
	"connectors_manage":    {"list", []string{"list"}},
	"zod_settings":         {"get", []string{"get", "list"}},
	"chat_manage":          {"list", []string{"get", "list", "read", "recent"}},
	"library_manage":       {"list", []string{"get", "list"}},
}

var historyTools = setOf("browser_history", "browser_bookmarks", "browser_downloads", "browser_recently_closed", "browser_windows", "browser_tab_groups")

func setOf(names ...string) map[string]bool {
	m := map[string]bool{}
	for _, n := range names {
		m[n] = true
	}
	return m
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

// riskOf is "safe" (looks only) or "change" (acts, saves, runs, deletes). Looking at history and bookmarks is safe; changing them is not.
func riskOf(name string, args map[string]any) string {
	if safeTools[name] {
		return "safe"
	}
	if name == "browser_ultra_act" {
		op := str(asMap(args["action"])["kind"])
		if op == "wait" || op == "scroll" || str(asMap(args["action"])["id"]) == "wait" ||
			strings.HasPrefix(str(asMap(args["action"])["id"]), "scroll_") {
			return "safe"
		}
		return "change"
	}
	if l, ok := lookingOps[name]; ok && contains(l.safe, orDefault(str(args["op"]), l.def)) {
		return "safe"
	}
	if historyTools[name] && contains([]string{"list", "search", "recent", "tree"}, str(args["op"])) {
		return "safe"
	}
	return "change"
}

var reOwnOps = regexp.MustCompile(`^(zod_settings|chat_manage|notifications_manage|update_manage|connectors_manage|library_manage)$`)

// describeCall is how a call reads when asking permission: "shell run: ls -la" in the person's words.
func describeCall(name string, args map[string]any) string {
	shown := ""
	for _, k := range []string{"command", "url", "path", "query", "text", "code", "id", "op", "spec"} {
		if truthy(args[k]) {
			shown = str(args[k])
			break
		}
	}
	if reOwnOps.MatchString(name) && truthy(args["op"]) { // Zod's own tools say what they change, not just the verb
		op := str(args["op"])
		if op == "clear" {
			op = "clear all"
		}
		parts := []string{op}
		for _, k := range []string{"key", "value", "title", "folder", "name", "id"} {
			switch v := args[k].(type) {
			case string:
				if v != "" {
					parts = append(parts, v)
				}
			case float64:
				parts = append(parts, str(v))
			}
		}
		shown = strings.Join(parts, " ")
	}
	out := strings.ReplaceAll(name, "_", " ")
	if shown != "" {
		out += ": " + clipRunes(reSpace.ReplaceAllString(shown, " "), 160)
	}
	return out
}

// permissionFor is what a mode lets a tool do: allow, ask or deny. Auto (yolo) skips asking, on purpose; Plan offers no tools at all.
func permissionFor(risk string, s map[string]any) string {
	if truthy(s["yolo"]) {
		return "allow"
	}
	key := str(s["permAsk"])
	if risk == "safe" {
		key = orDefault(str(s["permSafe"]), "allow")
	}
	if key == "allow" || key == "ask" || key == "deny" {
		return key
	}
	return "ask"
}

// ── the folder a chat works in ──────────────────────────────────────────────────────────────────────────────────────────

var pathArgs = map[string][]string{"fs_list": {"path"}, "fs_stat": {"path"}, "fs_read": {"path"}, "fs_write": {"path"}, "fs_mkdir": {"path"}, "fs_delete": {"path"}, "fs_move": {"from", "to"}}
var reAbs = regexp.MustCompile(`^([\\/]|[A-Za-z]:[\\/])`)

// dirParts are the parts of a path with . and .. resolved; ok is false when .. climbs above the start.
func dirParts(p string) ([]string, bool) {
	var out []string
	for _, s := range regexp.MustCompile(`[\\/]+`).Split(p, -1) {
		switch s {
		case "", ".":
		case "..":
			if len(out) == 0 {
				return nil, false
			}
			out = out[:len(out)-1]
		default:
			out = append(out, s)
		}
	}
	return out, true
}

// inside is a path inside folder (a relative one is read from it, none means the folder itself), or an error saying why not.
func inside(folder, given string) (string, string) {
	root := strings.TrimRight(folder, `\/`)
	sep := "/"
	if strings.Contains(root, `\`) && !strings.Contains(root, "/") {
		sep = `\`
	}
	lead := ""
	if regexp.MustCompile(`^[A-Za-z]:`).MatchString(root) {
		lead = root[:2]
	}
	base, _ := dirParts(strings.TrimPrefix(root, lead))
	g := strings.TrimSpace(given)
	if g == "" {
		return root, ""
	}
	refuse := g + " is outside the folder " + root + ": this chat works only in that folder. If the person wants to work somewhere else, call chat_manage with op \"move\" and that folder (they are asked first) or op \"new\" with a folder, then go on; do not ask them to copy files into " + root + "."
	home := strings.HasPrefix(root, "~")
	if strings.HasPrefix(g, "~") && !home {
		return "", refuse
	}
	var want []string
	var ok bool
	if strings.HasPrefix(g, "~") || reAbs.MatchString(g) {
		want, ok = dirParts(regexp.MustCompile(`^[A-Za-z]:`).ReplaceAllString(g, ""))
	} else {
		want, ok = dirParts(strings.Join(base, "/") + "/" + g)
	}
	if !ok || len(want) < len(base) {
		return "", refuse
	}
	for i, s := range base {
		if want[i] != s {
			return "", refuse
		}
	}
	if home {
		return strings.Join(want, sep), ""
	}
	return lead + sep + strings.Join(want, sep), ""
}

// scopeCall is the arguments to send for a call, or an error when it reaches outside the folder. With no folder chosen nothing changes.
func scopeCall(name string, args map[string]any, folder string) (map[string]any, string) {
	if folder == "" {
		return args, ""
	}
	next := map[string]any{}
	for k, v := range args {
		next[k] = v
	}
	for _, k := range pathArgs[name] {
		if !truthy(next[k]) && !(name == "fs_list" && k == "path") {
			continue // a missing path is the daemon's complaint, except a listing, which is the folder
		}
		p, e := inside(folder, str(next[k]))
		if e != "" {
			return nil, e
		}
		next[k] = p
	}
	if name == "shell_run" || name == "shell_start" {
		p, e := inside(folder, str(next["cwd"]))
		if e != "" {
			return nil, e
		}
		next["cwd"] = p
	}
	return next, ""
}

// ── what the daemon's answers are turned into ──────────────────────────────────────────────────────────────────────────

const extLink = "https://www.zodagent.com/resources/download"

var (
	reNotConnected = regexp.MustCompile(`(?i)not connected`)
	reNoModel      = regexp.MustCompile(`(?i)language model|no model|not set up|not configured`)
	reBadOp        = regexp.MustCompile(`(?i)(invalid|unknown|unsupported|no such|not a valid|does not exist|doesn't exist).{0,30}(op|action|step|tool)\b|(op|action|step)\b.{0,30}(invalid|unknown|unsupported|not a valid)`)
	reMissingArg   = regexp.MustCompile(`(?i)(needs?|requires?|missing|expected).{0,25}(ref|target|coordinate|x/y|argument|parameter)`)
	reReading      = regexp.MustCompile(`^(browser_(eval|snapshot|find|screenshot|status)|web_fetch|web_search|shell_read|computer_screenshot)$`)
	reEmptyText    = regexp.MustCompile(`^\s*(null|undefined|\[\]|\{\})?\s*$`)
)

// helpful says what a failed or empty tool answer means and what to do next, as words the model passes on.
func helpful(name string, r CallResult) string {
	text := r.Text
	if r.OK && r.Image == "" && reReading.MatchString(name) && reEmptyText.MatchString(text) {
		return "(nothing came back from " + name + ": that is not the answer. The page may still be loading, or a prompt may be waiting on the screen. Wait with browser_wait_for or browser_wait and read again, read it another way (browser_snapshot, or computer_screenshot to see the screen), and for browser_eval await a promise and return its value.)"
	}
	switch {
	case strings.HasPrefix(name, "browser_") && !r.OK && reNotConnected.MatchString(text):
		return text + "\nTell the person to install the Zod Chrome extension and keep Chrome open: [Install the extension](" + extLink + ")."
	case r.OK:
		if text == "" && r.Image != "" {
			return "(a picture was taken)"
		}
		if text == "" {
			return "(done)"
		}
		return text
	case name == "browser_act" && reNoModel.MatchString(text):
		return text + "\nThat route is not set up here, and need not be: do it with the plain tools. browser_snapshot reads the page, browser_click and browser_type act on what it lists, browser_wait_for waits for text; or look at the screen with computer_screenshot and use computer_click and computer_type."
	case reBadOp.MatchString(text):
		return text + "\nA step in a batch or script is named like the tool without its prefix (click, type, navigate, wait_for, snapshot, screenshot). Call the single tool instead, with the arguments its description lists, and go on."
	case reMissingArg.MatchString(text):
		return text + "\nCall it again with the missing argument: take a ref or the text of the element from browser_snapshot, or the x and y from a computer_screenshot."
	}
	if text == "" {
		return "(done)"
	}
	return text
}

// ── Zod's own tools ─────────────────────────────────────────────────────────────────────────────────────────────────────

// subBlocked: a background agent only looks, so everything that changes Zod or what it remembers is out. roleKeeps: an agent role keeps only these of Zod's own.
var subBlocked = setOf("agent_spawn", "zod_settings", "chat_manage", "library_manage", "theme_make", "wallpaper_manage", "notifications_manage", "update_manage", "connectors_manage", "plan_update", "memory_remember", "memory_forget", "loop_set")
var hubDoors = regexp.MustCompile(`^zod_(start|next|stop|listen|hub)$`) // the daemon's own doors to the hub: offering them to the hub's loop would let it start itself

func toolDefOf(m map[string]any) ToolDef {
	f := asMap(m["function"])
	return ToolDef{Name: str(f["name"]), Description: str(f["description"]), Parameters: asMap(f["parameters"])}
}

func zodToolDefs() []ToolDef {
	var out []ToolDef
	for _, m := range theTexts().ZodTools {
		out = append(out, toolDefOf(m))
	}
	return out
}

func isZodTool(name string) bool {
	for _, t := range theTexts().ZodTools {
		if str(asMap(t["function"])["name"]) == name {
			return true
		}
	}
	return name == "skill_use" || name == "agent_run"
}

// searchTools are the tools that best match a query, best first (what tools_search shows).
func searchTools(tools []ToolDef, query string, n int) []ToolDef {
	words := wordsOf(query)
	meant := map[string]float64{}
	for _, i := range intents {
		if i.when.MatchString(query) {
			for _, name := range i.tools {
				meant[name] = 3
			}
		}
	}
	type sc struct {
		t ToolDef
		s float64
		i int
	}
	var l []sc
	for i, t := range tools {
		if s := scoreTool(t, words, nil) + meant[t.Name]; s > 0 {
			l = append(l, sc{t, s, i})
		}
	}
	sort.SliceStable(l, func(a, b int) bool { return l[a].s > l[b].s })
	var out []ToolDef
	for i := 0; i < len(l) && i < n; i++ {
		out = append(out, l[i].t)
	}
	return out
}

var reAllTools = regexp.MustCompile(`(?i)\b(all|every|list|which|what)\b.{0,20}\btools?\b`)

// toolCatalogue is every tool by family, by name.
func toolCatalogue(tools []ToolDef) string {
	by, order := map[string][]string{}, []string{}
	for _, t := range tools {
		fam, _, _ := strings.Cut(t.Name, "_")
		if by[fam] == nil {
			order = append(order, fam)
		}
		by[fam] = append(by[fam], t.Name)
	}
	lines := []string{fmt.Sprintf("%d tools in all:", len(tools))}
	for _, fam := range order {
		lines = append(lines, fam+": "+strings.Join(by[fam], ", "))
	}
	return strings.Join(lines, "\n")
}

var reSlug = regexp.MustCompile(`[^a-z0-9]+`)

func slug(s string) string {
	s = strings.Trim(reSlug.ReplaceAllString(strings.ToLower(s), "-"), "-")
	return clipRunes(s, 60)
}

type toolFn func(r *run, args map[string]any) (bool, string)

func (r *run) zodTools() map[string]toolFn {
	h := r.h
	return map[string]toolFn{
		"tools_search": func(r *run, a map[string]any) (bool, string) {
			q := str(a["query"])
			if reAllTools.MatchString(q) { // the whole list, once: it used to be fished for with forty searches
				return true, toolCatalogue(r.tools)
			}
			found := searchTools(r.tools, q, 8)
			if len(found) == 0 {
				return true, "no tool matches that: say it differently"
			}
			var lines []string
			r.mu.Lock()
			for _, t := range found {
				if !contains(r.pinned, t.Name) {
					r.pinned = append(r.pinned, t.Name) // offered from the next step on
				}
				lines = append(lines, t.Name+": "+clipRunes(t.Description, 200))
			}
			r.mu.Unlock()
			return true, strings.Join(lines, "\n")
		},
		"loop_set": func(r *run, a map[string]any) (bool, string) {
			if r.decider == nil {
				return false, "no decision model is deciding this run: the chat model is the loop, so there is nothing to set"
			}
			raw := strings.TrimSpace(str(a["spec"]))
			if raw == "" {
				r.decider.setSpec(nil)
				return true, "cleared: the general loop, the default, decides from now on"
			}
			spec, reason := specOf(raw)
			if spec == nil {
				return false, "that does not validate as a loop (" + reason + "): the loop stays as it is"
			}
			r.decider.setSpec(spec)
			return true, "the loop for this run now asks " + spec.summarise()
		},
		"memory_remember": func(r *run, a map[string]any) (bool, string) {
			id := slug(str(a["name"]))
			if id == "" || strings.TrimSpace(str(a["note"])) == "" {
				return false, "a name and a note are needed"
			}
			_ = h.o.Files.Write("memory/"+id+".md", "# "+clipRunes(str(a["name"]), 120)+"\n\n"+clipRunes(str(a["note"]), 2000)+"\n")
			return true, `kept as "` + id + `"`
		},
		"memory_recall": func(r *run, a map[string]any) (bool, string) {
			q := strings.ToLower(strings.TrimSpace(str(a["query"])))
			var entries []Entry
			for _, e := range h.o.Files.List("memory") {
				if !e.Dir && strings.HasSuffix(e.Name, ".md") {
					entries = append(entries, e)
				}
			}
			if len(entries) == 0 {
				return true, "nothing has been kept yet"
			}
			var out []string
			for _, e := range entries {
				t, _ := h.o.Files.Read("memory/" + e.Name)
				if q == "" || strings.Contains(e.Name, slug(q)) || strings.Contains(strings.ToLower(t), q) {
					out = append(out, strings.TrimSpace(t))
				}
			}
			if len(out) == 0 {
				return true, "no kept note matches that"
			}
			return true, clipRunes(strings.Join(out, "\n\n---\n\n"), 8000)
		},
		"memory_forget": func(r *run, a map[string]any) (bool, string) {
			id := slug(str(a["name"]))
			if _, ok := h.o.Files.Read("memory/" + id + ".md"); id == "" || !ok {
				return false, `no note called "` + str(a["name"]) + `"`
			}
			_ = h.o.Files.Remove("memory/" + id + ".md")
			return true, `forgot "` + id + `"`
		},
		"chats_search": func(r *run, a map[string]any) (bool, string) {
			return h.searchChats(str(a["query"]))
		},
		"zod_status": func(r *run, a map[string]any) (bool, string) {
			b, _ := json.MarshalIndent(h.status(r.ctx), "", " ")
			return true, string(b)
		},
		"result_read":          func(r *run, a map[string]any) (bool, string) { return r.resultRead(a) },
		"llm_write":            func(r *run, a map[string]any) (bool, string) { return r.llmWrite(str(a["style"])) },
		"zod_settings":         func(r *run, a map[string]any) (bool, string) { return h.zodSettings(r, a) },
		"chat_manage":          func(r *run, a map[string]any) (bool, string) { return h.chatManage(r, a) },
		"zod_open":             func(r *run, a map[string]any) (bool, string) { return h.zodOpen(r, a) },
		"models_list":          func(r *run, a map[string]any) (bool, string) { return h.modelsList(r.ctx, str(a["query"])) },
		"notifications_manage": func(r *run, a map[string]any) (bool, string) { return h.notificationsManage(r, a) },
		"library_manage":       func(r *run, a map[string]any) (bool, string) { return h.libraryManage(r, a) },
		"wallpaper_manage":     func(r *run, a map[string]any) (bool, string) { return h.wallpaperManage(r, a) },
		"connectors_manage":    func(r *run, a map[string]any) (bool, string) { return h.connectorsManage(r, a) },
		"update_manage":        func(r *run, a map[string]any) (bool, string) { return h.updateManage(r, a) },
		"skill_use":            func(r *run, a map[string]any) (bool, string) { return h.lib.skill(str(a["skill"])) },
		"plan_update":          func(r *run, a map[string]any) (bool, string) { return r.planTool(a) },
		"theme_make":           func(r *run, a map[string]any) (bool, string) { return h.themeMake(r, a) },
		"agent_spawn": func(r *run, a map[string]any) (bool, string) {
			return h.agents.spawn(str(a["task"]), "", nil, r.settings)
		},
		"agent_run": func(r *run, a map[string]any) (bool, string) { return h.agentRun(r, a) },
		"agent_list": func(r *run, a map[string]any) (bool, string) {
			l := h.agents.list()
			if len(l) == 0 {
				return true, "no background agents"
			}
			b, _ := json.MarshalIndent(l, "", " ")
			return true, string(b)
		},
		"agent_result": func(r *run, a map[string]any) (bool, string) { return h.agents.result(str(a["id"])) },
	}
}

// status is how Zod stands, for zod_status.
func (h *Hub) status(ctx context.Context) map[string]any {
	s := h.Settings()
	p := providerOf(s, h.key("llmApiKey"))
	d := decisionOf(s, h.key)
	out := map[string]any{
		"app":       map[string]any{"version": h.o.Version, "mode": map[bool]string{true: "auto: runs without asking", false: "ask first"}[truthy(s["yolo"])], "planMode": truthy(s["planMode"])},
		"chatModel": map[string]any{"ready": p.Ready, "model": p.Model},
		"decisionModel": map[string]any{"ready": d != nil && d.Ready, "model": func() string {
			if d != nil {
				return d.Model
			}
			return ""
		}()},
		"notes": len(h.notes.read()),
	}
	if h.o.Link != nil {
		out["daemon"] = map[string]any{"running": true, "tools": len(h.o.Link.Tools(ctx))}
		out["relays"], out["connectedApps"] = h.relayStatus(ctx)
	}
	return out
}

func (h *Hub) modelsList(ctx context.Context, query string) (bool, string) {
	all, err := h.providerModels(ctx, false)
	if err != nil {
		return false, err.Error()
	}
	q := strings.ToLower(query)
	var hit []string
	for _, m := range all {
		if strings.Contains(strings.ToLower(m), q) {
			hit = append(hit, m)
		}
	}
	shown := hit
	more := ""
	if len(shown) > 60 {
		shown, more = shown[:60], ", ..."
	}
	match := ""
	if q != "" {
		match = fmt.Sprintf(" match %q", query)
	}
	return true, fmt.Sprintf("%d of %d models%s: %s%s", len(hit), len(all), match, strings.Join(shown, ", "), more)
}

func (h *Hub) zodOpen(r *run, a map[string]any) (bool, string) {
	page, search, chat := str(a["page"]), a["search"], str(a["chat"])
	if chat != "" {
		chat = r.chatOf(chat)
	} else if page == "" && search == nil && r.h.madeChat != "" {
		chat = r.h.madeChat // nothing said: the chat just made
	}
	switch {
	case page != "":
		h.Emit("", map[string]any{"kind": "ui_command", "action": "open_page", "params": openPage(page)})
	case search != nil:
		h.Emit("", map[string]any{"kind": "ui_command", "action": "open_search", "params": map[string]any{"q": str(search)}})
	case chat != "":
		h.Emit("", map[string]any{"kind": "ui_command", "action": "open_run", "params": map[string]any{"runId": chat}})
	default:
		return false, "say a page (Settings, Relays, Connected apps, Usage, Wallpaper), a search, or a chat id"
	}
	return true, "opened in the window"
}

var (
	reThisChat = regexp.MustCompile(`(?i)^(this|current|here|this chat|the current chat)$`)
	reLastChat = regexp.MustCompile(`(?i)^(that|last|new|newest|latest|that chat|the new chat|the new one)$`)
)

func isGap(v any) bool {
	if v == nil {
		return true
	}
	s, ok := v.(string)
	return ok && regexp.MustCompile(`(?i)^\s*(null|undefined)\s*$`).MatchString(s)
}

// chatOf is the chat a call means: the id given, or (none, "null", "this") the chat the person is in, or (that, new) the one made a moment ago.
func (r *run) chatOf(given string) string {
	g := strings.TrimSpace(given)
	switch {
	case g == "" || isGap(g) || reThisChat.MatchString(g):
		return r.id
	case reLastChat.MatchString(g):
		return orDefault(r.h.madeChat, r.id)
	}
	return g
}

var homeDirs = map[string]string{"downloads": "Downloads", "documents": "Documents", "desktop": "Desktop", "pictures": "Pictures", "music": "Music", "videos": "Videos", "home": ""}

// placeOf: a folder as the person says it ("downloads", "my Downloads folder") becomes its place under home (~/Downloads); a path stays as it is.
func placeOf(given string) string {
	g := strings.Trim(strings.TrimSpace(given), `"'`)
	if g == "" || isGap(g) {
		return ""
	}
	k := strings.ToLower(g)
	k = regexp.MustCompile(`^(my|the|system'?s?|this computer'?s?)\s+`).ReplaceAllString(k, "")
	k = regexp.MustCompile(`^(my|the|system'?s?)\s+`).ReplaceAllString(k, "")
	k = strings.TrimPrefix(regexp.MustCompile(`\s+folder$`).ReplaceAllString(k, ""), "~")
	k = strings.TrimPrefix(k, "/")
	if d, ok := homeDirs[k]; ok && !strings.ContainsAny(k, `\/`) {
		return strings.TrimSuffix("~/"+d, "/")
	}
	return g
}

func (h *Hub) chatManage(r *run, a map[string]any) (bool, string) {
	op := orDefault(str(a["op"]), "list")
	if op == "list" {
		l := h.chats.list()
		if len(l) > 40 {
			l = l[:40]
		}
		return true, jsonString(l)
	}
	if op == "recent" {
		return true, h.recentChats(int(num(a["limit"])), r.id)
	}
	if op == "read" {
		return h.readChat(r.chatOf(str(a["id"])), int(num(a["offset"])))
	}
	if op == "new" {
		where := ""
		if isGap(a["folder"]) || a["folder"] == nil {
			where = str(h.Settings()["workFolder"])
		} else {
			where = placeOf(str(a["folder"]))
		}
		title := str(a["title"])
		if isGap(title) || title == "" {
			title = "New chat"
			if t := str(a["task"]); t != "" {
				title = clipRunes(t, 60)
			}
		}
		made := h.chats.create(title, where)
		id := str(made["id"])
		h.madeChat = id // "open that chat", in this run or a later one, means this one
		task := str(a["task"])
		if task != "" {
			h.runner.start(id, task, runExtra{folder: where, hasFolder: true})
		}
		open := truthy(a["open"]) || task != ""
		if open {
			h.Emit("", map[string]any{"kind": "ui_command", "action": "open_run", "params": map[string]any{"runId": id}})
		}
		s := "made chat " + id
		if where != "" {
			s += " in " + where
		}
		if task != "" {
			s += " and started it on the task"
		}
		if open {
			s += "; it is open in the window now"
		}
		return true, s
	}
	id := r.chatOf(str(a["id"]))
	if id == "" {
		return false, "which chat? (the id from chat_manage list)"
	}
	if op == "rename" && (isGap(a["title"]) || strings.TrimSpace(str(a["title"])) == "") {
		return false, "what should the chat be called? Ask the person: no title was given"
	}
	if op == "delete" && id == r.id {
		return false, "this is the chat you are in: ask the person to delete it, or delete another one"
	}
	var res map[string]any
	switch op {
	case "rename":
		res = h.chats.rename(id, str(a["title"]))
	case "delete":
		res = h.chats.remove(id)
	case "move":
		folder := placeOf(str(a["folder"]))
		if id == r.id && folder != "" && !truthy(h.Settings()["yolo"]) {
			if !r.approve("Let this chat work in " + folder + "? Its file tools will then reach that folder.") {
				return false, "the person did not allow it"
			}
		}
		res = h.chats.move(id, folder)
		if res["ok"] == true && id == r.id {
			r.settings["workFolder"] = folder
		}
	case "compact":
		if id == r.id {
			r.wantCompact.Store(true) // this reply is not in the chat yet: it is compacted as soon as the reply ends
			return true, "this chat will be compacted when this reply ends"
		}
		res = h.compact(r.ctx, id)
		if res["ok"] != true {
			return false, str(res["reason"])
		}
	default:
		res = map[string]any{"ok": false, "error": "op is list, recent, read, new, rename, move, compact or delete"}
	}
	if res["ok"] == true {
		return true, op + " done"
	}
	return false, orDefault(str(res["error"]), str(res["reason"]))
}

func (h *Hub) notificationsManage(r *run, a map[string]any) (bool, string) {
	op := orDefault(str(a["op"]), "list")
	all := h.notes.read()
	if op == "list" {
		limit := int(num(a["limit"]))
		if limit <= 0 {
			limit = 20
		}
		limit = min(50, limit)
		unread := 0
		var shown []note
		for _, n := range all {
			if !truthy(n["read"]) {
				unread++
			}
			if !truthy(a["unread"]) || !truthy(n["read"]) {
				shown = append(shown, n)
			}
		}
		if len(shown) > limit {
			shown = shown[:limit]
		}
		var lines []string
		for _, n := range shown {
			l := str(n["id"]) + ": "
			if !truthy(n["read"]) {
				l += "(unread) "
			}
			l += str(n["title"])
			if b := str(n["body"]); b != "" {
				l += " — " + clipRunes(b, 120)
			}
			lines = append(lines, l)
		}
		return true, fmt.Sprintf("%d in all, %d unread. %s", len(all), unread, strings.Join(lines, "\n"))
	}
	if !contains([]string{"read", "readAll", "dismiss", "clear"}, op) {
		return false, "op is list, read, readAll, dismiss or clear"
	}
	if (op == "read" || op == "dismiss") && str(a["id"]) == "" {
		return false, op + " needs the id from list"
	}
	if op == "clear" && len(all) > 0 && !truthy(r.settings["yolo"]) && !r.approve(fmt.Sprintf("Delete all %d notifications? This cannot be undone.", len(all))) {
		return false, "the person did not allow it"
	}
	if res := h.notes.op(map[string]any{"op": op, "id": a["id"]}); res["ok"] != true {
		return false, orDefault(str(res["error"]), "did not work")
	}
	switch op {
	case "readAll":
		return true, "all marked as read"
	case "clear":
		return true, fmt.Sprintf("cleared %d notifications", len(all))
	}
	return true, op + " done for " + str(a["id"])
}

func (h *Hub) zodSettings(r *run, a map[string]any) (bool, string) {
	keys := allSettingKeys()
	now := h.Settings()
	op, key := orDefault(str(a["op"]), "get"), str(a["key"])
	show := func(k string) map[string]any {
		def := keys[k]
		v := now[k]
		if v == nil {
			v = def["def"]
		}
		takes := def["values"]
		if takes == nil {
			takes = def["type"]
		}
		return map[string]any{"key": k, "value": v, "takes": takes, "about": def["about"]}
	}
	names := make([]string, 0, len(keys))
	for k := range keys {
		names = append(names, k)
	}
	sort.Strings(names)
	switch op {
	case "get", "list":
		if key != "" {
			if _, ok := keys[key]; !ok {
				return false, `no setting "` + key + `"`
			}
			return true, jsonString(show(key))
		}
		var all []map[string]any
		for _, k := range names {
			all = append(all, show(k))
		}
		return true, jsonString(all)
	case "reset":
		def, ok := keys[key]
		if !ok {
			return false, `no setting "` + key + `"`
		}
		patch := map[string]any{key: def["def"]}
		for k, v := range asMap(def["also"]) {
			patch[k] = v
		}
		h.setSettings(patch)
		return true, fmt.Sprintf("%s is back to its default (%v); it was %v", key, def["def"], now[key])
	case "set":
	default:
		return false, "op is get, set or reset"
	}
	def, ok := keys[key]
	if !ok {
		return false, "set needs a key: " + strings.Join(names, ", ")
	}
	if a["value"] == nil || str(a["value"]) == "" {
		return false, "set needs a value for " + key + ". Call zod_settings again with op \"set\", key \"" + key + "\" and a value."
	}
	val, bad := checkSetting(key, def, a["value"])
	if bad != "" {
		return false, bad
	}
	if truthy(def["guard"]) && (val == true || val == "allow") && !truthy(now["yolo"]) {
		// a change that lets the agent do more without asking is the person's to allow, every time
		if !r.approve(fmt.Sprintf("Allow Zod to change %s to %v? %s", key, val, str(def["about"]))) {
			return false, "the person did not allow it"
		}
	}
	patch := map[string]any{key: val}
	for k, v := range asMap(def["also"]) {
		patch[k] = v
	}
	h.setSettings(patch)
	was := now[key]
	if was == nil {
		was = def["def"]
	}
	return true, fmt.Sprintf("%s is now %v (it was %v: to undo, set it back to that)", key, val, was)
}

// uiOnlyKeys are settings only the window draws from (its look and what it remembers): an agent may read and change them like the person does in the window. No secret is here.
var uiOnlyKeys = map[string]map[string]any{
	"wallUploads":    {"type": "json", "about": "The wallpapers the person added (addresses of uploaded pictures)."},
	"wallTheme":      {"type": "text", "about": "The colour theme that goes with the wallpaper."},
	"wallTarget":     {"type": "text", "about": "Where the wallpaper is shown."},
	"wallFavs":       {"type": "json", "about": "The wallpapers the person marked as favourites."},
	"wallDesktopUrl": {"type": "text", "about": "The picture set as the computer's desktop."},
	"customTheme":    {"type": "json", "about": "A colour theme the person made (its colours)."},
	"themeKept":      {"type": "json", "about": "The colour themes the person kept."},
	"themeWords":     {"type": "text", "about": "The words the current theme was made from."},
	"uiFont":         {"type": "text", "about": "The interface font."},
	"cTheme":         {"type": "text", "about": "The chosen colour theme's name."},
}

// allSettingKeys are the settings the app lists plus the ones only the window uses.
func allSettingKeys() map[string]map[string]any {
	out := map[string]map[string]any{}
	for k, v := range theTexts().SettingKeys {
		out[k] = v
	}
	for k, v := range uiOnlyKeys {
		out[k] = v
	}
	return out
}

// checkSetting is the value as the setting takes it, or why not.
func checkSetting(key string, def map[string]any, v any) (any, string) {
	switch str(def["type"]) {
	case "bool":
		switch s := str(v); s {
		case "true", "on":
			return true, ""
		case "false", "off":
			return false, ""
		}
		return nil, key + " is on or off"
	case "enum":
		var vals []string
		for _, x := range asList(def["values"]) {
			vals = append(vals, str(x))
		}
		if contains(vals, str(v)) {
			return str(v), ""
		}
		return nil, key + " is one of " + strings.Join(vals, ", ")
	case "number":
		var n float64
		if _, err := fmt.Sscanf(str(v), "%g", &n); err == nil && n >= num(def["min"]) && n <= num(def["max"]) {
			return n, ""
		}
		return nil, fmt.Sprintf("%s is a number from %v to %v", key, def["min"], def["max"])
	}
	if str(def["type"]) == "json" {
		if s, ok := v.(string); ok {
			var parsed any
			if json.Unmarshal([]byte(s), &parsed) == nil {
				v = parsed
			}
		}
		if b, _ := json.Marshal(v); len(b) <= 20000 {
			return v, ""
		}
		return nil, key + " is too long (20,000 characters at most)"
	}
	if s, ok := v.(string); ok && len(s) <= 300 {
		return s, ""
	}
	return nil, key + " is short text"
}

// themeMake asks the window to make a colour theme from a few words and switch it on (the window asks /api/colors, which the decision model answers).
func (h *Hub) themeMake(r *run, a map[string]any) (bool, string) {
	q := clipRunes(strings.TrimSpace(str(a["phrase"])), 120)
	if q == "" {
		return false, "say the look in a few words"
	}
	if h.Windows() == 0 {
		return false, "themes are made in the window, and no window is open"
	}
	h.Emit(r.id, map[string]any{"kind": "ui_command", "runId": r.id, "action": "make_theme", "params": map[string]any{"phrase": q}})
	return true, "asked the window to make a \"" + q + "\" theme (it needs the decision model; the window says if it could not)"
}
