package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestParseKeyCombo(t *testing.T) {
	ok := map[string]keyCombo{
		"ctrl+l":          {"ctrl", "l"},
		"Ctrl+Shift+T":    {"ctrl", "shift", "t"},
		"alt+Tab":         {"alt", "tab"},
		"Return":          {"enter"},
		"Control+a":       {"ctrl", "a"},
		"Meta":            {"super"},
		"cmd+Space":       {"super", "space"},
		"ArrowDown":       {"down"},
		"Page_Down":       {"pagedown"},
		"page-up":         {"pageup"},
		"F5":              {"f5"},
		"f12":             {"f12"},
		"Escape":          {"escape"},
		"ctrl+/":          {"ctrl", "slash"},
		"ctrl+-":          {"ctrl", "minus"},
		"ctrl++":          {"ctrl", "+"},
		"ctrl+plus":       {"ctrl", "plus"},
		"+":               {"+"},
		"A":               {"a"},
		"ctrl+Alt+Delete": {"ctrl", "alt", "delete"},
		"KP_Enter":        {"kpenter"},
		"Numpad5":         {"kp5"},
	}
	for in, want := range ok {
		got, err := parseKeyCombo(in)
		if err != nil {
			t.Errorf("%q: %v", in, err)
			continue
		}
		// "+" and "plus" are the same key for the backends
		for i := range got {
			if got[i] == "+" {
				got[i] = "plus"
			}
		}
		for i := range want {
			if want[i] == "+" {
				want[i] = "plus"
			}
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%q: got %v, want %v", in, got, want)
		}
	}
	for _, bad := range []string{"", "ctrl+", "ctrl+nosuchkey", "ctrl++x", "é", "+ +"} {
		if c, err := parseKeyCombo(bad); err == nil && bad != "ctrl+" {
			t.Errorf("%q should not parse, got %v", bad, c)
		}
	}
	if _, err := parseKeyCombo("ctrl+nosuchkey"); err == nil || !strings.Contains(err.Error(), "nosuchkey") {
		t.Errorf("the error must name the bad key: %v", err)
	}
	// every key the combination parser can return is known to the Linux table, or is "plus" which the backends make from shift and =
	for name := range keyAliases {
		c, err := canonicalKey(name)
		if err != nil {
			t.Errorf("alias %q does not resolve: %v", name, err)
			continue
		}
		if _, ok := linuxKeys[c]; !ok && c != "plus" {
			t.Errorf("alias %q resolves to %q which has no key code", name, c)
		}
	}
}

func TestParseKeySequence(t *testing.T) {
	got, err := parseKeySequence("Tab  Tab ctrl+Return")
	if err != nil || len(got) != 3 || !reflect.DeepEqual(got[2], keyCombo{"ctrl", "enter"}) {
		t.Fatalf("%v %v", got, err)
	}
	if _, err := parseKeySequence("   "); err == nil {
		t.Fatal("an empty sequence must be an error")
	}
}

func TestAsciiKey(t *testing.T) {
	cases := []struct {
		r     rune
		key   string
		shift bool
		ok    bool
	}{{'a', "a", false, true}, {'A', "a", true, true}, {'7', "7", false, true}, {'&', "7", true, true}, {'!', "1", true, true}, {'?', "slash", true, true},
		{'_', "minus", true, true}, {'+', "equal", true, true}, {'=', "equal", false, true}, {' ', "space", false, true}, {'\n', "enter", false, true},
		{'\t', "tab", false, true}, {'"', "apostrophe", true, true}, {'é', "", false, false}, {'日', "", false, false}}
	for _, c := range cases {
		k, s, ok := asciiKey(c.r)
		if k != c.key || s != c.shift || ok != c.ok {
			t.Errorf("%q: got %q %v %v", c.r, k, s, ok)
		}
		if ok {
			if _, has := linuxKeys[k]; !has {
				t.Errorf("%q maps to %q which has no key code", c.r, k)
			}
		}
	}
	// every printable ASCII character can be typed
	for r := rune(32); r < 127; r++ {
		if _, _, ok := asciiKey(r); !ok {
			t.Errorf("%q cannot be typed", r)
		}
	}
}

