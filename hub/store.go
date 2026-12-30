// Package hub is Zod's hub in Go: the routes the app asks of it, the chat runs, the decision harness, the step API for third-party agents and the listen mode. It was JavaScript
// (zod-pwa src/client/runtime/browser-hub and hub-host) and ran as a Bun sidecar of the daemon; it now runs inside the daemon. Everything it needs from its host is injected
// (Options): the files, the secrets, the network, the daemon's own tools, a desktop notification. Nothing here reads a global, so the tests run it on a memory store with a
// scripted model.
package hub

import (
	"sort"
	"strings"
	"sync"
	"time"
)

// Entry is one name of a folder listing (the shape of the files API's listing).
type Entry struct {
	Name  string `json:"name"`
	Dir   bool   `json:"dir"`
	Size  int64  `json:"size"`
	MTime int64  `json:"mtime"`
}

// Store is the hub's files: text at relative paths ("chats/<id>.md", "workspace/settings.json"). A folder is only the beginning of other files' names.
type Store interface {
	Read(path string) (string, bool)
	Write(path, text string) error
	Remove(path string) error // a file, or a folder with everything in it
	List(dir string) []Entry
}

// Secrets are the model keys. They are never written to the files, never logged and never given to a tool.
type Secrets interface {
	Get(name string) string
	Set(name, value string)
}

func norm(p string) string { return strings.Trim(strings.ReplaceAll(p, "\\", "/"), "/") }

// MemStore is a Store in memory (tests).
type MemStore struct {
	mu sync.Mutex
	m  map[string]memFile
}

type memFile struct {
	text  string
	mtime int64
}

func NewMemStore() *MemStore { return &MemStore{m: map[string]memFile{}} }

func (s *MemStore) Read(p string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, ok := s.m[norm(p)]
	return f.text, ok
}

func (s *MemStore) Write(p, text string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.m[norm(p)] = memFile{text, time.Now().UnixMilli()}
	return nil
}

func (s *MemStore) Remove(p string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	p = norm(p)
	for k := range s.m {
		if k == p || strings.HasPrefix(k, p+"/") {
			delete(s.m, k)
		}
	}
	return nil
}

func (s *MemStore) List(dir string) []Entry {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := norm(dir)
	prefix := ""
	if d != "" {
		prefix = d + "/"
	}
	seen := map[string]Entry{}
	for k, f := range s.m {
		if !strings.HasPrefix(k, prefix) {
			continue
		}
		rest := k[len(prefix):]
		if i := strings.Index(rest, "/"); i < 0 {
			seen[rest] = Entry{Name: rest, Size: int64(len(f.text)), MTime: f.mtime}
		} else if _, ok := seen[rest[:i]]; !ok {
			seen[rest[:i]] = Entry{Name: rest[:i], Dir: true}
		}
	}
	out := make([]Entry, 0, len(seen))
	for _, e := range seen {
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// MemSecrets is a Secrets in memory (tests).
type MemSecrets struct {
	mu sync.Mutex
	m  map[string]string
}

func NewMemSecrets() *MemSecrets { return &MemSecrets{m: map[string]string{}} }

func (s *MemSecrets) Get(n string) string { s.mu.Lock(); defer s.mu.Unlock(); return s.m[n] }
func (s *MemSecrets) Set(n, v string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if v == "" {
		delete(s.m, n)
	} else {
		s.m[n] = v
	}
}
