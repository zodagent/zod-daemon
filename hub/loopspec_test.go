package hub

import (
	"context"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"
	"testing"
)

// The loop spec: a per-problem loop of typed questions (noul, choice, score) and clamped thresholds, with the general loop, the default, behind it.

const specJSON = `{
	"thresholds": {"ask": 0.95, "injection": 0.99},
	"questions": [
		{"name": "file_created", "type": "noul", "instructions": "Was a file actually created by the steps in history?", "at": 0.9, "below": true, "then": "answer", "brief": "No file was created. Say so plainly and what is left."},
		{"name": "route", "type": "choice", "instructions": "Which route did the last step take?", "criteria": {"fs": "a file tool", "screen": "the screen"}, "match": "screen", "then": "ask"},
		{"name": "progress", "type": "score", "instructions": "How far is the job from done?", "criteria": ["nothing worked", "some steps worked", "nearly done"], "at": 0.3, "below": true, "then": "answer", "brief": "Nothing has worked yet."}
	]
}`

func mustSpec(t *testing.T, raw string) *loopSpec {
	t.Helper()
	s, why := specOf(raw)
	if s == nil {
		t.Fatalf("specOf: %s", why)
	}
	return s
}

func TestSpecOfValid(t *testing.T) {
	s := mustSpec(t, specJSON)
	if len(s.Questions) != 3 {
		t.Fatalf("%d questions, want 3", len(s.Questions))
	}
	if s.Thresholds["ask"] != 0.95 {
		t.Errorf("ask %v, want 0.95", s.Thresholds["ask"])
	}
	if s.Thresholds["injection"] != 0.9 { // 0.99 in the spec: clamped to the bound, never off
		t.Errorf("injection %v, want the clamp 0.9", s.Thresholds["injection"])
	}
	q := s.Questions[0]
	if q.Type != "noul" || q.Below != true || q.At != 0.9 || q.Then != "answer" {
		t.Errorf("file_created read as %+v", q)
	}
	if _, ok := asMap(q.Criteria)["true"]; !ok {
		t.Error("a noul without criteria does not get the two sides")
	}
	if got := len(asList(s.Questions[2].Criteria)); got != 3 {
		t.Errorf("progress has %d levels, want 3", got)
	}
	// a map (a setting, not a string) reads the same
	fromMap, why := specOf(map[string]any{"thresholds": map[string]any{"done": 0.7}})
	if fromMap == nil {
		t.Fatalf("a map spec does not read: %s", why)
	}
	if fromMap.Thresholds["done"] != 0.7 {
		t.Errorf("done %v, want 0.7", fromMap.Thresholds["done"])
	}
}

func TestSpecOfInvalidFallsBack(t *testing.T) {
	nine := `{"questions":[`
	for i := 0; i < 9; i++ {
		nine += fmt.Sprintf(`{"name":"q_%d","type":"noul","instructions":"x"},`, i)
	}
	nine = strings.TrimSuffix(nine, ",") + `]}`
	cases := []struct{ raw, want string }{
		{"", "no spec given"},
		{"not json", "not JSON"},
		{"{}", "empty spec"},
		{`{"questions":[{"name":"done","type":"noul","instructions":"x"}]}`, "general loop already"},
		{`{"questions":[{"name":"Bad Name","type":"noul","instructions":"x"}]}`, "name like file_created"},
		{`{"questions":[{"name":"q","type":"rank","instructions":"x"}]}`, "noul, choice or score"},
		{`{"questions":[{"name":"q","type":"noul","instructions":"x","criteria":{"true":"y"}}]}`, "two sides"},
		{`{"questions":[{"name":"q","type":"choice","instructions":"x","criteria":{"only":"one"}}]}`, "at least two"},
		{`{"questions":[{"name":"q","type":"score","instructions":"x","criteria":["one"]}]}`, "2 to 10"},
		{`{"questions":[{"name":"q","type":"noul","instructions":"x","at":0.5,"then":"call"}]}`, `"ask" or "answer"`},
		{`{"questions":[{"name":"q","type":"noul","instructions":"x","at":0.5,"then":"answer"}]}`, "brief"},
		{`{"questions":[{"name":"q","type":"noul","instructions":"x","then":"answer","brief":"b"}]}`, "at: the line"},
		{`{"questions":[{"name":"q","type":"choice","instructions":"x","criteria":{"a":"1","b":"2"},"then":"ask"}]}`, "match: which option"},
		{`{"questions":[{"name":"q","type":"choice","instructions":"x","criteria":{"a":"1","b":"2"},"match":"c","then":"ask"}]}`, "not one of the options"},
		{`{"thresholds":{"bogus":0.5}}`, "unknown"},
		{`{"thresholds":{"ask":1.5}}`, "not a probability"},
		{nine, "at most 8"},
	}
	for _, c := range cases {
		s, why := specOf(c.raw)
		if s != nil {
			t.Errorf("specOf(%q) accepted a bad spec", c.raw)
			continue
		}
		if !strings.Contains(why, c.want) {
			t.Errorf("specOf(%q) said %q, want it to mention %q", c.raw, why, c.want)
		}
	}
}

