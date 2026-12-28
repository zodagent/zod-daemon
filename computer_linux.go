//go:build linux

package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/png"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"github.com/godbus/dbus/v5"
)

// Linux. Input is written straight to /dev/uinput (a virtual keyboard and a virtual absolute pointer), which works the same on Wayland and on X11
// and needs no helper program, only the right to open /dev/uinput. Without it, xdotool (X11) is used when it is installed.
// A screenshot on Wayland goes through the desktop portal (org.freedesktop.portal.Screenshot); on X11 scrot, maim, ImageMagick's import or
// gnome-screenshot are used when they are there, and the portal otherwise.

type linuxDesk struct {
	ui       *uinputDevs
	xdo      string // path of xdotool, when it is the way to give input
	size     *screenInfo
	sizeAt   time.Time
	lastShot image.Rectangle // size of the last capture, when the display's size cannot be asked
}

func newDesktop() (desktop, error) { return &linuxDesk{}, nil }

func (l *linuxDesk) close() {
	if l.ui != nil {
		l.ui.close()
		l.ui = nil
	}
}

func sessionType() string {
	if s := strings.ToLower(os.Getenv("XDG_SESSION_TYPE")); s == "wayland" || s == "x11" {
		return s
	}
	if os.Getenv("WAYLAND_DISPLAY") != "" {
		return "wayland"
	}
	if os.Getenv("DISPLAY") != "" {
		return "x11"
	}
	return "unknown"
}

func noScreenMsg() string {
	return "there is no graphical session this daemon can reach (no WAYLAND_DISPLAY or DISPLAY). Start the daemon from the desktop session of the person (the systemd user service of `zod-daemon autostart on` normally has it) and, on a server, there is no screen to control"
}

