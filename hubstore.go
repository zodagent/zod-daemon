package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// The hub's storage. The Zod app is only a front end: its chats, settings, routines, memory, skills and the rest are text files at relative paths (chats/<id>.md, workspace/settings.json ...),
// and this is where they live: <data dir>/hub/files/<path>, written atomically, one copy, the source of truth. The app keeps a cache and syncs with it:
//
//	GET  /api/daemon/hub/index            { id, rev, files: [{ path, size, mtime, sha }] }   everything, with a hash of each, so a client can tell what differs
//	GET  /api/daemon/hub/file?path=       { text, mtime, sha }
//	POST /api/daemon/hub/put              { path, text, keep? }  keep: the file it replaces (if different) is copied to hub/trash first
//	POST /api/daemon/hub/remove           { path }               a file, or a folder with everything in it
//	GET  /api/daemon/hub/secrets          { names: [...] }       the names only
//	GET  /api/daemon/hub/secret?name=     { value }              (the admin token is needed for all of these, as for every control route)
//	POST /api/daemon/hub/secret           { name, value }        an empty value removes it
//
// Every change is also a `store` event on /api/daemon/events ({ op, path, mtime, sha, rev }), so another window sees it as it happens. A change made by the Zod app is
// not special: an MCP client or a person editing a file in the folder is a writer too (the index notices, by size and time).

const (
	hubFileMax = 32 << 20
	hubRing    = 1000
)

type hubChange struct {
	Rev   int64  `json:"rev"`
	Op    string `json:"op"` // put | del
	Path  string `json:"path"`
	MTime int64  `json:"mtime,omitempty"`
	SHA   string `json:"sha,omitempty"`
}

type hubFileInfo struct {
	Path  string `json:"path"`
	Size  int64  `json:"size"`
	MTime int64  `json:"mtime"`
	SHA   string `json:"sha"`
}

type hubStore struct {
	mu    sync.Mutex
	rev   atomic.Int64
	ring  [hubRing]hubChange
	shas  map[string]hubFileInfo // path -> what was last hashed (revalidated by size and time)
	idval string
}

func hubDir() string      { return path("hub") }
func hubFilesDir() string { return filepath.Join(hubDir(), "files") }

var errHubPath = errors.New("that path is not allowed")

// hubPath is the absolute file for a relative path of the store, or an error for anything that could leave the folder.
func hubPath(rel string) (string, string, error) {
	rel = strings.Trim(strings.ReplaceAll(rel, "\\", "/"), "/")
	if rel == "" || len(rel) > 400 || strings.ContainsRune(rel, 0) {
		return "", "", errHubPath
	}
	for _, seg := range strings.Split(rel, "/") {
		if seg == "" || seg == "." || seg == ".." || strings.HasPrefix(seg, ".tmp-") {
			return "", "", errHubPath
		}
	}
	return filepath.Join(hubFilesDir(), filepath.FromSlash(rel)), rel, nil
}

func shaOf(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }

// id says which store this is: a client that synced with another daemon (or a folder that was emptied) sees a different id and syncs from the start.
func (h *hubStore) id() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.idval != "" {
		return h.idval
	}
	p := filepath.Join(hubDir(), "id")
	if b, err := os.ReadFile(p); err == nil && len(strings.TrimSpace(string(b))) >= 8 {
		h.idval = strings.TrimSpace(string(b))
		return h.idval
	}
	h.idval = randomHex(8)
	_ = os.MkdirAll(hubDir(), 0o700)
	_ = os.WriteFile(p, []byte(h.idval+"\n"), 0o600)
	return h.idval
}

func (h *hubStore) note(c hubChange) {
	c.Rev = h.rev.Add(1)
	h.ring[(c.Rev-1)%hubRing] = c
}

// changesSince are the changes after rev (at most what the ring still holds) and the latest rev.
func (h *hubStore) changesSince(rev int64) ([]hubChange, int64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	latest := h.rev.Load()
	from := max(rev, latest-hubRing)
	out := make([]hubChange, 0, max(latest-from, 0))
	for r := from + 1; r <= latest; r++ {
		out = append(out, h.ring[(r-1)%hubRing])
	}
	return out, latest
}

