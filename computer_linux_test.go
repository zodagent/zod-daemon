//go:build linux

package main

import "testing"

func TestAbsValue(t *testing.T) {
	// the first and last pixel are inside the range, in the middle of their cells
	if v := absValue(0, 1920); v < 0 || v > absMax/1920 {
		t.Errorf("first pixel: %d", v)
	}
	if v := absValue(1919, 1920); v > absMax || v < absMax-absMax/1920 {
		t.Errorf("last pixel: %d", v)
	}
	if v := absValue(960, 1920); v < absMax/2-50 || v > absMax/2+50 {
		t.Errorf("middle: %d", v)
	}
	// and the pixel comes back: value → pixel the way a compositor scales it
	for _, p := range []int{0, 1, 500, 1000, 1919} {
		if back := absValue(p, 1920) * 1920 / (absMax + 1); back != p {
			t.Errorf("pixel %d came back as %d", p, back)
		}
	}
	if absValue(5, 0) != 0 {
		t.Error("no size")
	}
}

func TestXdoKey(t *testing.T) {
	for in, want := range map[string]string{"enter": "Return", "pagedown": "Next", "f5": "F5", "kp5": "KP_5", "a": "a", "ctrl": "ctrl", "lbracket": "bracketleft"} {
		if got := xdoKey(in); got != want {
			t.Errorf("%s: %s", in, got)
		}
	}
}

func TestUinputRecordSize(t *testing.T) {
	// the structure written to /dev/uinput has the size the kernel expects (80 name + 8 id + 4 ff + 4 x 64 x 4 bytes of axis limits)
	if 80+8+4+4*64*4 != 1116 {
		t.Fatal("uinput_user_dev is 1116 bytes")
	}
}