// uinputWritable says whether this process may open /dev/uinput, and why not.
func uinputWritable() error {
	f, err := os.OpenFile("/dev/uinput", os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	return f.Close()
}

const uinputHelp = "to let it, run once (as root): `sudo setfacl -m u:$USER:rw /dev/uinput` (until the next boot), or permanently: a udev rule `KERNEL==\"uinput\", GROUP=\"input\", MODE=\"0660\", TAG+=\"uaccess\"` in /etc/udev/rules.d/60-zod-uinput.rules, then `sudo udevadm control --reload && sudo udevadm trigger`"

func (l *linuxDesk) inputKind() string {
	if err := uinputWritable(); err == nil {
		return "uinput"
	}
	if p, err := exec.LookPath("xdotool"); err == nil && os.Getenv("DISPLAY") != "" {
		l.xdo = p
		return "xdotool"
	}
	return ""
}

func (l *linuxDesk) screenshotKind() string {
	s := sessionType()
	if s == "x11" {
		for _, c := range x11Shots {
			if _, err := exec.LookPath(c[0]); err == nil {
				return c[0]
			}
		}
	}
	if s == "wayland" && !strings.Contains(strings.ToUpper(os.Getenv("XDG_CURRENT_DESKTOP")), "GNOME") {
		if _, err := exec.LookPath("grim"); err == nil {
			return "grim"
		}
	}
	return "portal"
}

func (l *linuxDesk) info(ctx context.Context) (screenInfo, error) {
	in := screenInfo{Session: sessionType(), Screenshot: l.screenshotKind(), Scale: 1}
	if in.Session == "unknown" {
		return in, errors.New(noScreenMsg())
	}
	if k := l.inputKind(); k != "" {
		in.Input = k
	} else {
		in.Input = "none (cannot open /dev/uinput: " + uinputHelp + ")"
	}
	if l.size == nil || time.Since(l.sizeAt) > 5*time.Second {
		w, h, pw, ph, err := l.displaySize(ctx)
		if err != nil {
			return in, err
		}
		l.size, l.sizeAt = &screenInfo{Width: w, Height: h, PhysicalWidth: pw, PhysicalHeight: ph}, time.Now()
	}
	in.Width, in.Height, in.PhysicalWidth, in.PhysicalHeight = l.size.Width, l.size.Height, l.size.PhysicalWidth, l.size.PhysicalHeight
	if in.Width > 0 {
		in.Scale = float64(in.PhysicalWidth) / float64(in.Width)
	}
	return in, nil
}

var reDims = regexp.MustCompile(`(\d{3,5})x(\d{3,5})`)

// displaySize finds the size of the desktop in the pixels windows are laid out in (and the real pixels): from GNOME's display configuration, from
// X, or from a screenshot when nothing else answers.
func (l *linuxDesk) displaySize(ctx context.Context) (w, h, pw, ph int, err error) {
	if w, h, pw, ph, err = mutterSize(ctx); err == nil {
		return
	}
	if os.Getenv("DISPLAY") != "" {
		for _, c := range [][]string{{"xdpyinfo"}, {"xrandr", "--current"}} {
			if _, e := exec.LookPath(c[0]); e != nil {
				continue
			}
			out, e := exec.CommandContext(ctx, c[0], c[1:]...).Output()
			if e != nil {
				continue
			}
			var m []string
			if c[0] == "xdpyinfo" {
				m = regexp.MustCompile(`dimensions:\s+(\d+)x(\d+)`).FindStringSubmatch(string(out))
			} else {
				m = regexp.MustCompile(`current (\d+) x (\d+)`).FindStringSubmatch(string(out))
			}
			if len(m) == 3 {
				w, _ = strconv.Atoi(m[1])
				h, _ = strconv.Atoi(m[2])
				return w, h, w, h, nil
			}
		}
	}
	// last resort: look at the screen
	img, e := l.capture(ctx)
	if e != nil {
		return 0, 0, 0, 0, e
	}
	b := img.Bounds()
	return b.Dx(), b.Dy(), b.Dx(), b.Dy(), nil
}

// mutterSize asks GNOME's display configuration (no approval needed) for the layout of the monitors.
func mutterSize(ctx context.Context) (w, h, pw, ph int, err error) {
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		return 0, 0, 0, 0, err
	}
	defer conn.Close()
	var serial uint32
	type monID struct{ Connector, Vendor, Product, Serial string }
	type mode struct {
		ID        string
		W, H      int32
		Rate      float64
		PrefScale float64
		Scales    []float64
		Props     map[string]dbus.Variant
	}
	var monitors []struct {
		ID    monID
		Modes []mode
		Props map[string]dbus.Variant
	}
	var logical []struct {
		X, Y      int32
		Scale     float64
		Transform uint32
		Primary   bool
		Monitors  []monID
		Props     map[string]dbus.Variant
	}
	var props map[string]dbus.Variant
	cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	call := conn.Object("org.gnome.Mutter.DisplayConfig", "/org/gnome/Mutter/DisplayConfig").CallWithContext(cctx, "org.gnome.Mutter.DisplayConfig.GetCurrentState", 0)
	if call.Err != nil {
		return 0, 0, 0, 0, call.Err
	}
	if err = call.Store(&serial, &monitors, &logical, &props); err != nil {
		return 0, 0, 0, 0, err
	}
	// "layout-mode" 1: logical sizes are the mode's pixels divided by the scale; 2: they are the mode's pixels
	layoutLogical := true
	if v, ok := props["layout-mode"]; ok {
		if m, ok := v.Value().(uint32); ok && m == 2 {
			layoutLogical = false
		}
	}
	var maxX, maxY, maxPX, maxPY float64
	for _, lm := range logical {
		// the current mode of the monitor this logical monitor shows
		var mw, mh float64
		found := false
		for _, mon := range monitors {
			if len(lm.Monitors) == 0 || mon.ID.Connector != lm.Monitors[0].Connector {
				continue
			}
			for _, m := range mon.Modes {
				if cur, ok := m.Props["is-current"]; ok && cur.Value() == true {
					mw, mh, found = float64(m.W), float64(m.H), true
				}
			}
		}
		if !found {
			continue
		}
		if lm.Transform%2 == 1 { // rotated a quarter turn
			mw, mh = mh, mw
		}
		lw, lh := mw, mh
		if layoutLogical && lm.Scale > 0 {
			lw, lh = mw/lm.Scale, mh/lm.Scale
		}
		maxX, maxY = max(maxX, float64(lm.X)+lw), max(maxY, float64(lm.Y)+lh)
		maxPX, maxPY = max(maxPX, float64(lm.X)+mw), max(maxPY, float64(lm.Y)+mh)
	}
	if maxX == 0 || maxY == 0 {
		return 0, 0, 0, 0, errors.New("GNOME reported no monitor")
	}
	return int(maxX + 0.5), int(maxY + 0.5), int(maxPX + 0.5), int(maxPY + 0.5), nil
}

