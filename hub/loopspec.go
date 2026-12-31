package hub

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strings"
)

// A loop spec is how the decision loop of one problem may differ from the general one. It is data — written by the person, or by the chat model in a
// consultation — with the Decisions API's three primitives as its questions: noul (does this hold), choice (which of these), score (where on an ordered
// scale). The decision model still answers every question in it and still chooses every step: a spec may move thresholds and add questions, and a question
// with "then" ends the turn with words (ask or answer), but no part of a spec ever picks a tool, and the judgments that keep the run safe (instructions
// from outside, needs the person) and the gate are not the spec's to switch off.
//
// nil is the general loop: the default. It runs when there is no spec, when a spec does not validate, and when the decision model refuses a spec's
// questions — a run falls back to it instead of breaking.

const maxSpecQ = 8 // a spec's questions are asked every cycle: this keeps the request small

type loopSpec struct {
	Questions  []specQuestion     `json:"questions,omitempty"`
	Thresholds map[string]float64 `json:"thresholds,omitempty"`
}

// specQuestion is one question of a spec, in the words of the Decisions API. Criteria follows the primitive: the two sides (noul), the options (choice) or
// the ordered levels low to high (score). A question with Then set is also a verdict: it fires when the answer crosses At (Below fires under the line
// instead of over it), or, for a choice, when it is Match, and the turn ends with Brief.
type specQuestion struct {
	Name         string  `json:"name"`
	Type         string  `json:"type"` // noul, choice or score
	Instructions string  `json:"instructions"`
	Criteria     any     `json:"criteria,omitempty"`
	At           float64 `json:"at,omitempty"`
	Below        bool    `json:"below,omitempty"`
	Match        string  `json:"match,omitempty"`
	Then         string  `json:"then,omitempty"` // "ask" or "answer": what a firing question ends the turn with
	Brief        string  `json:"brief,omitempty"`
}

var reSpecName = regexp.MustCompile(`^[a-z][a-z0-9_]{0,30}$`)

// reservedQuestions are the questions the general loop and the gate ask: a spec may add questions, never replace or switch off these.
func reservedQuestions() map[string]bool {
	out := map[string]bool{"next": true, "safe": true, "risk": true, "on_task": true, "text": true, "goal_met": true}
	for k := range theTexts().Questions {
		out[k] = true
	}
	return out
}

// specOf reads a loop spec out of a setting or a tool's argument. Anything that does not validate is nil, with the reason: the general loop, the default,
// runs instead.
func specOf(v any) (*loopSpec, string) {
	var s loopSpec
	switch t := v.(type) {
	case string:
		if strings.TrimSpace(t) == "" {
			return nil, "no spec given"
		}
		if err := json.Unmarshal([]byte(t), &s); err != nil {
			return nil, "not JSON: " + clip(err.Error(), 120)
		}
	case map[string]any:
		b, err := json.Marshal(t)
		if err != nil {
			return nil, "not a loop spec"
		}
		if err := json.Unmarshal(b, &s); err != nil {
			return nil, "not a loop spec: " + clip(err.Error(), 120)
		}
	default:
		return nil, "not a loop spec"
	}
	return s.checked()
}

// checked is the spec cleaned and within bounds, or nil with the reason it is not usable.
func (s loopSpec) checked() (*loopSpec, string) {
	if len(s.Questions) == 0 && len(s.Thresholds) == 0 {
		return nil, "an empty spec: the general loop already runs"
	}
	if len(s.Questions) > maxSpecQ {
		return nil, fmt.Sprintf("%d questions: at most %d in one loop", len(s.Questions), maxSpecQ)
	}
	reserved := reservedQuestions()
	for i := range s.Questions {
		q := &s.Questions[i]
		if !reSpecName.MatchString(q.Name) {
			return nil, fmt.Sprintf("a question needs a name like file_created, not %q", clip(q.Name, 40))
		}
		if reserved[q.Name] {
			return nil, fmt.Sprintf("%q is asked by the general loop already", q.Name)
		}
		q.Instructions = strings.TrimSpace(q.Instructions)
		if q.Instructions == "" {
			return nil, q.Name + ": no instructions"
		}
		q.Instructions = clip(q.Instructions, 600)
		if why := q.checkCriteria(); why != "" {
			return nil, q.Name + ": " + why
		}
		if why := q.checkFires(); why != "" {
			return nil, q.Name + ": " + why
		}
	}
	for k, v := range s.Thresholds {
		bounds, ok := thBounds[k]
		if !ok {
			return nil, "threshold " + clip(k, 30) + ": unknown"
		}
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > 1 {
			return nil, "threshold " + k + ": not a probability"
		}
		s.Thresholds[k] = math.Max(bounds[0], math.Min(bounds[1], v)) // a moved judgment, never one switched off
	}
	return &s, ""
}

// checkCriteria is what the primitive needs: the two sides, at least two options, or 2 to 10 ordered levels. The values are cleaned here (clipped).
func (q *specQuestion) checkCriteria() string {
	switch q.Type {
	case "noul":
		if q.Criteria == nil {
			q.Criteria = map[string]any{"true": "Yes.", "false": "No."}
			return ""
		}
		m := asMap(q.Criteria)
		if _, ok := m["true"]; !ok {
			return `criteria: the two sides, "true" and "false"`
		}
		if _, ok := m["false"]; !ok {
			return `criteria: the two sides, "true" and "false"`
		}
		clean := map[string]any{}
		for k, v := range m {
			clean[k] = clip(str(v), 160)
		}
		q.Criteria = clean
	case "choice":
		m := asMap(q.Criteria)
		if len(m) < 2 {
			return "criteria: at least two options"
		}
		if len(m) > 20 {
			return "criteria: at most 20 options"
		}
		clean := map[string]any{}
		for k, v := range m {
			clean[clip(k, 60)] = clip(str(v), 160)
		}
		q.Criteria = clean
	case "score":
		l := asList(q.Criteria)
		if len(l) < 2 || len(l) > 10 {
			return "criteria: 2 to 10 levels, low to high"
		}
		clean := make([]any, 0, len(l))
		for _, v := range l {
			clean = append(clean, clip(str(v), 160))
		}
		q.Criteria = clean
	default:
		return "type: noul, choice or score"
	}
	return ""
}

