package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"math"
	"os"
	"runtime"
	"strings"
	"sync"
	"time"
)

// The computer group: the whole desktop, not just Chrome. A screenshot of the screen, the mouse and the keyboard.
//
// Coordinates are always in the screen's own pixels, the ones computer_screen_size reports (on a screen with display scaling these are the logical
// pixels, the same ones windows are laid out in), with 0,0 at the top left. A screenshot is returned in those pixels too unless maxWidth makes it
// smaller; its "scale" says by how much (image pixels per screen pixel), so a point in a smaller picture is divided by it.
//
// What is done is platform work, in computer_linux.go, computer_darwin.go and computer_other.go: they provide `desktop`, a handful of primitives.
// Everything an agent sees (the arguments, the key combinations, the typing, the picture scaling) is here and is the same everywhere.

// screenInfo describes the screen as the pointer sees it.
type screenInfo struct {
	Width, Height     int // the coordinate space of every computer_* tool
	PhysicalWidth     int // pixels the display really has (a screenshot at full size)
	PhysicalHeight    int
	Scale             float64 // physical pixels per coordinate pixel
	Session           string  // "wayland", "x11", "aqua", ...
	Screenshot, Input string  // what does the work here ("portal", "uinput", "screencapture", ...)
}

// desktop is what a platform has to do. Pointer and key primitives are the smallest steps; the tools are built from them.
type desktop interface {
	// info reads the screen size and says how a screenshot and input will be done (it must not need approval or change anything).
	info(ctx context.Context) (screenInfo, error)
	// capture returns the whole screen, at its physical size or any size: the caller scales it to the coordinate space.
	capture(ctx context.Context) (image.Image, error)
	// movePointer puts the pointer on a point of the coordinate space.
	movePointer(ctx context.Context, x, y int) error
	// button presses or releases a mouse button: 1 left, 2 middle, 3 right.
	button(ctx context.Context, b int, down bool) error
	// key presses or releases one key by its canonical name (see keyAliases).
	key(ctx context.Context, name string, down bool) error
	// wheel scrolls by steps: dy > 0 scrolls the content down (towards the end), dx > 0 to the right.
	wheel(ctx context.Context, dx, dy int) error
	// typeText types text as a keyboard would; it returns a note when something was done in a way that may not work everywhere.
	typeText(ctx context.Context, text string) (note string, err error)
	// close lets go of what the platform holds (a virtual device).
	close()
}

var (
	deskMu             sync.Mutex // one thing at a time: a pointer and a keyboard are single
	deskOnce           sync.Once
	desk               desktop
	deskErr            error
	pointerX, pointerY int                     = -1, -1     // where the daemon last put the pointer (-1: never)
	deskNow            func() (desktop, error) = newDesktop // replaced by tests
)

// theDesktop returns the platform's desktop, created on first use.
func theDesktop() (desktop, error) {
	deskOnce.Do(func() { desk, deskErr = deskNow() })
	return desk, deskErr
}