// ── screenshots ──────────────────────────────────────────────────────────────

var x11Shots = [][]string{
	{"scrot", "-o", "-z", "FILE"},
	{"maim", "FILE"},
	{"import", "-window", "root", "FILE"},
	{"gnome-screenshot", "-f", "FILE"},
}

func (l *linuxDesk) capture(ctx context.Context) (image.Image, error) {
	if sessionType() == "unknown" {
		return nil, errors.New(noScreenMsg())
	}
	var img image.Image
	var err error
	switch kind := l.screenshotKind(); kind {
	case "portal":
		img, err = portalScreenshot(ctx)
	case "grim":
		img, err = runShot(ctx, []string{"grim", "FILE"})
	default:
		for _, c := range x11Shots {
			if c[0] == kind {
				img, err = runShot(ctx, c)
			}
		}
		if img == nil && err == nil {
			err = fmt.Errorf("%s did not make a picture", kind)
		}
	}
	if err == nil {
		l.lastShot = img.Bounds()
	}
	return img, err
}

// runShot runs a screenshot program that writes a PNG file and reads it.
func runShot(ctx context.Context, argv []string) (image.Image, error) {
	dir, err := os.MkdirTemp("", "zod-shot")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	file := filepath.Join(dir, "screen.png")
	args := make([]string, len(argv)-1)
	for i, a := range argv[1:] {
		args[i] = strings.ReplaceAll(a, "FILE", file)
	}
	cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if out, err := exec.CommandContext(cctx, argv[0], args...).CombinedOutput(); err != nil {
		return nil, fmt.Errorf("%s failed: %v %s", argv[0], err, strings.TrimSpace(string(out)))
	}
	return decodePNGFile(file)
}

func decodePNGFile(p string) (image.Image, error) {
	f, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	img, err := png.Decode(f)
	if err != nil {
		return nil, fmt.Errorf("the screenshot is not a PNG picture: %w", err)
	}
	return img, nil
}

const portalApprove = "The desktop asked the person (a dialog on their screen) whether this program may take screenshots, and it was not allowed or not answered. " +
	"Only the person can approve it: on their screen, choose Allow / Share in the dialog that says it wants to take a screenshot (GNOME shows it once and remembers the answer). " +
	"If they chose \"Don't allow\" earlier, they can undo it in Settings > Privacy & Security > Screen Sharing or Screenshots (Application permissions), or by running `flatpak permission-reset` / `gsettings reset-recursively org.gnome.desktop.privacy`. Then call computer_screenshot again."

