package hub

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The chat model is one interface. The words and the arguments a decision model cannot read are written by it: the person's configured model (an OpenAI-compatible provider),
// a third-party agent's own model (the step API), or a client that listens. The loop never knows which; this is the writer seam of the hub contract (section 3a), one place.

type Message = map[string]any

// ToolDef is a tool as the models are told of it (OpenAI function form).
type ToolDef struct {
	Name        string
	Description string
	Parameters  map[string]any
}

func (t ToolDef) openAI() map[string]any {
	p := t.Parameters
	if p == nil {
		p = map[string]any{"type": "object", "properties": map[string]any{}}
	}
	return map[string]any{"type": "function", "function": map[string]any{"name": t.Name, "description": t.Description, "parameters": p}}
}

type ToolCall struct{ ID, Name, Args string }

// TurnReq is one request to the chat model.
type TurnReq struct {
	Messages []Message
	Tools    []ToolDef
	Force    string // a tool it must call
	Label    string // what the request is for (shown in the timing row)
	Note     func(text, verb string, ok bool)
}

// Sink receives what streams in.
type Sink struct {
	Text  func(string)
	Think func(string)
}

// Turn is what the model answered.
type Turn struct {
	Text    string
	Calls   []ToolCall
	Model   string
	FirstMS int64
	TotalMS int64
}

// ChatModel writes words and tool arguments.
type ChatModel interface {
	// Turn asks for one answer; text and thinking go to sink as they arrive.
	Turn(ctx context.Context, rq TurnReq, sink Sink) (Turn, error)
	// Words is one plain answer for places that only need text back (a summary, llm_write).
	Words(ctx context.Context, kind, system, text string) (string, error)
	// Label is how the reply names its writer (a client's name); "" for the configured model, whose own name is shown.
	Label() string
}

// Owner of tools a caller keeps (step API): its tools are offered like any other.
type ToolOwner interface{ OwnedTools() []ToolDef }

// ── the provider ────────────────────────────────────────────────────────────────────────────────────────────────────────

const (
	firstByte  = 45 * time.Second
	downFor    = 90 * time.Second
	maxWaits   = 4
	maxLineLen = 8 << 20
)

var reTrouble = regexp.MustCompile(`^HTTP (402|429|5\d\d)|did not start answering|connection refused|no such host|EOF`)

// httpModel is a provider that speaks the OpenAI chat protocol. One per hub: it remembers a failure so that a model that has just failed is not asked again for a while.
type httpModel struct {
	fetch    func(*http.Request) (*http.Response, error)
	provider func() Provider
	fallback func() string
	retry    time.Duration
	mu       sync.Mutex
	downTill time.Time
}

type providerErr struct {
	status  int
	msg     string
	holdOff time.Duration
}

func (e *providerErr) Error() string {
	if e.msg != "" {
		return fmt.Sprintf("HTTP %d: %s", e.status, e.msg)
	}
	return fmt.Sprintf("HTTP %d", e.status)
}

func (m *httpModel) Label() string { return "" }

func (m *httpModel) post(ctx context.Context, p Provider, body map[string]any) (*http.Response, error) {
	b, _ := json.Marshal(body)
	cctx, cancel := context.WithCancel(ctx)
	late := false
	timer := time.AfterFunc(firstByte, func() { late = true; cancel() })
	req, _ := http.NewRequestWithContext(cctx, http.MethodPost, p.Base+"/chat/completions", bytes.NewReader(b))
	req.Header.Set("content-type", "application/json")
	req.Header.Set("x-title", "Zod")
	if p.Key != "" {
		req.Header.Set("authorization", "Bearer "+p.Key)
	}
	res, err := m.fetch(req)
	timer.Stop()
	if err != nil {
		cancel()
		if late {
			return nil, fmt.Errorf("the provider did not start answering within %d seconds", int(firstByte.Seconds()))
		}
		return nil, err
	}
	res.Body = &cancelBody{res.Body, cancel}
	return res, nil
}

type cancelBody struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (c *cancelBody) Close() error { c.cancel(); return c.ReadCloser.Close() }

func (m *httpModel) wait(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}