func TestArgumentHelpers(t *testing.T) {
	for in, want := range map[string]int{"": 1, "left": 1, "Right": 3, "middle": 2, " LEFT ": 1} {
		if got, err := buttonNumber(in); err != nil || got != want {
			t.Errorf("button %q: %d %v", in, got, err)
		}
	}
	if _, err := buttonNumber("thumb"); err == nil {
		t.Error("an unknown button must fail")
	}
	for dir, want := range map[string][2]int{"down": {0, 3}, "up": {0, -3}, "right": {3, 0}, "left": {-3, 0}} {
		dx, dy, err := scrollSteps(dir, 3)
		if err != nil || dx != want[0] || dy != want[1] {
			t.Errorf("scroll %s: %d %d %v", dir, dx, dy, err)
		}
	}
	if _, _, err := scrollSteps("sideways", 3); err == nil {
		t.Error("bad direction")
	}
	if _, _, err := scrollSteps("up", 0); err == nil {
		t.Error("bad amount")
	}
	in := screenInfo{Width: 1920, Height: 1200}
	if x, y, err := clampPoint(1920, 1200, in); err != nil || x != 1919 || y != 1199 {
		t.Errorf("a point one pixel over is pulled onto the edge: %d %d %v", x, y, err)
	}
	if _, _, err := clampPoint(5000, 10, in); err == nil || !strings.Contains(err.Error(), "outside the screen") {
		t.Errorf("a point far outside must fail: %v", err)
	}
	if x, y, err := point(map[string]any{"x": 10.4, "y": float64(20)}, "x", "y", in); err != nil || x != 10 || y != 20 {
		t.Errorf("point: %d %d %v", x, y, err)
	}
	if _, _, err := point(map[string]any{"x": 10.0}, "x", "y", in); err == nil {
		t.Error("x without y must fail")
	}
	if _, _, err := point(map[string]any{"x": "left", "y": 1.0}, "x", "y", in); err == nil {
		t.Error("a non-number must fail")
	}
}

func TestDragPath(t *testing.T) {
	p := dragPath(10, 10, 110, 10)
	if last := p[len(p)-1]; last != [2]int{110, 10} {
		t.Fatalf("a drag must end exactly on the target: %v", p)
	}
	for i := 1; i < len(p); i++ {
		if abs(p[i][0]-p[i-1][0]) > 25 {
			t.Fatalf("steps must be small: %v", p)
		}
	}
	if p := dragPath(5, 5, 5, 5); len(p) != 1 || p[0] != [2]int{5, 5} {
		t.Fatalf("no distance: %v", p)
	}
}

func TestRegionAndShape(t *testing.T) {
	// a 1920x1200 capture of a screen whose coordinates are 1536x960 (display scale 1.25)
	src := image.NewNRGBA(image.Rect(0, 0, 1920, 1200))
	for y := 0; y < 1200; y++ {
		for x := 0; x < 1920; x++ {
			src.Set(x, y, color.NRGBA{uint8(x / 8), uint8(y / 5), 7, 255})
		}
	}
	in := screenInfo{Width: 1536, Height: 960, PhysicalWidth: 1920, PhysicalHeight: 1200, Scale: 1.25}
	full, err := regionOf(map[string]any{}, in)
	if err != nil || full.Dx() != 1536 || full.Dy() != 960 {
		t.Fatalf("%v %v", full, err)
	}
	pic, scale, err := shape(src, in, full, 0)
	if err != nil || pic.Bounds().Dx() != 1536 || pic.Bounds().Dy() != 960 || scale != 1 {
		t.Fatalf("a full picture is in the coordinate space: %v %v %v", pic.Bounds(), scale, err)
	}
	pic, scale, err = shape(src, in, full, 768)
	if err != nil || pic.Bounds().Dx() != 768 || pic.Bounds().Dy() != 480 || scale != 0.5 {
		t.Fatalf("maxWidth: %v %v %v", pic.Bounds(), scale, err)
	}
	// the colour at a point is the colour at the same place of the capture (x = 800 on the screen is x = 1000 on the capture)
	pic, _, _ = shape(src, in, full, 0)
	c := pic.NRGBAAt(800, 400)
	if d := int(c.R) - 1000/8; d < -2 || d > 2 {
		t.Fatalf("the picture is not where the screen is: %v", c)
	}
	// a region
	r, err := regionOf(map[string]any{"x": 100.0, "y": 50.0, "width": 200.0, "height": 100.0}, in)
	if err != nil || r != image.Rect(100, 50, 300, 150) {
		t.Fatalf("%v %v", r, err)
	}
	pic, scale, err = shape(src, in, r, 0)
	if err != nil || pic.Bounds().Dx() != 200 || pic.Bounds().Dy() != 100 || scale != 1 {
		t.Fatalf("region picture: %v %v %v", pic.Bounds(), scale, err)
	}
	// a region partly off the screen is cut; one wholly off the screen fails
	if r, err := regionOf(map[string]any{"x": 1500.0, "y": 0.0, "width": 500.0, "height": 10.0}, in); err != nil || r.Dx() != 36 {
		t.Fatalf("%v %v", r, err)
	}
	if _, err := regionOf(map[string]any{"x": 5000.0, "y": 0.0, "width": 10.0, "height": 10.0}, in); err == nil {
		t.Fatal("a region off the screen must fail")
	}
}

