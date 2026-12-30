//go:build linux

package main

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/godbus/dbus/v5"
)

// Windows and controls through AT-SPI, the accessibility bus every GTK, Qt, Electron and Chrome window of a Linux desktop speaks. It is how the
// daemon knows which window has the focus (a Wayland desktop will not tell a program that any other way), where windows are, and where a control
// called "Open" is, without a picture.

type atspiRef struct {
	Bus  string
	Path dbus.ObjectPath
}

type ref3 = struct {
	Bus  string
	Path dbus.ObjectPath
}

const (
	atspiAccessible = "org.a11y.atspi.Accessible"
	atspiComponent  = "org.a11y.atspi.Component"
	atspiAction     = "org.a11y.atspi.Action"
	stateActive     = 1
	stateShowing    = 25
	stateVisible    = 30
)

func atspiBus() (*dbus.Conn, error) {
	sess, err := dbus.ConnectSessionBus()
	if err != nil {
		return nil, err
	}
	defer sess.Close()
	var addr string
	if err := sess.Object("org.a11y.Bus", "/org/a11y/bus").Call("org.a11y.Bus.GetAddress", 0).Store(&addr); err != nil {
		return nil, fmt.Errorf("the accessibility bus is not there: %v", err)
	}
	c, err := dbus.Dial(addr)
	if err != nil {
		return nil, err
	}
	if err := c.Auth(nil); err != nil {
		c.Close()
		return nil, err
	}
	if err := c.Hello(); err != nil {
		c.Close()
		return nil, err
	}
	return c, nil
}

type atspi struct {
	c   *dbus.Conn
	ctx context.Context
}

func (a *atspi) obj(r atspiRef) dbus.BusObject { return a.c.Object(r.Bus, r.Path) }

func (a *atspi) children(r atspiRef) []atspiRef {
	var out []ref3
	if err := a.obj(r).CallWithContext(a.ctx, atspiAccessible+".GetChildren", 0).Store(&out); err != nil {
		return nil
	}
	res := make([]atspiRef, len(out))
	for i, o := range out {
		res[i] = atspiRef{o.Bus, o.Path}
	}
	return res
}

func (a *atspi) name(r atspiRef) string {
	v, err := a.obj(r).GetProperty(atspiAccessible + ".Name")
	if err != nil {
		return ""
	}
	s, _ := v.Value().(string)
	return s
}

func (a *atspi) roleName(r atspiRef) string {
	var s string
	_ = a.obj(r).CallWithContext(a.ctx, atspiAccessible+".GetRoleName", 0).Store(&s)
	return s
}

func (a *atspi) state(r atspiRef) (set map[int]bool) {
	var words []uint32
	if err := a.obj(r).CallWithContext(a.ctx, atspiAccessible+".GetState", 0).Store(&words); err != nil {
		return nil
	}
	set = map[int]bool{}
	for w, v := range words {
		for bit := 0; bit < 32; bit++ {
			if v&(1<<bit) != 0 {
				set[w*32+bit] = true
			}
		}
	}
	return set
}

func (a *atspi) extents(r atspiRef) (x, y, w, h int32, ok bool) {
	var e struct{ X, Y, W, H int32 } // the answer is one structure (iiii)
	if err := a.obj(r).CallWithContext(a.ctx, atspiComponent+".GetExtents", 0, uint32(0)).Store(&e); err != nil {
		return 0, 0, 0, 0, false
	}
	return e.X, e.Y, e.W, e.H, true
}

// windows lists the top-level windows of every application.
func (a *atspi) windows() []winInfo {
	root := atspiRef{"org.a11y.atspi.Registry", "/org/a11y/atspi/accessible/root"}
	var out []winInfo
	for _, app := range a.children(root) {
		appName := a.name(app)
		for _, fr := range a.children(app) {
			role := a.roleName(fr)
			if role != "frame" && role != "dialog" && role != "window" && role != "file chooser" && role != "alert" {
				continue
			}
			title := a.name(fr)
			x, y, w, h, ok := a.extents(fr)
			st := a.state(fr)
			focused := st[stateActive]
			if !ok || (title == "" && !focused) || (title == "" && (w < 50 || h < 50)) {
				continue // pop-ups and ghost frames with no name
			}
			if appName == "gnome-shell" {
				continue
			}
			out = append(out, winInfo{ID: string(fr.Bus) + "|" + string(fr.Path), App: appName, Title: title, Role: role, Focused: focused,
				X: int(x), Y: int(y), W: int(w), H: int(h), ref: fr})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Focused && !out[j].Focused })
	return out
}

func (l *linuxDesk) atspiRun(ctx context.Context, f func(a *atspi) error) error {
	c, err := atspiBus()
	if err != nil {
		return fmt.Errorf("cannot read the window list: %v", err)
	}
	defer c.Close()
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return f(&atspi{c: c, ctx: cctx})
}

func (l *linuxDesk) windows(ctx context.Context) ([]winInfo, error) {
	var out []winInfo
	err := l.atspiRun(ctx, func(a *atspi) error { out = a.windows(); return nil })
	return out, err
}