func init() {
	localTools = append(localTools,
		tool{Name: "computer_screenshot", Group: "computer", Spec: "x:n? y:n? width:n? height:n? region:a? window:s? maxWidth:n? format:s? quality:n? fresh:b?", Desc: "An identical picture to your last one is not sent again (a short note says so; fresh: true sends it). A picture of the person's whole screen (to click on what you see in a shrunken picture, pass space: \"shot\" to the click, move, drag or scroll with the picture's own pixel coordinates: no arithmetic) (every app, not just Chrome), as an image. Returns it in the screen's own pixels (see computer_screen_size) unless maxWidth makes it smaller; the result says its scale. x, y, width, height take just that part of the screen. format jpeg (default) or png. The first time on a Wayland desktop the person may have to approve a one-time permission dialog.", Local: computerScreenshot},
		tool{Name: "computer_screen_size", Group: "computer", Spec: "", Desc: "The screen's size in the pixels every computer_* tool uses (0,0 is the top left), the display scale, where the pointer was last put, and what does the screenshots and the input on this computer (and what is missing).", Local: computerScreenSize},
		tool{Name: "computer_move", Group: "computer", Spec: "x:n y:n space:s? shotId:s? window:s?", Desc: "Move the mouse pointer to a point of the screen.", Local: computerMove},
		tool{Name: "computer_click", Group: "computer", Spec: "x:n? y:n? name:s? role:s? button:s? double:b? triple:b? modifiers:s? space:s? shotId:s? window:s?", Desc: "Click the mouse, at x, y (the pointer goes there first) or where the pointer is. button left (default), right or middle; double: true double-clicks, triple: true triple-clicks (selects a line). modifiers is keys held during the click, for example \"ctrl\" or \"shift+ctrl\".", Local: computerClick},
		tool{Name: "computer_drag", Group: "computer", Spec: "fromX:n fromY:n toX:n toY:n button:s? modifiers:s? space:s? shotId:s? window:s?", Desc: "Press the mouse at one point, move to another and let go: drag and drop, selecting text, moving a window or a slider.", Local: computerDrag},
		tool{Name: "computer_type", Group: "computer", Spec: "text:s into:s? delayMs:n? window:s?", Desc: "Type text with the keyboard into whatever has the focus (a new line is Enter). Click the field first. delayMs is the pause between keys (default 8). For a key combination or a special key use computer_key.", Local: computerType},
		tool{Name: "computer_key", Group: "computer", Spec: "key:s repeat:n? window:s?", Desc: "Press a key or a combination: \"Return\", \"Escape\", \"ctrl+l\", \"alt+Tab\", \"ctrl+shift+t\", \"super\", \"F5\", \"Page_Down\", \"ctrl+a\". Several presses in a row can be separated by spaces (\"Tab Tab Return\"). repeat presses it that many times.", Local: computerKey},
		tool{Name: "computer_pick_file", Group: "computer", Spec: "path:s save:b? then:s?", Desc: "Finish a native file dialog that is open on screen (the one a paperclip, Upload or Save button opened): types the full path of the file and confirms. On Linux and macOS, in one call. Prefer browser_upload when the page has a file input; use this when a real dialog is already showing. save: true for a Save dialog (the file need not exist yet). Ends with a screenshot.", Local: computerPickFile},
		tool{Name: "computer_mouse", Group: "computer", Spec: "action:s button:s? x:n? y:n? space:s? shotId:s? window:s?", Desc: "Input goes to the window that has the focus. Press or release a mouse button on its own (action down or up; button left, right or middle; x, y first moves the pointer there). For gestures computer_drag cannot do: hold, move with computer_move, look with computer_screenshot, then release. Always release what you pressed.", Local: computerMouse},
		tool{Name: "computer_wait", Group: "computer", Spec: "seconds:n", Desc: "Wait up to 10 seconds (a dialog opening, a page loading), then look with computer_screenshot.", Local: computerWait},
		tool{Name: "computer_scroll", Group: "computer", Spec: "x:n? y:n? direction:s amount:n? space:s? shotId:s? window:s?", Desc: "Turn the mouse wheel at x, y (or where the pointer is): direction up, down, left or right; amount in wheel steps (default 3).", Local: computerScroll},
	)
}

// lastShot is how the last screenshot maps to the screen, so a point read off a picture (space: "shot") needs no arithmetic.
type shotMap struct {
	ok     bool
	scale  float64
	ox, oy int
}

var (
	lastShot  shotMap
	shots     = map[string]shotMap{} // by shotId, the last few
	shotOrder []string
	shotSeq   int
)

// rememberShot records how a screenshot maps to the screen and returns its id.
func rememberShot(m shotMap) string {
	shotSeq++
	id := fmt.Sprintf("s%d", shotSeq)
	shots[id] = m
	shotOrder = append(shotOrder, id)
	if len(shotOrder) > 16 {
		delete(shots, shotOrder[0])
		shotOrder = shotOrder[1:]
	}
	lastShot = m
	return id
}

// fromShot converts the coordinates of a call that says space: "shot" from the last screenshot's pixels to screen pixels.
func fromShot(a map[string]any) (map[string]any, error) {
	if sp, _ := a["space"].(string); !strings.EqualFold(sp, "shot") {
		return a, nil
	}
	sm := lastShot
	if id, _ := a["shotId"].(string); id != "" {
		var ok bool
		if sm, ok = shots[id]; !ok {
			return nil, fmt.Errorf("no screenshot %q (the last 16 are kept): take a new one", id)
		}
	}
	if !sm.ok {
		return nil, errors.New(`space "shot" means the pixels of a computer_screenshot: take one first`)
	}
	out := make(map[string]any, len(a))
	for k, v := range a {
		out[k] = v
	}
	delete(out, "space")
	delete(out, "shotId")
	for _, k := range []string{"x", "fromX", "toX"} {
		if f, ok := a[k]; ok && f != nil {
			out[k] = float64(sm.ox) + argNum(a, k, 0)/sm.scale
		}
	}
	for _, k := range []string{"y", "fromY", "toY"} {
		if f, ok := a[k]; ok && f != nil {
			out[k] = float64(sm.oy) + argNum(a, k, 0)/sm.scale
		}
	}
	return out, nil
}

// ── the tools ────────────────────────────────────────────────────────────────

