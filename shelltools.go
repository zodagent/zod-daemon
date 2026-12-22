package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"sort"
	"sync"
	"time"
)

// shellCommand builds the command line for the operating system: sh on Linux and macOS, PowerShell on Windows.
func shellCommand(shell, command string) (*exec.Cmd, error) {
	if runtime.GOOS == "windows" {
		switch shell {
		case "", "powershell":
			return exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", command), nil
		case "cmd":
			return exec.Command("cmd.exe", "/C", command), nil
		}
		return nil, fmt.Errorf("shell %q is not available on Windows (powershell or cmd)", shell)
	}
	switch shell {
	case "", "sh":
		return exec.Command("/bin/sh", "-c", command), nil
	case "bash", "zsh", "fish", "dash":
		p, err := exec.LookPath(shell)
		if err != nil {
			return nil, fmt.Errorf("%s is not installed on this computer", shell)
		}
		return exec.Command(p, "-c", command), nil
	}
	return nil, fmt.Errorf("shell %q is not supported (sh, bash, zsh, fish, dash)", shell)
}

func prepare(c *exec.Cmd, cwd string, env map[string]string) error {
	if cwd != "" {
		p, err := expand(cwd)
		if err != nil {
			return err
		}
		if fi, err := os.Stat(p); err != nil || !fi.IsDir() {
			return fmt.Errorf("%s is not a folder", p)
		}
		c.Dir = p
	} else if home, err := os.UserHomeDir(); err == nil {
		c.Dir = home
	}
	c.Env = os.Environ()
	for k, v := range env {
		c.Env = append(c.Env, k+"="+v)
	}
	setupGroup(c)
	return nil
}

func shellRun(_ *Daemon, ctx context.Context, a map[string]any) (any, error) {
	command := argStr(a, "command")
	if command == "" {
		return nil, errors.New("a command is needed")
	}
	c, err := shellCommand(argStr(a, "shell"), command)
	if err != nil {
		return nil, err
	}
	timeout := time.Duration(argNum(a, "timeoutSec", 60)) * time.Second
	if timeout < time.Second {
		timeout = time.Second
	}
	if timeout > time.Hour {
		timeout = time.Hour
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	// CommandContext needs the command built with the context, so rebuild it around the same arguments
	rc := exec.CommandContext(cctx, c.Path, c.Args[1:]...)
	if err := prepare(rc, argStr(a, "cwd"), argMap(a, "env")); err != nil {
		return nil, err
	}
	setupCmd(rc) // it was built with a context, so a timeout can end the whole group
	stdout, stderr := &limitedBuffer{limit: 1 << 20}, &limitedBuffer{limit: 1 << 20}
	rc.Stdout, rc.Stderr = stdout, stderr
	start := time.Now()
	err = rc.Run()
	res := map[string]any{"exitCode": 0, "stdout": stdout.String(), "stderr": stderr.String(), "durationMs": time.Since(start).Milliseconds(), "cwd": rc.Dir, "timedOut": false}
	if cctx.Err() == context.DeadlineExceeded {
		res["timedOut"], res["exitCode"] = true, -1
		res["note"] = fmt.Sprintf("stopped after %s", timeout)
	} else if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			res["exitCode"] = ee.ExitCode()
		} else {
			return nil, err
		}
	}
	return res, nil
}

// ── background commands ───────────────────────────────────────────────────────

// procOut keeps the tail of a command's output, with a running position so a reader can ask for what is new.
type procOut struct {
	mu    sync.Mutex
	data  []byte
	start int64 // the position of data[0]
}

const procKeep = 4 << 20

func (p *procOut) Write(b []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.data = append(p.data, b...)
	if over := len(p.data) - procKeep; over > 0 {
		p.data = append([]byte(nil), p.data[over:]...)
		p.start += int64(over)
	}
	return len(b), nil
}

func (p *procOut) since(pos int64) (string, int64, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	lost := pos < p.start
	if lost {
		pos = p.start
	}
	end := p.start + int64(len(p.data))
	if pos > end {
		pos = end
	}
	return string(p.data[pos-p.start:]), end, lost
}

type proc struct {
	id, command string
	cmd         *exec.Cmd
	stdin       io.WriteCloser
	out         *procOut
	started     time.Time
	mu          sync.Mutex
	done        bool
	exit        int
}

var (
	procMu sync.Mutex
	procs  = map[string]*proc{}
)

