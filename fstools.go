package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

// ── argument helpers ───────────────────────────────────────────────────────

func argStr(a map[string]any, k string) string {
	s, _ := a[k].(string)
	return s
}

func argBool(a map[string]any, k string, def bool) bool {
	if b, ok := a[k].(bool); ok {
		return b
	}
	return def
}

// argNum reads a number the way JSON clients send it (a float64), and also the integer types a Go caller may use.
func argNum(a map[string]any, k string, def float64) float64 {
	switch n := a[k].(type) {
	case float64:
		return n
	case int:
		return float64(n)
	case int64:
		return float64(n)
	case json.Number:
		if f, err := n.Float64(); err == nil {
			return f
		}
	}
	return def
}

func argMap(a map[string]any, k string) map[string]string {
	out := map[string]string{}
	if m, ok := a[k].(map[string]any); ok {
		for key, v := range m {
			out[key] = fmt.Sprint(v)
		}
	}
	return out
}

// expand turns what the agent wrote into a real path: "~" is the home folder, and a relative path is relative to it.
func expand(p string) (string, error) {
	if strings.TrimSpace(p) == "" {
		return "", errors.New("a path is needed")
	}
	home, _ := os.UserHomeDir()
	switch {
	case p == "~":
		p = home
	case strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`):
		p = filepath.Join(home, p[2:])
	case !filepath.IsAbs(p):
		p = filepath.Join(home, p)
	}
	return filepath.Clean(p), nil
}

func kindOf(fi os.FileInfo) string {
	switch {
	case fi.Mode()&os.ModeSymlink != 0:
		return "symlink"
	case fi.IsDir():
		return "dir"
	default:
		return "file"
	}
}

func entry(p string, fi os.FileInfo) map[string]any {
	return map[string]any{"path": p, "name": fi.Name(), "type": kindOf(fi), "size": fi.Size(), "modified": fi.ModTime().Format(time.RFC3339), "mode": fi.Mode().String()}
}

// ── the tools ────────────────────────────────────────────────────────────

const maxRead = 16 << 20

func fsList(_ *Daemon, _ context.Context, a map[string]any) (any, error) {
	root := argStr(a, "path")
	if root == "" {
		root = "~"
	}
	p, err := expand(root)
	if err != nil {
		return nil, err
	}
	depth := int(argNum(a, "depth", 1))
	if depth < 1 {
		depth = 1
	}
	if depth > 6 {
		depth = 6
	}
	var out []map[string]any
	truncated := false
	var walk func(dir string, level int)
	walk = func(dir string, level int) {
		ents, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		sort.Slice(ents, func(i, j int) bool { return ents[i].Name() < ents[j].Name() })
		for _, e := range ents {
			if len(out) >= 2000 {
				truncated = true
				return
			}
			fi, err := e.Info()
			if err != nil {
				continue
			}
			full := filepath.Join(dir, e.Name())
			out = append(out, entry(full, fi))
			if fi.IsDir() && level < depth {
				walk(full, level+1)
			}
		}
	}
	fi, err := os.Stat(p)
	if err != nil {
		return nil, err
	}
	if !fi.IsDir() {
		return map[string]any{"path": p, "entries": []any{entry(p, fi)}}, nil
	}
	walk(p, 1)
	return map[string]any{"path": p, "entries": out, "truncated": truncated}, nil
}

func fsStat(_ *Daemon, _ context.Context, a map[string]any) (any, error) {
	p, err := expand(argStr(a, "path"))
	if err != nil {
		return nil, err
	}
	fi, err := os.Lstat(p)
	if err != nil {
		if os.IsNotExist(err) {
			return map[string]any{"path": p, "exists": false}, nil
		}
		return nil, err
	}
	e := entry(p, fi)
	e["exists"] = true
	return e, nil
}

func fsRead(_ *Daemon, _ context.Context, a map[string]any) (any, error) {
	p, err := expand(argStr(a, "path"))
	if err != nil {
		return nil, err
	}
	f, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if fi.IsDir() {
		return nil, fmt.Errorf("%s is a folder: use fs_list", p)
	}
	limit := int64(argNum(a, "limit", 1<<20))
	if limit < 1 {
		limit = 1
	}
	if limit > maxRead {
		limit = maxRead
	}
	offset := int64(argNum(a, "offset", 0))
	if offset > 0 {
		if _, err := f.Seek(offset, io.SeekStart); err != nil {
			return nil, err
		}
	}
	buf, err := io.ReadAll(io.LimitReader(f, limit))
	if err != nil {
		return nil, err
	}
	enc := argStr(a, "encoding")
	if enc == "" {
		enc = "utf8"
	}
	content := ""
	switch {
	case enc == "base64" || !utf8.Valid(buf):
		// a limit may cut a character in two: only a file that is really not text becomes base64 by itself
		if enc != "base64" && offset+int64(len(buf)) < fi.Size() && utf8.Valid(trimPartialRune(buf)) {
			buf = trimPartialRune(buf)
			content, enc = string(buf), "utf8"
		} else {
			content, enc = base64.StdEncoding.EncodeToString(buf), "base64"
		}
	default:
		content = string(buf)
	}
	return map[string]any{"path": p, "size": fi.Size(), "offset": offset, "bytes": len(buf), "encoding": enc, "content": content, "truncated": offset+int64(len(buf)) < fi.Size()}, nil
}

func trimPartialRune(b []byte) []byte {
	for i := 0; i < 4 && len(b) > 0; i++ {
		if utf8.Valid(b) {
			return b
		}
		b = b[:len(b)-1]
	}
	return b
}

func fsWrite(_ *Daemon, _ context.Context, a map[string]any) (any, error) {
	p, err := expand(argStr(a, "path"))
	if err != nil {
		return nil, err
	}
	content, given := a["content"].(string)
	if !given { // left out is not the same as empty: writing it anyway would wipe the file that is there and call it done
		return nil, errors.New("no content was given, so nothing was written: send the text of the file as content (an empty string makes an empty file)")
	}
	data := []byte(content)
	if argStr(a, "encoding") == "base64" {
		if data, err = base64.StdEncoding.DecodeString(content); err != nil {
			return nil, fmt.Errorf("the content is not valid base64")
		}
	}
	if argBool(a, "createDirs", true) {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return nil, err
		}
	}
	flag := os.O_CREATE | os.O_WRONLY | os.O_TRUNC
	if argBool(a, "append", false) {
		flag = os.O_CREATE | os.O_WRONLY | os.O_APPEND
	}
	f, err := os.OpenFile(p, flag, 0o644)
	if err != nil {
		return nil, err
	}
	n, err := f.Write(data)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return nil, err
	}
	return map[string]any{"path": p, "bytesWritten": n, "appended": argBool(a, "append", false)}, nil
}

func fsMkdir(_ *Daemon, _ context.Context, a map[string]any) (any, error) {
	p, err := expand(argStr(a, "path"))
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(p, 0o755); err != nil {
		return nil, err
	}
	return map[string]any{"path": p, "created": true}, nil
}

func fsMove(_ *Daemon, _ context.Context, a map[string]any) (any, error) {
	from, err := expand(argStr(a, "from"))
	if err != nil {
		return nil, err
	}
	to, err := expand(argStr(a, "to"))
	if err != nil {
		return nil, err
	}
	if _, err := os.Lstat(to); err == nil && !argBool(a, "overwrite", false) {
		return nil, fmt.Errorf("%s already exists (overwrite: true replaces it)", to)
	}
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		return nil, err
	}
	if err := os.Rename(from, to); err != nil {
		return nil, err
	}
	return map[string]any{"from": from, "to": to}, nil
}

// protectedPath is what fs_delete never removes: a filesystem root (/ or C:\) and the home folder.
func protectedPath(p, home string) bool {
	p = filepath.Clean(p)
	return p == filepath.VolumeName(p)+string(filepath.Separator) || (home != "" && p == filepath.Clean(home))
}

func fsDelete(_ *Daemon, _ context.Context, a map[string]any) (any, error) {
	p, err := expand(argStr(a, "path"))
	if err != nil {
		return nil, err
	}
	home, _ := os.UserHomeDir()
	if protectedPath(p, home) {
		return nil, fmt.Errorf("refusing to delete %s", p)
	}
	fi, err := os.Lstat(p)
	if err != nil {
		return nil, err
	}
	if fi.IsDir() && !argBool(a, "recursive", false) {
		if err := os.Remove(p); err != nil {
			return nil, fmt.Errorf("%s is a folder that is not empty (recursive: true deletes it with everything inside)", p)
		}
	} else if err := os.RemoveAll(p); err != nil {
		return nil, err
	}
	return map[string]any{"path": p, "deleted": true}, nil
}

var localTools = []tool{
	{Name: "fs_list", Group: "files", Spec: "path:s? depth:n?", Desc: "List a folder on this computer (default: the home folder). depth up to 6 goes into subfolders. Paths: ~ is home, a relative path is relative to home.", Local: fsList},
	{Name: "fs_stat", Group: "files", Spec: "path:s", Desc: "Whether a file or folder exists, its type, size and modified time.", Local: fsStat},
	{Name: "fs_read", Group: "files", Spec: "path:s offset:n? limit:n? encoding:s? fresh:b?", Desc: "Read a file on this computer: text (utf8) or base64 for binary; limit in bytes (default 1 MB, at most 16 MB) with offset to read on. A file you read a moment ago that has not changed is not sent again (a short note says so); fresh: true sends it anyway.", Local: fsRead},
	{Name: "fs_write", Group: "files", Spec: "path:s content:s encoding:s? append:b? createDirs:b?", Desc: "Write a file on this computer (replaces it, or append: true adds to the end). Parent folders are created. encoding utf8 or base64.", Local: fsWrite},
	{Name: "fs_mkdir", Group: "files", Spec: "path:s", Desc: "Make a folder, with its parents.", Local: fsMkdir},
	{Name: "fs_move", Group: "files", Spec: "from:s to:s overwrite:b?", Desc: "Move or rename a file or folder.", Local: fsMove},
	{Name: "fs_delete", Group: "files", Spec: "path:s recursive:b?", Desc: "Delete a file or folder (recursive: true for a folder with contents). It cannot be undone, and it refuses the filesystem root and the home folder.", Local: fsDelete},
	{Name: "shell_run", Group: "shell", Spec: "command:s cwd:s? timeoutSec:n? env:m? shell:s?", Desc: "Run a command on this computer and wait for it: sh -c on Linux and macOS, PowerShell on Windows (shell: cmd, bash, sh or powershell to choose). Returns exitCode, stdout and stderr. timeoutSec defaults to 60 (at most 3600). Not a terminal: programs that need a TTY, or ask for a password, will not work. The command runs inside `sh -c`, so `pkill -f <pattern>` also matches that shell and kills it (exitCode -1, nothing after it runs): use `pkill -x name`, or a bracket trick such as `pkill -f \"[s]erver.py\"`.", Local: shellRun},
	{Name: "shell_start", Group: "shell", Spec: "command:s cwd:s? env:m? shell:s?", Desc: "Start a long-running command in the background and get an id. Read its output with shell_read, send it input with shell_write, end it with shell_stop.", Local: shellStart},
	{Name: "shell_read", Group: "shell", Spec: "id:s since:n?", Desc: "The output of a background command since a position (start at 0, then pass the returned next), and whether it still runs.", Local: shellRead},
	{Name: "shell_write", Group: "shell", Spec: "id:s input:s closeStdin:b?", Desc: "Send text to a background command's standard input (add \\n yourself); closeStdin: true ends its input.", Local: shellWrite},
	{Name: "shell_stop", Group: "shell", Spec: "id:s", Desc: "Stop a background command and everything it started.", Local: shellStop},
	{Name: "shell_list", Group: "shell", Spec: "", Desc: "The background commands: id, command, pid, whether they run.", Local: shellList},
}
