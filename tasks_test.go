package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestDueEveryAndDaily(t *testing.T) {
	loc := time.Now().Location()
	at := func(h, m int, day int) time.Time { return time.Date(2026, 12, day, h, m, 0, 0, loc) }
	fmtT := func(x time.Time) string { return x.Format(time.RFC3339) }

	every := Task{Name: "a", Every: "1h", Enabled: true, Created: fmtT(at(8, 0, 10))}
	if due(every, at(8, 59, 10)) || !due(every, at(9, 0, 10)) {
		t.Fatal("an hourly task is due one hour after it was created")
	}
	every.LastRun = fmtT(at(9, 0, 10))
	if due(every, at(9, 59, 10)) || !due(every, at(10, 1, 10)) {
		t.Fatal("an hourly task is due one hour after its last run")
	}
	every.Enabled = false
	if due(every, at(23, 0, 10)) {
		t.Fatal("a disabled task never runs")
	}

	daily := Task{Name: "b", Daily: "09:30", Enabled: true, Created: fmtT(at(10, 0, 10))}
	if due(daily, at(10, 5, 10)) {
		t.Fatal("a task created after today's time must not run for the time it missed")
	}
	if due(daily, at(9, 29, 11)) || !due(daily, at(9, 31, 11)) {
		t.Fatal("a daily task is due at its time the next day")
	}
	daily.LastRun = fmtT(at(9, 31, 11))
	if due(daily, at(15, 0, 11)) || !due(daily, at(9, 30, 12)) {
		t.Fatal("a daily task runs once a day")
	}
	// the daemon was off for three days: it catches up once, not three times
	if !due(daily, at(18, 0, 15)) {
		t.Fatal("a missed daily task runs when the daemon is back")
	}
}

func TestParsing(t *testing.T) {
	for in, want := range map[string]time.Duration{"30s": 30 * time.Second, "15m": 15 * time.Minute, "2h": 2 * time.Hour, "1d": 24 * time.Hour} {
		if got, err := parseEvery(in); err != nil || got != want {
			t.Fatalf("%s: %v %v", in, got, err)
		}
	}
	for _, bad := range []string{"", "soon", "5s", "0m"} {
		if _, err := parseEvery(bad); err == nil {
			t.Fatalf("%q must be refused", bad)
		}
	}
	if h, m, err := parseDaily("09:30"); err != nil || h != 9 || m != 30 {
		t.Fatal("09:30")
	}
	if _, _, err := parseDaily("25:00"); err == nil {
		t.Fatal("25:00 must be refused")
	}
	for _, ok := range []string{"daily-report", "a", "x_1"} {
		if !nameRe.MatchString(ok) {
			t.Fatalf("%q should be a name", ok)
		}
	}
	for _, bad := range []string{"", "Daily", "../x", "a b", "-a"} {
		if nameRe.MatchString(bad) {
			t.Fatalf("%q must not be a name", bad)
		}
	}
}

func TestBunAssets(t *testing.T) {
	cases := []struct {
		os, arch string
		musl     bool
		want     string
	}{
		{"linux", "amd64", false, "bun-linux-x64"}, {"linux", "arm64", false, "bun-linux-aarch64"},
		{"linux", "amd64", true, "bun-linux-x64-musl"}, {"darwin", "arm64", false, "bun-darwin-aarch64"},
		{"darwin", "amd64", false, "bun-darwin-x64"}, {"windows", "amd64", false, "bun-windows-x64"},
	}
	for _, c := range cases {
		if got, err := bunAsset(c.os, c.arch, c.musl); err != nil || got != c.want {
			t.Fatalf("%v: %q %v", c, got, err)
		}
	}
	if _, err := bunAsset("plan9", "amd64", false); err == nil {
		t.Fatal("an unknown system must be refused")
	}
	if h, err := checksumFor("abc123  bun-linux-x64.zip\nff00 *other.zip\n", "bun-linux-x64.zip"); err != nil || h != "abc123" {
		t.Fatal("checksum lookup")
	}
	if _, err := checksumFor("abc  other.zip", "bun-linux-x64.zip"); err == nil {
		t.Fatal("a missing checksum must be an error")
	}
}

