package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Routines: each is a file (workspace/routines/<id>.js: "// when — what" and then one function), the same files the Routines screen reads. The daemon keeps the schedule and runs
// the routine when the app is closed, so saving one also hands it to the daemon (a task of the same name).

var (
	reRoutineID   = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)
	reRoutineHead = regexp.MustCompile(`^(?://|#)\s*(.+?)\s+(?:[—–]|-{1,2})\s+(\S.*?)\s*$`)
)

// routineHead is the first line of a routine file: when it runs, what it does, and the schedule as the daemon takes it; or why not.
func routineHead(source string) (when, what string, sched map[string]any, problem string) {
	lines := strings.Split(strings.TrimPrefix(source, "\uFEFF"), "\n")
	first := lines[0]
	if strings.HasPrefix(first, "#!") && len(lines) > 1 {
		first = lines[1]
	}
	first = strings.TrimSpace(first)
	if !strings.HasPrefix(first, "//") && !strings.HasPrefix(first, "#") {
		return "", "", nil, "the first line must be a comment: // <when> — <what it does> (or # for Python and shell), like // weekdays 09:00 — save late orders"
	}
	m := reRoutineHead.FindStringSubmatch(first)
	if m == nil {
		return "", "", nil, "the first line must read // <when> — <what it does> (an em dash between the two)"
	}
	sched = parseSchedule(m[1])
	if sched == nil {
		return "", "", nil, `"` + m[1] + `" is not a schedule (try: weekdays 09:00, daily 08:00, mon,wed 18:30, every 15 min, monthly on the 1st at 08:00, first monday of the month at 08:00, once 2026-12-01 09:00, by hand)`
	}
	return m[1], m[2], sched, ""
}

// ── the words a schedule is written in ──────────────────────────────────────────────────────────────────────────────────

var (
	dayNames    = []string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"}
	nthWord     = map[string]int{"first": 1, "1st": 1, "second": 2, "2nd": 2, "third": 3, "3rd": 3, "fourth": 4, "4th": 4, "last": -1}
	reOnce      = regexp.MustCompile(`^once\s+(\d{4}-\d{2}-\d{2})(?:[ t](\d{1,2}:\d{2}))?$`)
	reEvery     = regexp.MustCompile(`^every\s+(\d+)\s*(s|sec|secs|seconds?|m|min|mins|minutes?|h|hrs?|hours?|d|days?)$`)
	reMonthWord = regexp.MustCompile(`^(monthly|every month|each month|once a month)\b|\b(of (the|each|every) month|every month)\b`)
	reNthDay    = regexp.MustCompile(`\b(first|1st|second|2nd|third|3rd|fourth|4th|last)\s+(sun|mon|tue|wed|thu|fri|sat)[a-z]*`)
	reLeadNth   = regexp.MustCompile(`^(the\s+)?(first|1st|second|2nd|third|3rd|fourth|4th|last)\s+(sun|mon|tue|wed|thu|fri|sat)`)
	reClockEnd  = regexp.MustCompile(`(\d{1,2}:\d{2})\s*$`)
	reDom       = regexp.MustCompile(`\b(\d{1,2})(?:st|nd|rd|th)?\b`)
	reClock     = regexp.MustCompile(`\d{1,2}:\d{2}`)
	reDayWord   = regexp.MustCompile(`^(sun|mon|tues?|wed|thu(rs?)?|fri|sat)(day|days)?s?$`)
	reSchedTail = regexp.MustCompile(`^(.*?)(?:\s+at\s+|\s+)?(\d{1,2}:\d{2})?$`)
)

func pad5(t string) string {
	if len(t) < 5 {
		return "0" + t
	}
	return t
}

func parseDays(words string) []int {
	switch {
	case regexp.MustCompile(`^(daily|every ?day|each day)$`).MatchString(words):
		return []int{0, 1, 2, 3, 4, 5, 6}
	case regexp.MustCompile(`^weekdays?$`).MatchString(words):
		return []int{1, 2, 3, 4, 5}
	}
	seen := map[int]bool{}
	var picked []int
	for _, w := range regexp.MustCompile(`[\s,]+|and`).Split(words, -1) {
		if w == "" || w == "on" || w == "every" || w == "each" {
			continue
		}
		if !reDayWord.MatchString(w) {
			return nil // a word that is not a day ("fortnightly") makes it not a schedule, rather than quietly becoming Monday
		}
		d := -1
		for i, n := range dayNames {
			if strings.HasPrefix(w, n) {
				d = i
			}
		}
		if !seen[d] {
			seen[d] = true
			picked = append(picked, d)
		}
	}
	sort.Ints(picked)
	if len(picked) == 0 {
		return nil
	}
	return picked
}