// checkFires is what a verdict needs: the line it fires on (noul and score), or the option it fires on (choice), the words it ends with, and nothing set
// when it is only a question.
func (q *specQuestion) checkFires() string {
	switch q.Then {
	case "":
		if q.At != 0 || q.Below || q.Match != "" || q.Brief != "" {
			return `then: a firing question says what it ends the turn with ("ask" or "answer")`
		}
		return ""
	case "ask", "answer":
	default:
		return `then: "ask" or "answer"`
	}
	switch q.Type {
	case "choice":
		if q.Match == "" {
			return "match: which option fires"
		}
		if !contains(q.options(), q.Match) {
			return "match: not one of the options"
		}
		if q.At != 0 {
			return "at: a choice fires on its match, not on a number"
		}
	default: // noul, score
		if q.Match != "" {
			return "match: only a choice fires on an option"
		}
		if q.At <= 0 || q.At > 1 {
			return "at: the line to fire on, above 0 and at most 1"
		}
	}
	if q.Then == "answer" && strings.TrimSpace(q.Brief) == "" {
		return "brief: the words to end with"
	}
	q.Brief = clip(strings.TrimSpace(q.Brief), 400)
	return ""
}

func (q *specQuestion) options() []string {
	var out []string
	for k := range asMap(q.Criteria) {
		out = append(out, k)
	}
	return out
}

// ask is the spec's questions as the Decisions API takes them; nil for the general loop.
func (s *loopSpec) ask() map[string]any {
	if s == nil {
		return nil
	}
	out := map[string]any{}
	for _, q := range s.Questions {
		body := map[string]any{"type": q.Type, "instructions": q.Instructions}
		if q.Criteria != nil {
			body["criteria"] = q.Criteria
		}
		out[q.Name] = body
	}
	return out
}

// verdict is a firing question of the spec: the turn ends with words (ask or answer), never with a step — the decision model's own "next" keeps choosing
// those. A question the model did not answer never fires (no answer is no verdict, never a guess), and an answer verdict needs a step to have run first,
// like the general loop's own "done": a report needs something to report.
func (s *loopSpec) verdict(a map[string]answer, st DState, model string) *Decision {
	if s == nil {
		return nil
	}
	for _, q := range s.Questions {
		if q.Then == "" {
			continue
		}
		if q.Then == "answer" && !st.Did {
			continue
		}
		ans, ok := a[q.Name]
		if !ok {
			continue
		}
		switch q.Type {
		case "noul":
			if ans.Type != "noul" || !crosses(ans.Noul, q.At, q.Below) {
				continue
			}
			return q.fires(why(model, q.Name, ans.Noul))
		case "score":
			if ans.Type != "score" {
				continue
			}
			top := float64(len(asList(q.Criteria)) - 1)
			if top < 1 {
				continue
			}
			pos := math.Max(0, math.Min(1, ans.Score/top)) // every scale reads 0 to 1 here, so At means the same on all of them; an answer off the scale is held to its ends
			if !crosses(pos, q.At, q.Below) {
				continue
			}
			return q.fires(why(model, q.Name, pos))
		case "choice":
			if ans.Type != "choice" || ans.Choice != q.Match {
				continue
			}
			return q.fires(model + ": " + q.Name + " " + q.Match + " " + pct(ans.Confidence))
		}
	}
	return nil
}

// crosses is which side of the line the answer is on: Below fires under At, otherwise over it.
func crosses(p, at float64, below bool) bool {
	if below {
		return p <= at
	}
	return p >= at
}

func (q specQuestion) fires(whyText string) *Decision {
	if q.Then == "ask" {
		brief := q.Brief
		if brief == "" {
			brief = "Ask the person, in one or two plain sentences, for the one thing you need to go on."
		}
		return &Decision{Op: "ask", Why: whyText, Brief: brief}
	}
	brief := q.Brief
	if brief == "" {
		brief = "Say what the results show, in one or two plain sentences."
	}
	return &Decision{Op: "answer", Why: whyText, Brief: brief}
}

// summarise is what the loop_set tool says it set: the questions and the moved thresholds, in one line.
func (s *loopSpec) summarise() string {
	if s == nil {
		return "the general loop"
	}
	var qs []string
	for _, q := range s.Questions {
		qs = append(qs, q.Name+" ("+q.Type+")")
	}
	out := "no new questions"
	if len(qs) > 0 {
		out = strings.Join(qs, ", ")
	}
	var names []string
	for k := range s.Thresholds {
		names = append(names, k)
	}
	sort.Strings(names)
	if len(names) > 0 {
		var th []string
		for _, k := range names {
			th = append(th, fmt.Sprintf("%s %d%%", k, int(math.Round(s.Thresholds[k]*100))))
		}
		out += "; thresholds " + strings.Join(th, ", ")
	}
	return out
}
