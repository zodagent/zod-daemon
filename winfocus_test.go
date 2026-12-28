package main

import (
	"context"
	"strings"
	"sync"
	"testing"
)

func syncOnce() sync.Once { return sync.Once{} }

// fakeWinDesk is a desktop that knows its windows, like Linux with the accessibility bus.
type fakeWinDesk struct {
	*fakeDesk
	wins    []winInfo
	grabbed string
}

func (f *fakeWinDesk) windows(context.Context) ([]winInfo, error) {
	out := make([]winInfo, len(f.wins))
	copy(out, f.wins)
	return out, nil
}
func (f *fakeWinDesk) findElement(_ context.Context, w winInfo, name, role string) (int, int, int, int, error) {
	if w.Title == "Open Files" && strings.EqualFold(name, "Open") {
		return 600, 400, 80, 30, nil
	}
	return 0, 0, 0, 0, context.DeadlineExceeded
}
func (f *fakeWinDesk) invoke(context.Context, winInfo, string, string) error { return errNoInvoke }
func (f *fakeWinDesk) grabFocus(_ context.Context, w winInfo) error {
	f.grabbed = w.ID
	for i := range f.wins {
		f.wins[i].Focused = f.wins[i].ID == w.ID
	}
	return nil
}

func withFakeWins(t *testing.T) (*Daemon, *fakeWinDesk) {
	t.Helper()
	d := localDaemon(t)
	f := &fakeWinDesk{fakeDesk: &fakeDesk{}, wins: []winInfo{
		{ID: "1", App: "claude-desktop", Title: "Claude", Role: "frame", Focused: true, W: 1000, H: 500},
		{ID: "2", App: "Google Chrome", Title: "Inbox - Gmail - Google Chrome", Role: "frame", X: 100, Y: 50, W: 800, H: 400},
		{ID: "3", App: "nautilus", Title: "Open Files", Role: "dialog", X: 600, Y: 400, W: 300, H: 200},
	}}
	oldNow := deskNow
	deskNow = func() (desktop, error) { return f, nil }
	deskOnce = syncOnce()
	pointerX, pointerY = -1, -1
	t.Cleanup(func() { deskNow, deskOnce = oldNow, syncOnce() })
	return d, f
}

func TestWindowGuardAndFocus(t *testing.T) {
	d, f := withFakeWins(t)
	r, e := call(t, d, "computer_windows", nil)
	if e != "" || len(r["windows"].([]any)) != 3 || r["focused"].(map[string]any)["app"] != "claude-desktop" {
		t.Fatalf("%v %s", r, e)
	}
	// with the focus elsewhere, a guarded input does nothing and names where the focus is
	_, e = call(t, d, "computer_type", map[string]any{"text": "x", "window": "Chrome"})
	if !strings.Contains(e, "the focus is on") || !strings.Contains(e, "Claude") || !strings.Contains(e, "nothing was sent") {
		t.Fatalf("%s", e)
	}
	if ops := f.take(); len(ops) != 0 {
		t.Fatalf("a refused input sends nothing: %v", ops)
	}
	// computer_focus brings the window forward, then the guarded input goes through, and says which window received it
	r, e = call(t, d, "computer_focus", map[string]any{"title": "gmail"})
	if e != "" || f.grabbed != "2" || r["focused"].(map[string]any)["app"] != "Google Chrome" {
		t.Fatalf("%v %s %s", r, e, f.grabbed)
	}
	r, e = call(t, d, "computer_type", map[string]any{"text": "x", "window": "gmail"})
	if e != "" || r["focused"].(map[string]any)["title"] != "Inbox - Gmail - Google Chrome" {
		t.Fatalf("%v %s", r, e)
	}
	if _, e = call(t, d, "computer_focus", map[string]any{"title": "nonesuch"}); !strings.Contains(e, "Open windows") {
		t.Fatalf("%s", e)
	}
	// a click by the name of a control in a named window: no coordinates given
	r, e = call(t, d, "computer_click", map[string]any{"name": "Open", "window": "Open Files"})
	if e == "" {
		t.Fatalf("the focus is on Chrome, not the dialog: %v", r)
	}
	f.grabFocus(context.Background(), f.wins[2])
	f.take()
	r, e = call(t, d, "computer_click", map[string]any{"name": "open", "window": "Open Files"})
	if e != "" || r["x"] != 640.0 || r["y"] != 415.0 {
		t.Fatalf("the centre of the control: %v %s", r, e)
	}
	if _, e = call(t, d, "computer_click", map[string]any{"name": "Cancel", "window": "Open Files"}); e == "" {
		t.Fatal("an unknown control is an error")
	}
	// a screenshot of one window
	r2 := d.callTool(context.Background(), "computer_screenshot", map[string]any{"window": "Gmail", "maxWidth": 400.0})
	if r2["isError"] == true {
		t.Fatal(resultText(r2))
	}
	if !strings.Contains(resultText(r2), `"region"`) || !strings.Contains(resultText(r2), "800") {
		t.Fatal(resultText(r2))
	}
}
