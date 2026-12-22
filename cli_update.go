package main

import (
	"fmt"
)

func cliUpdate(a []string) error {
	info, rel, err := checkUpdate()
	if err != nil {
		return err
	}
	if !info.Available {
		fmt.Printf("up to date (%s)\n", info.Current)
		return nil
	}
	fmt.Printf("%s is out (you have %s)\n", info.Latest, info.Current)
	if has(a, "--check") {
		return nil
	}
	if err := applyUpdate(selfExe, rel); err != nil {
		return err
	}
	fmt.Printf("updated to %s\n", info.Latest)
	if _, ok := running(); ok {
		if _, err := api("POST", "/api/daemon/restart", nil); err != nil {
			return fmt.Errorf("updated, but the running daemon did not restart (zod-daemon restart): %w", err)
		}
		fmt.Println("the running daemon is restarting into it")
	}
	return nil
}

func cliAutoUpdate(a []string) error {
	cfg := loadConfig()
	if len(a) == 0 {
		exposed := !isLoopback(listenHost(cfg))
		how := "default"
		if cfg.AutoUpdate != nil {
			how = "set"
		}
		fmt.Printf("autoupdate %s (%s). Change: zod-daemon autoupdate on|off  (ZOD_DAEMON_AUTOUPDATE overrides it)\n", map[bool]string{true: "on", false: "off"}[autoUpdateOn(exposed)], how)
		return nil
	}
	if a[0] != "on" && a[0] != "off" {
		return fmt.Errorf("usage: zod-daemon autoupdate [on|off]")
	}
	v := a[0] == "on"
	cfg.AutoUpdate = &v
	if err := saveConfig(cfg); err != nil {
		return err
	}
	fmt.Println("autoupdate is now", a[0])
	return nil
}