// imageResult is what a tool returns when it has a picture to show: the text first, then the image.
type imageResult struct {
	Text any
	Data string // base64
	Mime string
}

// deskIdle is how long the platform's input devices are kept after the last use. Then they are let go (on Linux the virtual keyboard and pointer
// disappear from the system) and made again, in under a second, when the next call needs them.
var (
	deskIdle  = 60 * time.Second
	deskTimer *time.Timer
)

// closeDesk lets go of whatever the platform holds.
func closeDesk() {
	deskMu.Lock()
	defer deskMu.Unlock()
	if deskTimer != nil {
		deskTimer.Stop()
		deskTimer = nil
	}
	if desk != nil {
		desk.close()
	}
}

func withDesk(ctx context.Context, f func(d desktop) (any, error)) (any, error) {
	d, err := theDesktop()
	if err != nil {
		return nil, err
	}
	deskMu.Lock()
	defer deskMu.Unlock()
	if deskTimer != nil {
		deskTimer.Stop()
	}
	deskTimer = time.AfterFunc(deskIdle, closeDesk)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return f(d)
}

func computerScreenSize(_ *Daemon, ctx context.Context, _ map[string]any) (any, error) {
	return withDesk(ctx, func(d desktop) (any, error) {
		in, err := d.info(ctx)
		if err != nil {
			return nil, err
		}
		out := map[string]any{"width": in.Width, "height": in.Height, "physicalWidth": in.PhysicalWidth, "physicalHeight": in.PhysicalHeight,
			"scale": in.Scale, "session": in.Session, "screenshot": in.Screenshot, "input": in.Input}
		if pointerX >= 0 {
			out["pointer"] = map[string]any{"x": pointerX, "y": pointerY, "note": "where this daemon last put it; the person may have moved it since"}
		}
		return out, nil
	})
}

// point reads x and y and checks them against the screen.
func point(a map[string]any, xk, yk string, in screenInfo) (int, int, error) {
	fx, okx := a[xk]
	fy, oky := a[yk]
	if okx != oky || (fx == nil) != (fy == nil) {
		return 0, 0, fmt.Errorf("give both %s and %s, or neither", xk, yk)
	}
	if !okx {
		return 0, 0, fmt.Errorf("%s and %s are needed", xk, yk)
	}
	x, y := argNum(a, xk, math.NaN()), argNum(a, yk, math.NaN())
	if math.IsNaN(x) || math.IsNaN(y) {
		return 0, 0, fmt.Errorf("%s and %s must be numbers", xk, yk)
	}
	return clampPoint(int(math.Round(x)), int(math.Round(y)), in)
}

// clampPoint refuses a point well outside the screen and pulls one that is a pixel or two over onto the edge.
func clampPoint(x, y int, in screenInfo) (int, int, error) {
	if x < -2 || y < -2 || x > in.Width+1 || y > in.Height+1 {
		return 0, 0, fmt.Errorf("the point %d,%d is outside the screen (%d x %d; 0,0 is the top left)", x, y, in.Width, in.Height)
	}
	return min(max(x, 0), in.Width-1), min(max(y, 0), in.Height-1), nil
}

func computerMove(_ *Daemon, ctx context.Context, a map[string]any) (any, error) {
	a, err0 := fromShot(a)
	if err0 != nil {
		return nil, err0
	}
	return withInput(ctx, a, func(d desktop) (any, error) {
		in, err := d.info(ctx)
		if err != nil {
			return nil, err
		}
		x, y, err := point(a, "x", "y", in)
		if err != nil {
			return nil, err
		}
		if err := d.movePointer(ctx, x, y); err != nil {
			return nil, err
		}
		pointerX, pointerY = x, y
		return map[string]any{"moved": true, "x": x, "y": y}, nil
	})
}

// buttonNumber turns "left", "right", "middle" into 1, 3, 2.
func buttonNumber(s string) (int, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "left", "primary", "1":
		return 1, nil
	case "right", "secondary", "3":
		return 3, nil
	case "middle", "wheel", "2":
		return 2, nil
	}
	return 0, fmt.Errorf("button %q is not left, right or middle", s)
}

func buttonName(b int) string { return map[int]string{1: "left", 2: "middle", 3: "right"}[b] }

// holdModifiers presses the modifiers of "ctrl+shift" and returns the function that lets them go.
func holdModifiers(ctx context.Context, d desktop, spec string) (func(), error) {
	if strings.TrimSpace(spec) == "" {
		return func() {}, nil
	}
	combo, err := parseKeyCombo(spec)
	if err != nil {
		return nil, fmt.Errorf("modifiers: %w", err)
	}
	var held []string
	release := func() {
		for i := len(held) - 1; i >= 0; i-- {
			_ = d.key(context.Background(), held[i], false)
		}
	}
	for _, k := range combo {
		if err := d.key(ctx, k, true); err != nil {
			release()
			return nil, err
		}
		held = append(held, k)
	}
	return release, nil
}