// attempt is one request to one model: a busy provider (429, 503) is waited out up to four times, a model that takes no tools is asked again without them.
func (m *httpModel) attempt(ctx context.Context, p Provider, rq TurnReq) (*http.Response, error) {
	build := func(withTools bool) map[string]any {
		b := map[string]any{"model": p.Model, "stream": true, "messages": rq.Messages}
		if withTools && len(rq.Tools) > 0 {
			ts := make([]any, len(rq.Tools))
			for i, t := range rq.Tools {
				ts[i] = t.openAI()
			}
			b["tools"] = ts
			if rq.Force != "" {
				b["tool_choice"] = map[string]any{"type": "function", "function": map[string]any{"name": rq.Force}}
			}
		}
		return b
	}
	post := func(withTools bool) (*http.Response, error) {
		res, err := m.post(ctx, p, build(withTools))
		for n := 0; err == nil && (res.StatusCode == 429 || res.StatusCode == 503) && n < maxWaits; n++ {
			told, _ := strconv.Atoi(res.Header.Get("Retry-After"))
			res.Body.Close()
			w := min(time.Duration(told)*time.Second, 10*time.Second)
			if told <= 0 {
				w = min(m.retry<<n, 10*time.Second)
			}
			if n == 0 && rq.Note != nil {
				rq.Note(fmt.Sprintf("The provider is busy (%d): waiting and trying again, up to four times", res.StatusCode), "Waiting", false)
			}
			if !m.wait(ctx, w) {
				return nil, ctx.Err()
			}
			res, err = m.post(ctx, p, build(withTools))
		}
		return res, err
	}
	res, err := post(true)
	if err != nil {
		return nil, err
	}
	if res.StatusCode >= 300 && len(rq.Tools) > 0 && (res.StatusCode == 400 || res.StatusCode == 422) {
		res.Body.Close()
		if res, err = post(false); err != nil { // this model does not take tools: it answers without them
			return nil, err
		}
	}
	if res.StatusCode >= 300 {
		defer res.Body.Close()
		var j struct{ Error struct{ Message string } }
		_ = json.NewDecoder(io.LimitReader(res.Body, 1<<16)).Decode(&j)
		told, _ := strconv.Atoi(res.Header.Get("Retry-After"))
		return nil, &providerErr{res.StatusCode, j.Error.Message, time.Duration(told) * time.Second}
	}
	return res, nil
}

func holdFor(e error) time.Duration {
	var pe *providerErr
	if errors.As(e, &pe) {
		switch {
		case pe.holdOff > 0:
			return min(max(pe.holdOff, 15*time.Second), 2*time.Minute)
		case pe.status == 429:
			return 45 * time.Second
		case pe.status == 402:
			return 30 * time.Minute
		}
	}
	return downFor
}

// ask is the model, unless it failed a moment ago; then the fallback model of Settings, or (with none) an answer at once instead of another long wait.
func (m *httpModel) ask(ctx context.Context, rq TurnReq) (*http.Response, string, error) {
	p := m.provider()
	fb := strings.TrimSpace(m.fallback())
	spare := fb != "" && fb != p.Model
	m.mu.Lock()
	down := m.downTill
	m.mu.Unlock()
	if time.Now().Before(down) && !spare {
		return nil, "", fmt.Errorf("the chat model is not answering right now (it failed a moment ago): %s until it is tried again", time.Until(down).Round(time.Second))
	}
	if !time.Now().Before(down) {
		res, err := m.attempt(ctx, p, rq)
		if err == nil {
			m.mu.Lock()
			m.downTill = time.Time{}
			m.mu.Unlock()
			return res, p.Model, nil
		}
		if !reTrouble.MatchString(err.Error()) || ctx.Err() != nil {
			return nil, "", err
		}
		m.mu.Lock()
		m.downTill = time.Now().Add(holdFor(err))
		m.mu.Unlock()
		if !spare {
			return nil, "", err
		}
	}
	if rq.Note != nil {
		rq.Note(p.Model+" is not answering: using "+fb+" for now", "Fallback", false)
	}
	p.Model = fb
	res, err := m.attempt(ctx, p, rq)
	return res, fb, err
}

func (m *httpModel) Turn(ctx context.Context, rq TurnReq, sink Sink) (Turn, error) {
	t0 := time.Now()
	res, _, err := m.ask(ctx, rq)
	if err != nil {
		return Turn{}, err
	}
	defer res.Body.Close()
	first := time.Since(t0).Milliseconds()
	turn, err := readStream(res.Body, sink)
	turn.FirstMS, turn.TotalMS = first, time.Since(t0).Milliseconds()
	return turn, err
}

func (m *httpModel) Words(ctx context.Context, kind, system, text string) (string, error) {
	p := m.provider()
	if !p.Ready {
		return "", errors.New("no model is linked: " + p.Reason)
	}
	res, err := m.post(ctx, p, map[string]any{"model": p.Model, "stream": false, "messages": []Message{{"role": "system", "content": system}, {"role": "user", "content": text}}})
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	if res.StatusCode >= 300 {
		return "", &providerErr{status: res.StatusCode}
	}
	var j struct {
		Choices []struct{ Message struct{ Content any } }
	}
	if json.NewDecoder(res.Body).Decode(&j) != nil || len(j.Choices) == 0 {
		return "", nil
	}
	return str(j.Choices[0].Message.Content), nil
}

// ── reading a streamed completion ───────────────────────────────────────────────────────────────────────────────────────

