package main

import (
	"context"
	"errors"
	"fmt"
	"image"
	"strings"
	"time"
)

// Which window has the focus, where the windows are, and controls by name. The platform tells through `windower` (Linux: AT-SPI, the accessibility
// bus; where it cannot, the tools say so instead of guessing).

type winInfo struct {
	ID, App, Title, Role string
	Focused              bool
	X, Y, W, H           int
	ref                  any // the platform's handle
}

func (w winInfo) public() map[string]any {
	return map[string]any{"id": w.ID, "app": w.App, "title": w.Title, "role": w.Role, "focused": w.Focused, "x": w.X, "y": w.Y, "w": w.W, "h": w.H}
}

type windower interface {
	windows(ctx context.Context) ([]winInfo, error)
	findElement(ctx context.Context, win winInfo, name, role string) (x, y, w, h int, err error)
	grabFocus(ctx context.Context, win winInfo) error
	// invoke does a control's default action by its name, with no coordinates (errNoInvoke: this platform or control cannot)
	invoke(ctx context.Context, win winInfo, name, role string) error
}

var errNoInvoke = errors.New("no action to invoke")

func init() {
	localTools = append(localTools,
		tool{Name: "computer_windows", Group: "computer", Spec: "", Desc: "The windows on the screen: id, app, title, focused, position and size. The focused one is where keys and typing go. (Where the desktop does not say, you are told, not guessed.)", Local: computerWindows},
		tool{Name: "computer_focus", Group: "computer", Spec: "title:s? app:s? id:s?", Desc: "Bring a window to the front and give it the focus: by part of its title, its app name, or its id from computer_windows. Says which window really has the focus afterwards.", Local: computerFocus},
	)
}

func windowsOf(d desktop, ctx context.Context) ([]winInfo, error) {
	w, ok := d.(windower)
	if !ok {
		return nil, errors.New("this computer cannot tell which windows are open (no accessibility bus): use computer_screenshot to see the screen")
	}
	return w.windows(ctx)
}

func focusedOf(ws []winInfo) *winInfo {
	for i := range ws {
		if ws[i].Focused {
			return &ws[i]
		}
	}
	return nil
}

func matchWindow(w winInfo, q string) bool {
	q = strings.ToLower(strings.TrimSpace(q))
	return q != "" && (strings.Contains(strings.ToLower(w.Title), q) || strings.Contains(strings.ToLower(w.App), q))
}

func describe(w *winInfo) any {
	if w == nil {
		return nil
	}
	return map[string]any{"app": w.App, "title": w.Title}
}

func computerWindows(_ *Daemon, ctx context.Context, _ map[string]any) (any, error) {
	return withDesk(ctx, func(d desktop) (any, error) {
		ws, err := windowsOf(d, ctx)
		if err != nil {
			return nil, err
		}
		list := make([]any, len(ws))
		for i, w := range ws {
			list[i] = w.public()
		}
		return map[string]any{"windows": list, "focused": describe(focusedOf(ws))}, nil
	})
}

// guardWindow refuses an input when the focus is not on the window the caller named.
func guardWindow(ctx context.Context, d desktop, want string) (*winInfo, error) {
	ws, err := windowsOf(d, ctx)
	if err != nil {
		if want != "" {
			return nil, fmt.Errorf("window %q was asked for, but %v", want, err)
		}
		return nil, nil
	}
	f := focusedOf(ws)
	if want == "" {
		return f, nil
	}
	if f == nil {
		return nil, fmt.Errorf("window %q was asked for, but no window reports having the focus: use computer_focus first", want)
	}
	if !matchWindow(*f, want) {
		return f, fmt.Errorf("the focus is on %q (%s), not on %q: nothing was sent. computer_focus {title: %q} first", f.Title, f.App, want, want)
	}
	return f, nil
}

// withInput runs an input tool: it checks the window guard, notes which window had the focus, and says so in the answer.
func withInput(ctx context.Context, a map[string]any, f func(d desktop) (any, error)) (any, error) {
	return withDesk(ctx, func(d desktop) (any, error) {
		want, _ := a["window"].(string)
		fw, err := guardWindow(ctx, d, want)
		if err != nil {
			return nil, err
		}
		out, err := f(d)
		if err == nil {
			if m, ok := out.(map[string]any); ok && fw != nil {
				m["focused"] = describe(fw)
			}
		}
		return out, err
	})
}

func computerFocus(_ *Daemon, ctx context.Context, a map[string]any) (any, error) {
	q := argStr(a, "title")
	if q == "" {
		q = argStr(a, "app")
	}
	id := argStr(a, "id")
	if q == "" && id == "" {
		return nil, errors.New("title, app or id is needed")
	}
	return withDesk(ctx, func(d desktop) (any, error) {
		w, ok := d.(windower)
		if !ok {
			return nil, errors.New("this computer cannot focus a window by name: click it instead")
		}
		ws, err := w.windows(ctx)
		if err != nil {
			return nil, err
		}
		var target *winInfo
		for i := range ws {
			if (id != "" && ws[i].ID == id) || (id == "" && matchWindow(ws[i], q)) {
				target = &ws[i]
				break
			}
		}
		if target == nil {
			var titles []string
			for _, x := range ws {
				titles = append(titles, x.App+": "+x.Title)
			}
			return nil, fmt.Errorf("no window matches %q. Open windows: %s", q+id, strings.Join(titles, "; "))
		}
		if target.Focused {
			return map[string]any{"focused": describe(target), "method": "already"}, nil
		}
		method := "accessibility"
		if err := w.grabFocus(ctx, *target); err != nil || !waitFocused(ctx, w, target.ID, 900*time.Millisecond) {
			// the desktop did not obey: cycle with Alt+Tab, holding Alt (a quick tap does nothing on GNOME), until it is in front
			method = "alt+tab"
			if err := cycleTo(ctx, d, w, target.ID); err != nil {
				cur, _ := w.windows(ctx)
				return nil, fmt.Errorf("could not bring %q to the front (%v); the focus is on %v", target.Title, err, describe(focusedOf(cur)))
			}
		}
		cur, _ := w.windows(ctx)
		return map[string]any{"focused": describe(focusedOf(cur)), "method": method}, nil
	})
}