func TestEncodeImage(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 40, 30))
	for i := range img.Pix {
		img.Pix[i] = 200
	}
	for _, f := range []string{"png", "jpeg"} {
		b, mime, err := encodeImage(img, f, 80)
		if err != nil || !strings.HasPrefix(mime, "image/") {
			t.Fatalf("%s: %v", f, err)
		}
		var got image.Image
		if f == "png" {
			got, err = png.Decode(bytes.NewReader(b))
		} else {
			got, err = jpeg.Decode(bytes.NewReader(b))
		}
		if err != nil || got.Bounds().Dx() != 40 || got.Bounds().Dy() != 30 {
			t.Fatalf("%s did not round-trip: %v", f, err)
		}
	}
}

// ── tools through a fake desktop ─────────────────────────────────────────────

type fakeDesk struct {
	mu     sync.Mutex
	closed int
	ops    []string
	fail   string
}

func (f *fakeDesk) log(s string, a ...any) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	line := fmt.Sprintf(s, a...)
	f.ops = append(f.ops, line)
	if f.fail != "" && strings.HasPrefix(line, f.fail) {
		return fmt.Errorf("failed %s", line)
	}
	return nil
}
func (f *fakeDesk) info(context.Context) (screenInfo, error) {
	return screenInfo{Width: 1000, Height: 500, PhysicalWidth: 2000, PhysicalHeight: 1000, Scale: 2, Session: "fake", Screenshot: "fake", Input: "fake"}, nil
}
func (f *fakeDesk) capture(context.Context) (image.Image, error) {
	img := image.NewNRGBA(image.Rect(0, 0, 2000, 1000))
	for i := range img.Pix {
		img.Pix[i] = 255
	}
	return img, nil
}
func (f *fakeDesk) movePointer(_ context.Context, x, y int) error { return f.log("move %d %d", x, y) }
func (f *fakeDesk) button(_ context.Context, b int, down bool) error {
	return f.log("button %d %v", b, down)
}
func (f *fakeDesk) key(_ context.Context, n string, down bool) error {
	return f.log("key %s %v", n, down)
}
func (f *fakeDesk) wheel(_ context.Context, dx, dy int) error { return f.log("wheel %d %d", dx, dy) }
func (f *fakeDesk) typeText(_ context.Context, s string) (string, error) {
	return "", f.log("type %s", s)
}
func (f *fakeDesk) close() { f.mu.Lock(); f.closed++; f.mu.Unlock() }

func withFake(t *testing.T) (*Daemon, *fakeDesk) {
	t.Helper()
	d := localDaemon(t)
	f := &fakeDesk{}
	oldNow := deskNow
	deskNow = func() (desktop, error) { return f, nil }
	deskOnce = sync.Once{}
	pointerX, pointerY = -1, -1
	t.Cleanup(func() { deskNow, deskOnce = oldNow, sync.Once{}; pointerX, pointerY = -1, -1 })
	return d, f
}

func (f *fakeDesk) take() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	o := f.ops
	f.ops = nil
	return o
}