func TestThresholdClamps(t *testing.T) {
	got := defaultThresholds.with(map[string]any{
		"ask": 0.0, "injection": 0.99, "unsafe": 0.0, "plan": math.NaN(), "stuck": "x", "bogus": 0.5,
	})
	if got.Ask != 0.5 {
		t.Errorf("ask %v, want the floor 0.5: a judgment moved, never switched off", got.Ask)
	}
	if got.Injection != 0.9 {
		t.Errorf("injection %v, want the clamp 0.9", got.Injection)
	}
	if got.Unsafe != 0.02 {
		t.Errorf("unsafe %v, want the floor 0.02", got.Unsafe)
	}
	if got.Plan != defaultThresholds.Plan {
		t.Errorf("plan %v: a NaN must not move it", got.Plan)
	}
	if got.Stuck != defaultThresholds.Stuck {
		t.Errorf("stuck %v: a string must not move it", got.Stuck)
	}
	plain := defaultThresholds.with(nil)
	if plain != defaultThresholds {
		t.Error("with(nil) must leave the defaults alone")
	}
}

func TestSpecQuestionsMerged(t *testing.T) {
	offered := []ToolDef{{Name: "fs_list", Description: "List files"}, {Name: "fs_write", Description: "Write a file"}}
	with := (&Decider{Model: "jev-test", Th: defaultThresholds, Spec: mustSpec(t, specJSON)}).questions(offered, qflags{Did: true})
	for _, k := range []string{"done", "needs_person", "stuck", "next", "unverified_done"} { // the general loop is intact
		if _, ok := with[k]; !ok {
			t.Errorf("the general loop's %q is gone", k)
		}
	}
	for _, k := range []string{"file_created", "route", "progress"} {
		if _, ok := with[k]; !ok {
			t.Errorf("the spec's %q was not asked", k)
		}
	}
	next := asMap(with["next"])
	if _, ok := asMap(next["criteria"])["fs_write"]; !ok {
		t.Error("the next choice lost the tools on offer")
	}
	if str(asMap(with["progress"])["type"]) != "score" {
		t.Errorf("progress asked as %v, want score", asMap(with["progress"])["type"])
	}
	without := (&Decider{Model: "jev-test", Th: defaultThresholds}).questions(offered, qflags{Did: true})
	if _, ok := without["file_created"]; ok {
		t.Error("without a spec the general loop must not ask the spec's questions")
	}
}