func waitFocused(ctx context.Context, w windower, id string, within time.Duration) bool {
	end := time.Now().Add(within)
	for time.Now().Before(end) {
		sleep(ctx, 150*time.Millisecond)
		if ws, err := w.windows(ctx); err == nil {
			if f := focusedOf(ws); f != nil && f.ID == id {
				return true
			}
		}
	}
	return false
}

// cycleTo holds Alt and taps Tab 1, 2, 3 ... times (the desktop's switcher picks the n-th most recent window) until the wanted window has the focus.
func cycleTo(ctx context.Context, d desktop, w windower, id string) error {
	for n := 1; n <= 6; n++ {
		if err := d.key(ctx, "alt", true); err != nil {
			return err
		}
		sleep(ctx, 120*time.Millisecond)
		for i := 0; i < n; i++ {
			_ = d.key(ctx, "tab", true)
			sleep(ctx, 60*time.Millisecond)
			_ = d.key(ctx, "tab", false)
			sleep(ctx, 120*time.Millisecond)
		}
		_ = d.key(ctx, "alt", false)
		if waitFocused(ctx, w, id, 700*time.Millisecond) {
			return nil
		}
	}
	return errors.New("Alt+Tab did not reach it")
}

// namedWindow is the window a control is looked for in: the named one, or the focused one.
func namedWindow(ctx context.Context, w windower, q string) (*winInfo, error) {
	ws, err := w.windows(ctx)
	if err != nil {
		return nil, err
	}
	for i := range ws {
		if (q == "" && ws[i].Focused) || (q != "" && matchWindow(ws[i], q)) {
			return &ws[i], nil
		}
	}
	return nil, errors.New("no such window")
}

// resolveName finds where a control with this accessible name is, in the named window or the focused one, and returns the centre of its box.
func resolveName(ctx context.Context, d desktop, win, name, role string) (int, int, *winInfo, error) {
	w, ok := d.(windower)
	if !ok {
		return 0, 0, nil, errors.New("this computer cannot find controls by name: use computer_screenshot and coordinates")
	}
	ws, err := w.windows(ctx)
	if err != nil {
		return 0, 0, nil, err
	}
	var target *winInfo
	for i := range ws {
		if (win == "" && ws[i].Focused) || (win != "" && matchWindow(ws[i], win)) {
			target = &ws[i]
			break
		}
	}
	if target == nil {
		if win == "" {
			return 0, 0, nil, errors.New("no window has the focus: name the window (window: \"Open Files\") or use computer_focus")
		}
		return 0, 0, nil, fmt.Errorf("no window matches %q (computer_windows lists them)", win)
	}
	if in, err := d.info(ctx); err == nil && !positionKnown(*target, in) {
		return 0, 0, target, fmt.Errorf("where the window %q is on the screen is not known (a Wayland program cannot say): its controls can be pressed by name with computer_click {name} but not located; use computer_screenshot for coordinates", target.Title)
	}
	x, y, bw, bh, err := w.findElement(ctx, *target, name, role)
	if err != nil {
		return 0, 0, target, err
	}
	return x + bw/2, y + bh/2, target, nil
}

// positionKnown says whether a window's reported position is a position on the screen. A Wayland client reports 0,0 whatever its place, so a window
// at 0,0 that does not span the screen has an unknown one.
func positionKnown(w winInfo, in screenInfo) bool {
	return !(w.X == 0 && w.Y == 0 && w.W < in.Width-40)
}

// windowRegion is the box of the window a screenshot is wanted of.
func windowRegion(ctx context.Context, d desktop, q string, in screenInfo) (image.Rectangle, *winInfo, error) {
	ws, err := windowsOf(d, ctx)
	if err != nil {
		return image.Rectangle{}, nil, err
	}
	var t *winInfo
	for i := range ws {
		if matchWindow(ws[i], q) && (t == nil || ws[i].Focused) {
			t = &ws[i]
		}
	}
	if t == nil {
		return image.Rectangle{}, nil, fmt.Errorf("no window matches %q (computer_windows lists them)", q)
	}
	if !positionKnown(*t, in) {
		return image.Rectangle{}, t, fmt.Errorf("where the window %q is on the screen is not known (a Wayland program cannot say): take a screenshot of the whole screen or a region", t.Title)
	}
	r := image.Rect(t.X, t.Y, t.X+t.W, t.Y+t.H).Intersect(image.Rect(0, 0, in.Width, in.Height))
	if r.Empty() {
		return r, t, fmt.Errorf("the window %q is not on the screen", t.Title)
	}
	return r, t, nil
}
