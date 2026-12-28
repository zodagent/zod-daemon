package main

import (
	"fmt"
	"strings"
	"unicode"
)

// Key names. A combination is written the way people write it ("ctrl+l", "Alt+Tab", "Return", "super") and also the way other tools write it
// ("Control+a", "Meta", "ArrowDown", "Page_Down"); every spelling becomes one canonical name, and a platform maps the canonical name to its own keys.

// keyCombo is the keys of one chord, in the order they are pressed (they are let go in reverse).
type keyCombo []string

// keyAliases: other spellings (lower case, without "_" and "-") → the canonical name.
var keyAliases = map[string]string{
	"control": "ctrl", "ctl": "ctrl", "lctrl": "ctrl", "rctrl": "ctrl", "controlleft": "ctrl", "controlright": "ctrl",
	"option": "alt", "opt": "alt", "lalt": "alt", "ralt": "alt", "altleft": "alt", "altright": "alt",
	"shiftleft": "shift", "shiftright": "shift", "lshift": "shift", "rshift": "shift",
	"meta": "super", "win": "super", "windows": "super", "cmd": "super", "command": "super", "lsuper": "super", "rsuper": "super", "metaleft": "super", "metaright": "super", "lmeta": "super",
	"return": "enter", "kpenter": "kpenter", "numpadenter": "kpenter",
	"esc": "escape", "del": "delete", "ins": "insert", "bksp": "backspace", "back": "backspace",
	"pgup": "pageup", "prior": "pageup", "pgdn": "pagedown", "pgdown": "pagedown", "next": "pagedown",
	"arrowup": "up", "arrowdown": "down", "arrowleft": "left", "arrowright": "right",
	"spacebar": "space", "caps": "capslock", "printscreen": "print", "prtsc": "print", "sysrq": "print",
	"menu": "compose", "apps": "compose", "break": "pause",
	"plus": "plus", "minus": "minus", "dash": "minus", "hyphen": "minus", "equals": "equal", "equal": "equal",
	"comma": "comma", "period": "period", "dot": "period", "fullstop": "period", "slash": "slash", "backslash": "backslash",
	"semicolon": "semicolon", "quote": "apostrophe", "apostrophe": "apostrophe", "grave": "grave", "backtick": "grave", "tilde": "grave",
	"bracketleft": "lbracket", "bracketright": "rbracket", "lbracket": "lbracket", "rbracket": "rbracket",
	"numpad0": "kp0", "numpad1": "kp1", "numpad2": "kp2", "numpad3": "kp3", "numpad4": "kp4", "numpad5": "kp5", "numpad6": "kp6", "numpad7": "kp7", "numpad8": "kp8", "numpad9": "kp9",
	"numpadadd": "kpplus", "numpadsubtract": "kpminus", "numpadmultiply": "kpasterisk", "numpaddivide": "kpslash", "numpaddecimal": "kpdot",
	"volumeup": "volumeup", "volumedown": "volumedown", "volumemute": "mute",
}

// single characters that stand for a key by themselves ("ctrl+/", "ctrl+-", "ctrl+,")
var keyChars = map[rune]string{
	'-': "minus", '=': "equal", ',': "comma", '.': "period", '/': "slash", '\\': "backslash", ';': "semicolon", '\'': "apostrophe", '`': "grave",
	'[': "lbracket", ']': "rbracket", '+': "plus", ' ': "space",
}

// linuxKeys maps the canonical names to Linux evdev key codes (input-event-codes.h). Keys are physical: the letter that comes out is the one of the
// person's keyboard layout, so these are right for the common US layout.
var linuxKeys = map[string]uint16{
	"escape": 1, "1": 2, "2": 3, "3": 4, "4": 5, "5": 6, "6": 7, "7": 8, "8": 9, "9": 10, "0": 11, "minus": 12, "equal": 13, "backspace": 14, "tab": 15,
	"q": 16, "w": 17, "e": 18, "r": 19, "t": 20, "y": 21, "u": 22, "i": 23, "o": 24, "p": 25, "lbracket": 26, "rbracket": 27, "enter": 28, "ctrl": 29,
	"a": 30, "s": 31, "d": 32, "f": 33, "g": 34, "h": 35, "j": 36, "k": 37, "l": 38, "semicolon": 39, "apostrophe": 40, "grave": 41, "shift": 42,
	"backslash": 43, "z": 44, "x": 45, "c": 46, "v": 47, "b": 48, "n": 49, "m": 50, "comma": 51, "period": 52, "slash": 53, "kpasterisk": 55, "alt": 56,
	"space": 57, "capslock": 58, "f1": 59, "f2": 60, "f3": 61, "f4": 62, "f5": 63, "f6": 64, "f7": 65, "f8": 66, "f9": 67, "f10": 68,
	"numlock": 69, "scrolllock": 70, "kp7": 71, "kp8": 72, "kp9": 73, "kpminus": 74, "kp4": 75, "kp5": 76, "kp6": 77, "kpplus": 78, "kp1": 79, "kp2": 80,
	"kp3": 81, "kp0": 82, "kpdot": 83, "f11": 87, "f12": 88, "kpenter": 96, "kpslash": 98, "print": 99, "home": 102, "up": 103,
	"pageup": 104, "left": 105, "right": 106, "end": 107, "down": 108, "pagedown": 109, "insert": 110, "delete": 111, "mute": 113, "volumedown": 114,
	"volumeup": 115, "pause": 119, "super": 125, "compose": 127,
	"f13": 183, "f14": 184, "f15": 185, "f16": 186, "f17": 187, "f18": 188, "f19": 189, "f20": 190, "f21": 191, "f22": 192, "f23": 193, "f24": 194,
	// "plus" is shift and "=" : see canonicalKey
}

