package main

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

//go:embed sdk/index.js
var sdkSource []byte

// Task is a routine the daemon runs on a schedule: a JavaScript file run by Bun, with the daemon's tools at hand.
type Task struct {
	Name       string    `json:"name"`
	Script     string    `json:"script"` // the file inside the task's own folder
	Source     string    `json:"source"` // where it was added from
	Every      string    `json:"every,omitempty"`
	Daily      string    `json:"daily,omitempty"`    // HH:MM, local time
	Sched      *Schedule `json:"schedule,omitempty"` // the web app's own schedule shape (once, interval, weekly, monthly); used instead of Every and Daily when set
	Title      string    `json:"title,omitempty"`
	What       string    `json:"what,omitempty"`
	TimeoutSec int       `json:"timeoutSec"`
	Enabled    bool      `json:"enabled"`
	Created    string    `json:"created"`
	LastRun    string    `json:"lastRun,omitempty"`
	LastStatus string    `json:"lastStatus,omitempty"`
	LastMs     int64     `json:"lastMs,omitempty"`
}

// Run is the record of one run.
type Run struct {
	Task     string `json:"task"`
	Trigger  string `json:"trigger"` // schedule or manual
	Status   string `json:"status"`  // ok, failed, timeout, skipped
	Started  string `json:"started"`
	Ms       int64  `json:"ms"`
	ExitCode int    `json:"exitCode"`
	Output   string `json:"output,omitempty"`
	Note     string `json:"note,omitempty"`
}

var nameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,39}$`)

func tasksDir() string { return path("tasks") }

// ── the task list (tasks.json) ───────────────────────────────────────────────

var storeMu sync.Mutex

func loadTasks() []Task {
	var t []Task
	if b, err := os.ReadFile(path("tasks.json")); err == nil {
		_ = json.Unmarshal(b, &t)
	}
	return t
}

func saveTasks(t []Task) error {
	if err := ensureDir(); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(t, "", "  ")
	return writeAtomic(path("tasks.json"), b, 0o600)
}

// update changes one task in the file (the CLI and the daemon both write it, so every change reads first).
func updateTask(name string, f func(*Task)) error {
	storeMu.Lock()
	defer storeMu.Unlock()
	all := loadTasks()
	for i := range all {
		if all[i].Name == name {
			f(&all[i])
			return saveTasks(all)
		}
	}
	return fmt.Errorf("no task named %q", name)
}

func findTask(name string) (Task, bool) {
	for _, t := range loadTasks() {
		if t.Name == name {
			return t, true
		}
	}
	return Task{}, false
}

// parseEvery accepts Go durations plus days ("1d"); a routine may not run more often than every 10 seconds.
func parseEvery(s string) (time.Duration, error) {
	s = strings.TrimSpace(s)
	if strings.HasSuffix(s, "d") {
		var n float64
		if _, err := fmt.Sscanf(strings.TrimSuffix(s, "d"), "%g", &n); err == nil {
			s = fmt.Sprintf("%gh", n*24)
		}
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0, fmt.Errorf("cannot read %q as a time (examples: 30s, 15m, 2h, 1d)", s)
	}
	if d < 10*time.Second {
		return 0, fmt.Errorf("a routine cannot run more often than every 10 seconds")
	}
	return d, nil
}

func parseDaily(s string) (h, m int, err error) {
	if _, err = fmt.Sscanf(strings.TrimSpace(s), "%d:%d", &h, &m); err != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return 0, 0, fmt.Errorf("cannot read %q as a time of day (example: 09:30)", s)
	}
	return h, m, nil
}

func parseTime(s string) time.Time {
	t, _ := time.Parse(time.RFC3339, s)
	return t
}

// due says whether a task should start now. A task that was missed because the daemon was off runs once when it is back.
func due(t Task, now time.Time) bool {
	if !t.Enabled {
		return false
	}
	last := parseTime(t.LastRun)
	created := parseTime(t.Created)
	if last.Before(created) {
		last = created
	}
	if t.Sched != nil {
		return t.Sched.due(parseTime(t.LastRun), created, now)
	}
	switch {
	case t.Every != "":
		d, err := parseEvery(t.Every)
		return err == nil && !now.Before(last.Add(d))
	case t.Daily != "":
		h, m, err := parseDaily(t.Daily)
		if err != nil {
			return false
		}
		today := time.Date(now.Year(), now.Month(), now.Day(), h, m, 0, 0, now.Location())
		if today.After(now) {
			today = today.AddDate(0, 0, -1)
		}
		return last.Before(today)
	}
	return false
}

// nextRun is for display: when the task will next start (empty for a disabled task).
func nextRun(t Task, now time.Time) time.Time {
	if !t.Enabled {
		return time.Time{}
	}
	last := parseTime(t.LastRun)
	if c := parseTime(t.Created); last.Before(c) {
		last = c
	}
	if t.Sched != nil {
		return t.Sched.nextRun(parseTime(t.LastRun), parseTime(t.Created), now)
	}
	if t.Every != "" {
		if d, err := parseEvery(t.Every); err == nil {
			n := last.Add(d)
			if n.Before(now) {
				return now
			}
			return n
		}
	}
	if t.Daily != "" {
		if h, m, err := parseDaily(t.Daily); err == nil {
			n := time.Date(now.Year(), now.Month(), now.Day(), h, m, 0, 0, now.Location())
			if !n.After(now) {
				n = n.AddDate(0, 0, 1)
			}
			return n
		}
	}
	return time.Time{}
}

// ── running ───────────────────────────────────────────────────────────────

type limitedBuffer struct {
	buf   bytes.Buffer
	limit int
	cut   bool
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	if room := l.limit - l.buf.Len(); room > 0 {
		if len(p) > room {
			l.buf.Write(p[:room])
			l.cut = true
		} else {
			l.buf.Write(p)
		}
	} else if len(p) > 0 {
		l.cut = true
	}
	return len(p), nil
}

func (l *limitedBuffer) String() string {
	if l.cut {
		return l.buf.String() + "\n[output cut at 1 MB]"
	}
	return l.buf.String()
}

// writeSDK puts the routines' helper where a bare `import ... from 'zod-daemon'` finds it (tasks/node_modules/zod-daemon).
func writeSDK() error {
	dir := filepath.Join(tasksDir(), "node_modules", "zod-daemon")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "package.json"), []byte(`{"name":"zod-daemon","version":"`+Version+`","type":"module","main":"index.js"}`+"\n"), 0o600); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "index.js"), sdkSource, 0o600)
}

const maxParallel = 4

var (
	runMu      sync.Mutex
	activeRuns = map[string]bool{}
	slots      = make(chan struct{}, maxParallel)
)

// runTask runs one task to the end and records it. It never starts a task that is already running.
func (d *Daemon) runTask(ctx context.Context, t Task, trigger string) Run {
	started := time.Now()
	r := Run{Task: t.Name, Trigger: trigger, Started: started.Format(time.RFC3339)}
	skip := func(note string) Run {
		r.Status, r.Note = "skipped", note
		return r
	}
	runMu.Lock()
	if activeRuns[t.Name] {
		runMu.Unlock()
		return skip("already running")
	}
	activeRuns[t.Name] = true
	runMu.Unlock()
	defer func() { runMu.Lock(); delete(activeRuns, t.Name); runMu.Unlock() }()

	if d.paused.Load() {
		return skip("the daemon is paused")
	}
	bun, ok := findBun()
	if !ok {
		return skip("the routines runtime is not installed: zod-daemon runtime install")
	}
	select {
	case slots <- struct{}{}:
		defer func() { <-slots }()
	case <-ctx.Done():
		return skip("cancelled")
	}
	if err := writeSDK(); err != nil {
		r.Status, r.Note = "failed", err.Error()
		return d.record(t, r, started)
	}
	script := filepath.Join(tasksDir(), t.Name, t.Script)
	timeout := time.Duration(t.TimeoutSec) * time.Second
	if timeout <= 0 {
		timeout = 5 * time.Minute
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, bun, "run", script)
	cmd.Dir = filepath.Join(tasksDir(), t.Name)
	cmd.Env = append(os.Environ(),
		fmt.Sprintf("ZOD_DAEMON_URL=http://127.0.0.1:%d", d.port),
		"ZOD_DAEMON_TOKEN="+d.admin,
		"ZOD_TASK="+t.Name,
	)
	out := &limitedBuffer{limit: 1 << 20}
	cmd.Stdout, cmd.Stderr = out, out
	setupCmd(cmd)
	d.logf("task %s started (%s)", t.Name, trigger)
	err := cmd.Run()
	r.Output = out.String()
	switch {
	case cctx.Err() == context.DeadlineExceeded:
		r.Status, r.Note, r.ExitCode = "timeout", fmt.Sprintf("stopped after %s", timeout), -1
	case err != nil:
		r.Status, r.Note, r.ExitCode = "failed", err.Error(), -1
		if ee, ok := err.(*exec.ExitError); ok {
			r.ExitCode = ee.ExitCode()
		}
	default:
		r.Status = "ok"
	}
	return d.record(t, r, started)
}

// record writes the run's log, appends it to the history and stamps the task.
func (d *Daemon) record(t Task, r Run, started time.Time) Run {
	r.Ms = time.Since(started).Milliseconds()
	dir := filepath.Join(tasksDir(), t.Name)
	_ = os.MkdirAll(dir, 0o700)
	body := fmt.Sprintf("# %s  %s  %s  %dms\n%s\n%s", r.Started, r.Trigger, r.Status, r.Ms, r.Note, r.Output)
	_ = os.WriteFile(filepath.Join(dir, "last.log"), []byte(body), 0o600)
	hist := r
	hist.Output = ""
	if b, err := json.Marshal(hist); err == nil {
		appendHistory(filepath.Join(dir, "runs.jsonl"), append(b, '\n'))
	}
	_ = updateTask(t.Name, func(x *Task) { x.LastRun, x.LastStatus, x.LastMs = r.Started, r.Status, r.Ms })
	d.logf("task %s finished: %s in %dms", t.Name, r.Status, r.Ms)
	return r
}

func appendHistory(p string, line []byte) {
	if fi, err := os.Stat(p); err == nil && fi.Size() > 512<<10 { // keep the last 100 runs when the file grows
		if b, err := os.ReadFile(p); err == nil {
			lines := bytes.Split(bytes.TrimSpace(b), []byte("\n"))
			if len(lines) > 100 {
				lines = lines[len(lines)-100:]
			}
			_ = os.WriteFile(p, append(bytes.Join(lines, []byte("\n")), '\n'), 0o600)
		}
	}
	f, err := os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.Write(line)
}

// scheduler looks every 10 seconds for tasks that are due.
func (d *Daemon) scheduler(stop <-chan struct{}) {
	tick := time.NewTicker(10 * time.Second)
	defer tick.Stop()
	d.tick(time.Now())
	for {
		select {
		case <-stop:
			return
		case <-tick.C:
			d.tick(time.Now())
		}
	}
}

func (d *Daemon) tick(now time.Time) {
	if d.paused.Load() { // due tasks wait; they run when the tools come back
		return
	}
	for _, t := range loadTasks() {
		if due(t, now) {
			runMu.Lock()
			busy := activeRuns[t.Name]
			runMu.Unlock()
			if !busy {
				go d.runTask(context.Background(), t, "schedule")
			}
		}
	}
}
