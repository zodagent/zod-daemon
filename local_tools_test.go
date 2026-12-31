package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func call(t *testing.T, d *Daemon, name string, args map[string]any) (map[string]any, string) {
	t.Helper()
	r := d.callTool(context.Background(), name, args)
	text := r["content"].([]any)[0].(map[string]any)["text"].(string)
	if r["isError"] == true {
		return nil, text
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatalf("%s gave non-JSON: %s", name, text)
	}
	return out, ""
}

// localDaemon is a daemon whose data folder and home folder are throwaway folders, so no test touches the real ones.
func localDaemon(t *testing.T) *Daemon {
	t.Helper()
	t.Setenv("ZOD_DAEMON_DIR", t.TempDir())
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	return newDaemon("admin-token-admin-token-admin-token", func(string, ...any) {})
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

// A write that came without its content is refused and leaves the file as it was; an empty string is a real, empty file.
func TestWriteWithoutContentKeepsTheFile(t *testing.T) {
	d := &Daemon{}
	p := filepath.Join(t.TempDir(), "notes.md")
	if err := os.WriteFile(p, []byte("keep me"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, a := range []map[string]any{{"path": p}, {"path": p, "content": nil}} {
		if _, err := fsWrite(d, context.Background(), a); err == nil {
			t.Fatalf("a write with no content was taken: %v", a)
		}
	}
	if b, _ := os.ReadFile(p); string(b) != "keep me" {
		t.Fatalf("the file was changed: %q", b)
	}
	if _, err := fsWrite(d, context.Background(), map[string]any{"path": p, "content": ""}); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(p); len(b) != 0 {
		t.Fatalf("not emptied: %q", b)
	}
}

func TestFileTools(t *testing.T) {
	d := localDaemon(t)
	dir := t.TempDir()
	p := filepath.Join(dir, "a", "b", "note.txt")

	if _, e := call(t, d, "fs_write", map[string]any{"path": p, "content": "héllo\n"}); e != "" {
		t.Fatal(e)
	}
	if _, e := call(t, d, "fs_write", map[string]any{"path": p, "content": "second\n", "append": true}); e != "" {
		t.Fatal(e)
	}
	r, e := call(t, d, "fs_read", map[string]any{"path": p})
	if e != "" || r["content"] != "héllo\nsecond\n" || r["encoding"] != "utf8" {
		t.Fatalf("read: %v %s", r, e)
	}
	// a window of a file, with a limit that would cut a character in two: still text
	r, _ = call(t, d, "fs_read", map[string]any{"path": p, "offset": 0, "limit": 2})
	if r["truncated"] != true || r["encoding"] != "utf8" || r["content"] != "h" {
		t.Fatalf("a limit inside a character must not turn text into base64: %v", r)
	}
	// binary comes back as base64 and round-trips
	bin := []byte{0, 255, 254, 1, 2}
	bp := filepath.Join(dir, "bin.dat")
	call(t, d, "fs_write", map[string]any{"path": bp, "content": base64.StdEncoding.EncodeToString(bin), "encoding": "base64"})
	r, _ = call(t, d, "fs_read", map[string]any{"path": bp})
	if r["encoding"] != "base64" {
		t.Fatalf("binary must be base64: %v", r)
	}
	if got, _ := base64.StdEncoding.DecodeString(r["content"].(string)); string(got) != string(bin) {
		t.Fatal("binary did not round-trip")
	}

	r, _ = call(t, d, "fs_list", map[string]any{"path": dir, "depth": 3})
	var names []string
	for _, x := range r["entries"].([]any) {
		names = append(names, x.(map[string]any)["name"].(string))
	}
	for _, want := range []string{"a", "b", "note.txt", "bin.dat"} {
		if !contains(names, want) {
			t.Fatalf("list depth 3 misses %s: %v", want, names)
		}
	}
	r, _ = call(t, d, "fs_stat", map[string]any{"path": filepath.Join(dir, "nope")})
	if r["exists"] != false {
		t.Fatal("stat of a missing file")
	}

	np := filepath.Join(dir, "moved", "n.txt")
	if _, e := call(t, d, "fs_move", map[string]any{"from": p, "to": np}); e != "" {
		t.Fatal(e)
	}
	call(t, d, "fs_write", map[string]any{"path": p, "content": "x"})
	if _, e := call(t, d, "fs_move", map[string]any{"from": p, "to": np}); !strings.Contains(e, "already exists") {
		t.Fatalf("a move onto an existing file must be refused: %q", e)
	}
	// deleting: only inside this test's own temp folder
	if _, e := call(t, d, "fs_delete", map[string]any{"path": filepath.Join(dir, "a")}); !strings.Contains(e, "recursive") {
		t.Fatalf("a folder with contents needs recursive: %q", e)
	}
	if _, e := call(t, d, "fs_delete", map[string]any{"path": filepath.Join(dir, "a"), "recursive": true}); e != "" {
		t.Fatal(e)
	}
	if _, err := os.Stat(filepath.Join(dir, "a")); err == nil {
		t.Fatal("the folder is still there")
	}
	// ~ and relative paths are the (throwaway) home folder
	home, _ := os.UserHomeDir()
	call(t, d, "fs_write", map[string]any{"path": "~/in-home.txt", "content": "h"})
	call(t, d, "fs_write", map[string]any{"path": "rel.txt", "content": "r"})
	for _, f := range []string{"in-home.txt", "rel.txt"} {
		if _, err := os.Stat(filepath.Join(home, f)); err != nil {
			t.Fatalf("%s must land in the home folder", f)
		}
	}
}

// the guard is tested as a function: no test ever asks the tool to delete a root or a home folder
func TestDeleteGuard(t *testing.T) {
	if !protectedPath(string(filepath.Separator), "/home/x") {
		t.Fatal("the filesystem root must be protected")
	}
	if !protectedPath("/home/x/", "/home/x") || !protectedPath("/home/x/../x", "/home/x") {
		t.Fatal("the home folder must be protected, however it is written")
	}
	if protectedPath("/home/x/project", "/home/x") || protectedPath("/tmp/a", "/home/x") {
		t.Fatal("a folder inside home is not protected")
	}
	if protectedPath("/anything", "") != false {
		t.Fatal("with no known home only roots are protected")
	}
}

func TestShellRun(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("these commands are for sh")
	}
	d := localDaemon(t)
	r, e := call(t, d, "shell_run", map[string]any{"command": "echo out; echo err >&2; echo $FOO; pwd", "env": map[string]any{"FOO": "bar"}, "cwd": "/tmp"})
	if e != "" || r["exitCode"].(float64) != 0 || !strings.Contains(r["stdout"].(string), "out\nbar\n/tmp") || !strings.Contains(r["stderr"].(string), "err") {
		t.Fatalf("run: %v %s", r, e)
	}
	r, _ = call(t, d, "shell_run", map[string]any{"command": "exit 7"})
	if r["exitCode"].(float64) != 7 {
		t.Fatalf("exit code: %v", r)
	}
	start := time.Now()
	r, _ = call(t, d, "shell_run", map[string]any{"command": "sleep 30; echo late", "timeoutSec": 1})
	if r["timedOut"] != true || time.Since(start) > 8*time.Second {
		t.Fatalf("a command past its timeout must be stopped: %v after %s", r, time.Since(start))
	}
	if _, e := call(t, d, "shell_run", map[string]any{"command": "echo x", "cwd": "/no/such/folder"}); !strings.Contains(e, "not a folder") {
		t.Fatalf("a bad cwd: %q", e)
	}
	if _, e := call(t, d, "shell_run", map[string]any{"command": "echo x", "shell": "powershell"}); !strings.Contains(e, "not supported") {
		t.Fatalf("a shell that does not exist here: %q", e)
	}
}

func TestBackgroundCommands(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("these commands are for sh")
	}
	d := localDaemon(t)
	defer stopAllProcs()
	r, e := call(t, d, "shell_start", map[string]any{"command": "echo ready; cat; echo bye"})
	if e != "" {
		t.Fatal(e)
	}
	id := r["id"].(string)
	var next float64
	read := func() string {
		x, _ := call(t, d, "shell_read", map[string]any{"id": id, "since": next})
		next = x["next"].(float64)
		return x["output"].(string)
	}
	var seen string
	for i := 0; i < 40 && !strings.Contains(seen, "ready"); i++ {
		time.Sleep(50 * time.Millisecond)
		seen += read()
	}
	if !strings.Contains(seen, "ready") {
		t.Fatalf("no output: %q", seen)
	}
	call(t, d, "shell_write", map[string]any{"id": id, "input": "hello there\n", "closeStdin": true})
	for i := 0; i < 40 && !strings.Contains(seen, "bye"); i++ {
		time.Sleep(50 * time.Millisecond)
		seen += read()
	}
	if !strings.Contains(seen, "hello there") || !strings.Contains(seen, "bye") {
		t.Fatalf("input did not reach the command: %q", seen)
	}
	x, _ := call(t, d, "shell_read", map[string]any{"id": id, "since": 0})
	if x["running"] != false || x["exitCode"].(float64) != 0 {
		t.Fatalf("it should have finished: %v", x)
	}

	// a long one is stopped with everything it started
	r, _ = call(t, d, "shell_start", map[string]any{"command": "sleep 60 & sleep 60"})
	long := r["id"].(string)
	pid := int(r["pid"].(float64))
	if l, _ := call(t, d, "shell_list", nil); len(l["commands"].([]any)) != 2 {
		t.Fatalf("list: %v", l)
	}
	s, _ := call(t, d, "shell_stop", map[string]any{"id": long})
	if s["stopped"] != true {
		t.Fatalf("stop: %v", s)
	}
	time.Sleep(200 * time.Millisecond)
	if err := signal0(pid); err == nil {
		t.Fatal("the stopped command is still alive")
	}
	if _, e := call(t, d, "shell_read", map[string]any{"id": "nope"}); !strings.Contains(e, "no background command") {
		t.Fatalf("an unknown id: %q", e)
	}
}

func TestAccessSwitches(t *testing.T) {
	d := localDaemon(t)
	names := func() map[string]bool {
		m := map[string]bool{}
		resp := d.handleRPC(context.Background(), rpcRequest{ID: []byte("1"), Method: "tools/list"})
		for _, x := range resp["result"].(map[string]any)["tools"].([]any) {
			m[x.(map[string]any)["name"].(string)] = true
		}
		return m
	}
	// a daemon on this computer: everything is on
	if n := names(); !n["fs_read"] || !n["shell_run"] || !n["browser_tabs"] {
		t.Fatalf("local default: files and shell are on: %d tools", len(n))
	}
	// beyond this computer: files and shell are off until someone says otherwise
	d.exposed = true
	if n := names(); n["fs_read"] || n["shell_run"] || !n["browser_tabs"] {
		t.Fatal("an exposed daemon must not offer files or shell by default")
	}
	if _, e := call(t, d, "shell_run", map[string]any{"command": "echo hi"}); !strings.Contains(e, "switched off") {
		t.Fatalf("a call to a switched-off group must say so: %q", e)
	}
	// config.json turns one on, the environment overrides config
	on := true
	if err := saveConfig(Config{Shell: &on}); err != nil {
		t.Fatal(err)
	}
	if n := names(); !n["shell_run"] || n["fs_read"] {
		t.Fatal("config.json must switch shell on and leave files off")
	}
	t.Setenv("ZOD_DAEMON_SHELL", "0")
	if n := names(); n["shell_run"] {
		t.Fatal("the environment must override the config file")
	}
	// the local default can be switched off too
	d.exposed = false
	t.Setenv("ZOD_DAEMON_SHELL", "")
	off := false
	if err := saveConfig(Config{Files: &off}); err != nil {
		t.Fatal(err)
	}
	if n := names(); n["fs_read"] || !n["shell_run"] {
		t.Fatal("files off on a local daemon")
	}
	// and a paused daemon runs none of them
	d.paused.Store(true)
	if _, e := call(t, d, "shell_run", map[string]any{"command": "echo hi"}); !strings.Contains(e, "paused") {
		t.Fatalf("paused: %q", e)
	}
}