func computerClick(_ *Daemon, ctx context.Context, a map[string]any) (any, error) {
	a, err0 := fromShot(a)
	if err0 != nil {
		return nil, err0
	}
	b, err := buttonNumber(argStr(a, "button"))
	if err != nil {
		return nil, err
	}
	n := 1
	if argBool(a, "double", false) {
		n = 2
	}
	if argBool(a, "triple", false) {
		n = 3
	}
	return withInput(ctx, a, func(d desktop) (any, error) {
		in, err := d.info(ctx)
		if err != nil {
			return nil, err
		}
		x, y := pointerX, pointerY
		if nm := argStr(a, "name"); nm != "" { // a control by its accessible name: no picture, no coordinates
			plain := argStr(a, "button") == "" || argStr(a, "button") == "left"
			if wd, ok := d.(windower); ok && plain && !argBool(a, "double", false) && !argBool(a, "triple", false) && argStr(a, "modifiers") == "" {
				if win, err := namedWindow(ctx, wd, argStr(a, "window")); err == nil {
					if err := wd.invoke(ctx, *win, nm, argStr(a, "role")); err == nil {
						return map[string]any{"clicked": true, "method": "accessibility action", "name": nm, "window": win.Title}, nil
					}
				}
			}
			cx, cy, _, err := resolveName(ctx, d, argStr(a, "window"), nm, argStr(a, "role"))
			if err != nil {
				return nil, err
			}
			a = map[string]any{"x": float64(cx), "y": float64(cy), "button": a["button"], "double": a["double"], "triple": a["triple"], "modifiers": a["modifiers"]}
		}
		if a["x"] != nil || a["y"] != nil {
			if x, y, err = point(a, "x", "y", in); err != nil {
				return nil, err
			}
			if err := d.movePointer(ctx, x, y); err != nil {
				return nil, err
			}
			pointerX, pointerY = x, y
			sleep(ctx, 40*time.Millisecond) // let the app see the pointer arrive before the press
		} else if x < 0 {
			return nil, errors.New("x and y are needed: the daemon has not placed the pointer yet, so it does not know where it is")
		}
		release, err := holdModifiers(ctx, d, argStr(a, "modifiers"))
		if err != nil {
			return nil, err
		}
		defer release()
		for i := 0; i < n; i++ {
			if err := d.button(ctx, b, true); err != nil {
				return nil, err
			}
			sleep(ctx, 30*time.Millisecond)
			if err := d.button(ctx, b, false); err != nil {
				return nil, err
			}
			if i < n-1 {
				sleep(ctx, 60*time.Millisecond)
			}
		}
		return map[string]any{"clicked": true, "x": x, "y": y, "button": buttonName(b), "count": n}, nil
	})
}

func computerMouse(_ *Daemon, ctx context.Context, a map[string]any) (any, error) {
	a, err0 := fromShot(a)
	if err0 != nil {
		return nil, err0
	}
	action := strings.ToLower(argStr(a, "action"))
	if action != "down" && action != "up" {
		return nil, errors.New("action is down or up")
	}
	b, err := buttonNumber(argStr(a, "button"))
	if err != nil {
		return nil, err
	}
	return withInput(ctx, a, func(d desktop) (any, error) {
		in, err := d.info(ctx)
		if err != nil {
			return nil, err
		}
		if a["x"] != nil || a["y"] != nil {
			x, y, err := point(a, "x", "y", in)
			if err != nil {
				return nil, err
			}
			if err := d.movePointer(ctx, x, y); err != nil {
				return nil, err
			}
			pointerX, pointerY = x, y
			sleep(ctx, 40*time.Millisecond)
		}
		if err := d.button(ctx, b, action == "down"); err != nil {
			return nil, err
		}
		return map[string]any{"button": buttonName(b), "action": action, "x": pointerX, "y": pointerY}, nil
	})
}

func computerWait(_ *Daemon, ctx context.Context, a map[string]any) (any, error) {
	s := argNum(a, "seconds", 1)
	if s < 0 || s > 10 {
		return nil, errors.New("seconds is from 0 to 10")
	}
	sleep(ctx, time.Duration(s*float64(time.Second)))
	return map[string]any{"waited": s}, nil
}

