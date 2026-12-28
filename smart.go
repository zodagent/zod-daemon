package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"
)

// Smart defaults: what the tools do so the caller does not have to ask twice.

// addToResult puts one more field into a tool answer that is a JSON object.
func addToResult(res map[string]any, key string, val any) {
	c, _ := res["content"].([]any)
	if len(c) == 0 {
		return
	}
	first, _ := c[0].(map[string]any)
	var v map[string]any
	if json.Unmarshal([]byte(fmt.Sprint(first["text"])), &v) != nil {
		return
	}
	v[key] = val
	b, _ := json.MarshalIndent(v, "", " ")
	first["text"] = string(b)
}

// windowSet is the windows open now, by id (nil when this computer cannot say).
func (d *Daemon) windowSet(ctx context.Context) map[string]winInfo {
	if !d.groupOn("computer") {
		return nil
	}
	out, err := withDesk(ctx, func(dk desktop) (any, error) {
		ws, err := windowsOf(dk, ctx)
		if err != nil {
			return nil, err
		}
		m := map[string]winInfo{}
		for _, w := range ws {
			m[w.ID] = w
		}
		return m, nil
	})
	if err != nil {
		return nil
	}
	return out.(map[string]winInfo)
}

var reChooser = regexp.MustCompile(`(?i)\b(open|upload|select|choose|save|browse|attach)\b`)

// newWindows says which windows appeared since `before`, waiting a moment for a dialog that is on its way.
func (d *Daemon) newWindows(ctx context.Context, before map[string]winInfo) []any {
	if before == nil {
		return nil
	}
	end := time.Now().Add(450 * time.Millisecond)
	for {
		now := d.windowSet(ctx)
		var ev []any
		for id, w := range now {
			if _, had := before[id]; had {
				continue
			}
			kind := "windowOpened"
			if w.Role == "dialog" || w.Role == "file chooser" || reChooser.MatchString(w.Title) {
				kind = "nativeDialogOpened"
				if reChooser.MatchString(w.Title) {
					kind = "fileChooserOpened"
				}
			}
			ev = append(ev, map[string]any{"type": kind, "app": w.App, "title": w.Title, "note": "a native window is on screen now: do not click again; finish it with computer_pick_file (or computer_click {name}), or close it"})
		}
		if len(ev) > 0 || time.Now().After(end) || ctx.Err() != nil {
			return ev
		}
		sleep(ctx, 120*time.Millisecond)
	}
}

// honestFocus replaces browser_windows' "focused" with what the desktop confirms: false when another program has the focus, null when it cannot be told
// which of several Chrome windows it is.
func (d *Daemon) honestFocus(ctx context.Context, res map[string]any) {
	c, _ := res["content"].([]any)
	if len(c) == 0 || !d.groupOn("computer") {
		return
	}
	first, _ := c[0].(map[string]any)
	var list []map[string]any
	if json.Unmarshal([]byte(fmt.Sprint(first["text"])), &list) != nil {
		return
	}
	set := d.windowSet(ctx)
	if set == nil {
		for _, w := range list {
			w["focused"] = nil // unknown: this computer does not say
		}
	} else {
		var focus *winInfo
		for _, w := range set {
			w := w
			if w.Focused {
				focus = &w
			}
		}
		chrome := focus != nil && regexp.MustCompile(`(?i)chrom`).MatchString(focus.App+" "+focus.Title)
		for _, w := range list {
			switch {
			case !chrome:
				w["focused"] = false
			case len(list) == 1:
				w["focused"] = true
			default:
				w["focused"] = nil // Chrome has the focus; which of its windows is not told
			}
		}
	}
	b, _ := json.MarshalIndent(list, "", " ")
	first["text"] = string(b)
}

