package main

import (
	"context"
	"strings"
)

// tool is one browser tool: the MCP name, the command sent to the extension, a compact argument spec, the description and the timeout.
// The names, commands and arguments are the same as the extension's own bridge (zod-browser-extension/bridge), so any agent keeps working.
type tool struct {
	Name, Cmd, Spec, Desc string
	TimeoutMs             int
	// Group is "browser" (through the extension), "files" or "shell" (done by the daemon itself, Local). Access to files and shell is a switch.
	Group string
	Local func(d *Daemon, ctx context.Context, args map[string]any) (any, error)
}

const tab = "tabId:n?"

var tools = []tool{
	{"browser_status", "", "", "Whether the Chrome extension is connected to this daemon.", 0, "browser", nil},
	{"browser_tabs", "tabs", "", "The tabs open in the person's browser: id, title, address, which is active.", 0, "browser", nil},
	{"browser_open", "open", "url:s foreground:b?", "Open an address in a new tab of YOUR OWN browser window and work in it. Returns its tab id. foreground: true opens it in the person's window instead.", 45000, "browser", nil},
	{"browser_navigate", "navigate", "url:s? action:s? " + tab, "Go to an address in a tab, or back, forward, reload with action.", 45000, "browser", nil},
	{"browser_snapshot", "snapshot", tab + " maxText:n? maxElements:n? fresh:b?", "Read the page: its text and a numbered list of what can be clicked or typed into (use the numbers as ref). Do this before acting. Read again with nothing changed, it answers with a short note (fresh: true reads it anyway).", 0, "browser", nil},
	{"browser_find", "find", "query:s limit:n? " + tab, "Find text on the page (visible text, labels, placeholders) and get a ref for what holds it.", 0, "browser", nil},
	{"browser_wait_for", "waitfor", "text:s? textGone:s? selector:s? url:s? urlContains:s? titleContains:s? networkIdle:b? seconds:n? " + tab, "Wait until the page shows text (visible text only), loses textGone, has a CSS selector, or its address contains url (up to seconds, default 10, at most 20). urlContains and titleContains are the same idea for the address and the tab title; networkIdle: true waits until the page is loaded, has requested nothing new for 0.6 s and has no request in flight or timer (up to 5 s) pending. For a button that has only an icon, wait for its selector, for example [aria-label=\"Attach files\"].", 25000, "browser", nil},
	{"browser_hover", "hover", "ref:n? target:s? " + tab, "Move the pointer over an element by its ref, or by the text it shows (target).", 0, "browser", nil},
	{"browser_fill", "fill", "fields:o " + tab, "Fill several form fields at once: fields is a list of { ref, value } or { ref, checked }; instead of a ref, a field can name its label or placeholder: { target: \"Subject\", value }.", 0, "browser", nil},
	{"browser_eval", "eval", "code:s " + tab, "Run JavaScript inside the page: a single expression (document.title) returns its value; otherwise the body of an async function (`return` the result). It runs as the person, in their logged-in page. Some sites (Gmail) forbid scripts from strings: then use browser_snapshot, browser_click, browser_type, browser_upload instead.", 0, "browser", nil},
	{"browser_activate", "activate", "tabId:n", "Bring a tab to the front and work in it.", 0, "browser", nil},
	{"browser_screenshot", "screenshot", tab + " fresh:b?", "A picture of the tab as it looks now (the browser window). Takes no focus. An identical picture to your last one is not sent again (a short note says so; fresh: true sends it).", 0, "browser", nil},
	{"browser_click", "click", "ref:n? target:s? x:n? y:n? picture:b? button:s? double:b? force:b? label:s? " + tab, "Click an element by its ref (from browser_snapshot or browser_find), by the text it shows (target: \"Send\", no snapshot needed), or at a point x, y. Returns the page after. A native file picker or any dialog outside the page cannot be clicked here: use computer_screenshot and computer_click.", 0, "browser", nil},
	{"browser_type", "type", "ref:n? target:s? text:s clear:b? submit:b? send:b? label:s? " + tab, "Type into a field by its ref, or by its label or placeholder (target: \"Subject\"), the way a keyboard does. clear (default) replaces; submit presses Enter afterwards; send: true (or submit: \"auto\") sends the message: it clicks the page's Send button when there is one (a mail body takes Enter as a new line), otherwise presses Enter.", 0, "browser", nil},
	{"browser_select", "select", "ref:n? target:s? value:s " + tab, "Choose an option in a dropdown by its ref (or target, the text of the field), by value or visible text.", 0, "browser", nil},
	{"browser_press", "press", "key:s " + tab, "Press a key or combination (Enter, Escape, Tab, ArrowDown, Control+a, ...) where the focus is.", 0, "browser", nil},
	{"browser_scroll", "scroll", "direction:s amount:n? ref:n? " + tab, "Scroll: direction up, down, top, bottom, or \"to\" with a ref to bring that element into view.", 0, "browser", nil},
	{"browser_wait", "wait", "seconds:n " + tab, "Wait up to 10 seconds for a page to settle, then say what is on screen.", 15000, "browser", nil},
	{"browser_close_tab", "close", "tabId:n", "Close a tab.", 0, "browser", nil},
	{"browser_tab_actions", "tabop", "op:s tabId:n index:n? windowId:n? zoom:n?", "Manage one tab: op pin, unpin, mute, unmute, duplicate, reload, discard, move (index, windowId) or zoom (zoom: 1 is normal).", 0, "browser", nil},
	{"browser_windows", "windows", "op:s windowId:n? url:s? state:s? width:n? height:n? left:n? top:n?", "Windows: op list, create, focus, state (normal, minimized, maximized, fullscreen), resize or close.", 0, "browser", nil},
	{"browser_tab_groups", "groups", "op:s tabIds:a? groupId:n? title:s? color:s? collapsed:b?", "Chrome's tab groups: op list, add, update or ungroup.", 0, "browser", nil},
	{"browser_bookmarks", "bookmarks", "op:s q:s? id:s? url:s? title:s? parentId:s? depth:n? limit:n?", "Bookmarks: op search, recent, tree, add, update or remove.", 0, "browser", nil},
	{"browser_history", "history", "op:s q:s? days:n? limit:n? url:s?", "History: op search (q, days, limit) or delete (url).", 0, "browser", nil},
	{"browser_downloads", "downloads", "op:s id:n? url:s? filename:s? q:s? limit:n?", "Downloads: op list, start, cancel, pause, resume, show or open.", 0, "browser", nil},
	{"browser_recently_closed", "recent", "op:s sessionId:s? limit:n?", "Recently closed tabs and windows: op list or restore.", 0, "browser", nil},
	{"browser_ultra_snapshot", "ultra_snapshot", tab + " maxText:n? maxElements:n?", "One atomic, structured read of the visible page: numbered elements (index, role, label, value, state, operations, options), typed actions (click, fill, select, scroll, wait), visible text (at most 6000 characters), a freshness marker, page key and per-node guards. No screenshot is taken. Used by the ultrafast browser loop.", 0, "browser", nil},
	{"browser_ultra_act", "ultra_act", "", "Execute one observed action from browser_ultra_snapshot after checking its freshness marker or guard; rejects hidden, disabled or covered targets. Returns the result and the next structured page in the same reply. The text of a TYPE_TEXT action is supplied by the chat model, never hardcoded.", 0, "browser", nil},
}

