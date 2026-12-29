package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/zodagent/zod-daemon/observe"
)

func observedDaemon(t *testing.T) *Daemon {
	t.Helper()
	t.Setenv("ZOD_DAEMON_DIR", t.TempDir())
	return newDaemon("admin-token-admin-token-admin-token", func(string, ...any) {})
}

// A tool of a group, and a browser tool that needs the extension (so it fails when none is connected).
func toolOfGroup(t *testing.T, group string) string {
	t.Helper()
	for _, x := range allTools() {
		if x.Group == group {
			return x.Name
		}
	}
	t.Fatalf("no tool in the group %q", group)
	return ""
}

func relayedBrowserTool(t *testing.T) string {
	t.Helper()
	for _, x := range allTools() {
		if x.Group == "browser" && x.Cmd != "" && x.Cmd != "screenshot" {
			return x.Name
		}
	}
	t.Fatal("no browser tool that goes to the extension")
	return ""
}

// The note kept of a refusal is read from the words the daemon shows the person: this runs the real refusals and checks what is recorded for each.
func TestCallToolNotesHowEachCallCameOut(t *testing.T) {
	d := observedDaemon(t)
	ctx := context.Background()
	want := func(step string, o observe.Outcome, why observe.Why) {
		t.Helper()
		s := d.observed.Snapshot()
		if s.Last != o || s.LastWhy != why {
			t.Fatalf("%s: recorded %q/%q, want %q/%q (%+v)", step, s.Last, s.LastWhy, o, why, s)
		}
	}

	d.callTool(ctx, "browser_status", nil) // answers even with no extension
	want("a call that answers", observe.OK, observe.WhyNone)

	d.callTool(ctx, relayedBrowserTool(t), map[string]any{}) // no extension is connected
	want("a tool that fails", observe.Failed, observe.WhyNone)

	d.callTool(ctx, "no_such_tool_at_all", nil)
	want("an unknown tool", observe.Refused, observe.WhyUnknownTool)

	t.Setenv("ZOD_DAEMON_FILES", "off")
	d.callTool(ctx, toolOfGroup(t, "files"), nil)
	want("a switched-off group", observe.Refused, observe.WhyGroupOff)

	d.paused.Store(true)
	d.callTool(ctx, "browser_status", nil)
	want("a paused daemon", observe.Refused, observe.WhyPaused)

	s := d.observed.Snapshot()
	if s.Total != 5 || s.OK != 1 || s.Errors != 1 || s.Refused != 3 || s.ConsecutiveFailed != 4 {
		t.Fatalf("totals after five calls: %+v", s)
	}
	if s.FailRate != 0.8 {
		t.Fatalf("four of five failed: %+v", s)
	}
}

func TestOutcomeOfAnythingElseThatIsAnErrorIsAFailure(t *testing.T) {
	for _, res := range []map[string]any{
		textOut(map[string]any{"error": "the page did not load"}, true),
		textOut("plain text, not JSON", true),
		{"isError": true}, // no content at all
		{"isError": true, "content": []any{}},
	} {
		if o, why := outcomeOf(res); o != observe.Failed || why != observe.WhyNone {
			t.Errorf("%v is %q/%q, want a failure", res, o, why)
		}
	}
	if o, _ := outcomeOf(textOut(map[string]any{"ok": true}, false)); o != observe.OK {
		t.Errorf("an answer without an error is not ok: %q", o)
	}
}

// The numbers reach the admin status, and only as numbers: the call's arguments and answer are not in them.
func TestStatusShowsTheNumbersButNotTheCall(t *testing.T) {
	d := observedDaemon(t)
	d.callTool(context.Background(), "browser_status", map[string]any{"secret": "do-not-record-this"})
	b, err := json.Marshal(d.status())
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Observed observe.Snapshot `json:"observed"`
	}
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if got.Observed.Total != 1 || got.Observed.OK != 1 || got.Observed.Last != observe.OK {
		t.Fatalf("status.observed: %+v", got.Observed)
	}
	if strings.Contains(string(b), "do-not-record-this") {
		t.Fatal("an argument of a call is in the status")
	}
}

// A routine that has to wait for a slot is backlog while it waits; one that finds a slot free is not.
func TestAcquireSlotCountsOnlyWhatWaits(t *testing.T) {
	d := observedDaemon(t)
	drain := func() {
		for len(slots) > 0 {
			<-slots
		}
	}
	drain()
	t.Cleanup(drain)

	if !d.acquireSlot(context.Background()) {
		t.Fatal("a free slot was not given")
	}
	if s := d.observed.Snapshot(); s.Waiting != 0 || s.PeakWaiting != 0 {
		t.Fatalf("a free slot counted as backlog: %+v", s)
	}
	drain()
	for range maxParallel {
		slots <- struct{}{}
	}

	ctx, cancel := context.WithCancel(context.Background())
	got := make(chan bool, 2)
	for range 2 {
		go func() { got <- d.acquireSlot(ctx) }()
	}
	deadline := time.Now().Add(5 * time.Second)
	for d.observed.Snapshot().Waiting != 2 {
		if time.Now().After(deadline) {
			t.Fatalf("two routines should be waiting: %+v", d.observed.Snapshot())
		}
		time.Sleep(5 * time.Millisecond)
	}
	if s := d.observed.Snapshot(); s.PeakWaiting != 2 {
		t.Fatalf("peak: %+v", s)
	}

	cancel() // they give up: no slot, and no longer backlog
	for range 2 {
		select {
		case ok := <-got:
			if ok {
				t.Fatal("a cancelled wait got a slot")
			}
		case <-time.After(5 * time.Second):
			t.Fatal("a cancelled wait did not return")
		}
	}
	if s := d.observed.Snapshot(); s.Waiting != 0 || s.PeakWaiting != 2 {
		t.Fatalf("after they gave up: %+v", s)
	}

	<-slots // one slot frees up: a waiter gets it
	if !d.acquireSlot(context.Background()) {
		t.Fatal("a slot that was freed was not given")
	}
}
