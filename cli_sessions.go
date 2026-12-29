package main

import (
	"fmt"
	"time"
)

// zod-daemon sessions [list|clear]: what the MCP clients did (sessions.go) and what the cost-saving layer spared them (savings.go), from the running daemon.
func cliSessions(a []string) error {
	sub := "list"
	if len(a) > 0 {
		sub = a[0]
	}
	switch sub {
	case "list":
		out, err := api("GET", "/api/daemon/sessions", nil)
		if err != nil {
			return err
		}
		list, _ := out["sessions"].([]any)
		if out["recording"] == false {
			fmt.Println("recording is off (zod-daemon access sessions on)")
		}
		if len(list) == 0 {
			fmt.Println("no MCP session yet")
		}
		for _, x := range list {
			s, _ := x.(map[string]any)
			last := time.UnixMilli(int64(num(s["last"]))).Format("2006-01-02 15:04")
			fmt.Printf("%-18s %-24s %4.0f calls %3.0f failed  spared %s  %s\n", s["id"], s["title"], num(s["calls"]), num(s["failed"]), kb(num(s["savedBytes"])), last)
		}
		if sv, err := api("GET", "/api/daemon/savings", nil); err == nil {
			if t, _ := sv["totals"].(map[string]any); t != nil {
				fmt.Printf("\nin all: %.0f calls, %s answered, %s given (%.1f%% spared), %.0f files not sent again, %.0f web requests replayed\n", num(t["calls"]), kb(num(t["rawBytes"])), kb(num(t["sentBytes"])), num(t["percent"]), num(t["unchanged"]), num(t["replayed"]))
			}
		}
		return nil
	case "clear":
		out, err := api("POST", "/api/daemon/sessions/clear", nil)
		if err != nil {
			return err
		}
		fmt.Printf("removed %.0f sessions\n", num(out["removed"]))
		return nil
	}
	return fmt.Errorf("usage: zod-daemon sessions [list|clear]")
}

func num(v any) float64 { f, _ := v.(float64); return f }

func kb(n float64) string {
	if n < 1024 {
		return fmt.Sprintf("%.0f B", n)
	}
	return fmt.Sprintf("%.1f KB", n/1024)
}