func computerDrag(_ *Daemon, ctx context.Context, a map[string]any) (any, error) {
	a, err0 := fromShot(a)
	if err0 != nil {
		return nil, err0
	}
	b, err := buttonNumber(argStr(a, "button"))
	if err != nil {
		return nil, err
	}
	return withInput(ctx, a, func(d desktop) (any, error) {
		in, err := d.info(ctx)
		if err != nil {
			return nil, err
		}
		x0, y0, err := point(a, "fromX", "fromY", in)
		if err != nil {
			return nil, err
		}
		x1, y1, err := point(a, "toX", "toY", in)
		if err != nil {
			return nil, err
		}
		if err := d.movePointer(ctx, x0, y0); err != nil {
			return nil, err
		}
		sleep(ctx, 60*time.Millisecond)
		release, err := holdModifiers(ctx, d, argStr(a, "modifiers"))
		if err != nil {
			return nil, err
		}
		defer release()
		if err := d.button(ctx, b, true); err != nil {
			return nil, err
		}
		// never leave a button down, whatever happens on the way
		up := func() { _ = d.button(context.Background(), b, false) }
		sleep(ctx, 80*time.Millisecond)
		for _, p := range dragPath(x0, y0, x1, y1) {
			if err := d.movePointer(ctx, p[0], p[1]); err != nil {
				up()
				return nil, err
			}
			sleep(ctx, 12*time.Millisecond)
		}
		sleep(ctx, 80*time.Millisecond)
		up()
		pointerX, pointerY = x1, y1
		return map[string]any{"dragged": true, "from": []int{x0, y0}, "to": []int{x1, y1}, "button": buttonName(b)}, nil
	})
}

// dragPath is the points a drag passes through after its start: steps of at most 24 pixels, ending exactly on the target.
func dragPath(x0, y0, x1, y1 int) [][2]int {
	dist := math.Hypot(float64(x1-x0), float64(y1-y0))
	n := max(int(math.Ceil(dist/24)), 1)
	out := make([][2]int, 0, n)
	for i := 1; i <= n; i++ {
		f := float64(i) / float64(n)
		out = append(out, [2]int{x0 + int(math.Round(float64(x1-x0)*f)), y0 + int(math.Round(float64(y1-y0)*f))})
	}
	return out
}

func computerType(_ *Daemon, ctx context.Context, a map[string]any) (any, error) {
	text, _ := a["text"].(string)
	if text == "" {
		return nil, errors.New("text is needed")
	}
	if len(text) > 20000 {
		return nil, errors.New("that is more than 20000 characters: type it in pieces, or write it to a file (fs_write) and use the app's own open or paste")
	}
	return withInput(ctx, a, func(d desktop) (any, error) {
		if into := argStr(a, "into"); into != "" { // click the control that has this name first
			cx, cy, _, err := resolveName(ctx, d, argStr(a, "window"), into, "")
			if err != nil {
				return nil, err
			}
			if err := d.movePointer(ctx, cx, cy); err != nil {
				return nil, err
			}
			sleep(ctx, 40*time.Millisecond)
			_ = d.button(ctx, 1, true)
			sleep(ctx, 30*time.Millisecond)
			_ = d.button(ctx, 1, false)
			sleep(ctx, 150*time.Millisecond)
		}
		note, err := d.typeText(withTypeDelay(ctx, argNum(a, "delayMs", 8)), text)
		if err != nil {
			return nil, err
		}
		out := map[string]any{"typed": true, "characters": len([]rune(text))}
		if note != "" {
			out["note"] = note
		}
		return out, nil
	})
}

type typeDelayKey struct{}

// withTypeDelay carries the pause between keys to the platform's typing.
func withTypeDelay(ctx context.Context, ms float64) context.Context {
	return context.WithValue(ctx, typeDelayKey{}, time.Duration(min(max(ms, 0), 500))*time.Millisecond)
}

func typeDelay(ctx context.Context) time.Duration {
	if d, ok := ctx.Value(typeDelayKey{}).(time.Duration); ok {
		return d
	}
	return 8 * time.Millisecond
}

func computerKey(_ *Daemon, ctx context.Context, a map[string]any) (any, error) {
	spec := argStr(a, "key")
	if strings.TrimSpace(spec) == "" {
		return nil, errors.New("key is needed, for example \"Return\", \"ctrl+l\" or \"alt+Tab\"")
	}
	combos, err := parseKeySequence(spec)
	if err != nil {
		return nil, err
	}
	repeat := int(argNum(a, "repeat", 1))
	if repeat < 1 || repeat > 100 {
		return nil, errors.New("repeat is from 1 to 100")
	}
	return withInput(ctx, a, func(d desktop) (any, error) {
		for r := 0; r < repeat; r++ {
			for _, c := range combos {
				if err := pressCombo(ctx, d, c); err != nil {
					return nil, err
				}
			}
		}
		return map[string]any{"pressed": spec, "repeat": repeat}, nil
	})
}