func shellStart(_ *Daemon, _ context.Context, a map[string]any) (any, error) {
	command := argStr(a, "command")
	if command == "" {
		return nil, errors.New("a command is needed")
	}
	c, err := shellCommand(argStr(a, "shell"), command)
	if err != nil {
		return nil, err
	}
	if err := prepare(c, argStr(a, "cwd"), argMap(a, "env")); err != nil {
		return nil, err
	}
	procMu.Lock()
	live := 0
	for _, p := range procs {
		p.mu.Lock()
		if !p.done {
			live++
		}
		p.mu.Unlock()
	}
	if live >= 16 {
		procMu.Unlock()
		return nil, errors.New("16 background commands are already running: stop some with shell_stop")
	}
	procMu.Unlock()
	p := &proc{id: randomHex(4), command: command, cmd: c, out: &procOut{}, started: time.Now()}
	c.Stdout, c.Stderr = p.out, p.out
	if p.stdin, err = c.StdinPipe(); err != nil {
		return nil, err
	}
	if err := c.Start(); err != nil {
		return nil, err
	}
	procMu.Lock()
	procs[p.id] = p
	procMu.Unlock()
	go func() {
		err := c.Wait()
		p.mu.Lock()
		p.done = true
		if err != nil {
			p.exit = -1
			if ee, ok := err.(*exec.ExitError); ok {
				p.exit = ee.ExitCode()
			}
		}
		p.mu.Unlock()
	}()
	return map[string]any{"id": p.id, "pid": c.Process.Pid, "cwd": c.Dir}, nil
}

func getProc(a map[string]any) (*proc, error) {
	procMu.Lock()
	defer procMu.Unlock()
	p := procs[argStr(a, "id")]
	if p == nil {
		return nil, fmt.Errorf("no background command with id %q (shell_list)", argStr(a, "id"))
	}
	return p, nil
}

func (p *proc) state() (bool, int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return !p.done, p.exit
}

func shellRead(_ *Daemon, _ context.Context, a map[string]any) (any, error) {
	p, err := getProc(a)
	if err != nil {
		return nil, err
	}
	out, next, lost := p.out.since(int64(argNum(a, "since", 0)))
	running, exit := p.state()
	res := map[string]any{"id": p.id, "output": out, "next": next, "running": running}
	if !running {
		res["exitCode"] = exit
	}
	if lost {
		res["note"] = "older output was dropped (only the last 4 MB is kept)"
	}
	return res, nil
}

func shellWrite(_ *Daemon, _ context.Context, a map[string]any) (any, error) {
	p, err := getProc(a)
	if err != nil {
		return nil, err
	}
	if running, _ := p.state(); !running {
		return nil, errors.New("that command has finished")
	}
	if in := argStr(a, "input"); in != "" {
		if _, err := io.WriteString(p.stdin, in); err != nil {
			return nil, err
		}
	}
	if argBool(a, "closeStdin", false) {
		_ = p.stdin.Close()
	}
	return map[string]any{"id": p.id, "ok": true}, nil
}

// killTree ends a command and everything it started.
func killTree(p *proc) {
	if p.cmd.Process == nil {
		return
	}
	killProcessTree(p.cmd)
}

func shellStop(_ *Daemon, _ context.Context, a map[string]any) (any, error) {
	p, err := getProc(a)
	if err != nil {
		return nil, err
	}
	if running, _ := p.state(); running {
		killTree(p)
		for i := 0; i < 40; i++ {
			if r, _ := p.state(); !r {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	running, exit := p.state()
	procMu.Lock()
	if !running {
		delete(procs, p.id)
	}
	procMu.Unlock()
	return map[string]any{"id": p.id, "stopped": !running, "exitCode": exit}, nil
}

func shellList(_ *Daemon, _ context.Context, _ map[string]any) (any, error) {
	procMu.Lock()
	defer procMu.Unlock()
	list := []map[string]any{}
	for _, p := range procs {
		running, exit := p.state()
		e := map[string]any{"id": p.id, "command": p.command, "pid": p.cmd.Process.Pid, "running": running, "started": p.started.Format(time.RFC3339)}
		if !running {
			e["exitCode"] = exit
		}
		list = append(list, e)
	}
	sort.Slice(list, func(i, j int) bool { return list[i]["started"].(string) < list[j]["started"].(string) })
	return map[string]any{"commands": list}, nil
}

// stopAllProcs ends every background command when the daemon stops, so nothing it started is left running.
func stopAllProcs() {
	procMu.Lock()
	defer procMu.Unlock()
	for _, p := range procs {
		if running, _ := p.state(); running {
			killTree(p)
		}
	}
}
