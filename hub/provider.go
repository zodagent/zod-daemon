package hub

import (
	"regexp"
	"strings"
)

// The model the person linked in Settings: an OpenAI-compatible address, a model name and a key.
const (
	openRouter   = "https://openrouter.ai/api/v1"
	defaultModel = "openrouter/free"
	defaultJudge = "typesafe/jev-1.16"
)

var reLocal = regexp.MustCompile(`^https?://(localhost|127\.0\.0\.1|\[::1\]|192\.168\.|10\.)`)

// Provider is one model endpoint: where, which model, whose key.
type Provider struct {
	Base, Model, Key string
	Local, Ready     bool
	Reason           string
	IsDefault        bool
}

func sget(m map[string]any, k string) string { return str(m[k]) }

func providerOf(settings map[string]any, key string) Provider {
	base := strings.TrimRight(orDefault(sget(settings, "llmBaseUrl"), openRouter), "/")
	model := sget(settings, "llmModel")
	if model == "" && base == openRouter {
		model = defaultModel
	}
	local := reLocal.MatchString(base)
	ready := model != "" && (key != "" || local)
	reason := ""
	if !ready {
		reason = "there is no key for it"
		if model == "" {
			reason = "no model is chosen"
		}
	}
	return Provider{Base: base, Model: model, Key: key, Local: local, Ready: ready, Reason: reason}
}

// decisionOf is the decision model: its own address, model and key when Settings sets any of them; with nothing set and the linked model on OpenRouter with a key, Jev there
// (a decision costs a fraction of a cent) unless decisionOff. nil when the linked model decides.
func decisionOf(settings map[string]any, getKey func(string) string) *Provider {
	own := strings.TrimSpace(sget(settings, "decisionModel"))
	if own == "" {
		own = strings.TrimSpace(sget(settings, "decisionBaseUrl"))
	}
	if own == "" {
		own = strings.TrimSpace(getKey("decisionApiKey"))
	}
	if own == "" {
		if truthy(settings["decisionOff"]) {
			return nil
		}
		p := providerOf(settings, getKey("llmApiKey"))
		if p.Ready && p.Base == openRouter {
			p.Model, p.IsDefault = defaultJudge, true
			return &p
		}
		return nil
	}
	baseOwn := strings.TrimSpace(sget(settings, "decisionBaseUrl"))
	s := map[string]any{}
	for k, v := range settings {
		s[k] = v
	}
	if baseOwn != "" {
		s["llmBaseUrl"] = baseOwn
	}
	if m := strings.TrimSpace(sget(settings, "decisionModel")); m != "" {
		s["llmModel"] = m
	}
	key := strings.TrimSpace(getKey("decisionApiKey"))
	if key == "" && baseOwn == "" {
		key = getKey("llmApiKey")
	}
	p := providerOf(s, key)
	return &p
}