// a release server with a fake "bun" inside the zip the daemon would download for this system
func bunRelease(t *testing.T, tamper bool) *httptest.Server {
	t.Helper()
	asset, _ := bunAsset(runtime.GOOS, runtime.GOARCH, isMusl())
	var zb bytes.Buffer
	zw := zip.NewWriter(&zb)
	w, _ := zw.Create(asset + "/" + bunBinaryName())
	w.Write([]byte("#!/bin/sh\necho fake bun\n"))
	zw.Close()
	sum := sha256.Sum256(zb.Bytes())
	list := fmt.Sprintf("%s  %s.zip\n", hex.EncodeToString(sum[:]), asset)
	body := zb.Bytes()
	if tamper {
		body = append(append([]byte{}, body...), 'x')
	}
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "SHASUMS256.txt"):
			w.Write([]byte(list))
		case strings.HasSuffix(r.URL.Path, asset+".zip"):
			w.Write(body)
		default:
			http.NotFound(w, r)
		}
	}))
}

func TestInstallBunChecksPublishedChecksum(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake bun is a shell script")
	}
	t.Setenv("ZOD_DAEMON_DIR", t.TempDir())
	t.Setenv("ZOD_DAEMON_BUN", "")
	bad := bunRelease(t, true)
	defer bad.Close()
	if _, err := installBun("0.0.0", bad.URL, func(string) {}); err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Fatalf("a tampered download must be refused: %v", err)
	}
	if _, ok := findBun(); ok {
		t.Fatal("nothing must be installed after a refused download")
	}
	good := bunRelease(t, false)
	defer good.Close()
	p, err := installBun("0.0.0", good.URL, func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := findBun(); !ok || got != p {
		t.Fatalf("findBun: %q %v", got, ok)
	}
}

// fakeBun is a stand-in for Bun: a shell script that prints what the daemon hands a routine, then does what the script file says.
func fakeBun(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake bun is a shell script")
	}
	p := filepath.Join(t.TempDir(), "bun")
	// bun run <script>: the "script" is shell here, so the fake just executes it
	os.WriteFile(p, []byte("#!/bin/sh\nshift\nexec sh \"$@\"\n"), 0o755)
	t.Setenv("ZOD_DAEMON_BUN", p)
}

func addTask(t *testing.T, name, script string, timeout int) Task {
	t.Helper()
	dir := filepath.Join(tasksDir(), name)
	os.MkdirAll(dir, 0o700)
	os.WriteFile(filepath.Join(dir, "main.js"), []byte(script), 0o600)
	task := Task{Name: name, Script: "main.js", Every: "1h", TimeoutSec: timeout, Enabled: true, Created: time.Now().Add(-2 * time.Hour).Format(time.RFC3339)}
	if err := saveTasks(append(loadTasks(), task)); err != nil {
		t.Fatal(err)
	}
	return task
}