// pressCombo holds the keys down in order and lets them go in reverse, so "ctrl+shift+t" is a real chord. Whatever fails, nothing stays held.
func pressCombo(ctx context.Context, d desktop, c keyCombo) error {
	var held []string
	defer func() {
		for i := len(held) - 1; i >= 0; i-- {
			_ = d.key(context.Background(), held[i], false)
		}
	}()
	for _, k := range c {
		if err := d.key(ctx, k, true); err != nil {
			return err
		}
		held = append(held, k)
		sleep(ctx, 8*time.Millisecond)
	}
	sleep(ctx, 20*time.Millisecond)
	return nil
}

func computerScroll(_ *Daemon, ctx context.Context, a map[string]any) (any, error) {
	a, err0 := fromShot(a)
	if err0 != nil {
		return nil, err0
	}
	dir := strings.ToLower(strings.TrimSpace(argStr(a, "direction")))
	dx, dy, err := scrollSteps(dir, int(argNum(a, "amount", 3)))
	if err != nil {
		return nil, err
	}
	return withInput(ctx, a, func(d desktop) (any, error) {
		in, err := d.info(ctx)
		if err != nil {
			return nil, err
		}
		if a["x"] != nil || a["y"] != nil {
			x, y, err := point(a, "x", "y", in)
			if err != nil {
				return nil, err
			}
			if err := d.movePointer(ctx, x, y); err != nil {
				return nil, err
			}
			pointerX, pointerY = x, y
			sleep(ctx, 60*time.Millisecond)
		}
		// one step at a time, so an app that scrolls smoothly follows
		for i := 0; i < max(abs(dx), abs(dy)); i++ {
			if err := d.wheel(ctx, signOf(dx), signOf(dy)); err != nil {
				return nil, err
			}
			sleep(ctx, 12*time.Millisecond)
		}
		return map[string]any{"scrolled": true, "direction": dir, "amount": max(abs(dx), abs(dy))}, nil
	})
}

// scrollSteps turns a direction and an amount into wheel steps: dy > 0 is down, dx > 0 is right.
func scrollSteps(dir string, amount int) (dx, dy int, err error) {
	if amount < 1 || amount > 200 {
		return 0, 0, errors.New("amount is from 1 to 200 wheel steps")
	}
	switch dir {
	case "down":
		return 0, amount, nil
	case "up":
		return 0, -amount, nil
	case "right":
		return amount, 0, nil
	case "left":
		return -amount, 0, nil
	}
	return 0, 0, fmt.Errorf("direction %q is not up, down, left or right", dir)
}

func abs(n int) int { return max(n, -n) }
func signOf(n int) int {
	switch {
	case n > 0:
		return 1
	case n < 0:
		return -1
	}
	return 0
}

