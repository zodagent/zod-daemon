package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// autostart: start at login, per system. Linux uses a systemd user unit, macOS a LaunchAgent, Windows the per-user Run key.
// Linux is tested; the macOS and Windows paths are written to each system's documented format and are not tested yet.
func cliAutostart(a []string) error {
	sub := "status"
	if len(a) > 0 {
		sub = a[0]
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	exe, _ = filepath.EvalSymlinks(exe)
	home, _ := os.UserHomeDir()
	switch runtime.GOOS {
	case "linux":
		unit := filepath.Join(home, ".config", "systemd", "user", "zod-daemon.service")
		switch sub {
		case "on":
			body := fmt.Sprintf("[Unit]\nDescription=Zod daemon\n\n[Service]\nExecStart=%q serve\nRestart=on-failure\nRestartSec=3\n\n[Install]\nWantedBy=default.target\n", exe)
			if err := os.MkdirAll(filepath.Dir(unit), 0o755); err != nil {
				return err
			}
			if err := os.WriteFile(unit, []byte(body), 0o644); err != nil {
				return err
			}
			_ = exec.Command("systemctl", "--user", "daemon-reload").Run()
			if out, err := exec.Command("systemctl", "--user", "enable", "zod-daemon.service").CombinedOutput(); err != nil {
				return fmt.Errorf("systemctl enable failed: %s", strings.TrimSpace(string(out)))
			}
			fmt.Println("will start at login (systemd user service). Start it now with: zod-daemon start")
		case "off":
			_ = exec.Command("systemctl", "--user", "disable", "zod-daemon.service").Run()
			_ = os.Remove(unit)
			_ = exec.Command("systemctl", "--user", "daemon-reload").Run()
			fmt.Println("will not start at login")
		default:
			_, e := os.Stat(unit)
			fmt.Println(map[bool]string{true: "starts at login", false: "does not start at login"}[e == nil])
		}
	case "darwin":
		plist := filepath.Join(home, "Library", "LaunchAgents", "com.zodagent.daemon.plist")
		switch sub {
		case "on":
			body := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>Label</key><string>com.zodagent.daemon</string>
<key>ProgramArguments</key><array><string>%s</string><string>serve</string></array>
<key>RunAtLoad</key><true/>
</dict></plist>
`, exe)
			if err := os.MkdirAll(filepath.Dir(plist), 0o755); err != nil {
				return err
			}
			if err := os.WriteFile(plist, []byte(body), 0o644); err != nil {
				return err
			}
			_ = exec.Command("launchctl", "load", "-w", plist).Run()
			fmt.Println("will start at login (LaunchAgent)")
		case "off":
			_ = exec.Command("launchctl", "unload", "-w", plist).Run()
			_ = os.Remove(plist)
			fmt.Println("will not start at login")
		default:
			_, e := os.Stat(plist)
			fmt.Println(map[bool]string{true: "starts at login", false: "does not start at login"}[e == nil])
		}
	case "windows":
		key := `HKCU\Software\Microsoft\Windows\CurrentVersion\Run`
		switch sub {
		case "on":
			// `start` returns at once and leaves the daemon running with no console window
			if out, err := exec.Command("reg", "add", key, "/v", "ZodDaemon", "/t", "REG_SZ", "/d", fmt.Sprintf(`"%s" start`, exe), "/f").CombinedOutput(); err != nil {
				return fmt.Errorf("reg add failed: %s", strings.TrimSpace(string(out)))
			}
			fmt.Println("will start at login")
		case "off":
			_ = exec.Command("reg", "delete", key, "/v", "ZodDaemon", "/f").Run()
			fmt.Println("will not start at login")
		default:
			err := exec.Command("reg", "query", key, "/v", "ZodDaemon").Run()
			fmt.Println(map[bool]string{true: "starts at login", false: "does not start at login"}[err == nil])
		}
	default:
		return fmt.Errorf("autostart is not supported on %s", runtime.GOOS)
	}
	return nil
}