// portalScreenshot asks the desktop portal for a screenshot without a dialog of its own (interactive: false). The first time the desktop may ask the
// person to allow it; the call waits for that answer.
func portalScreenshot(ctx context.Context) (image.Image, error) {
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		return nil, fmt.Errorf("cannot reach the desktop's D-Bus session bus (%v): the daemon must run inside the person's desktop session", err)
	}
	defer conn.Close()
	token := "zod" + randomHex(6)
	sender := strings.ReplaceAll(strings.TrimPrefix(conn.Names()[0], ":"), ".", "_")
	reqPath := dbus.ObjectPath("/org/freedesktop/portal/desktop/request/" + sender + "/" + token)
	ch := make(chan *dbus.Signal, 8)
	conn.Signal(ch)
	if err := conn.AddMatchSignal(dbus.WithMatchObjectPath(reqPath), dbus.WithMatchInterface("org.freedesktop.portal.Request"), dbus.WithMatchMember("Response")); err != nil {
		return nil, err
	}
	var handle dbus.ObjectPath
	portal := conn.Object("org.freedesktop.portal.Desktop", "/org/freedesktop/portal/desktop")
	opts := map[string]dbus.Variant{"handle_token": dbus.MakeVariant(token), "interactive": dbus.MakeVariant(false)}
	if err := portal.CallWithContext(ctx, "org.freedesktop.portal.Screenshot.Screenshot", 0, "", opts).Store(&handle); err != nil {
		return nil, fmt.Errorf("the desktop portal's screenshot call failed: %v (is xdg-desktop-portal and its GNOME/KDE backend installed and running?)", err)
	}
	if handle != reqPath && handle != "" { // an old portal does not honour the token: listen on the path it gave
		_ = conn.AddMatchSignal(dbus.WithMatchObjectPath(handle), dbus.WithMatchInterface("org.freedesktop.portal.Request"), dbus.WithMatchMember("Response"))
	}
	wait := time.NewTimer(2 * time.Minute) // the person may need a moment to find the dialog
	defer wait.Stop()
	for {
		select {
		case <-ctx.Done():
			_ = conn.Object("org.freedesktop.portal.Desktop", handle).Call("org.freedesktop.portal.Request.Close", 0)
			return nil, ctx.Err()
		case <-wait.C:
			_ = conn.Object("org.freedesktop.portal.Desktop", handle).Call("org.freedesktop.portal.Request.Close", 0)
			return nil, errors.New("no answer from the desktop for 2 minutes. " + portalApprove)
		case sig := <-ch:
			if sig.Name != "org.freedesktop.portal.Request.Response" || len(sig.Body) < 2 {
				continue
			}
			code, _ := sig.Body[0].(uint32)
			res, _ := sig.Body[1].(map[string]dbus.Variant)
			if code != 0 {
				return nil, fmt.Errorf("the desktop refused the screenshot (response %d). %s", code, portalApprove)
			}
			uri, _ := res["uri"].Value().(string)
			u, err := url.Parse(uri)
			if err != nil || u.Scheme != "file" {
				return nil, fmt.Errorf("the desktop portal answered without a picture file (%q)", uri)
			}
			img, err := decodePNGFile(u.Path)
			if err == nil {
				// the portal leaves the file in the person's Pictures folder; it was made for this call, so take it away again
				if fi, e := os.Stat(u.Path); e == nil && time.Since(fi.ModTime()) < 2*time.Minute && strings.HasSuffix(strings.ToLower(u.Path), ".png") {
					_ = os.Remove(u.Path)
				}
			}
			return img, err
		}
	}
}

// ── input: /dev/uinput ───────────────────────────────────────────────────────

const (
	evSyn, evKey, evRel, evAbs = 0, 1, 2, 3
	relHWheel, relWheel        = 6, 8
	absX, absY                 = 0, 1
	btnLeft, btnRight, btnMid  = 0x110, 0x111, 0x112
	absMax                     = 65535

	uiSetEvBit   = 0x40045564
	uiSetKeyBit  = 0x40045565
	uiSetRelBit  = 0x40045566
	uiSetAbsBit  = 0x40045567
	uiDevCreate  = 0x5501
	uiDevDestroy = 0x5502
)

type uinputDev struct{ f *os.File }

func ioctl(f *os.File, req, arg uintptr) error {
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), req, arg); e != 0 {
		return e
	}
	return nil
}