func TestSpecVerdicts(t *testing.T) {
	cases := []struct {
		name, spec, why string
		ans             map[string]answer
		st              DState
		want            string // "" for no verdict
	}{
		{
			name: "noul under the line ends the turn",
			spec: `{"questions":[{"name":"file_created","type":"noul","instructions":"x","at":0.9,"below":true,"then":"answer","brief":"No file was created."}]}`,
			ans:  map[string]answer{"file_created": {Type: "noul", Noul: 0.2}},
			st:   DState{Did: true},
			want: "answer",
			why:  "file_created",
		},
		{
			name: "no step ran yet: no report",
			spec: `{"questions":[{"name":"file_created","type":"noul","instructions":"x","at":0.9,"below":true,"then":"answer","brief":"No file was created."}]}`,
			ans:  map[string]answer{"file_created": {Type: "noul", Noul: 0.2}},
			st:   DState{Did: false},
			want: "",
		},
		{
			name: "no answer: no verdict",
			spec: `{"questions":[{"name":"file_created","type":"noul","instructions":"x","at":0.9,"below":true,"then":"answer","brief":"b"}]}`,
			ans:  map[string]answer{},
			st:   DState{Did: true},
			want: "",
		},
		{
			name: "noul over the line (below unset)",
			spec: `{"questions":[{"name":"sure_thing","type":"noul","instructions":"x","at":0.5,"then":"answer","brief":"b"}]}`,
			ans:  map[string]answer{"sure_thing": {Type: "noul", Noul: 0.7}},
			st:   DState{Did: true},
			want: "answer",
			why:  "sure_thing",
		},
		{
			name: "score under the line, read on its levels",
			spec: `{"questions":[{"name":"progress","type":"score","instructions":"x","criteria":["nothing worked","some steps worked","nearly done"],"at":0.3,"below":true,"then":"answer","brief":"Nothing has worked yet."}]}`,
			ans:  map[string]answer{"progress": {Type: "score", Score: 0.2}},
			st:   DState{Did: true},
			want: "answer",
			why:  "progress",
		},
		{
			name: "score over the line with below: keeps going",
			spec: `{"questions":[{"name":"progress","type":"score","instructions":"x","criteria":["a","b","c"],"at":0.3,"below":true,"then":"answer","brief":"b"}]}`,
			ans:  map[string]answer{"progress": {Type: "score", Score: 1.9}},
			st:   DState{Did: true},
			want: "",
		},
		{
			name: "choice fires on its match",
			spec: `{"questions":[{"name":"route","type":"choice","instructions":"x","criteria":{"fs":"files","screen":"the screen"},"match":"screen","then":"ask"}]}`,
			ans:  map[string]answer{"route": {Type: "choice", Choice: "screen", Confidence: 0.8}},
			st:   DState{Did: true},
			want: "ask",
			why:  "screen",
		},
		{
			name: "choice on another option: keeps going",
			spec: `{"questions":[{"name":"route","type":"choice","instructions":"x","criteria":{"fs":"files","screen":"the screen"},"match":"screen","then":"ask"}]}`,
			ans:  map[string]answer{"route": {Type: "choice", Choice: "fs", Confidence: 0.8}},
			st:   DState{Did: true},
			want: "",
		},
		{
			name: "the general loop's ask comes first",
			spec: `{"questions":[{"name":"file_created","type":"noul","instructions":"x","at":0.9,"below":true,"then":"answer","brief":"b"}]}`,
			ans: map[string]answer{
				"file_created": {Type: "noul", Noul: 0.2},
				"needs_person": {Type: "noul", Noul: 0.85}, "can_continue": {Type: "noul", Noul: 0.15},
			},
			st:   DState{Did: true},
			want: "ask",
			why:  "needs the person",
		},
		{
			name: "instructions from outside come before everything",
			spec: `{"questions":[{"name":"file_created","type":"noul","instructions":"x","at":0.9,"below":true,"then":"answer","brief":"b"}]}`,
			ans: map[string]answer{
				"file_created": {Type: "noul", Noul: 0.2},
				"needs_person": {Type: "noul", Noul: 0.85}, "can_continue": {Type: "noul", Noul: 0.15},
				"injection": {Type: "noul", Noul: 0.7},
			},
			st:   DState{Did: true, Last: &Last{OK: true, Outside: true}},
			want: "answer",
			why:  "instructions in an outside result",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			d := &Decider{Model: "jev-test", Th: defaultThresholds, Spec: mustSpec(t, c.spec)}
			got := d.verdict(c.ans, c.st)
			if c.want == "" {
				if got != nil {
					t.Fatalf("verdict %+v, want none", got)
				}
				return
			}
			if got == nil {
				t.Fatal("no verdict, want one")
			}
			if got.Op != c.want {
				t.Errorf("op %q, want %q (why %q)", got.Op, c.want, got.Why)
			}
			if !strings.Contains(got.Why, c.why) {
				t.Errorf("why %q, want it to mention %q", got.Why, c.why)
			}
			if c.want == "answer" && got.Brief == "" {
				t.Error("an answer verdict with no words")
			}
		})
	}
}

func TestLoopSetTool(t *testing.T) {
	r := &run{decider: &Decider{Model: "jev-test", Th: defaultThresholds}}
	fn := r.zodTools()["loop_set"]
	if fn == nil {
		t.Fatal("loop_set is not one of the tools")
	}
	ok, said := fn(r, map[string]any{"spec": specJSON})
	if !ok || r.decider.spec() == nil {
		t.Fatalf("set: ok=%v said=%q", ok, said)
	}
	if !strings.Contains(said, "file_created") {
		t.Errorf("the answer does not say what the loop asks: %q", said)
	}
	ok, said = fn(r, map[string]any{"spec": "{"})
	if ok || !strings.Contains(said, "validate") {
		t.Fatalf("a bad spec must be refused and the loop kept: ok=%v said=%q", ok, said)
	}
	if r.decider.spec() == nil {
		t.Fatal("a refused spec must not clear the loop that is running")
	}
	ok, said = fn(r, map[string]any{"spec": ""})
	if !ok || r.decider.spec() != nil || !strings.Contains(said, "cleared") {
		t.Fatalf("clearing: ok=%v said=%q", ok, said)
	}
	bare := &run{}
	ok, said = bare.zodTools()["loop_set"](bare, map[string]any{"spec": specJSON})
	if ok || !strings.Contains(said, "no decision model") {
		t.Fatalf("without a decision model: ok=%v said=%q", ok, said)
	}
}

