package main

import "testing"

// every key an agent can name has a code on Windows, and on a Mac except for keys a Mac keyboard does not have
func TestPlatformKeyTables(t *testing.T) {
	for name := range linuxKeys {
		if _, ok := windowsVK[name]; !ok {
			t.Errorf("%q has no Windows virtual-key code", name)
		}
	}
	noMac := map[string]bool{"print": true, "scrolllock": true, "numlock": true, "pause": true, "insert": true, "compose": true,
		"f21": true, "f22": true, "f23": true, "f24": true}
	for name := range linuxKeys {
		if _, ok := macKeys[name]; !ok && !noMac[name] {
			t.Errorf("%q has no macOS key code", name)
		}
	}
	for name := range windowsVK {
		if _, ok := linuxKeys[name]; !ok {
			t.Errorf("%q is in the Windows table but is not a known key", name)
		}
	}
	for name := range extendedVK {
		if _, ok := windowsVK[name]; !ok {
			t.Errorf("extended key %q has no code", name)
		}
	}
}