// newUinput creates a virtual input device named name that can send the given event kinds, keys, relative axes and absolute axes.
func newUinput(name string, keys, rels, abss []int) (*uinputDev, error) {
	f, err := os.OpenFile("/dev/uinput", os.O_WRONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	fail := func(e error) (*uinputDev, error) { f.Close(); return nil, e }
	set := func(req uintptr, v int) error { return ioctl(f, req, uintptr(v)) }
	if len(keys) > 0 {
		_ = set(uiSetEvBit, evKey)
		for _, k := range keys {
			if err := set(uiSetKeyBit, k); err != nil {
				return fail(err)
			}
		}
	}
	if len(rels) > 0 {
		_ = set(uiSetEvBit, evRel)
		for _, r := range rels {
			if err := set(uiSetRelBit, r); err != nil {
				return fail(err)
			}
		}
	}
	if len(abss) > 0 {
		_ = set(uiSetEvBit, evAbs)
		for _, a := range abss {
			if err := set(uiSetAbsBit, a); err != nil {
				return fail(err)
			}
		}
	}
	_ = set(uiSetEvBit, evSyn)
	// struct uinput_user_dev: name[80], id {bustype, vendor, product, version}, ff_effects_max, absmax[64], absmin[64], absfuzz[64], absflat[64]
	buf := make([]byte, 80+8+4+4*64*4)
	copy(buf, name)
	binary.LittleEndian.PutUint16(buf[80:], 0x06) // BUS_VIRTUAL
	binary.LittleEndian.PutUint16(buf[82:], 0x5a6f)
	binary.LittleEndian.PutUint16(buf[84:], 0x0001)
	binary.LittleEndian.PutUint16(buf[86:], 1)
	for _, a := range abss {
		binary.LittleEndian.PutUint32(buf[92+4*a:], uint32(absMax))
	}
	if _, err := f.Write(buf); err != nil {
		return fail(err)
	}
	if err := ioctl(f, uiDevCreate, 0); err != nil {
		return fail(err)
	}
	return &uinputDev{f}, nil
}

// send writes events and a sync report: each event is {type, code, value}.
func (u *uinputDev) send(ev ...[3]int) error {
	tv := int(unsafe.Sizeof(syscall.Timeval{}))
	rec := tv + 8
	buf := make([]byte, rec*(len(ev)+1))
	put := func(i int, t, c uint16, v int32) {
		o := i * rec
		binary.LittleEndian.PutUint16(buf[o+tv:], t)
		binary.LittleEndian.PutUint16(buf[o+tv+2:], c)
		binary.LittleEndian.PutUint32(buf[o+tv+4:], uint32(v))
	}
	for i, e := range ev {
		put(i, uint16(e[0]), uint16(e[1]), int32(e[2]))
	}
	put(len(ev), evSyn, 0, 0)
	_, err := u.f.Write(buf)
	return err
}

func (u *uinputDev) close() {
	_ = ioctl(u.f, uiDevDestroy, 0)
	u.f.Close()
}

type uinputDevs struct {
	kbd, ptr *uinputDev
}

func (d *uinputDevs) close() {
	d.kbd.close()
	d.ptr.close()
}

// devs creates the virtual devices on first use. The desktop needs a moment to notice a new device.
func (l *linuxDesk) devs(ctx context.Context) (*uinputDevs, error) {
	if l.ui != nil {
		return l.ui, nil
	}
	var keys []int
	for _, c := range linuxKeys {
		keys = append(keys, int(c))
	}
	kbd, err := newUinput("Zod virtual keyboard", keys, nil, nil)
	if err != nil {
		return nil, uinputErr(err)
	}
	ptr, err := newUinput("Zod virtual pointer", []int{btnLeft, btnRight, btnMid}, []int{relWheel, relHWheel}, []int{absX, absY})
	if err != nil {
		kbd.close()
		return nil, uinputErr(err)
	}
	l.ui = &uinputDevs{kbd, ptr}
	sleep(ctx, 700*time.Millisecond)
	return l.ui, nil
}

func uinputErr(err error) error {
	if errors.Is(err, os.ErrPermission) {
		return fmt.Errorf("this program may not use /dev/uinput (permission denied); %s", uinputHelp)
	}
	if errors.Is(err, os.ErrNotExist) {
		return errors.New("/dev/uinput does not exist: the kernel's uinput module is not loaded (sudo modprobe uinput)")
	}
	return fmt.Errorf("cannot create a virtual input device: %v", err)
}

// absValue maps a pixel to the centre of its cell of the pointer's 0..absMax range.
func absValue(p, size int) int {
	if size <= 0 {
		return 0
	}
	return min(max(int((float64(p)+0.5)/float64(size)*absMax), 0), absMax)
}

func (l *linuxDesk) input(ctx context.Context) (usesXdo bool, err error) {
	if l.ui != nil {
		return false, nil
	}
	switch l.inputKind() {
	case "uinput":
		return false, nil
	case "xdotool":
		return true, nil
	}
	return false, uinputErr(uinputWritable())
}

func (l *linuxDesk) movePointer(ctx context.Context, x, y int) error {
	if xdo, err := l.input(ctx); err != nil {
		return err
	} else if xdo {
		// xdotool works in the X screen's pixels, which are the physical ones
		return l.xdotool(ctx, "mousemove", strconv.Itoa(int(float64(x)*l.scale())), strconv.Itoa(int(float64(y)*l.scale())))
	}
	u, err := l.devs(ctx)
	if err != nil {
		return err
	}
	return u.ptr.send([3]int{evAbs, absX, absValue(x, l.size.Width)}, [3]int{evAbs, absY, absValue(y, l.size.Height)})
}

func (l *linuxDesk) scale() float64 {
	if l.size != nil && l.size.Width > 0 {
		return float64(l.size.PhysicalWidth) / float64(l.size.Width)
	}
	return 1
}

func (l *linuxDesk) button(ctx context.Context, b int, down bool) error {
	if xdo, err := l.input(ctx); err != nil {
		return err
	} else if xdo {
		return l.xdotool(ctx, map[bool]string{true: "mousedown", false: "mouseup"}[down], strconv.Itoa(b))
	}
	u, err := l.devs(ctx)
	if err != nil {
		return err
	}
	code := map[int]int{1: btnLeft, 2: btnMid, 3: btnRight}[b]
	return u.ptr.send([3]int{evKey, code, map[bool]int{true: 1, false: 0}[down]})
}

func (l *linuxDesk) wheel(ctx context.Context, dx, dy int) error {
	if xdo, err := l.input(ctx); err != nil {
		return err
	} else if xdo {
		n := map[[2]int]string{{0, 1}: "5", {0, -1}: "4", {1, 0}: "7", {-1, 0}: "6"}[[2]int{dx, dy}]
		if n == "" {
			return nil
		}
		return l.xdotool(ctx, "click", n)
	}
	u, err := l.devs(ctx)
	if err != nil {
		return err
	}
	var ev [][3]int
	if dy != 0 {
		ev = append(ev, [3]int{evRel, relWheel, -dy}) // the wheel reports "up" as positive
	}
	if dx != 0 {
		ev = append(ev, [3]int{evRel, relHWheel, dx})
	}
	return u.ptr.send(ev...)
}

func (l *linuxDesk) key(ctx context.Context, name string, down bool) error {
	if xdo, err := l.input(ctx); err != nil {
		return err
	} else if xdo {
		return l.xdotool(ctx, map[bool]string{true: "keydown", false: "keyup"}[down], xdoKey(name))
	}
	u, err := l.devs(ctx)
	if err != nil {
		return err
	}
	v := map[bool]int{true: 1, false: 0}[down]
	if name == "plus" { // shift and the = key
		if down {
			return u.kbd.send([3]int{evKey, int(linuxKeys["shift"]), 1}, [3]int{evKey, int(linuxKeys["equal"]), 1})
		}
		return u.kbd.send([3]int{evKey, int(linuxKeys["equal"]), 0}, [3]int{evKey, int(linuxKeys["shift"]), 0})
	}
	code, ok := linuxKeys[name]
	if !ok {
		return fmt.Errorf("no key %q on this computer", name)
	}
	return u.kbd.send([3]int{evKey, int(code), v})
}

func (l *linuxDesk) typeText(ctx context.Context, text string) (string, error) {
	if xdo, err := l.input(ctx); err != nil {
		return "", err
	} else if xdo {
		return "", l.xdotool(ctx, "type", "--delay", strconv.Itoa(int(typeDelay(ctx)/time.Millisecond)), "--", text)
	}
	delay := typeDelay(ctx)
	tap := func(key string, shift bool) error {
		if shift {
			if err := l.key(ctx, "shift", true); err != nil {
				return err
			}
		}
		err := l.key(ctx, key, true)
		sleep(ctx, delay)
		if e := l.key(ctx, key, false); err == nil {
			err = e
		}
		if shift {
			if e := l.key(ctx, "shift", false); err == nil {
				err = e
			}
		}
		sleep(ctx, delay)
		return err
	}
	unicode := 0
	for _, r := range text {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if k, shift, ok := asciiKey(r); ok {
			if err := tap(k, shift); err != nil {
				return "", err
			}
			continue
		}
		// a character with no key on a US keyboard: GTK's Ctrl+Shift+U, the hex code, then Space
		unicode++
		if err := l.key(ctx, "ctrl", true); err != nil {
			return "", err
		}
		_ = l.key(ctx, "shift", true)
		err := tap("u", false)
		_ = l.key(ctx, "shift", false)
		_ = l.key(ctx, "ctrl", false)
		if err != nil {
			return "", err
		}
		for _, h := range strconv.FormatInt(int64(r), 16) {
			if err := tap(string(h), false); err != nil {
				return "", err
			}
		}
		if err := tap("space", false); err != nil {
			return "", err
		}
		sleep(ctx, 150*time.Millisecond) // the input method commits the character; keys that come at once can be lost
	}
	if unicode > 0 {
		return fmt.Sprintf("%d character(s) are not on a US keyboard and were entered with Ctrl+Shift+U and their code, which GTK apps (and IBus) understand; other apps may show something else. Check the result with computer_screenshot.", unicode), nil
	}
	return "", nil
}

// ── xdotool (X11, when uinput is not allowed) ────────────────────────────────

func (l *linuxDesk) xdotool(ctx context.Context, args ...string) error {
	cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if out, err := exec.CommandContext(cctx, l.xdo, args...).CombinedOutput(); err != nil {
		return fmt.Errorf("xdotool %s failed: %v %s", args[0], err, bytes.TrimSpace(out))
	}
	return nil
}

var xdoNames = map[string]string{"enter": "Return", "escape": "Escape", "backspace": "BackSpace", "delete": "Delete", "insert": "Insert", "home": "Home", "end": "End",
	"pageup": "Prior", "pagedown": "Next", "up": "Up", "down": "Down", "left": "Left", "right": "Right", "tab": "Tab", "space": "space", "capslock": "Caps_Lock",
	"print": "Print", "pause": "Pause", "compose": "Menu", "ctrl": "ctrl", "alt": "alt", "shift": "shift", "super": "super", "numlock": "Num_Lock", "scrolllock": "Scroll_Lock",
	"minus": "minus", "equal": "equal", "comma": "comma", "period": "period", "slash": "slash", "backslash": "backslash", "semicolon": "semicolon", "apostrophe": "apostrophe",
	"grave": "grave", "lbracket": "bracketleft", "rbracket": "bracketright", "plus": "plus", "kpenter": "KP_Enter", "kpplus": "KP_Add", "kpminus": "KP_Subtract",
	"kpasterisk": "KP_Multiply", "kpslash": "KP_Divide", "kpdot": "KP_Decimal", "mute": "XF86AudioMute", "volumeup": "XF86AudioRaiseVolume", "volumedown": "XF86AudioLowerVolume"}

func xdoKey(name string) string {
	if n, ok := xdoNames[name]; ok {
		return n
	}
	if strings.HasPrefix(name, "kp") && len(name) == 3 {
		return "KP_" + name[2:]
	}
	if len(name) > 1 && name[0] == 'f' { // F1 ... F24
		return "F" + name[1:]
	}
	return name
}