// sleep waits, and gives up early when the call is cancelled.
func sleep(ctx context.Context, d time.Duration) {
	if d <= 0 {
		return
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}

// ── screenshots ──────────────────────────────────────────────────────────────

func computerScreenshot(_ *Daemon, ctx context.Context, a map[string]any) (any, error) {
	format := strings.ToLower(argStr(a, "format"))
	if format == "" || format == "jpg" {
		format = "jpeg"
	}
	if format != "jpeg" && format != "png" {
		return nil, errors.New("format is jpeg or png")
	}
	return withDesk(ctx, func(d desktop) (any, error) {
		in, err := d.info(ctx)
		if err != nil {
			return nil, err
		}
		img, err := d.capture(ctx)
		if err != nil {
			return nil, err
		}
		region, err := regionOf(a, in)
		if err != nil {
			return nil, err
		}
		if wq := argStr(a, "window"); wq != "" {
			if region, _, err = windowRegion(ctx, d, wq, in); err != nil {
				return nil, err
			}
		}
		pic, scale, err := shape(img, in, region, int(argNum(a, "maxWidth", 0)))
		if err != nil {
			return nil, err
		}
		shotID := rememberShot(shotMap{true, scale, region.Min.X, region.Min.Y})
		data, mime, err := encodeImage(pic, format, int(argNum(a, "quality", 80)))
		if err != nil {
			return nil, err
		}
		b := pic.Bounds()
		meta := map[string]any{"shotId": shotID, "width": b.Dx(), "height": b.Dy(), "scale": scale, "screenWidth": in.Width, "screenHeight": in.Height,
			"region": []int{region.Min.X, region.Min.Y, region.Dx(), region.Dy()}, "format": format, "bytes": len(data)}
		if scale != 1 {
			meta["note"] = "a point in this picture is at (x / scale + region x, y / scale + region y) on the screen"
		}
		if pointerX >= 0 {
			meta["pointer"] = map[string]any{"x": pointerX, "y": pointerY}
		}
		return imageResult{Text: meta, Data: base64.StdEncoding.EncodeToString(data), Mime: mime}, nil
	})
}

// regionOf reads x, y, width, height (all optional) as a rectangle of the screen.
func regionOf(a map[string]any, in screenInfo) (image.Rectangle, error) {
	full := image.Rect(0, 0, in.Width, in.Height)
	if r, ok := a["region"].([]any); ok && len(r) == 4 { // region: [x, y, width, height]
		b := make(map[string]any, len(a)+4)
		for k, v := range a {
			b[k] = v
		}
		for i, k := range []string{"x", "y", "width", "height"} {
			b[k] = r[i]
		}
		a = b
	}
	if a["x"] == nil && a["y"] == nil && a["width"] == nil && a["height"] == nil {
		return full, nil
	}
	x, y := int(argNum(a, "x", 0)), int(argNum(a, "y", 0))
	w, h := int(argNum(a, "width", float64(in.Width-x))), int(argNum(a, "height", float64(in.Height-y)))
	r := image.Rect(x, y, x+w, y+h).Intersect(full)
	if w < 1 || h < 1 || r.Empty() {
		return r, fmt.Errorf("the region x=%d y=%d width=%d height=%d is not on the screen (%d x %d)", x, y, w, h, in.Width, in.Height)
	}
	return r, nil
}

// shape cuts a region out of the capture (the capture may be bigger than the coordinate space: display scaling) and shrinks it to maxWidth if asked.
// It returns the picture and its scale: picture pixels per screen pixel.
func shape(src image.Image, in screenInfo, region image.Rectangle, maxWidth int) (*image.NRGBA, float64, error) {
	sb := src.Bounds()
	if sb.Empty() {
		return nil, 0, errors.New("the screenshot is empty")
	}
	// the factor between the capture and the coordinate space
	fx, fy := float64(sb.Dx())/float64(in.Width), float64(sb.Dy())/float64(in.Height)
	crop := image.Rect(int(math.Round(float64(region.Min.X)*fx)), int(math.Round(float64(region.Min.Y)*fy)),
		int(math.Round(float64(region.Max.X)*fx)), int(math.Round(float64(region.Max.Y)*fy))).Add(sb.Min).Intersect(sb)
	if crop.Empty() {
		return nil, 0, errors.New("that part of the screen is not in the screenshot")
	}
	outW := region.Dx() // the picture is one pixel per screen pixel unless asked otherwise
	if maxWidth > 0 && maxWidth < outW {
		outW = maxWidth
	}
	outW = max(outW, 1)
	scale := float64(outW) / float64(region.Dx())
	outH := max(int(math.Round(float64(region.Dy())*scale)), 1)
	return resize(src, crop, outW, outH), scale, nil
}

// resize cuts crop out of src and scales it to w x h (area average when it shrinks, bilinear when it grows).
func resize(src image.Image, crop image.Rectangle, w, h int) *image.NRGBA {
	dst := image.NewNRGBA(image.Rect(0, 0, w, h))
	sw, sh := float64(crop.Dx()), float64(crop.Dy())
	sx, sy := sw/float64(w), sh/float64(h)
	for y := 0; y < h; y++ {
		y0, y1 := float64(y)*sy, float64(y+1)*sy
		for x := 0; x < w; x++ {
			x0, x1 := float64(x)*sx, float64(x+1)*sx
			var r, g, b, a, wsum float64
			for yy := int(y0); yy < int(math.Ceil(y1)) && yy < crop.Dy(); yy++ {
				wy := math.Min(y1, float64(yy+1)) - math.Max(y0, float64(yy))
				for xx := int(x0); xx < int(math.Ceil(x1)) && xx < crop.Dx(); xx++ {
					wx := math.Min(x1, float64(xx+1)) - math.Max(x0, float64(xx))
					cr, cg, cb, ca := src.At(crop.Min.X+xx, crop.Min.Y+yy).RGBA()
					wt := wx * wy
					r, g, b, a, wsum = r+float64(cr)*wt, g+float64(cg)*wt, b+float64(cb)*wt, a+float64(ca)*wt, wsum+wt
				}
			}
			if wsum > 0 {
				dst.Set(x, y, color.RGBA64{uint16(r / wsum), uint16(g / wsum), uint16(b / wsum), uint16(a / wsum)})
			}
		}
	}
	return dst
}

func encodeImage(img image.Image, format string, quality int) ([]byte, string, error) {
	var buf bytes.Buffer
	if format == "png" {
		if err := png.Encode(&buf, img); err != nil {
			return nil, "", err
		}
		return buf.Bytes(), "image/png", nil
	}
	if err := jpeg.Encode(&buf, flatten(img), &jpeg.Options{Quality: min(max(quality, 30), 100)}); err != nil {
		return nil, "", err
	}
	return buf.Bytes(), "image/jpeg", nil
}

// flatten puts a picture on opaque black (a screenshot has no transparency; JPEG has no alpha).
func flatten(img image.Image) image.Image {
	b := img.Bounds()
	out := image.NewRGBA(b)
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			c := color.NRGBAModel.Convert(img.At(x, y)).(color.NRGBA)
			out.SetRGBA(x, y, color.RGBA{c.R, c.G, c.B, 255})
		}
	}
	return out
}

