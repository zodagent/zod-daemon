//go:build darwin

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// macOS. Best effort and NOT RUN by the authors yet (there was no Mac to test on): a screenshot is `screencapture`, the pointer and the keys are
// CoreGraphics events posted by `osascript -l JavaScript` (nothing to install), typing is System Events' `keystroke`.
// macOS asks the person once for each of two permissions, which only they can grant (System Settings > Privacy & Security):
// Screen Recording (for screenshots) and Accessibility (for the mouse and keyboard), for the app that runs the daemon.

const macScreenHelp = "Screen Recording permission is needed: the person must allow it in System Settings > Privacy & Security > Screen Recording for the program that runs the daemon (the terminal or zod-daemon), then restart it"
const macInputHelp = "Accessibility permission is needed: the person must allow it in System Settings > Privacy & Security > Accessibility for the program that runs the daemon (the terminal or zod-daemon), then restart it"

type macDesk struct {
	w, h         int
	pw, ph       int
	buttonDn     int       // the button held down (CGEvent number 0 left, 1 right, 2 other) + 1, 0 when none
	flags        uint64    // modifier flags held
	lastDown     time.Time // for double and triple clicks
	lastX, lastY int
	clicks       int
	x, y         int
}

func newDesktop() (desktop, error) { return &macDesk{}, nil }
func (m *macDesk) close()          {}

func osascript(ctx context.Context, lang, script string) (string, error) {
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	args := []string{"-e", script}
	if lang != "" {
		args = append([]string{"-l", lang}, args...)
	}
	out, err := exec.CommandContext(cctx, "osascript", args...).CombinedOutput()
	if err != nil {
		s := strings.TrimSpace(string(out))
		if strings.Contains(s, "not allowed") || strings.Contains(s, "assistive") || strings.Contains(s, "1002") {
			return "", fmt.Errorf("macOS refused the input: %s", macInputHelp)
		}
		return "", fmt.Errorf("osascript failed: %v %s", err, s)
	}
	return strings.TrimSpace(string(out)), nil
}

var reBounds = regexp.MustCompile(`(-?\d+),\s*(-?\d+),\s*(\d+),\s*(\d+)`)

func (m *macDesk) info(ctx context.Context) (screenInfo, error) {
	if m.w == 0 {
		out, err := osascript(ctx, "", `tell application "Finder" to get bounds of window of desktop`)
		if err != nil {
			return screenInfo{}, err
		}
		b := reBounds.FindStringSubmatch(out)
		if b == nil {
			return screenInfo{}, fmt.Errorf("could not read the screen size from %q", out)
		}
		m.w, _ = strconv.Atoi(b[3])
		m.h, _ = strconv.Atoi(b[4])
		m.pw, m.ph = m.w, m.h
	}
	return screenInfo{Width: m.w, Height: m.h, PhysicalWidth: m.pw, PhysicalHeight: m.ph, Scale: float64(m.pw) / float64(m.w), Session: "aqua",
		Screenshot: "screencapture", Input: "CoreGraphics via osascript (untested)"}, nil
}

func (m *macDesk) capture(ctx context.Context) (image.Image, error) {
	dir, err := os.MkdirTemp("", "zod-shot")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	file := filepath.Join(dir, "screen.png")
	cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if out, err := exec.CommandContext(cctx, "screencapture", "-x", "-t", "png", file).CombinedOutput(); err != nil {
		return nil, fmt.Errorf("screencapture failed: %v %s. %s", err, strings.TrimSpace(string(out)), macScreenHelp)
	}
	f, err := os.Open(file)
	if err != nil {
		return nil, fmt.Errorf("screencapture made no picture. %s", macScreenHelp)
	}
	defer f.Close()
	img, err := png.Decode(f)
	if err != nil {
		return nil, err
	}
	b := img.Bounds()
	m.pw, m.ph = b.Dx(), b.Dy()
	return img, nil
}

// post runs CoreGraphics event code. Every script starts with the same helpers.
func (m *macDesk) post(ctx context.Context, body string) error {
	_, err := osascript(ctx, "JavaScript", `ObjC.import('CoreGraphics'); `+body)
	return err
}

