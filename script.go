package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// A script is a list of steps run in one call, with the things a person's hands do between steps: look and decide (if / else), wait for something
// (wait), do it again (repeat, while), keep a value (set), try something that may fail (try / catch). browser_batch, computer_batch and run_script all run
// this; only the default tool prefix differs. Steps:
//
//	{"op": "click", "target": "Send"}                      a tool, with its arguments (op is the name without its prefix)
//	{"if": COND, "do": [...], "else": [...]}               branch
//	{"repeat": 5, "as": "i", "do": [...]}                  a fixed number of times ($i is 1, 2, ...)
//	{"while": COND, "do": [...], "max": 20}                while it holds (at most max times)
//	{"wait": COND, "timeoutSec": 10, "pollMs": 250}        until it holds (an error after the time, unless "onTimeout": "continue")
//	{"set": "name", "value": ANY}                          keep a value ("$other.field" and "${name}" are replaced)
//	{"inc": "name"}                                        add 1 to a number
//	{"try": [...], "catch": [...]}                         run catch when try fails
//	{"sleep": 1.5}  {"return": ANY}  {"fail": "message"}
//
// COND is a text (shorthand for visible), or one of: visible, gone, selector, url, title, eval (a JavaScript expression in the page), window (a window with
// this in its title exists), focused (the focused window has this in its title or app), var with equals / contains / exists / gt / lt, lastOk, and
// not / all / any around others.

const scriptMaxSteps = 400

type scriptEnv struct {
	d        *Daemon
	ctx      context.Context
	group    string
	vars     map[string]any
	results  []any
	images   []any
	lastTab  any
	lastOK   bool
	executed int
	stop     bool
	deadline time.Time
	halted   bool
	returned bool
	retVal   any
}

var errHalt = errors.New("halt")

func runScript(d *Daemon, ctx context.Context, a map[string]any, group string) (any, error) {
	steps, _ := a["steps"].([]any)
	if len(steps) == 0 {
		return nil, errors.New("steps is needed: a list of {op, ...arguments} (or if / repeat / while / wait / set / try)")
	}
	timeout := time.Duration(min(max(argNum(a, "timeoutSec", 120), 5), 900)) * time.Second
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	e := &scriptEnv{d: d, ctx: cctx, group: group, vars: map[string]any{}, lastOK: true, stop: argBool(a, "stopOnError", true), deadline: time.Now().Add(timeout)}
	err := e.runList(steps)
	if err != nil && err != errHalt {
		e.results = append(e.results, map[string]any{"step": len(e.results) + 1, "ok": false, "error": err.Error()})
		e.halted = true
	}
	// the last step that ran shows its page in full; the earlier ones only say what happened
	last := -1
	for i, r := range e.results {
		if m, ok := r.(map[string]any); ok && m["result"] != nil {
			last = i
		}
	}
	for i, r := range e.results {
		if m, ok := r.(map[string]any); ok && i != last {
			if rm, ok := m["result"].(map[string]any); ok {
				trimAfter(rm)
			}
		}
	}
	images := e.images
	if !strings.EqualFold(argStr(a, "screenshots"), "all") && len(images) > 1 {
		total := len(images)
		images = images[total-1:] // only the last picture comes back; the steps that took the others say so
		for _, r := range e.results {
			if en, ok := r.(map[string]any); ok && en["image"] != nil && en["image"] != total {
				delete(en, "image")
				en["screenshot"] = "taken, not returned (screenshots: \"all\" returns every one)"
			}
		}
	}
	out := map[string]any{"steps": e.results, "stopped": e.halted}
	if e.returned {
		out["return"] = e.retVal
	}
	if len(e.vars) > 0 {
		out["vars"] = e.vars
	}
	return batchResult{Text: out, Images: images}, nil
}

func (e *scriptEnv) tick() error {
	e.executed++
	if e.executed > scriptMaxSteps {
		return fmt.Errorf("a script runs at most %d steps", scriptMaxSteps)
	}
	return e.ctx.Err()
}

// runList runs steps in order. errHalt stops the whole script quietly (a failure already recorded, or a return).
func (e *scriptEnv) runList(steps []any) error {
	for _, s := range steps {
		if e.returned {
			return errHalt
		}
		sm, _ := s.(map[string]any)
		if sm == nil {
			return errors.New("a step is an object: {op, ...} or {if, do, else} ...")
		}
		if err := e.runStep(sm); err != nil {
			return err
		}
	}
	return nil
}

func listOf(sm map[string]any, keys ...string) []any {
	for _, k := range keys {
		if l, ok := sm[k].([]any); ok {
			return l
		}
	}
	return nil
}