// readStream reads server-sent events of a chat completion: text and thinking go to the sink as they arrive; the pieces of a tool call (its name, then its arguments, a bit at a
// time) are put together by their place. A server that ignores stream:true and answers with one JSON body is read as if it had streamed.
func readStream(r io.Reader, sink Sink) (Turn, error) {
	var t Turn
	var calls []*ToolCall
	var raw strings.Builder
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), maxLineLen)
	text := func(s string) {
		t.Text += s
		if sink.Text != nil {
			sink.Text(s)
		}
	}
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		if !strings.HasPrefix(line, "data:") {
			if !strings.HasPrefix(line, ":") && raw.Len() < 4<<20 {
				raw.WriteString(line + "\n")
			}
			continue
		}
		data := strings.TrimSpace(line[5:])
		if data == "" || data == "[DONE]" {
			continue
		}
		var j struct {
			Model   string `json:"model"`
			Error   any    `json:"error"`
			Choices []struct {
				Delta struct {
					Content          string `json:"content"`
					Reasoning        string `json:"reasoning"`
					ReasoningContent string `json:"reasoning_content"`
					ToolCalls        []struct {
						Index    *int   `json:"index"`
						ID       string `json:"id"`
						Function struct{ Name, Arguments string }
					} `json:"tool_calls"`
				}
			}
		}
		if json.Unmarshal([]byte(data), &j) != nil {
			continue
		}
		if j.Error != nil {
			if m := asMap(j.Error); m != nil {
				return t, errors.New(str(m["message"]))
			}
			return t, errors.New(str(j.Error))
		}
		if j.Model != "" {
			t.Model = j.Model
		}
		if len(j.Choices) == 0 {
			continue
		}
		d := j.Choices[0].Delta
		if th := orDefault(d.Reasoning, d.ReasoningContent); th != "" && sink.Think != nil {
			sink.Think(th)
		}
		if d.Content != "" {
			text(d.Content)
		}
		for _, tc := range d.ToolCalls {
			i := 0
			if tc.Index != nil {
				i = *tc.Index
			}
			for len(calls) <= i {
				calls = append(calls, &ToolCall{})
			}
			c := calls[i]
			if tc.ID != "" {
				c.ID = tc.ID
			}
			c.Name += tc.Function.Name
			c.Args += tc.Function.Arguments
		}
	}
	if err := sc.Err(); err != nil {
		return t, err
	}
	for _, c := range calls {
		if c != nil && c.Name != "" {
			t.Calls = append(t.Calls, *c)
		}
	}
	if t.Text == "" && len(t.Calls) == 0 {
		plainReply(raw.String(), &t, text)
	}
	return t, nil
}

func plainReply(raw string, t *Turn, text func(string)) {
	var j struct {
		Model   string
		Error   any
		Choices []struct {
			Message struct {
				Content   any
				ToolCalls []struct {
					ID       string
					Function struct{ Name, Arguments string }
				} `json:"tool_calls"`
			}
		}
	}
	if json.Unmarshal([]byte(raw), &j) != nil || j.Error != nil || len(j.Choices) == 0 {
		return
	}
	if j.Model != "" {
		t.Model = j.Model
	}
	m := j.Choices[0].Message
	if s, ok := m.Content.(string); ok && s != "" {
		text(s)
	}
	for _, tc := range m.ToolCalls {
		t.Calls = append(t.Calls, ToolCall{tc.ID, tc.Function.Name, tc.Function.Arguments})
	}
}

// ── a model that writes tool calls as text ──────────────────────────────────────────────────────────────────────────────

var (
	reToolTag = regexp.MustCompile(`(?i)</?(tool_call|tool_calls|function_call|function_calls|tool_response|tool_use|tool_result)\b`)
	openers   = []string{"<tool_call", "<tool_calls", "<function_call", "<function_calls", "<tool_response", "<tool_use", "<tool_result", "</tool_call", "</function_call"}
)

// cleaner cuts a reply at the first tool-call tag (it is not an answer and is not shown); letters that might be the start of one are held back until they are known not to be.
type cleaner struct {
	held string
	cut  bool
}

func (c *cleaner) push(chunk string) string {
	if c.cut {
		return ""
	}
	text := c.held + chunk
	if loc := reToolTag.FindStringIndex(text); loc != nil {
		c.cut, c.held = true, ""
		return text[:loc[0]]
	}
	if i := strings.LastIndex(text, "<"); i >= 0 {
		tail := strings.ToLower(text[i:])
		for _, o := range openers {
			if strings.HasPrefix(o, tail) && len(tail) < len(o) {
				c.held = text[i:]
				return text[:i]
			}
		}
	}
	c.held = ""
	return text
}

func (c *cleaner) flush() string {
	rest := c.held
	if c.cut {
		rest = ""
	}
	c.held = ""
	return rest
}
