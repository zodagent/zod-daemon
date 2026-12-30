package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"
)

// browser_act: a goal in words, done by a loop of "look at the page, ask a language model for the next step, do it". The daemon has no model of its own
// (the blind controller's pack is a small shadow-only network that cannot act), so this works only when the person points it at one:
//
//	ZOD_DAEMON_LLM_URL    an OpenAI-compatible chat completions address, or https://api.anthropic.com/v1/messages
//	ZOD_DAEMON_LLM_KEY    its key
//	ZOD_DAEMON_LLM_MODEL  the model name
//
// What the page shows (its text and the labels of its controls) is sent to that address, so it is off until configured. The model may click, type, upload,
// press, open an address, wait, say it is done or say it cannot. Anything that sends, posts, pays or deletes needs allowSend: true from the caller;
// without it the loop stops and says which step it would have taken.

func init() {
	localTools = append(localTools,
		tool{Name: "browser_act", Group: "browser", Spec: "goal:s maxSteps:n? allowSend:b? url:s? tabId:n?", Desc: "Do a goal written in words in the person's browser (\"fill the contact form with these details\"): it looks at the page, asks a language model for the next step, does it, and repeats (at most maxSteps, default 12). Needs a model configured on this computer (ZOD_DAEMON_LLM_URL, _KEY, _MODEL); the page's text is sent to it. Steps that send, post, pay or delete are NOT done unless allowSend is true: the call stops and names the step. Prefer browser_batch or a recipe when you know the steps.", Local: browserAct},
	)
}

type llmConf struct{ URL, Key, Model string }

func loadLLM() (llmConf, error) {
	c := llmConf{os.Getenv("ZOD_DAEMON_LLM_URL"), os.Getenv("ZOD_DAEMON_LLM_KEY"), os.Getenv("ZOD_DAEMON_LLM_MODEL")}
	if c.URL == "" || c.Model == "" {
		return c, errors.New("browser_act is not configured: it needs a language model. Set ZOD_DAEMON_LLM_URL (an OpenAI-compatible chat completions address, or https://api.anthropic.com/v1/messages), ZOD_DAEMON_LLM_KEY and ZOD_DAEMON_LLM_MODEL in the daemon's environment (for the systemd service: systemctl --user edit zod-daemon, add Environment= lines), then restart it. The page's text is sent to that model. Without one, use browser_batch or the recipes")
	}
	return c, nil
}

