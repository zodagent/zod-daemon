package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/zodagent/zod-daemon/hub"
)

// Automations are decision-first. browser_act and computer_act hand the goal to the hub's decision harness (hub/act.go): the decision model chooses each step among what is on the
// screen, and the harness retries a step that failed for a passing reason, sets aside one that did nothing, verifies "done" against what the screen shows, and consults the chat
// model only when the decision model is unsure. What each step does is still one of the daemon's own tools (browser_click, computer_click ...), through callTool, so it is on the
// record like any other call.

func init() {
	localTools = append(localTools,
		tool{Name: "computer_act", Group: "computer", Spec: "goal:s maxSteps:n? allowSend:b? window:s?", Desc: "Do a goal written in words in an application on this computer (\"open the Settings window and switch on dark mode\"). Zod's decision model chooses each step among the named controls of the window (computer_controls) and does it with computer_click / computer_type / computer_key; failed steps are retried, \"done\" is checked against the window, and anything that sends, pays or deletes stops unless allowSend is true. Needs the decision model (Settings > Models).", Local: computerAct},
	)
}

func (d *Daemon) toolOnce(ctx context.Context, name string, args map[string]any) error {
	res := d.callTool(ctx, name, args)
	if res["isError"] == true {
		return errors.New(clip(resultText(res), 200))
	}
	return nil
}

// decisionAct runs a goal in the hub's decision harness against an environment built from daemon tools.
func (d *Daemon) decisionAct(ctx context.Context, goal string, env hub.ActEnv, a map[string]any) (map[string]any, error) {
	return d.goHub().Act(ctx, env, goal, hub.ActOptions{MaxSteps: int(min(max(argNum(a, "maxSteps", 12), 1), 30)), AllowSend: argBool(a, "allowSend", false)})
}

func (d *Daemon) browserEnv(ctx context.Context, tab any) hub.ActEnv {
	return hub.ActEnv{
		Observe: func(ctx context.Context) (hub.Page, error) {
			args := map[string]any{"maxText": 1500.0, "maxElements": 50.0}
			if tab != nil {
				args["tabId"] = tab
			}
			raw, err := d.relay(ctx, "snapshot", args, 30*time.Second)
			if err != nil {
				return hub.Page{}, err
			}
			v := asMap(rawJSON(raw))
			p := hub.Page{Surface: "browser", URL: fmt.Sprint(v["url"]), Title: fmt.Sprint(v["title"]), Text: clip(fmt.Sprint(v["text"]), 1500)}
			for _, e := range asAnyList(v["elements"]) {
				m, _ := e.(map[string]any)
				p.Controls = append(p.Controls, hub.Control{Kind: fmt.Sprint(m["tag"]), Type: fmt.Sprint(m["type"]), Label: fmt.Sprint(firstNonNil(m["label"], m["placeholder"], m["text"]))})
			}
			return p, nil
		},
		Do: func(ctx context.Context, action string, args map[string]any) error {
			name := map[string]string{"click": "browser_click", "type": "browser_type", "press": "browser_press", "open": "browser_navigate", "wait": "browser_wait", "upload": "browser_upload"}[action]
			if name == "" {
				return fmt.Errorf("no such action %q", action)
			}
			if tab != nil && takesTab(name) {
				args["tabId"] = tab
			}
			return d.toolOnce(ctx, name, args)
		},
	}
}

func rawJSON(raw []byte) any {
	var v any
	_ = json.Unmarshal(raw, &v)
	return v
}

func (d *Daemon) desktopEnv(ctx context.Context, window string) hub.ActEnv {
	return hub.ActEnv{
		Observe: func(ctx context.Context) (hub.Page, error) {
			args := map[string]any{}
			if window != "" {
				args["window"] = window
				if err := d.toolOnce(ctx, "computer_focus", map[string]any{"title": window}); err != nil { // keys and clicks go to the window in front: it is brought there first
					return hub.Page{}, err
				}
			}
			res := d.callTool(ctx, "computer_controls", args)
			if res["isError"] == true {
				return hub.Page{}, errors.New(clip(resultText(res), 200))
			}
			v := asMap(parseText(resultText(res)))
			p := hub.Page{Surface: "desktop", Title: fmt.Sprint(v["window"]), URL: fmt.Sprint(v["app"])}
			var names []string
			for _, c := range asAnyList(v["controls"]) {
				m, _ := c.(map[string]any)
				role, name := fmt.Sprint(m["role"]), fmt.Sprint(m["name"])
				kind := "button"
				if strings.Contains(role, "text") || role == "entry" || role == "combo box" || role == "spin button" {
					kind = "input"
				}
				p.Controls = append(p.Controls, hub.Control{Kind: kind, Type: role, Label: name})
				names = append(names, name)
			}
			p.Text = clip(strings.Join(names, " · "), 1200)
			return p, nil
		},
		Do: func(ctx context.Context, action string, args map[string]any) error {
			in := map[string]any{} // every step names the window it is for: the one in front may be another by now
			if window != "" {
				in["window"] = window
			}
			with := func(m map[string]any) map[string]any {
				for k, v := range in {
					m[k] = v
				}
				return m
			}
			switch action {
			case "click":
				return d.toolOnce(ctx, "computer_click", with(map[string]any{"name": args["target"]}))
			case "type":
				if err := d.toolOnce(ctx, "computer_click", with(map[string]any{"name": args["target"]})); err != nil {
					return err
				}
				return d.toolOnce(ctx, "computer_type", with(map[string]any{"text": args["text"]}))
			case "press":
				return d.toolOnce(ctx, "computer_key", with(map[string]any{"keys": args["key"]}))
			case "wait":
				return d.toolOnce(ctx, "computer_wait", map[string]any{"seconds": args["seconds"]})
			}
			return fmt.Errorf("a desktop automation cannot %s", action)
		},
	}
}

func computerAct(d *Daemon, ctx context.Context, a map[string]any) (any, error) {
	goal := strings.TrimSpace(argStr(a, "goal"))
	if goal == "" {
		return nil, errors.New("goal is needed")
	}
	return d.decisionAct(ctx, goal, d.desktopEnv(ctx, strings.TrimSpace(argStr(a, "window"))), a)
}

func parseText(t string) any {
	var v any
	_ = json.Unmarshal([]byte(t), &v)
	return v
}