func (e *scriptEnv) runStep(sm map[string]any) error {
	if sm["if"] == nil && sm["while"] == nil && sm["wait"] == nil && (sm["set"] == nil || sm["value"] == nil) {
		sm = opForm(sm)
	}
	if err := e.tick(); err != nil {
		return err
	}
	switch {
	case sm["if"] != nil:
		ok, err := e.cond(sm["if"])
		if err != nil {
			return err
		}
		branch := listOf(sm, "do", "then")
		if !ok {
			branch = listOf(sm, "else")
		}
		return e.runList(branch)
	case sm["repeat"] != nil:
		n := int(min(max(argNum(sm, "repeat", 1), 0), 100))
		name := firstNonEmpty(argStr(sm, "as"), "i")
		for i := 1; i <= n; i++ {
			e.vars[name] = float64(i)
			if err := e.runList(listOf(sm, "do")); err != nil {
				return err
			}
			if err := e.tick(); err != nil {
				return err
			}
		}
		return nil
	case sm["while"] != nil:
		limit := int(min(max(argNum(sm, "max", 20), 1), 100))
		for i := 0; i < limit; i++ {
			ok, err := e.cond(sm["while"])
			if err != nil {
				return err
			}
			if !ok {
				return nil
			}
			e.vars["i"] = float64(i + 1)
			if err := e.runList(listOf(sm, "do")); err != nil {
				return err
			}
			if err := e.tick(); err != nil {
				return err
			}
		}
		return nil
	case sm["wait"] != nil:
		return e.waitCond(sm)
	case sm["try"] != nil:
		err := e.runList(listOf(sm, "try"))
		if err == errHalt && e.returned {
			return err
		}
		if err != nil { // a failure inside try (already recorded): run catch, with $error set
			e.halted = false
			e.vars["error"] = fmt.Sprint(lastError(e.results, err))
			return e.runList(listOf(sm, "catch"))
		}
		return nil
	case sm["set"] != nil && sm["op"] == nil && sm["tool"] == nil:
		name := fmt.Sprint(sm["set"])
		val := sm["value"]
		holder := map[string]any{"v": val}
		substituteRefs(holder, e.results, e.lastTab)
		substituteVars(holder, e.vars)
		interpolate(holder, e.vars)
		e.vars[name] = holder["v"]
		return nil
	case sm["inc"] != nil:
		name := fmt.Sprint(sm["inc"])
		cur, _ := e.vars[name].(float64)
		e.vars[name] = cur + max(argNum(sm, "by", 1), 1)
		return nil
	case sm["sleep"] != nil:
		sleep(e.ctx, time.Duration(min(max(argNum(sm, "sleep", 1), 0), 30)*float64(time.Second)))
		return nil
	case sm["return"] != nil:
		holder := map[string]any{"v": sm["return"]}
		substituteVars(holder, e.vars)
		interpolate(holder, e.vars)
		e.retVal, e.returned = holder["v"], true
		return errHalt
	case sm["fail"] != nil:
		msg := fmt.Sprint(sm["fail"])
		e.results = append(e.results, map[string]any{"step": len(e.results) + 1, "ok": false, "error": msg})
		e.halted = true
		return errHalt
	}
	return e.toolStep(sm)
}

func lastError(results []any, err error) any {
	if err != nil && err != errHalt {
		return err.Error()
	}
	for i := len(results) - 1; i >= 0; i-- {
		if m, ok := results[i].(map[string]any); ok && m["error"] != nil {
			return m["error"]
		}
	}
	return "a step failed"
}

func (e *scriptEnv) waitCond(sm map[string]any) error {
	limit := time.Duration(min(max(argNum(sm, "timeoutSec", 10), 1), 120)) * time.Second
	poll := time.Duration(min(max(argNum(sm, "pollMs", 250), 100), 5000)) * time.Millisecond
	end := time.Now().Add(limit)
	for {
		ok, err := e.cond(sm["wait"])
		if err == nil && ok {
			return nil
		}
		if time.Now().After(end) || e.ctx.Err() != nil {
			break
		}
		sleep(e.ctx, poll)
	}
	if strings.EqualFold(argStr(sm, "onTimeout"), "continue") {
		e.results = append(e.results, map[string]any{"step": len(e.results) + 1, "ok": true, "waitTimedOut": fmt.Sprint(sm["wait"])})
		return nil
	}
	b, _ := json.Marshal(sm["wait"])
	e.results = append(e.results, map[string]any{"step": len(e.results) + 1, "ok": false, "error": "still not true after " + limit.String() + ": " + string(b)})
	e.halted = e.stop
	if e.stop {
		return errHalt
	}
	return nil
}