// complete asks the model one question and returns its text.
func (c llmConf) complete(ctx context.Context, system, user string) (string, error) {
	var body []byte
	anthropic := strings.Contains(c.URL, "anthropic.com")
	if anthropic {
		body, _ = json.Marshal(map[string]any{"model": c.Model, "max_tokens": 600, "system": system, "messages": []any{map[string]any{"role": "user", "content": user}}})
	} else {
		body, _ = json.Marshal(map[string]any{"model": c.Model, "temperature": 0, "messages": []any{map[string]any{"role": "system", "content": system}, map[string]any{"role": "user", "content": user}}})
	}
	req, _ := http.NewRequestWithContext(ctx, "POST", c.URL, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if anthropic {
		req.Header.Set("x-api-key", c.Key)
		req.Header.Set("anthropic-version", "2023-06-01")
	} else if c.Key != "" {
		req.Header.Set("Authorization", "Bearer "+c.Key)
	}
	resp, err := (&http.Client{Timeout: 90 * time.Second}).Do(req)
	if err != nil {
		return "", fmt.Errorf("the model did not answer: %v", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode != 200 {
		return "", fmt.Errorf("the model answered %d: %s", resp.StatusCode, clip(string(raw), 300))
	}
	var v struct {
		Choices []struct {
			Message struct{ Content string }
		}
		Content []struct{ Text string }
	}
	if json.Unmarshal(raw, &v) != nil {
		return "", errors.New("the model's answer was not JSON")
	}
	if len(v.Choices) > 0 {
		return v.Choices[0].Message.Content, nil
	}
	if len(v.Content) > 0 {
		return v.Content[0].Text, nil
	}
	return "", errors.New("the model's answer was empty")
}

const actSystem = `You operate a web browser for a person, one step at a time. You are given the goal, the steps done so far and what the page shows now (its text and its controls with their labels).
Answer with ONE JSON object and nothing else:
{"action":"click|type|upload|press|open|wait|done|fail","target":"the visible label of the control","text":"text to type","path":"absolute file path","url":"address","key":"Enter","seconds":2,"reason":"why, in a few words"}
- click: target is the control's label. type: target is the field's label, text is what to type. upload: path is a file named in the goal, target is the button that attaches it.
- open: url. press: key. wait: seconds. done: the goal is complete. fail: it cannot be done, say why in reason.
- Use only labels you see. Never invent file paths: use only paths written in the goal. Do not repeat a step that already worked.`

var reRisky = regexp.MustCompile(`(?i)^\s*(send|post|publish|submit|reply|tweet|share|pay|buy|purchase|place order|checkout|confirm|delete|remove|discard|unsend|sign out|log out|unfollow|block|transfer)\b`)

type actStep struct {
	Action, Target, Text, Path, URL, Key, Reason string
	Seconds                                      float64
}

// parseAct reads the model's answer: the first JSON object in it.
func parseAct(s string) (actStep, error) {
	i, j := strings.Index(s, "{"), strings.LastIndex(s, "}")
	if i < 0 || j <= i {
		return actStep{}, fmt.Errorf("the model did not answer with a JSON step: %s", clip(s, 120))
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(s[i:j+1]), &m); err != nil {
		return actStep{}, fmt.Errorf("the model's step is not valid JSON: %v", err)
	}
	return actStep{Action: strings.ToLower(argStr(m, "action")), Target: argStr(m, "target"), Text: argStr(m, "text"), Path: argStr(m, "path"), URL: argStr(m, "url"),
		Key: argStr(m, "key"), Reason: argStr(m, "reason"), Seconds: argNum(m, "seconds", 1)}, nil
}

// risky says whether a step sends, posts, pays or deletes.
func (s actStep) risky() bool {
	switch s.Action {
	case "click":
		return reRisky.MatchString(s.Target)
	}
	return false
}

// actEnv is what the loop needs from the world, so it can be tested without a browser or a model.
type actEnv struct {
	ask     func(system, user string) (string, error)
	observe func() (string, error)
	do      func(name string, args map[string]any) (map[string]any, error)
}

func runAct(ctx context.Context, env actEnv, goal string, maxSteps int, allowSend bool) (map[string]any, error) {
	var history []string
	var log []any
	for n := 1; n <= maxSteps; n++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		page, err := env.observe()
		if err != nil {
			return nil, err
		}
		prompt := "GOAL: " + goal + "\n\nSTEPS DONE SO FAR:\n" + strings.Join(history, "\n") + "\n\nTHE PAGE NOW:\n" + page + "\n\nNext step (one JSON object):"
		ans, err := env.ask(actSystem, prompt)
		if err != nil {
			return nil, err
		}
		st, err := parseAct(ans)
		if err != nil {
			return nil, err
		}
		entry := map[string]any{"step": n, "action": st.Action, "target": st.Target, "reason": st.Reason}
		switch st.Action {
		case "done":
			log = append(log, entry)
			return map[string]any{"done": true, "steps": log, "reason": st.Reason}, nil
		case "fail":
			log = append(log, entry)
			return map[string]any{"done": false, "steps": log, "reason": st.Reason}, nil
		case "click", "type", "upload", "press", "open", "wait":
		default:
			return nil, fmt.Errorf("the model asked for an unknown action %q", st.Action)
		}
		if !allowSend && (st.risky() || (st.Action == "press" && strings.EqualFold(st.Key, "Enter") && len(history) > 0 && strings.HasPrefix(history[len(history)-1], "type"))) {
			entry["blocked"] = "this step sends, posts, pays or deletes"
			log = append(log, entry)
			return map[string]any{"done": false, "needsApproval": entry, "steps": log, "reason": "stopped before a step that sends or changes something; call again with allowSend: true to let it, or do that step yourself"}, nil
		}
		var name string
		args := map[string]any{}
		switch st.Action {
		case "click":
			name, args["target"] = "browser_click", st.Target
		case "type":
			name, args["target"], args["text"] = "browser_type", st.Target, st.Text
		case "upload":
			if st.Path == "" || !strings.Contains(goal, st.Path) {
				return nil, fmt.Errorf("the model asked to upload %q, which the goal does not name: refused", st.Path)
			}
			name, args["path"], args["target"] = "browser_upload", st.Path, st.Target
		case "press":
			name, args["key"] = "browser_press", st.Key
		case "open":
			name, args["url"] = "browser_navigate", st.URL
		case "wait":
			name, args["seconds"] = "browser_wait", min(max(st.Seconds, 0.2), 10)
		}
		if _, err := env.do(name, args); err != nil {
			history = append(history, fmt.Sprintf("FAILED %s %s: %v", st.Action, st.Target, err))
			entry["error"] = err.Error()
		} else {
			history = append(history, fmt.Sprintf("%s %s %s", st.Action, st.Target, clip(st.Text, 40)))
		}
		log = append(log, entry)
	}
	return map[string]any{"done": false, "steps": log, "reason": fmt.Sprintf("stopped after %d steps without finishing", maxSteps)}, nil
}

func browserAct(d *Daemon, ctx context.Context, a map[string]any) (any, error) {
	goal := strings.TrimSpace(argStr(a, "goal"))
	if goal == "" {
		return nil, errors.New("goal is needed")
	}
	tab := a["tabId"]
	var err error
	if u := argStr(a, "url"); u != "" {
		if tab, err = d.recipeTab(ctx, u); err != nil {
			return nil, err
		}
	}
	if d != nil && d.goHub().DecisionReady() { // the decision model is the root: it chooses each step (hub/act.go); the loop below is the fallback for a daemon with only a chat model
		out, err := d.decisionAct(ctx, goal, d.browserEnv(ctx, tab), a)
		if err == nil {
			out["tabId"] = tab
		}
		return out, err
	}
	conf, err := loadLLM()
	if err != nil {
		return nil, errors.New("browser_act needs the decision model (Settings > Models): it chooses each step. (A chat model set in ZOD_DAEMON_LLM_URL is the fallback: " + err.Error() + ")")
	}
	env := actEnv{
		ask: func(system, user string) (string, error) { return conf.complete(ctx, system, user) },
		observe: func() (string, error) {
			args := map[string]any{"maxText": 1500.0, "maxElements": 50.0}
			if tab != nil {
				args["tabId"] = tab
			}
			raw, err := d.relay(ctx, "snapshot", args, 30*time.Second)
			if err != nil {
				return "", err
			}
			var v map[string]any
			_ = json.Unmarshal(raw, &v)
			var sb strings.Builder
			fmt.Fprintf(&sb, "address: %v\ntitle: %v\ntext: %v\ncontrols:\n", v["url"], v["title"], clip(fmt.Sprint(v["text"]), 1500))
			if els, ok := v["elements"].([]any); ok {
				for _, e := range els {
					if m, ok := e.(map[string]any); ok {
						fmt.Fprintf(&sb, "- %v %v \"%v\"\n", m["tag"], m["type"], firstNonNil(m["label"], m["placeholder"], m["text"]))
					}
				}
			}
			return sb.String(), nil
		},
		do: func(name string, args map[string]any) (map[string]any, error) {
			if tab != nil && takesTab(name) {
				args["tabId"] = tab
			}
			res := d.callTool(ctx, name, args)
			if res["isError"] == true {
				return nil, errors.New(clip(resultText(res), 200))
			}
			return map[string]any{}, nil
		},
	}
	out, err := runAct(ctx, env, goal, int(min(max(argNum(a, "maxSteps", 12), 1), 30)), argBool(a, "allowSend", false))
	if err == nil {
		out["tabId"] = tab
	}
	return out, err
}
