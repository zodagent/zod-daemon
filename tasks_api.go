package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// TaskSpec is what the CLI and the web app hand over to make or replace a routine.
type TaskSpec struct {
	Name       string    `json:"name"`
	Title      string    `json:"title"`
	What       string    `json:"what"`
	Script     string    `json:"script"`
	Ext        string    `json:"ext"`
	Every      string    `json:"every"`
	Daily      string    `json:"daily"`
	Schedule   *Schedule `json:"schedule"`
	TimeoutSec int       `json:"timeoutSec"`
	Enabled    *bool     `json:"enabled"`
	Replace    bool      `json:"replace"`
}

const maxScript = 200 << 10

// saveTask checks a spec, writes the script into the task's folder and records the task. With Replace it overwrites a task of the same name and
// keeps its history; without, a name already in use is refused.
func saveTask(sp TaskSpec) (Task, error) {
	if !nameRe.MatchString(sp.Name) {
		return Task{}, fmt.Errorf("a task name is lowercase letters, digits, - and _ (up to 40 characters): %q", sp.Name)
	}
	n := 0
	for _, set := range []bool{sp.Every != "", sp.Daily != "", sp.Schedule != nil} {
		if set {
			n++
		}
	}
	if n != 1 {
		return Task{}, fmt.Errorf("give exactly one schedule: every, daily or schedule")
	}
	if sp.Every != "" {
		if _, err := parseEvery(sp.Every); err != nil {
			return Task{}, err
		}
	}
	if sp.Daily != "" {
		if _, _, err := parseDaily(sp.Daily); err != nil {
			return Task{}, err
		}
	}
	if sp.Schedule != nil {
		switch sp.Schedule.Mode {
		case "manual", "once", "interval", "daily", "weekdays", "weekly", "monthly":
		default:
			return Task{}, fmt.Errorf("unknown schedule mode %q", sp.Schedule.Mode)
		}
	}
	ext := sp.Ext
	if ext == "" {
		ext = ".js"
	}
	if !strings.HasPrefix(ext, ".") {
		ext = "." + ext
	}
	switch ext {
	case ".js", ".mjs", ".ts", ".mts":
	default:
		return Task{}, fmt.Errorf("a routine is a .js, .mjs or .ts file")
	}
	if strings.TrimSpace(sp.Script) == "" || len(sp.Script) > maxScript {
		return Task{}, fmt.Errorf("a script is needed (up to %d KB)", maxScript>>10)
	}
	timeout := sp.TimeoutSec
	if timeout <= 0 {
		timeout = 300
	}
	if timeout > 3600 {
		timeout = 3600
	}
	storeMu.Lock()
	defer storeMu.Unlock()
	all := loadTasks()
	idx := -1
	for i, t := range all {
		if t.Name == sp.Name {
			idx = i
		}
	}
	if idx >= 0 && !sp.Replace {
		return Task{}, fmt.Errorf("a task named %q already exists", sp.Name)
	}
	dir := filepath.Join(tasksDir(), sp.Name)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return Task{}, err
	}
	script := "main" + ext
	if idx >= 0 && all[idx].Script != script {
		_ = os.Remove(filepath.Join(dir, all[idx].Script))
	}
	if err := os.WriteFile(filepath.Join(dir, script), []byte(sp.Script), 0o600); err != nil {
		return Task{}, err
	}
	t := Task{Name: sp.Name, Title: sp.Title, What: sp.What, Script: script, Every: sp.Every, Daily: sp.Daily, Sched: sp.Schedule,
		TimeoutSec: timeout, Enabled: sp.Enabled == nil || *sp.Enabled, Created: time.Now().Format(time.RFC3339)}
	if idx >= 0 {
		old := all[idx]
		t.Created, t.LastRun, t.LastStatus, t.LastMs, t.Source = old.Created, old.LastRun, old.LastStatus, old.LastMs, old.Source
		if sp.Enabled == nil {
			t.Enabled = old.Enabled
		}
		all[idx] = t
	} else {
		all = append(all, t)
	}
	return t, saveTasks(all)
}

func removeTask(name string) error {
	storeMu.Lock()
	var keep []Task
	found := false
	for _, t := range loadTasks() {
		if t.Name == name {
			found = true
			continue
		}
		keep = append(keep, t)
	}
	err := saveTasks(keep)
	storeMu.Unlock()
	if err != nil {
		return err
	}
	if !found {
		return fmt.Errorf("no task named %q", name)
	}
	return os.RemoveAll(filepath.Join(tasksDir(), name))
}

func readBody(w http.ResponseWriter, r *http.Request, v any) bool {
	if r.Method != http.MethodPost {
		writeJSON(w, 405, map[string]any{"ok": false, "error": "use POST"})
		return false
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 512<<10)).Decode(v); err != nil {
		writeJSON(w, 400, map[string]any{"ok": false, "error": "bad request"})
		return false
	}
	return true
}

func (d *Daemon) tasksSave(w http.ResponseWriter, r *http.Request) {
	var sp TaskSpec
	if !readBody(w, r, &sp) {
		return
	}
	t, err := saveTask(sp)
	if err != nil {
		writeJSON(w, 400, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "name": t.Name, "schedule": scheduleText(t)})
}

func (d *Daemon) tasksSet(w http.ResponseWriter, r *http.Request) {
	var b struct {
		Name    string `json:"name"`
		Enabled bool   `json:"enabled"`
	}
	if !readBody(w, r, &b) {
		return
	}
	if err := updateTask(b.Name, func(t *Task) { t.Enabled = b.Enabled }); err != nil {
		writeJSON(w, 404, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (d *Daemon) tasksRemove(w http.ResponseWriter, r *http.Request) {
	var b struct {
		Name string `json:"name"`
	}
	if !readBody(w, r, &b) {
		return
	}
	if err := removeTask(b.Name); err != nil {
		writeJSON(w, 404, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// tasksLog: the last run's output and the recent runs of one routine.
func (d *Daemon) tasksLog(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("name")
	if _, ok := findTask(name); !ok {
		writeJSON(w, 404, map[string]any{"ok": false, "error": "no such task"})
		return
	}
	dir := filepath.Join(tasksDir(), name)
	last, _ := os.ReadFile(filepath.Join(dir, "last.log"))
	var runs []Run
	if b, err := os.ReadFile(filepath.Join(dir, "runs.jsonl")); err == nil {
		lines := strings.Split(strings.TrimSpace(string(b)), "\n")
		if len(lines) > 30 {
			lines = lines[len(lines)-30:]
		}
		for _, l := range lines {
			var x Run
			if json.Unmarshal([]byte(l), &x) == nil {
				runs = append(runs, x)
			}
		}
	}
	writeJSON(w, 200, map[string]any{"ok": true, "last": string(last), "runs": runs})
}
