package hub

import (
	"fmt"
	"regexp"
	"strings"
)

// Reading earlier chats as an agent needs to: a digest of the recent ones in one call, one chat a window at a time, and a search that says where a match is. The agent could list and
// search titles only, so "read my old chats" ended in opening them on the screen and taking pictures of them.

const chatWindow = 6000

// recentChats is the last few chats, with what the person asked in each and how it ended.
func (h *Hub) recentChats(limit int, here string) string {
	if limit <= 0 {
		limit = 8
	}
	limit = min(limit, 20)
	var out []string
	for _, c := range h.chats.list() {
		if len(out) >= limit {
			break
		}
		if c.ID == here {
			continue
		}
		run := h.chats.read(c.ID)
		if run == nil {
			continue
		}
		var asks []string
		last := ""
		for _, m := range run.Messages {
			t := flat(str(m["text"]))
			if t == "" {
				continue
			}
			if m["role"] == "user" {
				asks = append(asks, clipRunes(t, 140))
			} else {
				last = clipRunes(t, 220)
			}
		}
		if len(asks) > 6 {
			asks = append([]string{fmt.Sprintf("(%d earlier)", len(asks)-6)}, asks[len(asks)-6:]...)
		}
		out = append(out, fmt.Sprintf("%s · %s\n  asked: %s\n  last reply: %s", c.ID, orDefault(c.Title, "New chat"), strings.Join(asks, " / "), orDefault(last, "none")))
	}
	if len(out) == 0 {
		return "there are no other chats"
	}
	return strings.Join(out, "\n") + "\n(op read with an id shows a whole chat)"
}

func flat(s string) string { return strings.TrimSpace(reSpace.ReplaceAllString(s, " ")) }

// readChat is what was said and done in a chat, from an offset. With none it starts far enough from the end to show how the chat finished.
func (h *Hub) readChat(id string, offset int) (bool, string) {
	run := h.chats.read(id)
	if run == nil {
		return false, "no chat " + id + ": op recent or list shows the ids"
	}
	var b strings.Builder
	for _, m := range run.Messages {
		fmt.Fprintf(&b, "%s: %s\n", str(m["role"]), clipRunes(strings.TrimSpace(str(m["text"])), 3000))
		for _, t := range asList(m["toolRuns"]) {
			if tr := asMap(t); str(tr["name"]) != "decision" {
				fmt.Fprintf(&b, "  [%s %s: %s]\n", str(tr["name"]), str(tr["status"]), clipRunes(flat(str(tr["result"])), 160))
			}
		}
	}
	all := []rune(b.String())
	from := offset
	if offset <= 0 {
		from = max(0, len(all)-chatWindow)
	}
	from = min(from, len(all))
	to := min(len(all), from+chatWindow)
	head := fmt.Sprintf("%s (%d messages, characters %d to %d of %d", orDefault(run.Title, "New chat"), len(run.Messages), from, to, len(all))
	if from > 0 {
		head += "; offset 1 starts at the beginning"
	}
	return true, head + ")\n" + string(all[from:to])
}

var reQueryWord = regexp.MustCompile(`[\p{L}\p{N}]{3,}`)

// searchChats finds the chats that hold the phrase, else all of its words, with the lines they are in.
func (h *Hub) searchChats(query string) (bool, string) {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return false, "a query is needed (chat_manage with op recent shows the last chats)"
	}
	words := reQueryWord.FindAllString(q, -1)
	var exact, loose []string
	for _, c := range h.chats.list() {
		run := h.chats.read(c.ID)
		if run == nil {
			continue
		}
		var hits []string
		body := strings.ToLower(run.Title)
		for _, m := range run.Messages {
			t := flat(str(m["text"]))
			low := strings.ToLower(t)
			body += "\n" + low
			if i := strings.Index(low, q); i >= 0 && len(hits) < 3 {
				lo, hi := max(0, min(i, len(t))-80), min(len(t), i+len(q)+160)
				hits = append(hits, str(m["role"])+": "+strings.ToValidUTF8(t[lo:hi], ""))
			}
		}
		name := c.ID + " · " + orDefault(run.Title, "New chat")
		if len(hits) > 0 {
			exact = append(exact, name+"\n  "+strings.Join(hits, "\n  "))
			continue
		}
		all := len(words) > 0
		for _, w := range words {
			all = all && strings.Contains(body, w)
		}
		if all {
			loose = append(loose, name)
		}
	}
	hits := append(exact, loose...)
	if len(hits) == 0 {
		return true, "no earlier chat mentions that (chat_manage with op recent shows the last chats)"
	}
	if len(hits) > 10 {
		hits = hits[:10]
	}
	return true, strings.Join(hits, "\n") + "\n(chat_manage with op read and an id shows a whole chat)"
}
