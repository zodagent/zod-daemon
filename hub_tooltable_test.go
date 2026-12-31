package main

import (
	"encoding/json"
	"os"
	"testing"
)

// The hub's tests choose among the daemon's real tools: hub/testdata/tools.json is that table. ZOD_WRITE_TOOLS=1 writes it again after a tool changed.
func TestHubToolTableIsCurrent(t *testing.T) {
	type def struct {
		Name        string
		Description string
		Parameters  map[string]any
	}
	var l []def
	for _, x := range allTools() {
		if x.Group != "hub" {
			l = append(l, def{x.Name, x.Desc, toolSchema(x)})
		}
	}
	b, _ := json.MarshalIndent(l, "", " ")
	const file = "hub/testdata/tools.json"
	if os.Getenv("ZOD_WRITE_TOOLS") != "" {
		if err := os.WriteFile(file, append(b, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	have, _ := os.ReadFile(file)
	var was []def
	_ = json.Unmarshal(have, &was)
	names := map[string]bool{}
	for _, x := range was {
		names[x.Name] = true
	}
	for _, x := range l {
		if !names[x.Name] {
			t.Errorf("%s is not in %s: run ZOD_WRITE_TOOLS=1 go test -run HubToolTable .", x.Name, file)
		}
	}
}
