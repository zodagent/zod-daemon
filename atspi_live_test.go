//go:build linux

package main

import (
	"context"
	"os"
	"testing"
)

// ZOD_LIVE_ATSPI=1 go test -run TestAtspiLive -v : lists this desktop's windows through the accessibility bus.
func TestAtspiLive(t *testing.T) {
	if os.Getenv("ZOD_LIVE_ATSPI") == "" {
		t.Skip("set ZOD_LIVE_ATSPI=1 to try the accessibility bus of this desktop")
	}
	l := &linuxDesk{}
	c, err := atspiBus()
	if err != nil {
		t.Fatal("bus:", err)
	}
	defer c.Close()
	a := &atspi{c: c, ctx: context.Background()}
	root := atspiRef{"org.a11y.atspi.Registry", "/org/a11y/atspi/accessible/root"}
	kids := a.children(root)
	t.Logf("apps: %d", len(kids))
	for _, k := range kids {
		t.Logf("app %v name=%q children=%d", k, a.name(k), len(a.children(k)))
		for _, f := range a.children(k) {
			x, y, w, h, ok := a.extents(f)
			t.Logf("   child %v role=%q name=%q ext=%d,%d,%d,%d ok=%v state=%v", f, a.roleName(f), a.name(f), x, y, w, h, ok, a.state(f)[stateActive])
		}
	}
	ws, err := l.windows(context.Background())
	t.Logf("windows: %v %v", ws, err)
}