// autoSend finishes a typed message: press the page's Send button when there is one (a mail body takes Enter as a new line), otherwise Enter.
func (d *Daemon) autoSend(ctx context.Context, a map[string]any, res map[string]any) map[string]any {
	var tabID any = a["tabId"]
	how := ""
	if m, err := d.findTarget(ctx, "Send", tabID); err == nil && m.Interactive && strings.EqualFold(strings.TrimSpace(firstNonEmpty(m.Label, m.Text)), "send") {
		args := map[string]any{"ref": m.Ref}
		if tabID != nil {
			args["tabId"] = tabID
		}
		if _, err := d.relay(ctx, "click", args, 30*time.Second); err == nil {
			how = "clicked the Send button"
		}
	}
	if how == "" {
		args := map[string]any{"key": "Enter"}
		if tabID != nil {
			args["tabId"] = tabID
		}
		if _, err := d.relay(ctx, "press", args, 30*time.Second); err != nil {
			addToResult(res, "sent", false)
			addToResult(res, "sendError", err.Error())
			return res
		}
		how = "pressed Enter"
	}
	addToResult(res, "sent", true)
	addToResult(res, "how", how)
	return res
}

func firstNonEmpty(s ...string) string {
	for _, x := range s {
		if strings.TrimSpace(x) != "" {
			return x
		}
	}
	return ""
}

// ── recipes ──────────────────────────────────────────────────────────────────

func init() {
	localTools = append(localTools,
		tool{Name: "gmail_send", Group: "browser", Spec: "to:s subject:s body:s attachments:t? send:b? tabId:n?", Desc: "Write a Gmail message in the person's own Gmail: to, subject, body, attachments (a list of absolute file paths). It is sent ONLY when send is true; otherwise it stays an open draft in a tab for the person to read. Returns what Gmail showed as evidence (the attachment names, \"Message sent\").", Local: gmailSend},
		tool{Name: "instagram_dm", Group: "browser", Spec: "user:s text:s images:t? send:b? url:s?", Desc: "Open the Instagram conversation with a user (instagram.com handle, no @), type the message once into the box and send it when send is true. Verifies the text is in the box exactly once before sending.", Local: dmRecipe("instagram")},
		tool{Name: "whatsapp_send", Group: "browser", Spec: "phone:s text:s send:b? url:s?", Desc: "Open WhatsApp Web's chat with a phone number (digits, with country code) with the text typed in, and send it when send is true.", Local: dmRecipe("whatsapp")},
		tool{Name: "linkedin_message", Group: "browser", Spec: "profile:s text:s send:b? url:s?", Desc: "Open a LinkedIn profile (its address), press Message, type the text once, and send it when send is true.", Local: dmRecipe("linkedin")},
	)
}

// recipeTab opens an address in the agent's own window and returns its tab id.
func (d *Daemon) recipeTab(ctx context.Context, addr string) (any, error) {
	raw, err := d.relay(ctx, "open", map[string]any{"url": addr}, 45*time.Second)
	if err != nil {
		return nil, err
	}
	var v map[string]any
	_ = json.Unmarshal(raw, &v)
	if v["tabId"] == nil {
		return nil, fmt.Errorf("the page did not open: %s", string(raw))
	}
	return v["tabId"], nil
}

func (d *Daemon) toolJSON(ctx context.Context, name string, args map[string]any) (map[string]any, error) {
	res := d.callTool(ctx, name, args)
	var v map[string]any
	_ = json.Unmarshal([]byte(resultText(res)), &v)
	if res["isError"] == true {
		return v, fmt.Errorf("%s: %v", name, firstNonNil(v["error"], resultText(res)))
	}
	return v, nil
}

func pageText(v map[string]any) string {
	if a, ok := v["after"].(map[string]any); ok {
		return fmt.Sprint(a["text"])
	}
	return ""
}

