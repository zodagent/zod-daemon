package main

import (
	"fmt"
	"os"
	"strings"
)

func envBool(name string) (bool, bool) {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(name))) {
	case "1", "true", "on", "yes":
		return true, true
	case "0", "false", "off", "no":
		return false, true
	}
	return false, false
}

// accessOn says whether a tool group (files, shell or computer) or the extension's own pairing is switched on: the environment first (ZOD_DAEMON_FILES, ZOD_DAEMON_SHELL, ZOD_DAEMON_COMPUTER, ZOD_DAEMON_PAIRING), then
// config.json, then the default (on for a daemon that listens on this computer only, off beyond it). The browser group is always on.
func accessOn(group string, exposed bool) bool {
	var env string
	var set *bool
	cfg := loadConfig()
	switch group {
	case "files":
		env, set = "ZOD_DAEMON_FILES", cfg.Files
	case "shell":
		env, set = "ZOD_DAEMON_SHELL", cfg.Shell
	case "computer":
		env, set = "ZOD_DAEMON_COMPUTER", cfg.Computer
	case "pairing":
		env, set = "ZOD_DAEMON_PAIRING", cfg.Pairing
	case "sessions":
		env, set = "ZOD_DAEMON_SESSIONS", cfg.Sessions
	default:
		return true
	}
	if v, ok := envBool(env); ok {
		return v
	}
	if set != nil {
		return *set
	}
	return !exposed
}

func (d *Daemon) groupOn(group string) bool { return accessOn(group, d.exposed) }

// accessGroups are the switches `zod-daemon access` knows, in the order it shows them.
var accessGroups = []string{"files", "shell", "computer", "pairing", "sessions"}

// configSwitch is the place in config.json that holds a switch.
func configSwitch(cfg *Config, group string) **bool {
	switch group {
	case "files":
		return &cfg.Files
	case "shell":
		return &cfg.Shell
	case "computer":
		return &cfg.Computer
	case "pairing":
		return &cfg.Pairing
	case "sessions":
		return &cfg.Sessions
	}
	return nil
}

// cliAccess shows or changes the switches. The running daemon reads config.json on every call, so no restart is needed.
func cliAccess(a []string) error {
	cfg := loadConfig()
	if len(a) == 0 {
		exposed := !isLoopback(listenHost(cfg))
		for _, g := range accessGroups {
			how := "default"
			if *configSwitch(&cfg, g) != nil {
				how = "set"
			}
			fmt.Printf("%-8s %-3s (%s)\n", g, map[bool]string{true: "on", false: "off"}[accessOn(g, exposed)], how)
		}
		fmt.Println("Change: zod-daemon access files|shell|computer|pairing|sessions on|off   (the environment ZOD_DAEMON_FILES / _SHELL / _COMPUTER / _PAIRING overrides it)")
		fmt.Println("computer: the whole screen, the mouse and the keyboard (any app, not just Chrome); the first screenshot on Wayland may ask the person once")
		fmt.Println("sessions: keep a record of what each MCP client did (the tool, a short copy of its arguments and answer) so the web app can show it as a chat; zod-daemon sessions clear removes it")
		fmt.Println("pairing: the Chrome extension may ask for a code to pair the web app by itself (on a shared computer, switch it off: zod-daemon pair still works)")
		return nil
	}
	if len(a) != 2 || configSwitch(&cfg, a[0]) == nil || (a[1] != "on" && a[1] != "off") {
		return fmt.Errorf("usage: zod-daemon access [files|shell|computer|pairing|sessions on|off]")
	}
	v := a[1] == "on"
	*configSwitch(&cfg, a[0]) = &v
	if err := saveConfig(cfg); err != nil {
		return err
	}
	fmt.Printf("%s access is now %s\n", a[0], a[1])
	return nil
}