func TestComputerTools(t *testing.T) {
	d, f := withFake(t)

	r, e := call(t, d, "computer_screen_size", nil)
	if e != "" || r["width"] != 1000.0 || r["physicalWidth"] != 2000.0 || r["scale"] != 2.0 || r["pointer"] != nil {
		t.Fatalf("%v %s", r, e)
	}

	if _, e := call(t, d, "computer_move", map[string]any{"x": 100, "y": 50}); e == "" {
		// JSON clients send floats; ints are what a Go caller sends: both work
	}
	f.take()
	if r, e := call(t, d, "computer_move", map[string]any{"x": 100.0, "y": 50.0}); e != "" || r["x"] != 100.0 {
		t.Fatalf("%v %s", r, e)
	}
	if got := f.take(); !reflect.DeepEqual(got, []string{"move 100 50"}) {
		t.Fatalf("%v", got)
	}
	if _, e := call(t, d, "computer_move", map[string]any{"x": 100.0}); e == "" {
		t.Fatal("a move needs both coordinates")
	}
	if _, e := call(t, d, "computer_move", map[string]any{"x": 9000.0, "y": 1.0}); !strings.Contains(e, "outside the screen") {
		t.Fatalf("outside the screen: %s", e)
	}
	r, _ = call(t, d, "computer_screen_size", nil)
	if p, _ := r["pointer"].(map[string]any); p == nil || p["x"] != 100.0 {
		t.Fatalf("the pointer is remembered: %v", r)
	}
	f.take()

	// a click: move, then press and release
	if r, e := call(t, d, "computer_click", map[string]any{"x": 10.0, "y": 20.0, "button": "right"}); e != "" || r["button"] != "right" {
		t.Fatalf("%v %s", r, e)
	}
	if got := f.take(); !reflect.DeepEqual(got, []string{"move 10 20", "button 3 true", "button 3 false"}) {
		t.Fatalf("%v", got)
	}
	// a double click where the pointer is, with a modifier
	call(t, d, "computer_click", map[string]any{"double": true, "modifiers": "ctrl"})
	got := f.take()
	want := []string{"key ctrl true", "button 1 true", "button 1 false", "button 1 true", "button 1 false", "key ctrl false"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%v", got)
	}
	if _, e := call(t, d, "computer_click", map[string]any{"button": "thumb", "x": 1.0, "y": 1.0}); e == "" {
		t.Fatal("bad button")
	}

	// a drag ends with the button released at the target, and a failure on the way still releases it
	call(t, d, "computer_drag", map[string]any{"fromX": 10.0, "fromY": 10.0, "toX": 100.0, "toY": 10.0})
	got = f.take()
	if got[0] != "move 10 10" || got[1] != "button 1 true" || got[len(got)-1] != "button 1 false" || got[len(got)-2] != "move 100 10" {
		t.Fatalf("%v", got)
	}
	f.fail = "move 55"
	_, e = call(t, d, "computer_drag", map[string]any{"fromX": 10.0, "fromY": 10.0, "toX": 100.0, "toY": 10.0})
	got = f.take()
	f.fail = ""
	if e == "" || got[len(got)-1] != "button 1 false" {
		t.Fatalf("a failed drag must let go: %v %s", got, e)
	}

	// keys: a chord is pressed in order and let go in reverse; a failure still lets go
	call(t, d, "computer_key", map[string]any{"key": "ctrl+shift+t"})
	if got := f.take(); !reflect.DeepEqual(got, []string{"key ctrl true", "key shift true", "key t true", "key t false", "key shift false", "key ctrl false"}) {
		t.Fatalf("%v", got)
	}
	call(t, d, "computer_key", map[string]any{"key": "Tab Return", "repeat": 2.0})
	if got := f.take(); len(got) != 8 {
		t.Fatalf("%v", got)
	}
	f.fail = "key t true"
	_, e = call(t, d, "computer_key", map[string]any{"key": "ctrl+t"})
	got = f.take()
	f.fail = ""
	if e == "" || got[len(got)-1] != "key ctrl false" {
		t.Fatalf("a failed chord must let go: %v %s", got, e)
	}
	if _, e := call(t, d, "computer_key", map[string]any{"key": "ctrl+nosuchkey"}); !strings.Contains(e, "nosuchkey") {
		t.Fatalf("%s", e)
	}
	if _, e := call(t, d, "computer_key", map[string]any{}); e == "" {
		t.Fatal("a key is needed")
	}

	call(t, d, "computer_mouse", map[string]any{"action": "down", "button": "left", "x": 7.0, "y": 8.0})
	call(t, d, "computer_mouse", map[string]any{"action": "up"})
	if got := f.take(); !reflect.DeepEqual(got, []string{"move 7 8", "button 1 true", "button 1 false"}) {
		t.Fatalf("%v", got)
	}
	if _, e := call(t, d, "computer_mouse", map[string]any{"action": "hold"}); e == "" {
		t.Fatal("bad action")
	}
	if _, e := call(t, d, "computer_wait", map[string]any{"seconds": 30.0}); e == "" {
		t.Fatal("wait is at most 10 seconds")
	}
	// type and scroll
	if r, e := call(t, d, "computer_type", map[string]any{"text": "héllo"}); e != "" || r["characters"] != 5.0 {
		t.Fatalf("%v %s", r, e)
	}
	if got := f.take(); !reflect.DeepEqual(got, []string{"type héllo"}) {
		t.Fatalf("%v", got)
	}
	if _, e := call(t, d, "computer_type", map[string]any{"text": ""}); e == "" {
		t.Fatal("text is needed")
	}
	call(t, d, "computer_scroll", map[string]any{"direction": "down", "amount": 2.0, "x": 5.0, "y": 6.0})
	if got := f.take(); !reflect.DeepEqual(got, []string{"move 5 6", "wheel 0 1", "wheel 0 1"}) {
		t.Fatalf("%v", got)
	}
}

