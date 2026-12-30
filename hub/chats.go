package hub

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The chats as the agent and the window both handle them: a chat is chats/<id>.md (its journal is journal/<id>.md). Every change is told to the open window
// (the list as a state_patch; what only a window can do, such as moving a chat into a folder, as a ui_command).

var reChatID = regexp.MustCompile(`^[\w.-]{1,80}$`)

type chats struct {
	mu       sync.Mutex
	seen     map[string]chatSeen // what a chat file looked like when it was last read: a list reads only the files that changed
	files    Store
	emit     func(runID string, ev map[string]any)
	complete func(ctx context.Context, prompt, system string) (string, error)
	stop     func(id string)
}

type chatSeen struct {
	size, mtime int64
	info        *chatInfo // nil: not a chat
}

type chatInfo struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Updated  int64  `json:"updated"`
	Folder   string `json:"folder"`
	Messages int    `json:"messages"`
}

func chatPath(id string) string { return "chats/" + id + ".md" }

func (c *chats) read(id string) *Run {
	t, ok := c.files.Read(chatPath(id))
	if !ok || t == "" {
		return nil
	}
	return FromMarkdown(t)
}

func (c *chats) save(r *Run) error {
	r.UpdatedAt = time.Now().UnixMilli()
	return c.files.Write(chatPath(r.ID), ToMarkdown(r))
}

// list is every chat, newest first.
func (c *chats) list() []chatInfo {
	out := []chatInfo{}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.seen == nil {
		c.seen = map[string]chatSeen{}
	}
	now := map[string]chatSeen{}
	for _, e := range c.files.List("chats") {
		if e.Dir || !strings.HasSuffix(e.Name, ".md") {
			continue
		}
		s, ok := c.seen[e.Name]
		if !ok || s.size != e.Size || s.mtime != e.MTime {
			s = chatSeen{size: e.Size, mtime: e.MTime}
			if r := c.read(strings.TrimSuffix(e.Name, ".md")); r != nil {
				title := r.Title
				if title == "" {
					title = "New chat"
				}
				s.info = &chatInfo{r.ID, title, r.UpdatedAt, r.Folder, len(r.Messages)}
			}
		}
		now[e.Name] = s
		if s.info != nil {
			out = append(out, *s.info)
		}
	}
	c.seen = now
	sort.SliceStable(out, func(i, j int) bool { return out[i].Updated > out[j].Updated })
	return out
}

func (c *chats) told() {
	list := []map[string]any{}
	for _, i := range c.list() {
		list = append(list, map[string]any{"id": i.ID, "title": i.Title})
	}
	c.emit("", map[string]any{"kind": "state_patch", "patch": map[string]any{"chats": list}})
}

func newID(prefix string) string {
	b := make([]byte, 2)
	_, _ = rand.Read(b)
	return prefix + strconv.FormatInt(time.Now().UnixMilli(), 36) + hex.EncodeToString(b)[:3]
}

func folderMeta(folder string) (string, string) {
	f := strings.TrimRight(folder, `\/`)
	i := strings.LastIndexAny(f, `\/`)
	return folder, f[i+1:]
}

func (c *chats) create(title, folder string) map[string]any {
	if title == "" {
		title = "New chat"
	}
	r := &Run{ID: newID("n"), Title: clipRunes(title, 120), Type: "direct", CreatedAt: time.Now().UnixMilli()}
	if folder != "" {
		r.Folder, r.Project = folderMeta(folder)
	}
	_ = c.save(r)
	c.emit("", map[string]any{"kind": "ui_command", "action": "refresh_chats"})
	return map[string]any{"ok": true, "id": r.ID}
}

func (c *chats) rename(id, title string) map[string]any {
	r := c.read(id)
	if r == nil {
		return map[string]any{"ok": false, "error": `no chat "` + id + `"`}
	}
	if title = clipRunes(title, 120); title != "" {
		r.Title = title
	}
	_ = c.save(r)
	c.told()
	return map[string]any{"ok": true}
}

func (c *chats) remove(id string) map[string]any {
	if _, ok := c.files.Read(chatPath(id)); !reChatID.MatchString(id) || !ok {
		return map[string]any{"ok": false, "error": `no chat "` + id + `"`}
	}
	if c.stop != nil {
		c.stop(id) // a chat that is still answering is stopped first, or it would write itself back
	}
	_ = c.files.Remove(chatPath(id))
	_ = c.files.Remove("journal/" + id + ".md")
	c.told()
	return map[string]any{"ok": true}
}

func (c *chats) clear() map[string]any {
	list := c.list()
	for _, i := range list {
		if c.stop != nil {
			c.stop(i.ID)
		}
	}
	for _, i := range list {
		_ = c.files.Remove(chatPath(i.ID))
		_ = c.files.Remove("journal/" + i.ID + ".md")
	}
	c.told()
	return map[string]any{"ok": true}
}

func (c *chats) move(id, folder string) map[string]any {
	r := c.read(id)
	if r == nil {
		return map[string]any{"ok": false, "error": `no chat "` + id + `"`}
	}
	if folder != "" {
		r.Folder, r.Project = folderMeta(folder)
	} else {
		r.Folder, r.Project = "", ""
	}
	_ = c.save(r)
	c.emit("", map[string]any{"kind": "ui_command", "action": "move_chat", "params": map[string]any{"id": id, "folder": folder}})
	return map[string]any{"ok": true}
}

// compact summarises the older part of a chat into one message and keeps the latest few.
func (c *chats) compact(ctx context.Context, id string, keep int) map[string]any {
	r := c.read(id)
	if r == nil || len(r.Messages) <= keep+2 {
		return map[string]any{"ok": false, "reason": "Nothing to compact yet"}
	}
	var lines []string
	for _, m := range r.Messages[:len(r.Messages)-keep] {
		lines = append(lines, str(m["role"])+": "+clipRunes(str(m["text"]), 1500))
	}
	text := clipRunes(strings.Join(lines, "\n"), 24000)
	summary, err := c.complete(ctx, text, "Summarise this earlier part of a chat in under 300 words: what the person wants, what was done and what it returned, and anything still open. Plain sentences, no preamble.")
	if err != nil {
		return map[string]any{"ok": false, "reason": "Could not summarise: " + clipRunes(err.Error(), 120)}
	}
	if summary = strings.TrimSpace(summary); summary == "" {
		return map[string]any{"ok": false, "reason": "The model gave no summary"}
	}
	msgs := []map[string]any{{"role": "assistant", "text": "Summary of the earlier part of this chat:\n\n" + summary, "time": ""}}
	r.Messages = append(msgs, r.Messages[len(r.Messages)-keep:]...)
	_ = c.save(r)
	c.emit("", map[string]any{"kind": "ui_command", "action": "refresh_chats"})
	return map[string]any{"ok": true}
}

// op is POST /flow/zod/chats: the window's own delete, rename and clear.
func (c *chats) op(body map[string]any) map[string]any {
	switch str(body["op"]) {
	case "delete":
		return c.remove(str(body["id"]))
	case "rename":
		return c.rename(str(body["id"]), str(body["title"]))
	case "clear":
		return c.clear()
	}
	return map[string]any{"ok": false, "error": "op is delete, rename or clear"}
}