// findElement looks in a window for a visible control with this name (exact first, then a part), and returns its box on the screen.
func (l *linuxDesk) findElement(ctx context.Context, win winInfo, name, role string) (x, y, w, h int, err error) {
	x, y, w, h, _, err = l.findRef(ctx, win, name, role, false)
	return
}

// invoke does the control's own default action (a button's press), with no coordinates: where a window is on a Wayland screen is not something its
// own program can say, so a position read from it cannot be trusted, but the action needs none.
func (l *linuxDesk) invoke(ctx context.Context, win winInfo, name, role string) error {
	_, _, _, _, did, err := l.findRef(ctx, win, name, role, true)
	if err != nil {
		return err
	}
	if !did {
		return errNoInvoke
	}
	return nil
}

func (l *linuxDesk) findRef(ctx context.Context, win winInfo, name, role string, act bool) (x, y, w, h int, did bool, err error) {
	want := strings.ToLower(strings.TrimSpace(name))
	found := func(a *atspi, r atspiRef) error {
		if act {
			var ok bool
			if e := a.obj(r).CallWithContext(a.ctx, atspiAction+".DoAction", 0, int32(0)).Store(&ok); e == nil && ok {
				did = true
			}
			return nil
		}
		bx, by, bw, bh, ok := a.extents(r)
		if !ok || bw <= 0 || bh <= 0 {
			return errors.New("the control has no box on the screen")
		}
		x, y, w, h = int(bx), int(by), int(bw), int(bh)
		return nil
	}
	err = l.atspiRun(ctx, func(a *atspi) error {
		type item struct {
			r     atspiRef
			depth int
		}
		queue := []item{{win.ref.(atspiRef), 0}}
		var partial *atspiRef
		for n := 0; len(queue) > 0 && n < 4000; n++ {
			it := queue[0]
			queue = queue[1:]
			if a.ctx.Err() != nil {
				break
			}
			if it.depth > 0 {
				st := a.state(it.r)
				if st != nil && !st[stateShowing] {
					continue // not on screen: neither is anything inside it
				}
				nm := strings.ToLower(strings.TrimSpace(a.name(it.r)))
				if nm != "" && (role == "" || strings.EqualFold(a.roleName(it.r), role)) {
					if nm == want {
						if found(a, it.r) == nil {
							partial = nil
							return nil
						}
					} else if partial == nil && strings.Contains(nm, want) {
						r := it.r
						partial = &r
					}
				}
			}
			if it.depth < 16 {
				for _, c := range a.children(it.r) {
					queue = append(queue, item{c, it.depth + 1})
				}
			}
		}
		if partial != nil && found(a, *partial) == nil {
			return nil
		}
		return fmt.Errorf("no visible control named %q in the window %q (its accessible names are what a person would read on it)", name, win.Title)
	})
	return
}

// grabFocus asks the window to take the focus. Some compositors do not obey a program that is not the focused one; the caller checks.
func (l *linuxDesk) grabFocus(ctx context.Context, win winInfo) error {
	return l.atspiRun(ctx, func(a *atspi) error {
		var ok bool
		if err := a.obj(win.ref.(atspiRef)).CallWithContext(a.ctx, atspiComponent+".GrabFocus", 0).Store(&ok); err != nil {
			return err
		}
		if !ok {
			return errors.New("the window did not take the focus when asked")
		}
		return nil
	})
}

// controls are the visible named controls of a window, in reading order (breadth first, so what is near the top comes first), at most 150.
func (l *linuxDesk) controls(ctx context.Context, win winInfo) ([]ctrlInfo, error) {
	var out []ctrlInfo
	err := l.atspiRun(ctx, func(a *atspi) error {
		type item struct {
			r     atspiRef
			depth int
		}
		queue := []item{{win.ref.(atspiRef), 0}}
		seen := map[string]bool{}
		for n := 0; len(queue) > 0 && n < 4000 && len(out) < 150; n++ {
			it := queue[0]
			queue = queue[1:]
			if a.ctx.Err() != nil {
				break
			}
			if it.depth > 0 {
				if st := a.state(it.r); st != nil && !st[stateShowing] {
					continue
				}
				role, nm := a.roleName(it.r), strings.TrimSpace(a.name(it.r))
				if nm != "" && !inertRoles[strings.ToLower(role)] && !seen[role+nm] {
					seen[role+nm] = true
					out = append(out, ctrlInfo{Role: role, Name: nm})
				}
			}
			if it.depth < 16 {
				for _, c := range a.children(it.r) {
					queue = append(queue, item{c, it.depth + 1})
				}
			}
		}
		return nil
	})
	return out, err
}

// inertRoles are what a window is made of but a person does not press: containers, text that only labels, pictures.
var inertRoles = map[string]bool{"frame": true, "panel": true, "filler": true, "scroll pane": true, "viewport": true, "separator": true, "window": true, "dialog": true, "application": true,
	"section": true, "redundant object": true, "header": true, "tool bar": true, "menu bar": true, "status bar": true, "image": true, "label": true, "static": true, "heading": true,
	"paragraph": true, "document frame": true, "document web": true, "unknown": true, "list": true, "tree": true, "table": true, "icon": true, "canvas": true, "tooltip": true}