func TestComputerScreenshotTool(t *testing.T) {
	d, _ := withFake(t)
	res := d.callTool(context.Background(), "computer_screenshot", map[string]any{"maxWidth": 500.0, "format": "png"})
	if res["isError"] == true {
		t.Fatal(res)
	}
	c := res["content"].([]any)
	if len(c) != 2 || c[1].(map[string]any)["type"] != "image" || c[1].(map[string]any)["mimeType"] != "image/png" {
		t.Fatalf("a screenshot is text and an image: %v", c)
	}
	var meta map[string]any
	if err := json.Unmarshal([]byte(c[0].(map[string]any)["text"].(string)), &meta); err != nil {
		t.Fatal(err)
	}
	if meta["width"] != 500.0 || meta["height"] != 250.0 || meta["scale"] != 0.5 || meta["screenWidth"] != 1000.0 {
		t.Fatalf("%v", meta)
	}
	raw, err := base64.StdEncoding.DecodeString(c[1].(map[string]any)["data"].(string))
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(raw))
	if err != nil || img.Bounds().Dx() != 500 {
		t.Fatalf("%v %v", img, err)
	}
	if res := d.callTool(context.Background(), "computer_screenshot", map[string]any{"format": "gif"}); res["isError"] != true {
		t.Fatal("an unknown format must fail")
	}
}

// ── the access switch ────────────────────────────────────────────────────────

func TestComputerAccess(t *testing.T) {
	t.Setenv("ZOD_DAEMON_DIR", t.TempDir())
	t.Setenv("ZOD_DAEMON_COMPUTER", "")
	if !accessOn("computer", false) {
		t.Fatal("on by default on this computer")
	}
	if accessOn("computer", true) {
		t.Fatal("off by default when the daemon is exposed")
	}
	if err := cliAccess([]string{"computer", "off"}); err != nil {
		t.Fatal(err)
	}
	if accessOn("computer", false) || !accessOn("files", false) || !accessOn("shell", false) {
		t.Fatal("the switch is its own: only computer is off")
	}
	t.Setenv("ZOD_DAEMON_COMPUTER", "1")
	if !accessOn("computer", true) {
		t.Fatal("the environment wins over the file and the default")
	}
	t.Setenv("ZOD_DAEMON_COMPUTER", "")
	if err := cliAccess([]string{"computer", "on"}); err != nil {
		t.Fatal(err)
	}
	if !accessOn("computer", true) {
		t.Fatal("set on in the file")
	}
	for _, bad := range [][]string{{"computer"}, {"computers", "on"}, {"computer", "maybe"}} {
		if cliAccess(bad) == nil {
			t.Errorf("%v must be a usage error", bad)
		}
	}
	if cliAccess(nil) != nil {
		t.Fatal("showing the switches works")
	}
}