// toolStep runs one tool: the arguments get their $ and ${} values, and the step's own keys (retry, onError, set, ifVisible) are handled here.
func (e *scriptEnv) toolStep(sm map[string]any) error {
	op := strings.TrimSpace(fmt.Sprint(firstNonNil(sm["op"], sm["tool"], "")))
	name, err := batchTool(op, e.group)
	n := len(e.results) + 1
	if err != nil {
		e.results = append(e.results, map[string]any{"step": n, "op": op, "ok": false, "error": err.Error()})
		e.halted = e.stop
		if e.stop {
			return errHalt
		}
		return nil
	}
	args := map[string]any{}
	if inner, ok := sm["args"].(map[string]any); ok {
		for k, v := range inner {
			args[k] = v
		}
	}
	for k, v := range sm {
		switch k {
		case "op", "tool", "args", "set", "ifVisible", "retry", "onError":
		default:
			args[k] = v
		}
	}
	substituteRefs(args, e.results, e.lastTab)
	substituteVars(args, e.vars)
	interpolate(args, e.vars)
	if iv, _ := sm["ifVisible"].(string); iv != "" && e.group == "browser" { // a step that only runs when this text is on the page
		if vis, _ := e.visible(iv); !vis {
			e.results = append(e.results, map[string]any{"step": n, "op": name, "ok": true, "skipped": "nothing on the page shows " + iv})
			return nil
		}
	}
	if _, has := args["tabId"]; !has && e.lastTab != nil && takesTab(name) {
		args["tabId"] = e.lastTab // a step works in the tab the steps before it opened or went to
	}
	if err := e.tick(); err != nil {
		return err
	}
	res := e.d.callTool(e.ctx, name, args)
	if rt, ok := sm["retry"].(map[string]any); ok { // try again, with a pause, while it fails
		for k := int(argNum(rt, "times", 0)); k > 0 && res["isError"] == true && e.ctx.Err() == nil; k-- {
			sleep(e.ctx, time.Duration(argNum(rt, "delayMs", 500))*time.Millisecond)
			res = e.d.callTool(e.ctx, name, args)
		}
	}
	entry := map[string]any{"step": n, "op": name, "ok": res["isError"] != true}
	e.lastOK = res["isError"] != true
	content, _ := res["content"].([]any)
	for _, c := range content {
		cm, _ := c.(map[string]any)
		switch cm["type"] {
		case "text":
			var v any
			txt, _ := cm["text"].(string)
			if json.Unmarshal([]byte(txt), &v) != nil {
				v = txt
			}
			if res["isError"] == true {
				if vm, ok := v.(map[string]any); ok && vm["error"] != nil {
					entry["error"] = vm["error"]
					continue
				}
			}
			if vm, ok := v.(map[string]any); ok {
				if id, ok := vm["tabId"]; ok && id != nil {
					e.lastTab = id
					entry["tabId"] = id
				}
			}
			if entry["result"] == nil { // the first text is the answer; a picture's caption after it is not
				entry["result"] = v
				if sv, _ := sm["set"].(string); sv != "" {
					e.vars[sv] = v // later steps can use it as $name or $name.field
				}
			}
		case "image":
			e.images = append(e.images, c)
			entry["image"] = len(e.images)
		}
	}
	e.results = append(e.results, entry)
	if res["isError"] == true && e.stop && !strings.EqualFold(fmt.Sprint(sm["onError"]), "continue") {
		e.halted = true
		return errHalt
	}
	return nil
}

// ── conditions ───────────────────────────────────────────────────────────────

