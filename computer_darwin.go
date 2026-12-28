//go:build darwin

package main

import (
	"context"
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

var macKeys = map[string]int{"a": 0, "s": 1, "d": 2, "f": 3, "h": 4, "g": 5, "z": 6, "x": 7, "c": 8, "v": 9, "b": 11, "q": 12, "w": 13, "e": 14, "r": 15, "y": 16, "t": 17,
	"1": 18, "2": 19, "3": 20, "4": 21, "6": 22, "5": 23, "equal": 24, "9": 25, "7": 26, "minus": 27, "8": 28, "0": 29, "rbracket": 30, "o": 31, "u": 32, "lbracket": 33,
	"i": 34, "p": 35, "enter": 36, "l": 37, "j": 38, "apostrophe": 39, "k": 40, "semicolon": 41, "backslash": 42, "comma": 43, "slash": 44, "n": 45, "m": 46, "period": 47,
	"tab": 48, "space": 49, "grave": 50, "backspace": 51, "escape": 53, "super": 55, "shift": 56, "capslock": 57, "alt": 58, "ctrl": 59, "kpenter": 76,
	"f5": 96, "f6": 97, "f7": 98, "f3": 99, "f8": 100, "f9": 101, "f11": 103, "f10": 109, "f12": 111, "home": 115, "pageup": 116, "delete": 117, "f4": 118, "end": 119,
	"f2": 120, "pagedown": 121, "f1": 122, "left": 123, "right": 124, "down": 125, "up": 126}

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
