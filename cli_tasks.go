package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func cliTask(a []string) error {
	sub := "list"
	if len(a) > 0 {
		sub, a = a[0], a[1:]
	}
	switch sub {
	case "add":
		return taskAdd(a)
	case "list":
		return taskList()
	case "remove", "enable", "disable", "run", "logs":
		if len(a) < 1 {
			return fmt.Errorf("usage: zod-daemon task %s <name>", sub)
		}
		name := a[0]
		if _, ok := findTask(name); !ok {
			return fmt.Errorf("no task named %q (zod-daemon task list)", name)
		}
		switch sub {
		case "remove":
			storeMu.Lock()
			var keep []Task
			for _, t := range loadTasks() {
				if t.Name != name {
					keep = append(keep, t)
				}
			}
			err := saveTasks(keep)
			storeMu.Unlock()
			if err != nil {
				return err
			}
			_ = os.RemoveAll(filepath.Join(tasksDir(), name))
			fmt.Println("removed", name)
		case "enable", "disable":
			if err := updateTask(name, func(t *Task) { t.Enabled = sub == "enable" }); err != nil {
				return err
			}
			fmt.Println(name, sub+"d")
		case "run":
			return taskRunNow(name)
		case "logs":
			return taskLogs(name)
		}
		return nil
	}
	return fmt.Errorf("usage: zod-daemon task add <name> <script> (--every 30m | --daily 09:30) [--timeout 5m] | list | run | logs | enable | disable | remove <name>")
}

func flagValue(a []string, name string) (string, bool) {
	for i, x := range a {
		if x == name && i+1 < len(a) {
			return a[i+1], true
		}
		if strings.HasPrefix(x, name+"=") {
			return strings.TrimPrefix(x, name+"="), true
		}
	}
	return "", false
}

func taskAdd(a []string) error {
	var pos []string
	for i := 0; i < len(a); i++ {
		if strings.HasPrefix(a[i], "--") {
			if !strings.Contains(a[i], "=") && a[i] != "--disabled" {
				i++
			}
			continue
		}
		pos = append(pos, a[i])
	}
	if len(pos) != 2 {
		return fmt.Errorf("usage: zod-daemon task add <name> <script.js> (--every 30m | --daily 09:30) [--timeout 5m] [--disabled]")
	}
	name, src := pos[0], pos[1]
	if !nameRe.MatchString(name) {
		return fmt.Errorf("a task name is lowercase letters, digits, - and _ (up to 40 characters): %q", name)
	}
	every, hasEvery := flagValue(a, "--every")
	daily, hasDaily := flagValue(a, "--daily")
	if hasEvery == hasDaily {
		return fmt.Errorf("give exactly one schedule: --every 30m or --daily 09:30")
	}
	if hasEvery {
		if _, err := parseEvery(every); err != nil {
			return err
		}
	}
	if hasDaily {
		if _, _, err := parseDaily(daily); err != nil {
			return err
		}
	}
	timeout := 300
	if v, ok := flagValue(a, "--timeout"); ok {
		d, err := parseEvery(v)
		if err != nil {
			return err
		}
		timeout = int(d.Seconds())
	}
	body, err := os.ReadFile(src)
	if err != nil {
		return fmt.Errorf("cannot read %s: %w", src, err)
	}
	ext := filepath.Ext(src)
	switch ext {
	case ".js", ".mjs", ".ts", ".mts":
	default:
		return fmt.Errorf("a routine is a .js, .mjs or .ts file")
	}
	storeMu.Lock()
	defer storeMu.Unlock()
	all := loadTasks()
	for _, t := range all {
		if t.Name == name {
			return fmt.Errorf("a task named %q already exists (zod-daemon task remove %s)", name, name)
		}
	}
	dir := filepath.Join(tasksDir(), name)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	script := "main" + ext
	if err := os.WriteFile(filepath.Join(dir, script), body, 0o600); err != nil {
		return err
	}
	abs, _ := filepath.Abs(src)
	t := Task{Name: name, Script: script, Source: abs, Every: every, Daily: daily, TimeoutSec: timeout,
		Enabled: !has(a, "--disabled"), Created: time.Now().Format(time.RFC3339)}
	if err := saveTasks(append(all, t)); err != nil {
		return err
	}
	fmt.Printf("added %s (%s). ", name, scheduleText(t))
	if _, ok := findBun(); !ok {
		fmt.Print("The routines runtime is not installed yet: zod-daemon runtime install. ")
	}
	fmt.Println("Try it now: zod-daemon task run " + name)
	return nil
}

func scheduleText(t Task) string {
	if t.Sched != nil {
		return t.Sched.text()
	}
	if t.Every != "" {
		return "every " + t.Every
	}
	return "daily at " + t.Daily
}

func taskList() error {
	all := loadTasks()
	if len(all) == 0 {
		fmt.Println("no tasks yet: zod-daemon task add <name> <script.js> --every 30m")
		return nil
	}
	now := time.Now()
	fmt.Printf("%-20s %-16s %-9s %-24s %s\n", "NAME", "SCHEDULE", "ENABLED", "LAST", "NEXT")
	for _, t := range all {
		last := "never"
		if t.LastRun != "" {
			last = fmt.Sprintf("%s %s", parseTime(t.LastRun).Local().Format("Jan 2 15:04"), t.LastStatus)
		}
		next := "-"
		if n := nextRun(t, now); !n.IsZero() {
			next = n.Local().Format("Jan 2 15:04")
		}
		fmt.Printf("%-20s %-16s %-9v %-24s %s\n", t.Name, scheduleText(t), t.Enabled, last, next)
	}
	return nil
}

func taskRunNow(name string) error {
	body, _ := json.Marshal(map[string]string{"name": name})
	out, err := apiWait(70*time.Minute, "POST", "/api/daemon/tasks/run", body) // the routine's own timeout ends it
	if err != nil {
		return err
	}
	if o, _ := out["output"].(string); o != "" {
		fmt.Print(o)
		if !strings.HasSuffix(o, "\n") {
			fmt.Println()
		}
	}
	fmt.Printf("-> %v in %vms", out["status"], out["ms"])
	if n, _ := out["note"].(string); n != "" {
		fmt.Printf(" (%s)", n)
	}
	fmt.Println()
	if out["status"] != "ok" {
		os.Exit(1)
	}
	return nil
}

func taskLogs(name string) error {
	dir := filepath.Join(tasksDir(), name)
	if b, err := os.ReadFile(filepath.Join(dir, "last.log")); err == nil {
		fmt.Println(strings.TrimRight(string(b), "\n"))
	} else {
		fmt.Println("it has not run yet")
	}
	f, err := os.Open(filepath.Join(dir, "runs.jsonl"))
	if err != nil {
		return nil
	}
	defer f.Close()
	var lines []string
	sc := bufio.NewScanner(io.Reader(f))
	for sc.Scan() {
		lines = append(lines, sc.Text())
		if len(lines) > 8 {
			lines = lines[1:]
		}
	}
	fmt.Println("\nrecent runs:")
	for _, l := range lines {
		var r Run
		if json.Unmarshal(bytes.TrimSpace([]byte(l)), &r) == nil {
			fmt.Printf("  %s  %-8s %-9s %dms %s\n", parseTime(r.Started).Local().Format("Jan 2 15:04:05"), r.Trigger, r.Status, r.Ms, r.Note)
		}
	}
	return nil
}