// canonicalKey turns one word of a combination into its canonical name.
func canonicalKey(word string) (string, error) {
	w := strings.TrimSpace(word)
	if w == "" {
		return "", fmt.Errorf("an empty key in the combination")
	}
	if r := []rune(w); len(r) == 1 {
		if n, ok := keyChars[r[0]]; ok {
			return n, nil
		}
		l := unicode.ToLower(r[0])
		if _, ok := linuxKeys[string(l)]; ok {
			return string(l), nil
		}
		return "", fmt.Errorf("%q is not a key (for a character that is not on a key use computer_type)", w)
	}
	n := strings.ToLower(strings.NewReplacer("_", "", "-", "", " ", "").Replace(w))
	if a, ok := keyAliases[n]; ok {
		n = a
	}
	if n == "plus" {
		return "plus", nil
	}
	if _, ok := linuxKeys[n]; ok {
		return n, nil
	}
	return "", fmt.Errorf("%q is not a key name I know (examples: Return, Escape, Tab, ctrl, alt, shift, super, F5, Page_Down, ArrowLeft, a)", w)
}

// parseKeyCombo reads one chord: keys joined by "+". A "+" at the end is the plus key ("ctrl++").
func parseKeyCombo(s string) (keyCombo, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, fmt.Errorf("a key is needed")
	}
	var words []string
	if s == "+" {
		words = []string{"+"}
	} else if strings.HasSuffix(s, "+") {
		s = strings.TrimSuffix(s, "+")
		if strings.HasSuffix(s, "+") { // "ctrl++": the second one is the key
			s = strings.TrimSuffix(s, "+")
		}
		words = append(strings.Split(s, "+"), "+")
	} else {
		words = strings.Split(s, "+")
	}
	out := make(keyCombo, 0, len(words))
	for _, w := range words {
		k, err := canonicalKey(w)
		if err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, nil
}

// parseKeySequence reads one or more chords separated by spaces: "ctrl+l", "Tab Tab Return".
func parseKeySequence(s string) ([]keyCombo, error) {
	var out []keyCombo
	for _, f := range strings.Fields(s) {
		c, err := parseKeyCombo(f)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("a key is needed")
	}
	return out, nil
}

// asciiKey says which key and whether shift types the character on a US layout.
func asciiKey(r rune) (key string, shift bool, ok bool) {
	switch {
	case r >= 'a' && r <= 'z':
		return string(r), false, true
	case r >= 'A' && r <= 'Z':
		return string(unicode.ToLower(r)), true, true
	case r >= '0' && r <= '9':
		return string(r), false, true
	}
	switch r {
	case ' ':
		return "space", false, true
	case '\n', '\r':
		return "enter", false, true
	case '\t':
		return "tab", false, true
	}
	if k, ok := usUnshifted[r]; ok {
		return k, false, true
	}
	if k, ok := usShifted[r]; ok {
		return k, true, true
	}
	return "", false, false
}

var usUnshifted = map[rune]string{'-': "minus", '=': "equal", '[': "lbracket", ']': "rbracket", '\\': "backslash", ';': "semicolon", '\'': "apostrophe", '`': "grave", ',': "comma", '.': "period", '/': "slash"}

var usShifted = map[rune]string{'!': "1", '@': "2", '#': "3", '$': "4", '%': "5", '^': "6", '&': "7", '*': "8", '(': "9", ')': "0", '_': "minus", '+': "equal",
	'{': "lbracket", '}': "rbracket", '|': "backslash", ':': "semicolon", '"': "apostrophe", '~': "grave", '<': "comma", '>': "period", '?': "slash"}