func TestRunTask(t *testing.T) {
	t.Setenv("ZOD_DAEMON_DIR", t.TempDir())
	fakeBun(t)
	d := newDaemon("admin-token-admin-token-admin-token", func(string, ...any) {})
	d.port = 8785

	ok := addTask(t, "hello", `echo "task=$ZOD_TASK url=$ZOD_DAEMON_URL token=${ZOD_DAEMON_TOKEN%%-*}"`, 30)
	r := d.runTask(context.Background(), ok, "manual")
	if r.Status != "ok" || !strings.Contains(r.Output, "task=hello url=http://127.0.0.1:8785 token=admin") {
		t.Fatalf("run: %+v", r)
	}
	if after, _ := findTask("hello"); after.LastStatus != "ok" || after.LastRun == "" {
		t.Fatalf("the task must be stamped: %+v", after)
	}
	if b, _ := os.ReadFile(filepath.Join(tasksDir(), "hello", "last.log")); !strings.Contains(string(b), "task=hello") {
		t.Fatal("last.log")
	}
	if _, err := os.Stat(filepath.Join(tasksDir(), "node_modules", "zod-daemon", "index.js")); err != nil {
		t.Fatal("the helper must be written where a bare import finds it")
	}

	bad := addTask(t, "broken", `echo oops; exit 3`, 30)
	if r := d.runTask(context.Background(), bad, "manual"); r.Status != "failed" || r.ExitCode != 3 || !strings.Contains(r.Output, "oops") {
		t.Fatalf("failed run: %+v", r)
	}

	slow := addTask(t, "slow", `sleep 30`, 1)
	start := time.Now()
	if r := d.runTask(context.Background(), slow, "manual"); r.Status != "timeout" || time.Since(start) > 8*time.Second {
		t.Fatalf("a routine past its timeout must be stopped: %+v after %s", r, time.Since(start))
	}

	d.paused.Store(true)
	if r := d.runTask(context.Background(), ok, "schedule"); r.Status != "skipped" || !strings.Contains(r.Note, "paused") {
		t.Fatalf("a paused daemon must not run routines: %+v", r)
	}
}

func TestOneRunAtATimeAndNoRuntime(t *testing.T) {
	t.Setenv("ZOD_DAEMON_DIR", t.TempDir())
	fakeBun(t)
	d := newDaemon("admin-token-admin-token-admin-token", func(string, ...any) {})
	long := addTask(t, "long", `sleep 2`, 30)
	done := make(chan Run, 1)
	go func() { done <- d.runTask(context.Background(), long, "schedule") }()
	time.Sleep(400 * time.Millisecond)
	if r := d.runTask(context.Background(), long, "schedule"); r.Status != "skipped" || !strings.Contains(r.Note, "already running") {
		t.Fatalf("the same task must not start twice: %+v", r)
	}
	if r := <-done; r.Status != "ok" {
		t.Fatalf("first run: %+v", r)
	}
	t.Setenv("ZOD_DAEMON_BUN", "")
	if r := d.runTask(context.Background(), long, "manual"); r.Status != "skipped" || !strings.Contains(r.Note, "runtime install") {
		t.Fatalf("without the runtime it must say what to do: %+v", r)
	}
}

func TestTaskAddAndSchedulerTick(t *testing.T) {
	t.Setenv("ZOD_DAEMON_DIR", t.TempDir())
	fakeBun(t)
	src := filepath.Join(t.TempDir(), "r.js")
	os.WriteFile(src, []byte(`echo ran-by-schedule`), 0o600)
	if err := taskAdd([]string{"nightly", src, "--every", "1h"}); err != nil {
		t.Fatal(err)
	}
	if err := taskAdd([]string{"nightly", src, "--every", "1h"}); err == nil {
		t.Fatal("a duplicate name must be refused")
	}
	if err := taskAdd([]string{"both", src, "--every", "1h", "--daily", "09:00"}); err == nil {
		t.Fatal("two schedules must be refused")
	}
	if err := taskAdd([]string{"Bad Name", src, "--every", "1h"}); err == nil {
		t.Fatal("a bad name must be refused")
	}
	d := newDaemon("admin-token-admin-token-admin-token", func(string, ...any) {})
	d.tick(time.Now()) // just created: not due
	time.Sleep(300 * time.Millisecond)
	if x, _ := findTask("nightly"); x.LastRun != "" {
		t.Fatal("a new task must wait for its first time")
	}
	d.tick(time.Now().Add(61 * time.Minute)) // an hour later
	for i := 0; i < 50; i++ {
		if x, _ := findTask("nightly"); x.LastStatus == "ok" {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("the scheduler did not run the due task")
}