// computerPickFile drives a GTK, Qt or macOS file dialog that is already open: the location bar takes a typed path.
func computerPickFile(_ *Daemon, ctx context.Context, a map[string]any) (any, error) {
	p, err := expand(argStr(a, "path"))
	if err != nil {
		return nil, err
	}
	save := argBool(a, "save", false)
	if !save {
		if fi, err := os.Stat(p); err != nil || fi.IsDir() {
			return nil, fmt.Errorf("%s is not a file on this computer", p)
		}
	}
	mac := runtime.GOOS == "darwin"
	return withDesk(ctx, func(d desktop) (any, error) {
		note := ""
		dlgID := ""
		if w, ok := d.(windower); ok {
			if ws, err := w.windows(ctx); err == nil {
				var dlg *winInfo
				for i := range ws {
					if ws[i].Role == "dialog" || ws[i].Role == "file chooser" || reChooser.MatchString(ws[i].Title) {
						if dlg == nil || ws[i].Focused {
							dlg = &ws[i]
						}
					}
				}
				if dlg != nil {
					dlgID = dlg.ID
				}
				switch {
				case dlg == nil:
					note = "no file dialog was found on screen, so the keys went to the focused window; "
				case !dlg.Focused: // the keys must reach the dialog, not the page that opened it
					if err := w.grabFocus(ctx, *dlg); err != nil || !waitFocused(ctx, w, dlg.ID, 900*time.Millisecond) {
						if err := cycleTo(ctx, d, w, dlg.ID); err != nil {
							return nil, fmt.Errorf("the file dialog %q is open but could not be given the focus (%v): nothing was typed", dlg.Title, err)
						}
					}
				}
			}
		}
		open, _ := parseKeyCombo("ctrl+l")
		if mac {
			open, _ = parseKeyCombo("super+shift+g")
		}
		if err := pressCombo(ctx, d, open); err != nil {
			return nil, err
		}
		sleep(ctx, 400*time.Millisecond) // the location field takes a moment to appear
		if _, err := d.typeText(withTypeDelay(ctx, 6), p); err != nil {
			return nil, err
		}
		sleep(ctx, 300*time.Millisecond)
		enter, _ := parseKeyCombo("Return")
		for i := 0; i < map[bool]int{true: 2, false: 1}[mac]; i++ {
			if err := pressCombo(ctx, d, enter); err != nil {
				return nil, err
			}
			sleep(ctx, 400*time.Millisecond)
		}
		// a GTK 4 / portal dialog only selects the file when the path is typed and Enter pressed; a second Enter (or its Open / Select button) confirms
		if w, ok := d.(windower); ok {
			for try := 0; try < 3; try++ {
				ws, err := w.windows(ctx)
				if err != nil || !dialogStillOpen(ws, dlgID) {
					break
				}
				var win *winInfo
				for i := range ws {
					if ws[i].ID == dlgID {
						win = &ws[i]
					}
				}
				if win != nil {
					for _, btn := range []string{"Open", "Select", "Save"} {
						if w.invoke(ctx, *win, btn, "") == nil {
							sleep(ctx, 400*time.Millisecond)
							goto next
						}
					}
				}
				if err := pressCombo(ctx, d, enter); err != nil {
					return nil, err
				}
				sleep(ctx, 500*time.Millisecond)
			next:
			}
		}
		return map[string]any{"picked": p, "note": note + "if the dialog is still on screen, take a screenshot: the path may not have been accepted"}, nil
	})
}

// dialogStillOpen says whether the window with this id (the file dialog) is still on the screen.
func dialogStillOpen(ws []winInfo, id string) bool {
	for _, w := range ws {
		if w.ID == id {
			return id != ""
		}
	}
	return false
}