func (h *hubStore) put(rel, text string, keep bool) (hubFileInfo, error) {
	abs, rel, err := hubPath(rel)
	if err != nil {
		return hubFileInfo{}, err
	}
	if len(text) > hubFileMax {
		return hubFileInfo{}, errors.New("that file is too big (32 MB at most)")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if err := os.MkdirAll(filepath.Dir(abs), 0o700); err != nil {
		return hubFileInfo{}, err
	}
	if old, err := os.ReadFile(abs); err == nil && keep && string(old) != text {
		trash := filepath.Join(hubDir(), "trash", filepath.FromSlash(rel)+"."+time.Now().Format("20060102-150405"))
		if os.MkdirAll(filepath.Dir(trash), 0o700) == nil {
			_ = os.WriteFile(trash, old, 0o600)
		}
	}
	tmp := filepath.Join(filepath.Dir(abs), ".tmp-"+randomHex(4))
	if err := os.WriteFile(tmp, []byte(text), 0o600); err != nil {
		return hubFileInfo{}, err
	}
	if err := os.Rename(tmp, abs); err != nil {
		_ = os.Remove(tmp)
		return hubFileInfo{}, err
	}
	fi, err := os.Stat(abs)
	if err != nil {
		return hubFileInfo{}, err
	}
	info := hubFileInfo{Path: rel, Size: fi.Size(), MTime: fi.ModTime().UnixMilli(), SHA: shaOf([]byte(text))}
	if h.shas == nil {
		h.shas = map[string]hubFileInfo{}
	}
	h.shas[rel] = info
	h.note(hubChange{Op: "put", Path: rel, MTime: info.MTime, SHA: info.SHA})
	return info, nil
}

func (h *hubStore) get(rel string) (string, hubFileInfo, error) {
	abs, rel, err := hubPath(rel)
	if err != nil {
		return "", hubFileInfo{}, err
	}
	b, err := os.ReadFile(abs)
	if err != nil {
		return "", hubFileInfo{}, err
	}
	fi, _ := os.Stat(abs)
	return string(b), hubFileInfo{Path: rel, Size: int64(len(b)), MTime: fi.ModTime().UnixMilli(), SHA: shaOf(b)}, nil
}

func (h *hubStore) remove(rel string) (int, error) {
	abs, rel, err := hubPath(rel)
	if err != nil {
		return 0, err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	n := 0
	if fi, err := os.Stat(abs); err == nil {
		if fi.IsDir() {
			_ = filepath.Walk(abs, func(p string, i os.FileInfo, e error) error {
				if e == nil && !i.IsDir() {
					r, _ := filepath.Rel(hubFilesDir(), p)
					delete(h.shas, filepath.ToSlash(r))
					h.note(hubChange{Op: "del", Path: filepath.ToSlash(r)})
					n++
				}
				return nil
			})
		} else {
			delete(h.shas, rel)
			h.note(hubChange{Op: "del", Path: rel})
			n = 1
		}
		if err := os.RemoveAll(abs); err != nil {
			return 0, err
		}
	}
	return n, nil
}

// index walks the folder. A file's hash is computed again only when its size or time changed, so a client may ask often.
func (h *hubStore) index() []hubFileInfo {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.shas == nil {
		h.shas = map[string]hubFileInfo{}
	}
	seen := map[string]bool{}
	out := []hubFileInfo{} // never nil: an empty store answers [], not null
	_ = filepath.Walk(hubFilesDir(), func(p string, fi os.FileInfo, err error) error {
		if err != nil || fi.IsDir() || strings.HasPrefix(fi.Name(), ".tmp-") {
			return nil
		}
		r, _ := filepath.Rel(hubFilesDir(), p)
		rel := filepath.ToSlash(r)
		seen[rel] = true
		prev, ok := h.shas[rel]
		if !ok || prev.Size != fi.Size() || prev.MTime != fi.ModTime().UnixMilli() {
			b, err := os.ReadFile(p)
			if err != nil {
				return nil
			}
			prev = hubFileInfo{Path: rel, Size: fi.Size(), MTime: fi.ModTime().UnixMilli(), SHA: shaOf(b)}
			if ok && prev.SHA != h.shas[rel].SHA { // changed outside this program (an editor, a sync tool): tell the windows
				h.note(hubChange{Op: "put", Path: rel, MTime: prev.MTime, SHA: prev.SHA})
			}
			h.shas[rel] = prev
		}
		out = append(out, prev)
		return nil
	})
	for rel := range h.shas {
		if !seen[rel] {
			delete(h.shas, rel)
			h.note(hubChange{Op: "del", Path: rel})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

// ── secrets: the model keys, kept in one private file; the app holds a working copy and the daemon holds the one that survives a cleared browser ─────────────

func hubSecretsFile() string { return filepath.Join(hubDir(), "secrets.json") }

var hubSecretsMu sync.Mutex

func readHubSecrets() map[string]string {
	m := map[string]string{}
	if b, err := os.ReadFile(hubSecretsFile()); err == nil {
		_ = json.Unmarshal(b, &m)
	}
	return m
}

// ── the API ─────────────────────────────────────────────────────────────────

func (d *Daemon) hubAPI(w http.ResponseWriter, r *http.Request) {
	op := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/daemon/hub/"), "/")
	h := &d.hub
	var body struct {
		Path  string `json:"path"`
		Text  string `json:"text"`
		Keep  bool   `json:"keep"`
		Name  string `json:"name"`
		Value string `json:"value"`
	}
	if r.Method == http.MethodPost {
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, hubFileMax+1<<20)).Decode(&body); err != nil {
			writeJSON(w, 400, map[string]any{"ok": false, "error": "could not read the request"})
			return
		}
	}
	fail := func(code int, err error) { writeJSON(w, code, map[string]any{"ok": false, "error": err.Error()}) }
	switch {
	case op == "index" && r.Method == http.MethodGet:
		files := h.index()
		_, rev := h.changesSince(1 << 62)
		writeJSON(w, 200, map[string]any{"ok": true, "id": h.id(), "rev": rev, "files": files})
	case op == "file" && r.Method == http.MethodGet:
		text, info, err := h.get(r.URL.Query().Get("path"))
		switch {
		case errors.Is(err, errHubPath):
			fail(400, err)
		case err != nil:
			fail(404, errors.New("no such file"))
		default:
			writeJSON(w, 200, map[string]any{"ok": true, "text": text, "mtime": info.MTime, "sha": info.SHA})
		}
	case op == "put" && r.Method == http.MethodPost:
		info, err := h.put(body.Path, body.Text, body.Keep)
		if err != nil {
			fail(400, err)
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "mtime": info.MTime, "sha": info.SHA})
	case op == "remove" && r.Method == http.MethodPost:
		n, err := h.remove(body.Path)
		if err != nil {
			fail(400, err)
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "removed": n})
	case op == "secrets" && r.Method == http.MethodGet:
		hubSecretsMu.Lock()
		m := readHubSecrets()
		hubSecretsMu.Unlock()
		names := make([]string, 0, len(m))
		for k := range m {
			names = append(names, k)
		}
		sort.Strings(names)
		writeJSON(w, 200, map[string]any{"ok": true, "names": names})
	case op == "secret" && r.Method == http.MethodGet:
		hubSecretsMu.Lock()
		v, ok := readHubSecrets()[r.URL.Query().Get("name")]
		hubSecretsMu.Unlock()
		if !ok {
			fail(404, errors.New("no such secret"))
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "value": v})
	case op == "secret" && r.Method == http.MethodPost:
		if !reSecretName.MatchString(body.Name) {
			fail(400, errors.New("a secret name is letters, digits, - and _"))
			return
		}
		hubSecretsMu.Lock()
		m := readHubSecrets()
		if body.Value == "" {
			delete(m, body.Name)
		} else {
			m[body.Name] = body.Value
		}
		b, _ := json.Marshal(m)
		_ = os.MkdirAll(hubDir(), 0o700)
		err := writeAtomic(hubSecretsFile(), b, 0o600)
		hubSecretsMu.Unlock()
		if err != nil {
			fail(500, err)
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true})
	default:
		fail(404, errors.New("no such route in the hub store"))
	}
}