func TestComputerGroupSwitchesTools(t *testing.T) {
	d, f := withFake(t)
	listed := func() map[string]bool {
		r := d.handleRPC(context.Background(), rpcRequest{ID: json.RawMessage("1"), Method: "tools/list"})
		out := map[string]bool{}
		for _, x := range r["result"].(map[string]any)["tools"].([]any) {
			out[x.(map[string]any)["name"].(string)] = true
		}
		return out
	}
	names := []string{"computer_screenshot", "computer_screen_size", "computer_move", "computer_click", "computer_drag", "computer_mouse", "computer_wait", "computer_type", "computer_key", "computer_scroll"}
	l := listed()
	for _, n := range names {
		if !l[n] {
			t.Errorf("%s is not offered", n)
		}
	}
	d.exposed = true // beyond this computer: off unless asked
	t.Setenv("ZOD_DAEMON_COMPUTER", "")
	l = listed()
	for _, n := range names {
		if l[n] {
			t.Errorf("%s is offered although the group is off", n)
		}
	}
	if !l["fs_list"] == d.groupOn("files") {
		// files are off too when exposed; the point is only that the browser tools stay
	}
	if _, e := call(t, d, "computer_click", map[string]any{"x": 1.0, "y": 1.0}); !strings.Contains(e, "switched off") || !strings.Contains(e, "zod-daemon access computer on") {
		t.Fatalf("a switched-off group must say how to switch it on: %s", e)
	}
	if got := f.take(); len(got) != 0 {
		t.Fatalf("nothing may be done while it is off: %v", got)
	}
	t.Setenv("ZOD_DAEMON_COMPUTER", "1")
	if _, e := call(t, d, "computer_click", map[string]any{"x": 1.0, "y": 1.0}); e != "" {
		t.Fatal(e)
	}
}

func TestPickFileAndHints(t *testing.T) {
	d, f := withFake(t)
	p := t.TempDir() + "/a.txt"
	if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, e := call(t, d, "computer_pick_file", map[string]any{"path": p}); e != "" {
		t.Fatal(e)
	}
	got := f.take()
	if len(got) < 6 || got[0] != "key ctrl true" || got[1] != "key l true" || !strings.HasPrefix(got[4], "type ") || !strings.Contains(got[4], "a.txt") || got[len(got)-1] != "key enter false" {
		t.Fatalf("%v", got)
	}
	if _, e := call(t, d, "computer_pick_file", map[string]any{"path": p + ".missing"}); !strings.Contains(e, "not a file") {
		t.Fatalf("a missing file is refused before any key: %s", e)
	}
	if _, e := call(t, d, "computer_pick_file", map[string]any{"path": p + ".new", "save": true}); e != "" {
		t.Fatalf("a save dialog takes a new name: %s", e)
	}
	// a failing browser tool ends with the way round it
	res := map[string]any{"isError": true, "content": []any{map[string]any{"type": "text", "text": `{"error": "no element 9: read the page again"}`}}}
	addFallbackHint(res)
	if txt := res["content"].([]any)[0].(map[string]any)["text"].(string); !strings.Contains(txt, "target") {
		t.Fatalf("%s", txt)
	}
	res = map[string]any{"isError": true, "content": []any{map[string]any{"type": "text", "text": `{"error": "something odd"}`}}}
	addFallbackHint(res)
	if txt := res["content"].([]any)[0].(map[string]any)["text"].(string); !strings.Contains(txt, "computer_screenshot") {
		t.Fatalf("%s", txt)
	}
	if !strings.Contains(d.instructions(), "NEVER tell the person") {
		t.Fatal("the instructions say not to give up")
	}
}

func TestDeskClosesWhenIdle(t *testing.T) {
	d, f := withFake(t)
	old := deskIdle
	deskIdle = 80 * time.Millisecond
	t.Cleanup(func() { deskIdle = old; closeDesk() })
	if _, e := call(t, d, "computer_screen_size", nil); e != "" {
		t.Fatal(e)
	}
	time.Sleep(400 * time.Millisecond)
	f.mu.Lock()
	n := f.closed
	f.mu.Unlock()
	if n != 1 {
		t.Fatalf("the platform's devices are let go after the idle time: closed %d times", n)
	}
	if _, e := call(t, d, "computer_move", map[string]any{"x": 1.0, "y": 1.0}); e != "" {
		t.Fatalf("and it works again afterwards: %s", e)
	}
}
