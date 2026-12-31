package main

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
)

// The step API as MCP tools (hubhost.go). An MCP client such as Claude Code gives Zod a task; Zod's decision models choose every step that needs no words, and the client's own model
// is asked only for the words: the reply, the arguments of a call the decision model could not read off the request, a step the decision model was unsure of, a plan. The ask comes back
// as the answer of the tool call, and the client answers it with the next call: one round trip per ask. The caller is the client's MCP session, taken from the connection by this daemon;
// a run belongs to the session that started it.

const hubStartDesc = "Give Zod a task and let it run the steps. Zod's decision models pick each step (which tool, with what arguments) and run it on this computer; YOU only write words, when asked. " +
	"Returns {run, state}: state \"ask\" holds an ask {id, kind, instruction, request, ask, steps?, tools?} that you answer with zod_next (kind reply: write the reply, text; args or step: call one of tools; call: run the tool yourself and give its result; plan: the JSON asked for); " +
	"\"done\" holds the reply and what was done; \"running\" means call zod_next again. tools: tools you own ({name, description, parameters}); Zod may choose one and hands the call back to you as an ask of kind call. " +
	"Use it for work that is several steps of this computer's tools; for a single tool call, call the tool."
const hubNextDesc = "Answer the ask that zod_start (or the last zod_next) returned, and get the next ask or the end. answer = {id, text?, calls?: [{name, arguments}], result?}: text for words, calls for a tool call you chose, result for a call you ran yourself. With no answer it waits for the run's next ask (state running)."
const hubStopDesc = "Stop a run of zod_start."
const hubListenDesc = "Listen to Zod: while you call this in a loop, the model's part of the person's own Zod chats is answered by you instead of by their configured model (the words, the arguments the decision model could not read). Returns {state:\"ask\", ask:{id, run, kind, instruction, request, ...}} to answer by calling zod_listen again with answer:{id, text? | calls:[{name, arguments}]}, or {state:\"idle\"} (call again). stop:true ends it, and their own model answers again. Use it only when the person told you to listen (prompt listen-to-zod)."

const hubRouteDesc = "Call any route of Zod's own hub, as the person's window does: chats (/api/chat...), settings (/api/settings/patch, /api/state), wallpaper and theme, library, relays (/api/relays), approvals, files (/api/files/...). Whatever the person can do in Zod you can do here. method GET or POST, path such as /api/unified, optional search (\"?a=b\") and body (a JSON string). Returns {status, json|text}. Your session and client name are on the call."

// hubRoute lets a third-party agent use the hub's routes: everything the person's own window can do.
func hubRoute(d *Daemon, ctx context.Context, args map[string]any) (any, error) {
	who, err := hubSession(ctx)
	if err != nil {
		return nil, err
	}
	str := func(k string) string { s, _ := args[k].(string); return s }
	body := str("body")
	if body == "" {
		if o, ok := args["json"]; ok {
			b, _ := json.Marshal(o)
			body = string(b)
		}
	}
	rep, err := d.hubCall(ctx, map[string]any{"caller": who, "method": str("method"), "path": str("path"), "search": str("search"), "body": body})
	if err != nil {
		return nil, err
	}
	var j any
	_ = json.Unmarshal(rep.JSON, &j)
	return map[string]any{"status": rep.Status, "json": j, "text": rep.Text}, nil
}

func hubSession(ctx context.Context) (map[string]any, error) {
	c := callerOf(ctx)
	if c.name == labelApp {
		return nil, errors.New("the Zod app uses the hub through its own window, not through this tool")
	}
	return map[string]any{"kind": "mcp", "session": c.session, "client": c.name}, nil
}

