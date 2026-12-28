package main

// Key codes of the other platforms, keyed by the canonical key names of computer_keys.go. They sit here (and not in the platform files) so a test
// on any machine can check that every key an agent may name has a code everywhere.

// windowsVK are Windows virtual-key codes. extendedVK keys need the "extended key" flag.
var windowsVK = map[string]uint16{
	"escape": 0x1B, "1": 0x31, "2": 0x32, "3": 0x33, "4": 0x34, "5": 0x35, "6": 0x36, "7": 0x37, "8": 0x38, "9": 0x39, "0": 0x30,
	"minus": 0xBD, "equal": 0xBB, "backspace": 0x08, "tab": 0x09,
	"q": 0x51, "w": 0x57, "e": 0x45, "r": 0x52, "t": 0x54, "y": 0x59, "u": 0x55, "i": 0x49, "o": 0x4F, "p": 0x50, "lbracket": 0xDB, "rbracket": 0xDD,
	"enter": 0x0D, "ctrl": 0x11, "a": 0x41, "s": 0x53, "d": 0x44, "f": 0x46, "g": 0x47, "h": 0x48, "j": 0x4A, "k": 0x4B, "l": 0x4C,
	"semicolon": 0xBA, "apostrophe": 0xDE, "grave": 0xC0, "shift": 0x10, "backslash": 0xDC,
	"z": 0x5A, "x": 0x58, "c": 0x43, "v": 0x56, "b": 0x42, "n": 0x4E, "m": 0x4D, "comma": 0xBC, "period": 0xBE, "slash": 0xBF,
	"kpasterisk": 0x6A, "alt": 0x12, "space": 0x20, "capslock": 0x14,
	"f1": 0x70, "f2": 0x71, "f3": 0x72, "f4": 0x73, "f5": 0x74, "f6": 0x75, "f7": 0x76, "f8": 0x77, "f9": 0x78, "f10": 0x79, "f11": 0x7A, "f12": 0x7B,
	"f13": 0x7C, "f14": 0x7D, "f15": 0x7E, "f16": 0x7F, "f17": 0x80, "f18": 0x81, "f19": 0x82, "f20": 0x83, "f21": 0x84, "f22": 0x85, "f23": 0x86, "f24": 0x87,
	"numlock": 0x90, "scrolllock": 0x91, "kp7": 0x67, "kp8": 0x68, "kp9": 0x69, "kpminus": 0x6D, "kp4": 0x64, "kp5": 0x65, "kp6": 0x66, "kpplus": 0x6B,
	"kp1": 0x61, "kp2": 0x62, "kp3": 0x63, "kp0": 0x60, "kpdot": 0x6E, "kpenter": 0x0D, "kpslash": 0x6F, "print": 0x2C, "home": 0x24, "up": 0x26,
	"pageup": 0x21, "left": 0x25, "right": 0x27, "end": 0x23, "down": 0x28, "pagedown": 0x22, "insert": 0x2D, "delete": 0x2E, "mute": 0xAD,
	"volumedown": 0xAE, "volumeup": 0xAF, "pause": 0x13, "super": 0x5B, "compose": 0x5D,
}

var extendedVK = map[string]bool{"kpenter": true, "kpslash": true, "print": true, "home": true, "up": true, "pageup": true, "left": true, "right": true,
	"end": true, "down": true, "pagedown": true, "insert": true, "delete": true, "super": true, "compose": true}

// macKeys are macOS key codes (ANSI layout). A key that is not here does not exist on a Mac keyboard (print, scroll lock, ...).
var macKeys = map[string]int{"a": 0, "s": 1, "d": 2, "f": 3, "h": 4, "g": 5, "z": 6, "x": 7, "c": 8, "v": 9, "b": 11, "q": 12, "w": 13, "e": 14, "r": 15, "y": 16, "t": 17,
	"1": 18, "2": 19, "3": 20, "4": 21, "6": 22, "5": 23, "equal": 24, "9": 25, "7": 26, "minus": 27, "8": 28, "0": 29, "rbracket": 30, "o": 31, "u": 32, "lbracket": 33,
	"i": 34, "p": 35, "enter": 36, "l": 37, "j": 38, "apostrophe": 39, "k": 40, "semicolon": 41, "backslash": 42, "comma": 43, "slash": 44, "n": 45, "m": 46, "period": 47,
	"tab": 48, "space": 49, "grave": 50, "backspace": 51, "escape": 53, "super": 55, "shift": 56, "capslock": 57, "alt": 58, "ctrl": 59, "kpenter": 76,
	"f5": 96, "f6": 97, "f7": 98, "f3": 99, "f8": 100, "f9": 101, "f11": 103, "f13": 105, "f16": 106, "f14": 107, "f10": 109, "f12": 111, "f15": 113,
	"home": 115, "pageup": 116, "delete": 117, "f4": 118, "end": 119, "f2": 120, "pagedown": 121, "f1": 122, "left": 123, "right": 124, "down": 125, "up": 126,
	"kpdot": 65, "kpasterisk": 67, "kpplus": 69, "kpslash": 75, "kpminus": 78, "kp0": 82, "kp1": 83, "kp2": 84, "kp3": 85, "kp4": 86, "kp5": 87, "kp6": 88, "kp7": 89, "kp8": 91, "kp9": 92,
	"mute": 74, "volumeup": 72, "volumedown": 73, "f17": 64, "f18": 79, "f19": 80, "f20": 90}