func (m *macDesk) movePointer(ctx context.Context, x, y int) error {
	typ := 5 // kCGEventMouseMoved
	btn := 0
	if m.buttonDn > 0 {
		btn = m.buttonDn - 1
		typ = []int{6, 7, 27}[btn] // dragged: left, right, other
	}
	if err := m.post(ctx, fmt.Sprintf(`var e=$.CGEventCreateMouseEvent(null,%d,$.CGPointMake(%d,%d),%d); $.CGEventPost($.kCGHIDEventTap,e);`, typ, x, y, btn)); err != nil {
		return err
	}
	m.x, m.y = x, y
	return nil
}

func (m *macDesk) button(ctx context.Context, b int, down bool) error {
	btn := map[int]int{1: 0, 2: 2, 3: 1}[b]
	typ := map[bool]map[int]int{true: {0: 1, 1: 3, 2: 25}, false: {0: 2, 1: 4, 2: 26}}[down][btn]
	count := 1
	if down {
		if time.Since(m.lastDown) < 400*time.Millisecond && m.lastX == m.x && m.lastY == m.y {
			m.clicks++
		} else {
			m.clicks = 1
		}
		m.lastDown, m.lastX, m.lastY = time.Now(), m.x, m.y
		m.buttonDn = btn + 1
	} else {
		m.buttonDn = 0
	}
	count = max(m.clicks, 1)
	return m.post(ctx, fmt.Sprintf(`var e=$.CGEventCreateMouseEvent(null,%d,$.CGPointMake(%d,%d),%d); $.CGEventSetIntegerValueField(e,1,%d); $.CGEventSetFlags(e,%d); $.CGEventPost($.kCGHIDEventTap,e);`,
		typ, m.x, m.y, btn, count, m.flags))
}

func (m *macDesk) wheel(ctx context.Context, dx, dy int) error {
	// units: lines; positive is up / left in CoreGraphics
	return m.post(ctx, fmt.Sprintf(`var e=$.CGEventCreateScrollWheelEvent(null,1,2,%d,%d); $.CGEventPost($.kCGHIDEventTap,e);`, -dy, -dx))
}

var macFlags = map[string]uint64{"super": 0x100000, "shift": 0x20000, "alt": 0x80000, "ctrl": 0x40000}

func (m *macDesk) key(ctx context.Context, name string, down bool) error {
	if name == "plus" {
		if down {
			if err := m.key(ctx, "shift", true); err != nil {
				return err
			}
			return m.key(ctx, "equal", true)
		}
		if err := m.key(ctx, "equal", false); err != nil {
			return err
		}
		return m.key(ctx, "shift", false)
	}
	code, ok := macKeys[name]
	if !ok {
		return fmt.Errorf("the key %q is not available on macOS here", name)
	}
	if f, isMod := macFlags[name]; isMod {
		if down {
			m.flags |= f
		} else {
			m.flags &^= f
		}
	}
	return m.post(ctx, fmt.Sprintf(`var e=$.CGEventCreateKeyboardEvent(null,%d,%v); $.CGEventSetFlags(e,%d); $.CGEventPost($.kCGHIDEventTap,e);`, code, down, m.flags))
}

func (m *macDesk) typeText(ctx context.Context, text string) (string, error) {
	// System Events types any text, in the layout of the person's keyboard; Return and Tab are keys of their own
	var parts []string
	var cur strings.Builder
	flush := func() {
		if cur.Len() > 0 {
			s := strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(cur.String())
			parts = append(parts, `keystroke "`+s+`"`)
			cur.Reset()
		}
	}
	for _, r := range text {
		switch r {
		case '\n', '\r':
			flush()
			parts = append(parts, "key code 36")
		case '\t':
			flush()
			parts = append(parts, "key code 48")
		default:
			cur.WriteRune(r)
		}
	}
	flush()
	_, err := osascript(ctx, "", `tell application "System Events"`+"\n"+strings.Join(parts, "\n")+"\nend tell")
	return "", err
}