func hubStep(step string) func(d *Daemon, ctx context.Context, args map[string]any) (any, error) {
	return func(d *Daemon, ctx context.Context, args map[string]any) (any, error) {
		who, err := hubSession(ctx)
		if err != nil {
			return nil, err
		}
		body := map[string]any{}
		for _, k := range []string{"task", "tools", "run", "answer", "stop"} { // only these: nothing else of what a client sends goes on
			if v, ok := args[k]; ok {
				body[k] = v
			}
		}
		rep, err := d.hubCall(ctx, map[string]any{"op": "step", "step": step, "caller": who, "body": body})
		if err != nil {
			return nil, err
		}
		var out map[string]any
		if json.Unmarshal(rep.JSON, &out) != nil {
			return nil, errors.New("the Zod hub gave an answer that could not be read")
		}
		if pics := takePictures(out); len(pics) > 0 { // what a step showed (a screenshot) comes as pictures, not as text the model cannot read
			return batchResult{Text: out, Images: pics}, nil
		}
		return out, nil
	}
}

func objectSchema(props map[string]any, required ...string) map[string]any {
	s := map[string]any{"type": "object", "properties": props}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

func init() {
	str := func(d string) map[string]any { return map[string]any{"type": "string", "description": d} }
	localTools = append(localTools,
		tool{Name: "zod_start", Group: "hub", Desc: hubStartDesc, Local: hubStep("start")},
		tool{Name: "zod_next", Group: "hub", Desc: hubNextDesc, Local: hubStep("next")},
		tool{Name: "zod_stop", Group: "hub", Desc: hubStopDesc, Local: hubStep("stop")},
		tool{Name: "zod_listen", Group: "hub", Desc: hubListenDesc, Local: hubStep("listen")},
		tool{Name: "zod_hub", Group: "hub", Desc: hubRouteDesc, Local: hubRoute},
	)
	toolSchemas["zod_start"] = objectSchema(map[string]any{
		"task":  str("What to do, in the person's words."),
		"tools": map[string]any{"type": "array", "description": "Tools you own that Zod may choose: {name, description, parameters (JSON schema)}.", "items": map[string]any{"type": "object"}},
	}, "task")
	toolSchemas["zod_next"] = objectSchema(map[string]any{
		"run": str("The run id."),
		"answer": map[string]any{"type": "object", "description": "Your answer to the ask: {id, text?, calls?: [{name, arguments}], result?}.", "properties": map[string]any{
			"id": str("The ask's id."), "text": str("Words."), "result": str("The result of a call you ran."),
			"calls": map[string]any{"type": "array", "items": map[string]any{"type": "object"}},
		}},
	}, "run")
	toolSchemas["zod_listen"] = objectSchema(map[string]any{
		"answer": map[string]any{"type": "object", "description": "Your answer to the ask that is out: {id, text?, calls?: [{name, arguments}]}.", "properties": map[string]any{
			"id": str("The ask's id."), "text": str("Words."),
			"calls": map[string]any{"type": "array", "items": map[string]any{"type": "object"}},
		}},
		"stop": map[string]any{"type": "boolean", "description": "Stop listening."},
	})
	toolSchemas["zod_hub"] = objectSchema(map[string]any{
		"method": str("GET or POST."),
		"path":   str("The route, such as /api/unified."),
		"search": str("The query string with its ?, if any."),
		"body":   str("The request body as a JSON string."),
		"json":   map[string]any{"type": "object", "description": "Or the body as an object."},
	}, "path")
	toolSchemas["zod_stop"] = objectSchema(map[string]any{"run": str("The run id.")}, "run")
}

// takePictures removes the pictures an ask carries (data addresses: ask.images) from the answer and returns them as MCP image contents.
func takePictures(out map[string]any) []any {
	ask, ok := out["ask"].(map[string]any)
	if !ok {
		return nil
	}
	list, _ := ask["images"].([]any)
	delete(ask, "images")
	var pics []any
	for _, v := range list {
		s, _ := v.(string)
		head, data, found := strings.Cut(s, ",")
		if !found || !strings.HasPrefix(head, "data:image/") || !strings.HasSuffix(head, ";base64") {
			continue
		}
		mime := strings.TrimSuffix(strings.TrimPrefix(head, "data:"), ";base64")
		pics = append(pics, map[string]any{"type": "image", "data": data, "mimeType": mime})
	}
	return pics
}