func init() {
	toolSchemas["browser_ultra_act"] = objectSchema(map[string]any{
		"action":   map[string]any{"type": "object", "description": "One action from browser_ultra_snapshot."},
		"text":     map[string]any{"type": "string", "description": "The generated value for a fill (TYPE_TEXT) action."},
		"marker":   map[string]any{"type": "string", "description": "The snapshot's freshness marker."},
		"guard":    map[string]any{"type": "array", "description": "The observed node's guard, for clicks and selects.", "items": map[string]any{}},
		"pageKey":  map[string]any{"type": "array", "description": "The snapshot's form-state page key.", "items": map[string]any{}},
		"tabId":    map[string]any{"type": "number", "description": "The tab to act in."},
	}, "action")
}

var kinds = map[string]string{"n": "number", "s": "string", "b": "boolean", "a": "array", "o": "array", "t": "array", "m": "object"}

// toolSchema is a tool's input schema: its own when it has one, else the one its Spec says.
// (toolSchemas: the one-line Spec cannot say an object with arrays inside).
var toolSchemas = map[string]map[string]any{}

func toolSchema(t tool) map[string]any {
	if s, ok := toolSchemas[t.Name]; ok {
		return s
	}
	return schema(t.Spec)
}

// schema turns "name:type" (n number, s string, b boolean, a array of numbers, o array of objects; a trailing ? is optional) into a JSON schema.
func schema(spec string) map[string]any {
	props := map[string]any{}
	required := []string{}
	for _, p := range strings.Fields(spec) {
		name, t, _ := strings.Cut(p, ":")
		opt := strings.HasSuffix(t, "?")
		t = strings.TrimSuffix(t, "?")
		switch t {
		case "a":
			props[name] = map[string]any{"type": "array", "items": map[string]any{"type": "number"}}
		case "t":
			props[name] = map[string]any{"type": "array", "items": map[string]any{"type": "string"}}
		case "o":
			props[name] = map[string]any{"type": "array", "items": map[string]any{"type": "object"}}
		case "m":
			props[name] = map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}}
		default:
			props[name] = map[string]any{"type": kinds[t]}
		}
		if !opt {
			required = append(required, name)
		}
	}
	out := map[string]any{"type": "object", "properties": props}
	if len(required) > 0 {
		out["required"] = required
	}
	return out
}

// allTools is the browser tools plus the files and shell tools.
func allTools() []tool {
	out := make([]tool, 0, len(tools)+len(localTools))
	for _, t := range tools {
		t.Group = "browser"
		out = append(out, t)
	}
	out = append(out, localTools...)
	for i := range out {
		out[i].Spec = withExtras(out[i].Name, out[i].Spec)
	}
	return out
}

func toolByName(name string) (tool, bool) {
	for _, t := range allTools() {
		if t.Name == name {
			return t, true
		}
	}
	return tool{}, false
}
