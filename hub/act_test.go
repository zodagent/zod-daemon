package hub

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// screen is a small fake world: a login form. Typing fills the field; pressing Sign in changes the page.
type screen struct {
	typed    map[string]string
	signedIn bool
	failNext int // the next N steps fail with a passing error
	did      []string
}

func (s *screen) env() ActEnv {
	return ActEnv{
		Observe: func(context.Context) (Page, error) {
			if s.signedIn {
				return Page{Surface: "browser", URL: "https://app.example/home", Title: "Home", Text: "Welcome back, ann", Controls: []Control{{"button", "", "Log out"}}}, nil
			}
			return Page{Surface: "browser", URL: "https://app.example/login", Title: "Sign in", Text: "Please sign in",
				Controls: []Control{{"input", "text", "Email"}, {"input", "password", "Password"}, {"button", "", "Sign in"}, {"link", "", "Sign up"}}}, nil
		},
		Do: func(_ context.Context, action string, args map[string]any) error {
			if s.failNext > 0 {
				s.failNext--
				return errors.New("timeout waiting for the control")
			}
			s.did = append(s.did, action+" "+str(args["target"])+" "+str(args["text"]))
			switch action {
			case "type":
				s.typed[str(args["target"])] = str(args["text"])
			case "click":
				if str(args["target"]) == "Sign in" && s.typed["Email"] != "" {
					s.signedIn = true
				}
			}
			return nil
		},
	}
}

// pick answers the decision model's questions from a script: the next step by what the history already holds.
func pick(screenDone func(state string) bool) func(int, map[string]any, string) map[string]any {
	return func(n int, qs map[string]any, state string) map[string]any {
		a := map[string]any{}
		if _, ok := qs["goal_met"]; ok {
			met := 0.1
			if screenDone(state) {
				met = 0.9
			}
			return map[string]any{"goal_met": map[string]any{"type": "noul", "noul": met}}
		}
		if _, ok := qs["text"]; ok {
			return map[string]any{"text": map[string]any{"type": "choice", "choice": "ann@x.com", "probabilities": map[string]any{"ann@x.com": 0.9}}}
		}
		next := ""
		switch {
		case strings.Contains(state, "Welcome back"):
			next = "done"
		case !strings.Contains(state, "type"):
			next = "type: Email"
		default:
			next = "click: Sign in"
		}
		done := 0.05
		if next == "done" {
			done = 0.95
		}
		a["next"] = map[string]any{"type": "choice", "choice": next, "probabilities": map[string]any{next: 0.9}}
		a["done"] = map[string]any{"type": "noul", "noul": done}
		a["needs_person"] = map[string]any{"type": "noul", "noul": 0.02}
		a["stuck"] = map[string]any{"type": "noul", "noul": 0.02}
		a["transient"] = map[string]any{"type": "noul", "noul": 0.9}
		return a
	}
}

func actHub(t *testing.T, decide func(int, map[string]any, string) map[string]any, chat func(int, map[string]any) (string, []map[string]any)) *Hub {
	h, _, _ := harness(t, &scripted{decide: decide, chat: chat}, map[string]any{"decisionModel": "jev"})
	return h
}

