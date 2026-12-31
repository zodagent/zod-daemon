package hub

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

// needs answers the questions of a compaction: a piece is needed when it holds the word KEEP; every other question gets no answer.
func needs(_ int, qs map[string]any, state string) map[string]any {
	out := map[string]any{}
	items := strings.Split(state, `{"from":`)
	for k := range qs {
		if !strings.HasPrefix(k, "need_") {
			continue
		}
		var i int
		_, _ = fmt.Sscanf(k, "need_%d", &i)
		p := 0.05
		if strings.Contains(items[i+1], "KEEP") {
			p = 0.95
		}
		out[k] = map[string]any{"type": "noul", "noul": p}
	}
	return out
}

func longChat(h *Hub, id string, turns int) {
	r := &Run{ID: id, Title: "Long", CreatedAt: 1}
	for i := 0; i < turns; i++ {
		word := "noise"
		if i == 1 {
			word = "KEEP the port is 8123"
		}
		r.Messages = append(r.Messages, Message{"role": "user", "text": fmt.Sprintf("question %d", i)},
			Message{"role": "assistant", "text": fmt.Sprintf("answer %d %s\n\n%s", i, word, strings.Repeat(fmt.Sprintf("filler%d ", i), 200))})
	}
	_ = h.chats.save(r)
}

func compactNow(h *Hub, id string) map[string]any {
	return asMap(h.Handle(context.Background(), Request{Method: "POST", Path: "/api/compact", Body: `{"runId":"` + id + `"}`, Caller: Caller{Kind: "owner"}}).JSON)
}

func TestCompactNowKeepsWhatIsNeeded(t *testing.T) {
	s := &scripted{decide: needs}
	h, _, ev := harness(t, s, map[string]any{"decisionModel": "jev"})
	longChat(h, "c1", 8)
	res := compactNow(h, "c1")
	if res["ok"] != true || res["by"] != "decision model" || res["freed"].(int) < 1500 || s.chats != 0 {
		t.Fatalf("%v (chat model asked %d times)", res, s.chats)
	}
	r := h.chats.read("c1")
	if len(r.Messages) != 17 { // all sixteen are still in the file, and the note
		t.Fatalf("messages were lost: %d", len(r.Messages))
	}
	hist := historyOf(r)
	first := str(hist[0]["content"])
	if len(hist) != 5 || !strings.Contains(first, "8123") || strings.Contains(first, "filler4") {
		t.Fatalf("%d: %s", len(hist), first)
	}
	k := strings.Join(ev.kinds(), " ")
	if !strings.Contains(k, "compact") || !strings.Contains(k, "usage") {
		t.Fatal(k)
	}
	if once := compactNow(h, "c1"); once["ok"] != true || once["tail"] != 2 { // pressed again: down to the last exchange, and then there is nothing left
		t.Fatalf("%v", once)
	}
	if again := compactNow(h, "c1"); again["ok"] == true {
		t.Fatalf("nothing new to compact: %v", again)
	}
	// what was carried once is judged again, and not lost, the next time
	r = h.chats.read("c1")
	for i := 0; i < 3; i++ {
		r.Messages = append(r.Messages, Message{"role": "user", "text": "more"}, Message{"role": "assistant", "text": strings.Repeat(fmt.Sprintf("later%d ", i), 200)})
	}
	_ = h.chats.save(r)
	if again := compactNow(h, "c1"); again["ok"] != true || !strings.Contains(carriedOf(h.chats.read("c1")), "8123") {
		t.Fatalf("%v", again)
	}
}

func TestCompactAShortFullChatWithoutADecisionModel(t *testing.T) {
	s := &scripted{chat: func(int, map[string]any) (string, []map[string]any) { return "They asked two things.", nil }}
	h, _, _ := harness(t, s, nil)
	longChat(h, "c2", 2)
	if res := compactNow(h, "c2"); res["ok"] != true || res["by"] != "chat model" {
		t.Fatalf("%v", res)
	}
}

func TestAChatIsCompactedOnItsOwnWhenTheReplyEnds(t *testing.T) {
	for at, want := range map[float64]bool{50: true, 100: false} {
		s := &scripted{decide: func(n int, qs map[string]any, st string) map[string]any { return needs(n, qs, st) },
			chat: func(int, map[string]any) (string, []map[string]any) { return "Done.", nil }}
		h, _, ev := harness(t, s, map[string]any{"decisionModel": "jev", "autoCompactAt": at})
		p, tools := h.carries(h.Settings())
		set := h.Settings()
		set["contextWindow"] = float64((p + tools + 3500) * 10 / 9) // the chat fills about 90% of it, its instructions included
		h.setSettings(set)
		longChat(h, "c3", 9)
		start(h, "c3", "go on")
		ev.waitDone(t)
		if got := carriedOf(h.chats.read("c3")) != ""; got != want {
			t.Fatalf("at %v%%: compacted %v, kinds %v", at, got, ev.kinds())
		}
	}
}

// In the middle of a job: the results that are not needed leave, the request and the last steps stay, and the loop goes on with what was kept.
func TestCompactInARun(t *testing.T) {
	s := &scripted{decide: needs}
	h, _, _ := harness(t, s, map[string]any{"decisionModel": "jev", "contextWindow": 6000.0})
	r := newRun(h, context.Background(), "c4", runExtra{})
	r.settings = h.Settings()
	r.decider, r.model = h.deciderFor(r.settings), h.provided()
	r.messages = []Message{{"role": "system", "content": "sys"}, {"role": "user", "content": "the request"}}
	for i := 0; i < 10; i++ {
		word := "noise"
		if i == 2 {
			word = "KEEP token"
		}
		id := fmt.Sprint("k", i)
		r.messages = append(r.messages, Message{"role": "assistant", "content": nil, "tool_calls": []any{map[string]any{"id": id, "function": map[string]any{"name": "fs_read", "arguments": "{}"}}}},
			Message{"role": "tool", "tool_call_id": id, "content": word + strings.Repeat(fmt.Sprintf(" out%d", i), 500)})
	}
	was := tokensOf(r.messages)
	r.compact()
	if now := tokensOf(r.messages); now > was*2/3 || r.objective() != "the request" {
		t.Fatalf("%d -> %d, request %q", was, now, r.objective())
	}
	if c := str(r.messages[1]["content"]); !strings.Contains(c, "KEEP token") || strings.Contains(c, "out4") || r.messages[3]["role"] == "tool" {
		t.Fatalf("%v", c)
	}
}

func TestPiecesDropWhatIsSaidAgain(t *testing.T) {
	file := strings.Repeat("a line of the file\n", 10)
	ps, again := piecesOf([]pastItem{{"Result of fs_read", file}, {"Zod", "ok"}, {"Result of fs_read", file}})
	if again != 1 || len(ps) != 2 || ps[1].at != 2 {
		t.Fatalf("%d %v", again, ps)
	}
}