// parseSchedule reads "weekdays 09:00", "every 15 min", "monthly on the 15th at 08:00", "once 2026-12-01 09:00", "by hand" as the daemon's schedule; nil when it is not one.
func parseSchedule(text string) map[string]any {
	t := strings.ToLower(strings.TrimSpace(text))
	if t == "" {
		return nil
	}
	if t == "by hand" || t == "manual" || t == "manually" {
		return map[string]any{"mode": "manual"}
	}
	if m := reOnce.FindStringSubmatch(t); m != nil {
		return map[string]any{"mode": "once", "datetime": m[1] + "T" + pad5(orDefault(m[2], "09:00"))}
	}
	if m := reEvery.FindStringSubmatch(t); m != nil {
		n, _ := strconv.Atoi(m[1])
		mult := 1
		switch m[2][0] {
		case 'd':
			mult = 86400
		case 'h':
			mult = 3600
		case 'm':
			mult = 60
		}
		return map[string]any{"mode": "interval", "intervalSec": max(60, n*mult)}
	}
	if reMonthWord.MatchString(t) || reLeadNth.MatchString(t) {
		out := map[string]any{"mode": "monthly"}
		if m := reClockEnd.FindStringSubmatch(t); m != nil {
			out["time"] = pad5(m[1])
		}
		if m := reNthDay.FindStringSubmatch(t); m != nil {
			out["nth"], out["weekday"] = nthWord[m[1]], indexOf(dayNames, m[2])
			return out
		}
		out["dom"] = 1
		if m := reDom.FindStringSubmatch(reClock.ReplaceAllString(t, "")); m != nil {
			n, _ := strconv.Atoi(m[1])
			out["dom"] = min(31, max(1, n))
		}
		return out
	}
	m := reSchedTail.FindStringSubmatch(t)
	if m == nil {
		return nil
	}
	days := parseDays(strings.TrimSpace(m[1]))
	if days == nil {
		return nil
	}
	out := map[string]any{"mode": "weekly", "days": days}
	if m[2] != "" {
		out["time"] = pad5(m[2])
	}
	return out
}

func indexOf(l []string, s string) int {
	for i, x := range l {
		if x == s {
			return i
		}
	}
	return -1
}

// ── the routines of the hub ──────────────────────────────────────────────────────────────────────────────────────────────

const routinesNeedDaemon = "Routines run on the Zod daemon."

type routines struct{ h *Hub }

func routinePath(id string) string { return "workspace/routines/" + id + ".js" }
func routineOff(id string) string  { return "workspace/routines/" + id + ".off" }
func routineRuns(id string) string { return "state/routines/" + id + ".json" }

// body is the routine's function, with `zod.<group>.<name>(args)` calling the daemon's tools (browser_tabs, fs_read, ...).
func routineBody(source string) string {
	s := strings.TrimSpace(source)
	s = regexp.MustCompile(`(?m)^\s*;+`).ReplaceAllString(s, "")
	return strings.TrimRight(s, ";")
}

func daemonScript(source string) string {
	return "import { tool, log } from 'zod-daemon'\n" +
		"const zod = new Proxy({}, { get: (_t, group) => (group === 'call' ? tool : new Proxy({}, { get: (_g, name) => (args = {}) => tool(`${String(group)}_${String(name)}`, args) })) })\n" +
		"async function __routine(input) {\nreturn (" + routineBody(source) + "\n)(input)\n}\n" +
		"const __result = await __routine({})\nlog(typeof __result === 'string' ? __result : JSON.stringify(__result ?? null))\n"
}

func (rt *routines) problem(source string) string {
	if strings.TrimSpace(source) == "" {
		return "the routine is empty"
	}
	if len(source) > 20000 {
		return "the routine is longer than 20,000 characters"
	}
	_, _, _, p := routineHead(source)
	return p
}

func (rt *routines) api(ctx context.Context, method, path string, body any) (int, map[string]any) {
	if rt.h.o.Link == nil {
		return 0, nil
	}
	return rt.h.o.Link.API(ctx, method, path, body)
}

func (rt *routines) sync(ctx context.Context, id, source string, enabled bool) error {
	_, what, sched, _ := routineHead(source)
	st, r := rt.api(ctx, "POST", "/api/daemon/tasks/save", map[string]any{"name": id, "title": id, "what": what, "script": daemonScript(source), "schedule": sched, "enabled": enabled, "replace": true})
	if r == nil || r["ok"] != true {
		return fmt.Errorf("%s", orDefault(str(r["error"]), fmt.Sprintf("the daemon did not take the routine (%d)", st)))
	}
	return nil
}

