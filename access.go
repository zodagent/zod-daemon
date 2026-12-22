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

// accessOn says whether a tool group (files or shell) is switched on: the environment first (ZOD_DAEMON_FILES, ZOD_DAEMON_SHELL), then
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

// cliAccess shows or changes the switches. The running daemon reads config.json on every call, so no restart is needed.
func cliAccess(a []string) error {
	cfg := loadConfig()
	if len(a) == 0 {
		exposed := !isLoopback(listenHost(cfg))
		for _, g := range []string{"files", "shell"} {
			how := "default"
			if cfg.Files != nil && g == "files" || cfg.Shell != nil && g == "shell" {
				how = "set"
			}
			fmt.Printf("%-6s %-3s (%s)\n", g, map[bool]string{true: "on", false: "off"}[accessOn(g, exposed)], how)
		}
		fmt.Println("Change: zod-daemon access files|shell on|off   (the environment ZOD_DAEMON_FILES / ZOD_DAEMON_SHELL overrides it)")
		return nil
	}
	if len(a) != 2 || (a[0] != "files" && a[0] != "shell") || (a[1] != "on" && a[1] != "off") {
		return fmt.Errorf("usage: zod-daemon access [files|shell on|off]")
	}
	v := a[1] == "on"
	if a[0] == "files" {
		cfg.Files = &v
	} else {
		cfg.Shell = &v
	}
	if err := saveConfig(cfg); err != nil {
		return err
	}
	fmt.Printf("%s access is now %s\n", a[0], a[1])
	return nil
}