// ── windows, focus and controls by name (AppKit through JXA; System Events for controls) ────────────────────────
// Window titles need the Screen Recording permission (macOS hides them otherwise); controls need Accessibility.

const macWindowsJS = `ObjC.import('Cocoa'); ObjC.import('CoreGraphics');
var front = ObjC.unwrap($.NSWorkspace.sharedWorkspace.frontmostApplication.localizedName);
var list = ObjC.deepUnwrap(ObjC.castRefToObject($.CGWindowListCopyWindowInfo($.kCGWindowListOptionOnScreenOnly | $.kCGWindowListExcludeDesktopElements, 0)));
var out = [], seenFront = false;
list.forEach(function (w) {
  if (w.kCGWindowLayer !== 0) return;
  var b = w.kCGWindowBounds; if (b.Width < 50 || b.Height < 30) return;
  var app = w.kCGWindowOwnerName || '', f = (app === front && !seenFront); if (f) seenFront = true;
  out.push({ id: String(w.kCGWindowNumber), app: app, title: w.kCGWindowName || '', role: 'window', focused: f, x: Math.round(b.X), y: Math.round(b.Y), w: Math.round(b.Width), h: Math.round(b.Height) });
});
JSON.stringify(out);`

func (m *macDesk) windows(ctx context.Context) ([]winInfo, error) {
	s, err := osascript(ctx, "JavaScript", macWindowsJS)
	if err != nil {
		return nil, err
	}
	var raw []struct {
		ID, App, Title, Role string
		Focused              bool
		X, Y, W, H           int
	}
	if err := json.Unmarshal([]byte(s), &raw); err != nil {
		return nil, fmt.Errorf("could not read the window list: %v", err)
	}
	out := make([]winInfo, len(raw))
	for i, r := range raw {
		out[i] = winInfo{ID: r.ID, App: r.App, Title: r.Title, Role: r.Role, Focused: r.Focused, X: r.X, Y: r.Y, W: r.W, H: r.H}
	}
	return out, nil
}

func asEsc(s string) string { return strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) }

func (m *macDesk) grabFocus(ctx context.Context, win winInfo) error {
	script := fmt.Sprintf(`tell application "%s" to activate`+"\n"+`tell application "System Events" to tell process "%s" to perform action "AXRaise" of (first window whose title is "%s")`,
		asEsc(win.App), asEsc(win.App), asEsc(win.Title))
	if _, err := osascript(ctx, "", script); err != nil {
		// raising a specific window can fail (no title, or no Accessibility); the app itself is in front
		_, err2 := osascript(ctx, "", fmt.Sprintf(`tell application "%s" to activate`, asEsc(win.App)))
		return err2
	}
	return nil
}

func (m *macDesk) findElement(ctx context.Context, win winInfo, name, role string) (x, y, w, h int, err error) {
	script := fmt.Sprintf(`tell application "System Events" to tell process "%s"
set e to first UI element of (entire contents of (first window whose title is "%s")) whose name is "%s"
set p to position of e
set s to size of e
return (item 1 of p as text) & "," & (item 2 of p as text) & "," & (item 1 of s as text) & "," & (item 2 of s as text)
end tell`, asEsc(win.App), asEsc(win.Title), asEsc(name))
	out, err := osascript(ctx, "", script)
	if err != nil {
		return 0, 0, 0, 0, fmt.Errorf("no control named %q in the window %q (%v)", name, win.Title, err)
	}
	f := strings.Split(strings.TrimSpace(out), ",")
	if len(f) != 4 {
		return 0, 0, 0, 0, fmt.Errorf("could not read the control's box from %q", out)
	}
	n := make([]int, 4)
	for i := range f {
		v, _ := strconv.ParseFloat(strings.TrimSpace(f[i]), 64)
		n[i] = int(v)
	}
	return n[0], n[1], n[2], n[3], nil
}

func (m *macDesk) invoke(ctx context.Context, win winInfo, name, role string) error {
	return errNoInvoke
}