func (rt *routines) save(ctx context.Context, id, source string) map[string]any {
	if !reRoutineID.MatchString(id) {
		return map[string]any{"ok": false, "error": "a routine id is lowercase letters, digits, - and _ (up to 64)"}
	}
	if p := rt.problem(source); p != "" {
		return map[string]any{"ok": false, "error": p}
	}
	_ = rt.h.o.Files.Write(routinePath(id), source)
	_ = rt.h.o.Files.Remove(routineOff(id))
	if rt.h.o.Link == nil {
		return map[string]any{"ok": true, "saved": true, "warning": routinesNeedDaemon}
	}
	if err := rt.sync(ctx, id, source, true); err != nil {
		return map[string]any{"ok": true, "saved": true, "warning": "Saved here, but the daemon did not take it: " + err.Error()}
	}
	return map[string]any{"ok": true, "saved": true, "synced": true}
}

func (rt *routines) remember(id string, run map[string]any) {
	doc := struct{ Runs []any }{}
	if t, ok := rt.h.o.Files.Read(routineRuns(id)); ok {
		_ = json.Unmarshal([]byte(t), &doc)
	}
	doc.Runs = append([]any{run}, doc.Runs...)
	if len(doc.Runs) > 30 {
		doc.Runs = doc.Runs[:30]
	}
	b, _ := json.Marshal(map[string]any{"runs": doc.Runs})
	_ = rt.h.o.Files.Write(routineRuns(id), string(b))
}

func (rt *routines) run(ctx context.Context, id string) map[string]any {
	if rt.h.o.Link == nil {
		return map[string]any{"ok": false, "error": routinesNeedDaemon}
	}
	source, ok := rt.h.o.Files.Read(routinePath(id))
	if !ok {
		return map[string]any{"ok": false, "error": "no such routine"}
	}
	_, off := rt.h.o.Files.Read(routineOff(id))
	if err := rt.sync(ctx, id, source, !off); err != nil {
		return map[string]any{"ok": false, "error": err.Error()}
	}
	started := time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
	_, r := rt.api(ctx, "POST", "/api/daemon/tasks/run", map[string]any{"name": id})
	okRun := str(r["status"]) == "ok"
	result := strings.TrimSpace(orDefault(str(r["output"]), str(r["note"])))
	status := "error"
	if okRun {
		status = "ok"
	}
	rt.remember(id, map[string]any{"id": "r" + strconv.FormatInt(time.Now().UnixMilli(), 10), "startedAt": started, "finishedAt": time.Now().UTC().Format("2006-01-02T15:04:05.000Z"), "status": status, "result": result})
	out := map[string]any{"ok": okRun, "result": result}
	if !okRun {
		out["error"] = orDefault(str(r["note"]), orDefault(str(r["status"]), "the routine failed"))
	}
	return out
}

func (rt *routines) toggle(ctx context.Context, id string) map[string]any {
	_, wasOff := rt.h.o.Files.Read(routineOff(id))
	if wasOff {
		_ = rt.h.o.Files.Remove(routineOff(id))
	} else {
		_ = rt.h.o.Files.Write(routineOff(id), "")
	}
	rt.api(ctx, "POST", "/api/daemon/tasks/set", map[string]any{"name": id, "enabled": wasOff})
	return map[string]any{"ok": true, "enabled": wasOff}
}

func (rt *routines) remove(ctx context.Context, id string) map[string]any {
	for _, p := range []string{routinePath(id), routineOff(id), routineRuns(id)} {
		_ = rt.h.o.Files.Remove(p)
	}
	rt.api(ctx, "POST", "/api/daemon/tasks/remove", map[string]any{"name": id})
	return map[string]any{"ok": true}
}

func (rt *routines) list() []map[string]any {
	out := []map[string]any{}
	for _, e := range rt.h.o.Files.List("workspace/routines") {
		if !strings.HasSuffix(e.Name, ".js") {
			continue
		}
		id := strings.TrimSuffix(e.Name, ".js")
		src, _ := rt.h.o.Files.Read(routinePath(id))
		when, what, _, _ := routineHead(src)
		_, off := rt.h.o.Files.Read(routineOff(id))
		last := "never run"
		if t, ok := rt.h.o.Files.Read(routineRuns(id)); ok {
			var doc struct{ Runs []map[string]any }
			if json.Unmarshal([]byte(t), &doc) == nil && len(doc.Runs) > 0 {
				last = str(doc.Runs[0]["status"]) + " " + str(doc.Runs[0]["startedAt"])
			}
		}
		out = append(out, map[string]any{"id": id, "when": when, "what": what, "on": !off, "last": last})
	}
	return out
}

