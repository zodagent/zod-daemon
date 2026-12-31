package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
)

// TestHelperMCP is not a test: run with GO_WANT_MCP_HELPER=1 it is a tiny MCP server on stdin/stdout (one tool, "echo").
func TestHelperMCP(t *testing.T) {
	if os.Getenv("GO_WANT_MCP_HELPER") != "1" {
		return
	}
	sc := bufio.NewScanner(os.Stdin)
	for sc.Scan() {
		var m struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params struct {
				Name string         `json:"name"`
				Args map[string]any `json:"arguments"`
			} `json:"params"`
		}
		if json.Unmarshal(sc.Bytes(), &m) != nil || len(m.ID) == 0 {
			continue
		}
		var res any
		switch m.Method {
		case "initialize":
			res = map[string]any{"protocolVersion": "2025-03-26", "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]any{"name": "helper"}}
		case "tools/list":
			res = map[string]any{"tools": []any{map[string]any{"name": "echo", "description": "Echo a word", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{"word": map[string]any{"type": "string"}}}}}}
		case "tools/call":
			res = map[string]any{"content": []any{map[string]any{"type": "text", "text": fmt.Sprint("echo: ", m.Params.Args["word"])}}}
		}
		b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": json.RawMessage(m.ID), "result": res})
		fmt.Println(string(b))
	}
	os.Exit(0)
}

func TestConnectorsStartListCallAndStop(t *testing.T) {
	d, srv := testDaemon(t)
	tok := "admin-token-admin-token-admin-token"
	_, cat := do(t, "GET", srv.URL+"/api/daemon/connectors", tok, "", "")
	if len(cat["catalog"].([]any)) == 0 {
		t.Fatal("the catalog is empty")
	}
	t.Setenv("GO_WANT_MCP_HELPER", "1")
	exe, _ := os.Executable()
	body := fmt.Sprintf(`{"id":"echoer","name":"Echoer","command":%q,"args":["-test.run=TestHelperMCP"]}`, exe)
	if _, r := do(t, "POST", srv.URL+"/api/daemon/connectors/connect", tok, "", body); r["ok"] != true {
		t.Fatalf("connect: %v", r)
	}
	_, list := do(t, "GET", srv.URL+"/api/daemon/connectors", tok, "", "")
	s := list["servers"].([]any)[0].(map[string]any)
	if s["status"] != "connected" || len(s["tools"].([]any)) != 1 {
		t.Fatalf("server row: %v", s)
	}
	tl := mcp(t, srv, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	if !strings.Contains(fmt.Sprint(tl), "echoer__echo") {
		t.Fatalf("the connector's tool is not offered: %v", tl)
	}
	out := mcp(t, srv, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"echoer__echo","arguments":{"word":"hi"}}}`)
	if !strings.Contains(fmt.Sprint(out), "echo: hi") {
		t.Fatalf("call: %v", out)
	}
	// stopped: gone from the list, and a call says so
	do(t, "POST", srv.URL+"/api/daemon/connectors/disconnect", tok, "", `{"id":"echoer"}`)
	if tl := mcp(t, srv, `{"jsonrpc":"2.0","id":3,"method":"tools/list"}`); strings.Contains(fmt.Sprint(tl), "echoer__echo") {
		t.Fatal("a stopped connector still offers tools")
	}
	// switched off it is still known by name (never its command or keys), and remove forgets it
	_, list = do(t, "GET", srv.URL+"/api/daemon/connectors", tok, "", "")
	if k := list["known"].([]any); len(k) != 1 || len(k[0].(map[string]any)) != 2 || k[0].(map[string]any)["name"] != "Echoer" {
		t.Fatalf("known: %v", list["known"])
	}
	do(t, "POST", srv.URL+"/api/daemon/connectors/remove", tok, "", `{"id":"echoer"}`)
	if _, list = do(t, "GET", srv.URL+"/api/daemon/connectors", tok, "", ""); len(list["known"].([]any)) != 0 {
		t.Fatalf("still known: %v", list["known"])
	}
	d.stopConnectors()
}

func TestConnectorNeedsShellAccessAndAnInstalledCommand(t *testing.T) {
	d, srv := testDaemon(t)
	tok := "admin-token-admin-token-admin-token"
	_, r := do(t, "POST", srv.URL+"/api/daemon/connectors/connect", tok, "", `{"id":"x","command":"definitely-not-installed-zz","args":[]}`)
	if r["ok"] != false || !strings.Contains(fmt.Sprint(r["error"]), "not installed") {
		t.Fatalf("missing command: %v", r)
	}
	d.exposed = true // beyond this computer, shell access is off by default
	_, r = do(t, "POST", srv.URL+"/api/daemon/connectors/connect", tok, "", `{"id":"memory"}`)
	if r["ok"] != false || !strings.Contains(fmt.Sprint(r["error"]), "shell access") {
		t.Fatalf("exposed: %v", r)
	}
}
