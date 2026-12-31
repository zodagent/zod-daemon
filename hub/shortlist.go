package hub

import (
	"regexp"
	"sort"
	"strings"
)

// Which tools the decision model chooses among. A choice is only as good as what is on offer: it used to be handed all of Zod's own twenty-odd tools (themes, wallpaper, the bell) every
// time, which left eight places for the ones that do the work, picked by words in their descriptions; "make a .md file here" was decided without fs_write in the list. Now the tools
// that do most jobs are always there, the ones a request is plainly about come next, and the rest have to earn their place.

const shortN = 24

// coreTools are on every list: with these alone most jobs can be done.
var coreTools = setOf("fs_list", "fs_read", "fs_write", "shell_run", "web_search", "web_fetch", "browser_tabs", "browser_open", "browser_snapshot", "browser_click", "browser_type",
	"tools_search", "memory_recall", "zod_status", "chats_search", "llm_write")

type intent struct {
	when  *regexp.Regexp
	tools []string
}

func on(re string, tools ...string) intent {
	return intent{regexp.MustCompile(`(?i)` + re), tools}
}

// intents: words people use, and the tools they are about.
var intents = []intent{
	on(`\btabs?\b`, "browser_activate", "browser_tabs", "browser_close_tab", "browser_navigate", "browser_tab_actions"),
	on(`\b(play|pause|resume|mute|song|music|video|youtube|watch)\b`, "browser_activate", "browser_eval", "browser_navigate", "browser_press"),
	on(`\b(flights?|hotels?|cheap\w*|prices?|book|shop|order|site|website|page|browse\w*|chrome|url|link\w*|https?)\b`, "browser_navigate", "browser_eval", "browser_wait_for", "browser_press", "browser_batch"),
	on(`\b(fill|form|sign ?up|log ?in|submit|dropdown)\b`, "browser_fill", "browser_select", "browser_press"),
	on(`\b(history|visited|bookmarks?|downloads?)\b`, "browser_history", "browser_bookmarks", "browser_downloads", "chat_manage"),
	on(`\b(chats?|messages?|msg\w*|conversations?|earlier|previous)\b`, "chat_manage"),
	on(`\b(routines?|schedul\w*|every (day|week|hour|morning|monday)|daily|weekly|cron)\b`, "routine_list", "routine_save", "routine_run", "routine_toggle", "routine_remove"),
	on(`\b(settings?|dark|light mode|language|font|mode)\b`, "zod_settings", "theme_make"),
	on(`\b(themes?|colou?rs?)\b`, "theme_make", "zod_settings"),
	on(`\bwallpapers?\b`, "wallpaper_manage"),
	on(`\b(connect\w*|mcp|github)\b`, "connectors_manage"),
	on(`\b(update|version|upgrade)\b`, "update_manage"),
	on(`\b(notifications?|bell|alerts?)\b`, "notifications_manage"),
	on(`\b(models?|provider)\b`, "models_list", "zod_settings"),
	on(`\b(skills?|agents?)\b`, "library_manage", "agent_list", "agent_run", "agent_spawn", "agent_result", "skill_use"),
	on(`\b(background|meanwhile)\b`, "agent_spawn", "shell_start"),
	on(`\b(remember|keep a note|note that)\b`, "memory_remember"),
	on(`\bforget\b`, "memory_forget"),
	on(`\b(move|rename|organi[sz]e|tidy|sort)\b`, "fs_move", "fs_mkdir", "chat_manage"),
	on(`\b(delete|remove|clean)\b`, "fs_delete", "chat_manage"),
	on(`\b(folders?|director\w+|dir)\b`, "fs_mkdir", "fs_stat"),
	on(`\b(server|watch|dev|long|start)\b`, "shell_start", "shell_read", "shell_stop"),
	on(`\b(screen\w*|desktop|windows?|apps?|application|mouse|keyboard)\b`, "computer_screenshot", "computer_windows", "computer_focus", "computer_controls", "computer_click", "computer_type", "computer_key", "browser_screenshot"),
	on(`\b(e?-?mails?|gmail)\b`, "gmail_send"),
	on(`\bwhats ?app\b`, "whatsapp_send"),
	on(`\blinke?d ?in\b`, "linkedin_message", "browser_navigate"),
	on(`\binstagram\b`, "instagram_dm"),
	on(`\b(upload|attach)\b`, "browser_upload"),
}

// companions: once a family is in use, the tools the next step is likely to need.
var companions = map[string][]string{
	"browser_":  {"browser_navigate", "browser_eval", "browser_wait_for", "browser_press", "browser_activate", "browser_scroll", "browser_batch", "computer_screenshot"},
	"computer_": {"computer_screenshot", "computer_click", "computer_type", "computer_key", "computer_focus", "computer_controls", "computer_windows"},
	"shell_":    {"shell_start", "shell_read", "shell_stop"},
	"fs_":       {"fs_stat", "fs_move", "fs_mkdir"},
	"routine_":  {"routine_list", "routine_run", "routine_save"},
	"agent_":    {"agent_list", "agent_result"},
}

// said is the request in the words it needs to be understood: a short one ("fix it", "yes, search it") leans on what the person asked just before.
func said(st DState) string {
	text := st.Objective
	if len([]rune(text)) >= 60 {
		return text
	}
	n := 0
	for i := len(st.Conversation) - 1; i >= 0 && n < 2; i-- {
		if st.Conversation[i].Role == "user" {
			text += "\n" + clipRunes(st.Conversation[i].Text, 300)
			n++
		}
	}
	return text
}

// shortlist is at most n tools: the core ones, the ones found or pinned, the ones the request is about, the companions of what is in use, then the best of the rest by their words.
func (d *Decider) shortlist(tools []ToolDef, text string, history []Step, n int, pinned []string) []ToolDef {
	if len(tools) <= n {
		return tools
	}
	rank := map[string]float64{}
	up := func(v float64, names ...string) {
		for _, name := range names {
			rank[name] = max(rank[name], v)
		}
	}
	for name := range coreTools {
		up(50, name)
	}
	up(100, pinned...)
	for _, i := range intents {
		if i.when.MatchString(text) {
			for k, name := range i.tools {
				up(80-float64(k), name)
			}
		}
	}
	for _, h := range history {
		for fam, names := range companions {
			if strings.HasPrefix(h.Gist, fam) {
				up(40, names...)
			}
		}
	}
	words := wordsOf(text)
	type sc struct {
		t ToolDef
		s float64
	}
	l := make([]sc, 0, len(tools))
	for _, t := range tools {
		s := scoreTool(t, words, history)
		if v := rank[t.Name]; v > 0 {
			s = v + min(s, 9)/10
		} else if s < 2 && !(s > 0 && strings.Contains(t.Name, "__")) { // (a connector's tool, name__tool, needs only a hint)
			continue // nothing says this tool is about the request: a longer list only splits the vote
		} else {
			s = min(s, 30)
		}
		l = append(l, sc{t, s})
	}
	sort.SliceStable(l, func(i, j int) bool { return l[i].s > l[j].s })
	if len(l) > n {
		l = l[:n]
	}
	out := make([]ToolDef, len(l))
	for i, x := range l {
		out[i] = x.t
	}
	return out
}
