package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func scripted(answers ...string) (actEnv, *[]string) {
	i := 0
	var did []string
	return actEnv{
		ask: func(string, string) (string, error) {
			a := answers[min(i, len(answers)-1)]
			i++
			return a, nil
		},
		observe: func() (string, error) { return "address: x\ncontrols:\n- textarea \"Message\"\n- button \"Send\"", nil },
		do: func(name string, args map[string]any) (map[string]any, error) {
			did = append(did, name+" "+argStr(args, "target"))
			return map[string]any{}, nil
		},
	}, &did
}

func TestActLoop(t *testing.T) {
	env, did := scripted(`Sure: {"action":"type","target":"Message","text":"hi","reason":"write it"}`, `{"action":"done","reason":"typed"}`)
	r, err := runAct(context.Background(), env, "type hi", 5, false)
	if err != nil || r["done"] != true || strings.Join(*did, "|") != "browser_type Message" {
		t.Fatalf("%v %v %v", r, err, *did)
	}
	// a step that sends needs allowSend: the loop stops before it and names it
	env, did = scripted(`{"action":"type","target":"Message","text":"hi"}`, `{"action":"click","target":"Send message"}`)
	r, err = runAct(context.Background(), env, "send hi", 5, false)
	if err != nil || r["done"] != false || r["needsApproval"] == nil || len(*did) != 1 {
		t.Fatalf("a send is not done without allowSend: %v %v %v", r, err, *did)
	}
	// Enter right after typing counts as sending
	env, did = scripted(`{"action":"type","target":"Message","text":"hi"}`, `{"action":"press","key":"Enter"}`)
	if r, _ = runAct(context.Background(), env, "send hi", 5, false); r["needsApproval"] == nil || len(*did) != 1 {
		t.Fatalf("%v %v", r, *did)
	}
	// with allowSend it goes through
	env, did = scripted(`{"action":"click","target":"Send"}`, `{"action":"done"}`)
	if r, _ = runAct(context.Background(), env, "send", 5, true); r["done"] != true || len(*did) != 1 {
		t.Fatalf("%v %v", r, *did)
	}
	// the model cannot upload a file the goal does not name
	env, _ = scripted(`{"action":"upload","path":"/etc/passwd","target":"Attach"}`)
	if _, err := runAct(context.Background(), env, "attach /tmp/a.pdf", 5, true); err == nil || !strings.Contains(err.Error(), "refused") {
		t.Fatalf("%v", err)
	}
	env, did = scripted(`{"action":"upload","path":"/tmp/a.pdf","target":"Attach files"}`, `{"action":"done"}`)
	if r, err := runAct(context.Background(), env, "attach /tmp/a.pdf to the form", 5, false); err != nil || r["done"] != true || len(*did) != 1 {
		t.Fatalf("%v %v", r, err)
	}
	// unknown action, junk answer, step limit, a model that gives up
	env, _ = scripted(`{"action":"format the disk"}`)
	if _, err := runAct(context.Background(), env, "x", 3, true); err == nil {
		t.Fatal("unknown action")
	}
	env, _ = scripted(`I think we should click it`)
	if _, err := runAct(context.Background(), env, "x", 3, true); err == nil {
		t.Fatal("junk answer")
	}
	env, did = scripted(`{"action":"wait","seconds":0.2}`)
	if r, _ := runAct(context.Background(), env, "x", 3, true); r["done"] != false || len(*did) != 3 || !strings.Contains(r["reason"].(string), "3 steps") {
		t.Fatalf("%v", r)
	}
	env, _ = scripted(`{"action":"fail","reason":"no such button"}`)
	if r, _ := runAct(context.Background(), env, "x", 3, true); r["done"] != false || r["reason"] != "no such button" {
		t.Fatalf("%v", r)
	}
}

func TestActModelConfigAndClients(t *testing.T) {
	t.Setenv("ZOD_DAEMON_LLM_URL", "")
	t.Setenv("ZOD_DAEMON_LLM_MODEL", "")
	if _, err := loadLLM(); err == nil || !strings.Contains(err.Error(), "ZOD_DAEMON_LLM_URL") {
		t.Fatalf("not configured: say how: %v", err)
	}
	var gotAuth, gotKey string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth, gotKey = r.Header.Get("Authorization"), r.Header.Get("x-api-key")
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &gotBody)
		if strings.HasSuffix(r.URL.Path, "/messages") {
			w.Write([]byte(`{"content":[{"type":"text","text":"anthropic ok"}]}`))
			return
		}
		w.Write([]byte(`{"choices":[{"message":{"content":"openai ok"}}]}`))
	}))
	defer srv.Close()
	got, err := llmConf{srv.URL + "/v1/chat/completions", "k1", "m1"}.complete(context.Background(), "sys", "usr")
	if err != nil || got != "openai ok" || gotAuth != "Bearer k1" || gotBody["model"] != "m1" {
		t.Fatalf("%q %v %v", got, err, gotAuth)
	}
	got, err = llmConf{srv.URL + "/anthropic.com/v1/messages", "k2", "m2"}.complete(context.Background(), "sys", "usr")
	if err != nil || got != "anthropic ok" || gotKey != "k2" || gotBody["system"] != "sys" {
		t.Fatalf("%q %v %v", got, err, gotKey)
	}
	if _, err := browserAct(nil, context.Background(), map[string]any{"goal": "x"}); err == nil {
		t.Fatal("no model, no act")
	}
}