// The decision model chooses every step, the text typed comes from what the goal names, and "done" is verified against the screen.
func TestActDecisionModelDrivesAndVerifies(t *testing.T) {
	sc := &screen{typed: map[string]string{}}
	h := actHub(t, pick(func(string) bool { return sc.signedIn }), nil)
	out, err := h.Act(context.Background(), sc.env(), `sign in with "ann@x.com"`, ActOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if out["done"] != true || out["verified"] != true {
		t.Fatalf("%v", out)
	}
	if len(sc.did) != 2 || sc.did[0] != "type Email ann@x.com" || !strings.HasPrefix(sc.did[1], "click Sign in") {
		t.Fatalf("steps: %v", sc.did)
	}
	if out["counts"].(map[string]int)["verifications"] != 1 {
		t.Fatalf("%v", out["counts"])
	}
}

// A step that failed for a passing reason is tried again after a moment, not given up on.
func TestActRetriesAPassingFailure(t *testing.T) {
	sc := &screen{typed: map[string]string{}, failNext: 1}
	h := actHub(t, pick(func(string) bool { return sc.signedIn }), nil)
	out, _ := h.Act(context.Background(), sc.env(), `sign in with "ann@x.com"`, ActOptions{})
	if out["done"] != true || out["counts"].(map[string]int)["retries"] != 1 {
		t.Fatalf("%v", out)
	}
}

// Reporting "done" that the screen does not show is not accepted: it is said plainly.
func TestActDoesNotReportWhatItCannotVerify(t *testing.T) {
	sc := &screen{typed: map[string]string{}}
	h := actHub(t, pick(func(string) bool { return false }), nil) // the screen never shows the goal met
	out, _ := h.Act(context.Background(), sc.env(), `sign in with "ann@x.com"`, ActOptions{MaxSteps: 8})
	if out["verified"] == true {
		t.Fatalf("%v", out)
	}
	if out["done"] == true && !strings.Contains(str(out["reason"]), "does not show it") {
		t.Fatalf("an unverified done was not said: %v", out)
	}
}

// What sends, posts, pays or deletes stops for the person unless the caller allowed it.
func TestActStopsBeforeASend(t *testing.T) {
	s := &screen{typed: map[string]string{}}
	env := s.env()
	env.Observe = func(context.Context) (Page, error) {
		return Page{Surface: "browser", Title: "Compose", Text: "Draft", Controls: []Control{{"button", "", "Send"}}}, nil
	}
	h := actHub(t, func(n int, qs map[string]any, state string) map[string]any {
		return map[string]any{"next": map[string]any{"type": "choice", "choice": "click: Send", "probabilities": map[string]any{"click: Send": 0.9}},
			"done": map[string]any{"type": "noul", "noul": 0.0}, "needs_person": map[string]any{"type": "noul", "noul": 0.0}, "stuck": map[string]any{"type": "noul", "noul": 0.0}}
	}, nil)
	out, _ := h.Act(context.Background(), env, "send the draft", ActOptions{})
	if out["needsApproval"] == nil || len(s.did) != 0 {
		t.Fatalf("it sent: %v %v", out, s.did)
	}
}

// With no decision model there is no automation (the decision model is the root); with an unsure one and no chat model it stops and says so; with a chat model it is consulted for one step.
func TestActNeedsTheDecisionModelAndConsultsWhenUnsure(t *testing.T) {
	h, _, _ := harness(t, &scripted{}, nil)
	if _, err := h.Act(context.Background(), (&screen{typed: map[string]string{}}).env(), "x", ActOptions{}); err == nil {
		t.Fatal("an automation ran with no decision model")
	}
	unsure := func(n int, qs map[string]any, state string) map[string]any {
		if _, ok := qs["goal_met"]; ok {
			return map[string]any{"goal_met": map[string]any{"type": "noul", "noul": 0.9}}
		}
		return map[string]any{"next": map[string]any{"type": "choice", "choice": "click: Sign in", "probabilities": map[string]any{"click: Sign in": 0.2, "type: Email": 0.2}},
			"done": map[string]any{"type": "noul", "noul": 0.0}, "needs_person": map[string]any{"type": "noul", "noul": 0.0}, "stuck": map[string]any{"type": "noul", "noul": 0.0}}
	}
	sc := &screen{typed: map[string]string{}}
	h = actHub(t, unsure, func(n int, b map[string]any) (string, []map[string]any) { return "type: Email", nil })
	out, _ := h.Act(context.Background(), sc.env(), `sign in with "ann@x.com"`, ActOptions{MaxSteps: 2})
	if out["counts"].(map[string]int)["consulted"] == 0 || len(sc.did) == 0 || !strings.HasPrefix(sc.did[0], "type Email") {
		t.Fatalf("the chat model was not consulted for the step: %v %v", out, sc.did)
	}
}