func (e *scriptEnv) visible(text string) (bool, error) {
	if _, err := e.d.findTarget(e.ctx, text, e.lastTab); err != nil {
		if strings.Contains(err.Error(), "nothing on the page") {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// pageValue runs a JavaScript expression in the current tab and returns its value.
func (e *scriptEnv) pageValue(expr string) (any, error) {
	args := map[string]any{"code": "return (" + expr + ")"}
	if e.lastTab != nil {
		args["tabId"] = e.lastTab
	}
	res := e.d.callToolCore(e.ctx, "browser_eval", args)
	var v map[string]any
	if json.Unmarshal([]byte(resultText(res)), &v) != nil || res["isError"] == true {
		return nil, fmt.Errorf("could not read the page: %s", clip(resultText(res), 160))
	}
	var out any
	if s, ok := v["result"].(string); ok && json.Unmarshal([]byte(s), &out) == nil {
		return out, nil
	}
	return v["result"], nil
}

func truthy(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case float64:
		return x != 0
	case string:
		return x != "" && x != "false" && x != "0"
	case []any:
		return len(x) > 0
	}
	return true
}

func (e *scriptEnv) cond(c any) (bool, error) {
	switch x := c.(type) {
	case string:
		return e.visible(x)
	case bool:
		return x, nil
	case map[string]any:
		return e.condMap(x)
	}
	return false, fmt.Errorf("a condition is a text (visible) or an object like {\"url\": \"mail.google\"}")
}

func (e *scriptEnv) condMap(m map[string]any) (bool, error) {
	holder := map[string]any{}
	for k, v := range m {
		holder[k] = v
	}
	substituteVars(holder, e.vars)
	interpolate(holder, e.vars)
	m = holder
	switch {
	case m["not"] != nil:
		ok, err := e.cond(m["not"])
		return !ok, err
	case m["all"] != nil:
		for _, c := range listOf(m, "all") {
			if ok, err := e.cond(c); err != nil || !ok {
				return false, err
			}
		}
		return true, nil
	case m["any"] != nil:
		for _, c := range listOf(m, "any") {
			if ok, err := e.cond(c); err != nil {
				return false, err
			} else if ok {
				return true, nil
			}
		}
		return false, nil
	case m["visible"] != nil:
		return e.visible(fmt.Sprint(m["visible"]))
	case m["gone"] != nil:
		ok, err := e.visible(fmt.Sprint(m["gone"]))
		return !ok, err
	case m["selector"] != nil:
		v, err := e.pageValue("!!document.querySelector(" + jsString(fmt.Sprint(m["selector"])) + ")")
		return truthy(v), err
	case m["url"] != nil:
		v, err := e.pageValue("location.href")
		return strings.Contains(fmt.Sprint(v), fmt.Sprint(m["url"])), err
	case m["title"] != nil:
		v, err := e.pageValue("document.title")
		return strings.Contains(strings.ToLower(fmt.Sprint(v)), strings.ToLower(fmt.Sprint(m["title"]))), err
	case m["eval"] != nil:
		v, err := e.pageValue(fmt.Sprint(m["eval"]))
		return truthy(v), err
	case m["window"] != nil:
		for _, w := range e.d.windowSet(e.ctx) {
			if matchWindow(w, fmt.Sprint(m["window"])) {
				return true, nil
			}
		}
		return false, nil
	case m["focused"] != nil:
		for _, w := range e.d.windowSet(e.ctx) {
			if w.Focused && matchWindow(w, fmt.Sprint(m["focused"])) {
				return true, nil
			}
		}
		return false, nil
	case m["lastOk"] != nil:
		return e.lastOK == truthy(m["lastOk"]), nil
	case m["var"] != nil:
		return e.varCond(m)
	}
	return false, fmt.Errorf("unknown condition: use visible, gone, selector, url, title, eval, window, focused, var, lastOk, not, all or any")
}

func (e *scriptEnv) varCond(m map[string]any) (bool, error) {
	name, field, _ := strings.Cut(fmt.Sprint(m["var"]), ".")
	v, has := e.vars[name]
	if field != "" {
		if vm, ok := v.(map[string]any); ok {
			v, has = vm[field], vm[field] != nil
		} else {
			has = false
		}
	}
	switch {
	case m["exists"] != nil:
		return has == truthy(m["exists"]), nil
	case m["equals"] != nil:
		return fmt.Sprint(v) == fmt.Sprint(m["equals"]), nil
	case m["contains"] != nil:
		return strings.Contains(fmt.Sprint(v), fmt.Sprint(m["contains"])), nil
	case m["gt"] != nil:
		f, _ := v.(float64)
		return f > argNum(m, "gt", 0), nil
	case m["lt"] != nil:
		f, _ := v.(float64)
		return f < argNum(m, "lt", 0), nil
	}
	return truthy(v), nil
}

// interpolate replaces ${name} and ${name.field} inside every string of args (and of what it holds).
func interpolate(v any, vars map[string]any) {
	switch x := v.(type) {
	case map[string]any:
		for k, val := range x {
			if s, ok := val.(string); ok {
				x[k] = interpString(s, vars)
			} else {
				interpolate(val, vars)
			}
		}
	case []any:
		for i, val := range x {
			if s, ok := val.(string); ok {
				x[i] = interpString(s, vars)
			} else {
				interpolate(val, vars)
			}
		}
	}
}

func interpString(s string, vars map[string]any) string {
	for {
		i := strings.Index(s, "${")
		if i < 0 {
			return s
		}
		j := strings.Index(s[i:], "}")
		if j < 0 {
			return s
		}
		key := s[i+2 : i+j]
		name, field, _ := strings.Cut(key, ".")
		val, has := vars[name]
		if has && field != "" {
			if m, ok := val.(map[string]any); ok {
				val = m[field]
			}
		}
		repl := ""
		if has && val != nil {
			if f, ok := val.(float64); ok && f == float64(int64(f)) {
				repl = fmt.Sprint(int64(f))
			} else {
				repl = fmt.Sprint(val)
			}
		}
		s = s[:i] + repl + s[i+j+1:]
	}
}