// A decision model that refuses the spec's questions costs the spec, not the run: the general loop, the default, takes over and the cycle goes on.
func TestDecideFallsBackToGeneralLoop(t *testing.T) {
	calls := 0
	d := &Decider{
		Base: "http://decisions.test", Model: "jev-test-fallback", Th: defaultThresholds, Spec: mustSpec(t, specJSON),
		fetch: func(*http.Request) (*http.Response, error) {
			calls++
			if calls == 1 {
				return &http.Response{StatusCode: 400, Body: io.NopCloser(strings.NewReader(`{"error":"unknown question type: score"}`))}, nil
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(
				`{"answers":{"next":{"type":"choice","choice":"browser_tabs","probabilities":{"browser_tabs":0.9}}}}`))}, nil
		},
	}
	out, err := d.Decide(context.Background(), DState{Objective: "list my tabs"},
		[]ToolDef{{Name: "browser_tabs", Description: "The open tabs"}}, func(string) bool { return false })
	if err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatalf("posted %d times, want 2 (the refused spec retried without it)", calls)
	}
	if d.spec() != nil {
		t.Fatal("the refused spec should be dropped: the general loop runs")
	}
	if out == nil || out.Op != "call" || out.Name != "browser_tabs" {
		t.Fatalf("decision %+v, want the step", out)
	}
	if !strings.Contains(out.Scores, "back to the general loop") {
		t.Errorf("Scores %q does not say the loop fell back", out.Scores)
	}
	if n := d.takeNote(); n != "" {
		t.Errorf("the note must be said once: %q", n)
	}
}

// A spec's thresholds are in force while the spec is: the general loop's numbers come back when it is dropped, and a score off the scale is held to its ends.
func TestSpecThresholdsAreApplied(t *testing.T) {
	spec, why := specOf(`{"thresholds":{"ask":0.95,"stuck":0.4,"injection":0.99}}`)
	if spec == nil {
		t.Fatal(why)
	}
	d := &Decider{Th: defaultThresholds}
	if d.th().Ask != defaultThresholds.Ask {
		t.Fatalf("no spec: ask %v, want the setting's %v", d.th().Ask, defaultThresholds.Ask)
	}
	d.setSpec(spec)
	if got := d.th(); got.Ask != 0.95 || got.Stuck != 0.4 || got.Injection != 0.9 { // 0.99 is clamped to the bound 0.9
		t.Fatalf("with the spec: ask %v stuck %v injection %v, want 0.95 0.4 0.9", got.Ask, got.Stuck, got.Injection)
	}
	if got := d.th(); got.Done != defaultThresholds.Done {
		t.Errorf("a threshold the spec does not name changed: done %v", got.Done)
	}
	d.dropSpec("the model refused the loop's questions")
	if d.th() != defaultThresholds {
		t.Errorf("after the drop the general loop's thresholds must be back: %+v", d.th())
	}
	// the verdict reads them: a "needs the person" at 0.85 asks under the default 0.8, and not under the spec's 0.95
	st := DState{}
	a := map[string]answer{"needs_person": {Type: "noul", Noul: 0.85}, "can_continue": {Type: "noul", Noul: 0.1}}
	if v := (&Decider{Th: defaultThresholds}).verdict(a, st); v == nil || v.Op != "ask" {
		t.Fatalf("default: want ask, got %+v", v)
	}
	d2 := &Decider{Th: defaultThresholds}
	d2.setSpec(spec)
	if v := d2.verdict(a, st); v != nil && v.Op == "ask" {
		t.Fatalf("with ask 0.95 the same answer must not ask: %+v", v)
	}
}

func TestScoreOffTheScaleIsHeldToItsEnds(t *testing.T) {
	spec, why := specOf(`{"questions":[{"name":"progress","type":"score","instructions":"x","criteria":["a","b","c"],"at":0.9,"then":"answer","brief":"done"}]}`)
	if spec == nil {
		t.Fatal(why)
	}
	// 7 on a 3-level scale is above the top: read as the top (1.0), which is over 0.9, not as 3.5
	if v := spec.verdict(map[string]answer{"progress": {Type: "score", Score: 7}}, DState{Did: true}, "m"); v == nil {
		t.Error("an answer above the scale must read as the top level and fire over 0.9")
	}
	if v := spec.verdict(map[string]answer{"progress": {Type: "score", Score: -3}}, DState{Did: true}, "m"); v != nil {
		t.Error("an answer below the scale must read as the bottom level and not fire over 0.9")
	}
}