func gmailSend(d *Daemon, ctx context.Context, a map[string]any) (any, error) {
	files, err := recipeFiles(a["attachments"])
	if err != nil {
		return nil, err
	}
	q := url.Values{"view": {"cm"}, "fs": {"1"}, "to": {argStr(a, "to")}, "su": {argStr(a, "subject")}, "body": {argStr(a, "body")}}
	tab := a["tabId"]
	if tab == nil {
		if tab, err = d.recipeTab(ctx, "https://mail.google.com/mail/?"+q.Encode()); err != nil {
			return nil, err
		}
	}
	// the compose window is ready when its Send button is there
	if _, err := d.relay(ctx, "waitfor", map[string]any{"selector": `[aria-label^="Send"]`, "seconds": 15.0, "tabId": tab}, 30*time.Second); err != nil {
		return nil, fmt.Errorf("Gmail's compose window did not appear (is the person signed in to Gmail in this Chrome?): %v", err)
	}
	var chips []string
	for _, f := range files {
		if _, err := d.toolJSON(ctx, "browser_upload", map[string]any{"path": f, "tabId": tab}); err != nil {
			return nil, fmt.Errorf("attaching %s: %v", f, err)
		}
		chips = append(chips, f)
	}
	if len(files) > 0 { // the file is attached when its name shows in the message
		for _, f := range files {
			base := f[strings.LastIndexAny(f, `/\`)+1:]
			if _, err := d.relay(ctx, "waitfor", map[string]any{"text": base, "seconds": 20.0, "tabId": tab}, 40*time.Second); err != nil {
				return nil, fmt.Errorf("%s was handed to Gmail but its chip did not show: %v", base, err)
			}
		}
	}
	out := map[string]any{"tabId": tab, "to": argStr(a, "to"), "subject": argStr(a, "subject"), "attachments": chips, "sent": false}
	if !argBool(a, "send", false) {
		out["note"] = "left as an open draft in this tab; call again with send: true, or the person sends it"
		return out, nil
	}
	if _, err := d.toolJSON(ctx, "browser_click", map[string]any{"target": "Send", "tabId": tab}); err != nil {
		return nil, err
	}
	if _, err := d.relay(ctx, "waitfor", map[string]any{"text": "Message sent", "seconds": 15.0, "tabId": tab}, 30*time.Second); err != nil {
		out["note"] = "Send was clicked but Gmail did not say \"Message sent\": check the tab"
		return out, nil
	}
	out["sent"], out["evidence"] = true, "Gmail said: Message sent"
	return out, nil
}

// recipeFiles reads a list of paths and checks each exists.
func recipeFiles(v any) ([]string, error) {
	var out []string
	switch x := v.(type) {
	case []any:
		for _, e := range x {
			out = append(out, fmt.Sprint(e))
		}
	case string:
		if x != "" {
			out = append(out, x)
		}
	}
	for i, p := range out {
		ep, err := expand(p)
		if err != nil {
			return nil, err
		}
		if fi, err := os.Stat(ep); err != nil || fi.IsDir() {
			return nil, fmt.Errorf("%s is not a file on this computer", ep)
		}
		out[i] = ep
	}
	return out, nil
}

var composerNames = map[string][]string{
	"instagram": {"Message", "Message..."},
	"whatsapp":  {"Type a message", "Message"},
	"linkedin":  {"Write a message", "Write a message…"},
}

func dmRecipe(site string) func(*Daemon, context.Context, map[string]any) (any, error) {
	return func(d *Daemon, ctx context.Context, a map[string]any) (any, error) {
		text := argStr(a, "text")
		if text == "" {
			return nil, fmt.Errorf("text is needed")
		}
		var addr string
		switch site {
		case "instagram":
			addr = "https://ig.me/m/" + url.PathEscape(strings.TrimPrefix(argStr(a, "user"), "@"))
		case "whatsapp":
			addr = "https://web.whatsapp.com/send?phone=" + url.QueryEscape(strings.TrimPrefix(argStr(a, "phone"), "+"))
		default:
			addr = argStr(a, "profile")
			if !strings.HasPrefix(addr, "https://") {
				return nil, fmt.Errorf("profile is the full https address of the LinkedIn profile")
			}
		}
		if u := argStr(a, "url"); u != "" { // advanced: open this address instead (a copy of the page, a test page)
			addr = u
		}
		files, err := recipeFiles(a["images"])
		if err != nil {
			return nil, err
		}
		tab, err := d.recipeTab(ctx, addr)
		if err != nil {
			return nil, err
		}
		if site == "linkedin" && argStr(a, "url") == "" { // the profile's Message button opens the composer
			if _, err := d.toolJSON(ctx, "browser_click", map[string]any{"target": "Message", "tabId": tab}); err != nil {
				return nil, fmt.Errorf("no Message button on that profile (not connected to them?): %v", err)
			}
		}
		composer := ""
		for _, n := range composerNames[site] {
			if _, err := d.findTarget(ctx, n, tab); err == nil {
				composer = n
				break
			}
		}
		if composer == "" {
			return nil, fmt.Errorf("the message box did not appear on %s: is the person signed in there in this Chrome? Take a look with browser_snapshot (tab %v)", site, tab)
		}
		typed, err := d.toolJSON(ctx, "browser_type", map[string]any{"target": composer, "text": text, "tabId": tab})
		if err != nil {
			return nil, err
		}
		out := map[string]any{"tabId": tab, "site": site, "typed": typed["typed"], "verified": typed["verified"], "sent": false}
		// the text must be in the box exactly once
		if got := strings.Count(pageText(typed), text); got > 1 {
			return nil, fmt.Errorf("the text appears %d times in the page after typing (a double insert): nothing was sent; clear the box and look at tab %v", got, tab)
		}
		for _, f := range files {
			if _, err := d.toolJSON(ctx, "browser_upload", map[string]any{"path": f, "tabId": tab}); err != nil {
				return nil, fmt.Errorf("attaching %s: %v", f, err)
			}
		}
		if !argBool(a, "send", false) {
			out["note"] = "typed and left unsent in this tab; call with send: true to send"
			return out, nil
		}
		sent := d.autoSend(ctx, map[string]any{"tabId": tab}, textOut(map[string]any{}, false))
		var sv map[string]any
		_ = json.Unmarshal([]byte(resultText(sent)), &sv)
		if sv["sent"] != true {
			return nil, fmt.Errorf("could not send: %v", firstNonNil(sv["sendError"], "no Send button and Enter failed"))
		}
		out["sent"], out["evidence"] = true, fmt.Sprint(sv["how"])
		return out, nil
	}
}

func init() {
	localTools = append(localTools,
		tool{Name: "run_script", Group: "browser", Spec: "steps:o stopOnError:b? screenshots:s? timeoutSec:n?", Desc: "Run a script of browser AND desktop steps in one call, with if / else, repeat, while, wait-until, variables and try / catch, so a whole task (open, check, fill, upload, wait, confirm, handle a dialog) is one round trip. Steps are tools (op: click, computer_key, ...) or control steps. " + scriptHelp, Local: batchFor("browser")},
		tool{Name: "browser_settle", Group: "browser", Spec: "quietMs:n? timeoutSec:n? tabId:n?", Desc: "Wait until the page is quiet instead of for a fixed number of seconds: loaded, its text unchanged for quietMs (default 700), no request in flight and no timer of up to 5 s waiting to fire (it counts those in the tabs you work in, from the moment you first act in or open the tab; a timer set before that is not seen). Up to timeoutSec (default 10, at most 20). Use it after a click that loads something.", Local: browserSettle},
	)
}

func browserSettle(d *Daemon, ctx context.Context, a map[string]any) (any, error) {
	limit := min(max(argNum(a, "timeoutSec", 10), 1), 20)
	args := map[string]any{"settle": true, "quietMs": min(max(argNum(a, "quietMs", 700), 200), 5000), "seconds": limit}
	if a["tabId"] != nil {
		args["tabId"] = a["tabId"]
	}
	start := time.Now()
	raw, err := d.relay(ctx, "waitfor", args, time.Duration(limit+15)*time.Second)
	if err != nil {
		if strings.Contains(err.Error(), "still not there") {
			return map[string]any{"settled": false, "waitedMs": time.Since(start).Milliseconds(), "note": "the page was still changing or still had timers or requests pending"}, nil
		}
		return nil, err
	}
	var v map[string]any
	_ = json.Unmarshal(raw, &v)
	return map[string]any{"settled": true, "waitedMs": time.Since(start).Milliseconds()}, nil
}