// PullRuns brings in the runs that happened on the daemon while the app was closed, so the Routines screen shows them.
func (rt *routines) pullRuns(ctx context.Context) {
	if rt.h.o.Link == nil {
		return
	}
	for _, e := range rt.h.o.Files.List("workspace/routines") {
		if !strings.HasSuffix(e.Name, ".js") {
			continue
		}
		id := strings.TrimSuffix(e.Name, ".js")
		_, r := rt.api(ctx, "GET", "/api/daemon/tasks/log?name="+url.QueryEscape(id), nil)
		if r == nil || r["ok"] != true {
			continue
		}
		doc := struct{ Runs []map[string]any }{}
		if t, ok := rt.h.o.Files.Read(routineRuns(id)); ok {
			_ = json.Unmarshal([]byte(t), &doc)
		}
		known := map[string]bool{}
		for _, x := range doc.Runs {
			known[str(x["startedAt"])] = true
		}
		runs := asList(r["runs"])
		var fresh []map[string]any
		for i, x := range runs {
			m := asMap(x)
			if str(m["trigger"]) != "schedule" || str(m["status"]) == "skipped" || known[str(m["started"])] {
				continue
			}
			started, _ := time.Parse(time.RFC3339Nano, str(m["started"]))
			status := "error"
			if str(m["status"]) == "ok" {
				status = "ok"
			}
			result := str(m["note"])
			if i == len(runs)-1 {
				if _, rest, ok := strings.Cut(str(r["last"]), "\n"); ok {
					result = clipRunes(strings.TrimSpace(rest), 4000)
				}
			}
			fresh = append(fresh, map[string]any{"id": "d" + strconv.FormatInt(started.UnixMilli(), 10), "startedAt": str(m["started"]),
				"finishedAt": started.Add(time.Duration(num(m["ms"])) * time.Millisecond).UTC().Format("2006-01-02T15:04:05.000Z"), "status": status, "result": result})
		}
		if len(fresh) > 0 {
			for l, rgt := 0, len(fresh)-1; l < rgt; l, rgt = l+1, rgt-1 {
				fresh[l], fresh[rgt] = fresh[rgt], fresh[l]
			}
			all := append(toAny(fresh), toAny(doc.Runs)...)
			if len(all) > 30 {
				all = all[:30]
			}
			b, _ := json.Marshal(map[string]any{"runs": all})
			_ = rt.h.o.Files.Write(routineRuns(id), string(b))
		}
	}
}

// op is POST /api/schedules/op: run | toggle | remove | save.
func (rt *routines) op(ctx context.Context, name, ref string, extra map[string]any) map[string]any {
	switch name {
	case "run":
		return rt.run(ctx, ref)
	case "toggle":
		return rt.toggle(ctx, ref)
	case "remove":
		return rt.remove(ctx, ref)
	case "save":
		return rt.save(ctx, ref, str(extra["source"]))
	}
	return map[string]any{"ok": false, "error": "unknown operation " + name}
}

// tool is the chat's routine_* tools: [ok, words for the model].
func (rt *routines) tool(ctx context.Context, name string, a map[string]any) (bool, string) {
	id := str(a["id"])
	switch name {
	case "routine_list":
		return true, jsonString(rt.list())
	case "routine_toggle", "routine_remove":
		if _, ok := rt.h.o.Files.Read(routinePath(id)); !ok {
			return false, `no routine "` + id + `"`
		}
		if name == "routine_remove" {
			rt.remove(ctx, id)
			return true, "removed " + id
		}
		on := "off"
		if rt.toggle(ctx, id)["enabled"] == true {
			on = "on"
		}
		return true, id + " is now " + on
	case "routine_run":
		r := rt.run(ctx, id)
		if r["ok"] != true {
			return false, str(r["error"])
		}
		return true, orDefault(str(r["result"]), "(it finished and returned nothing)")
	case "routine_save":
		src := "// " + strings.TrimSpace(str(a["when"])) + " — " + strings.TrimSpace(str(a["what"])) + "\n" + strings.TrimSpace(str(a["script"])) + "\n"
		r := rt.save(ctx, id, src)
		if r["ok"] != true {
			return false, str(r["error"])
		}
		s := "saved " + id
		if r["synced"] == true {
			s += " and handed to the daemon, which runs it on schedule"
		}
		if w := str(r["warning"]); w != "" {
			s += ". " + w
		}
		return true, s
	}
	return false, "no such routine tool"
}
