package hub

import (
	_ "embed"
	"encoding/json"
	"sync"
)

// The words the models are given. They are the ones the app has always used (generated from the JS prompts and question sets, hub/texts/texts.json), kept as data so a
// wording change is one place and the Go code never carries a long sentence.

//go:embed texts/texts.json
var textsJSON []byte

type textSet struct {
	Harness        string                    `json:"harness"`
	HarnessLooking string                    `json:"harnessLooking"`
	PlainPaired    string                    `json:"plainPaired"`
	PlainAlone     string                    `json:"plainAlone"`
	PlanSuffix     string                    `json:"planSuffix"`
	Guide          string                    `json:"guide"`
	ArgRule        string                    `json:"argRule"`
	Questions      map[string]map[string]any `json:"questions"`
	AskWithScreen  string                    `json:"askWithScreen"`
	Gate           map[string]any            `json:"gate"`
	Colours        [][]string                `json:"colours"`
	UI             struct {
		FieldTypes map[string]string `json:"fieldTypes"`
		Sources    map[string]string `json:"sources"`
		Views      map[string]string `json:"views"`
		Kinds      map[string]string `json:"kinds"`
	} `json:"ui"`
	PlanChoice   string                    `json:"planChoice"`
	ZodTools     []map[string]any          `json:"zodTools"`
	RoutineTools []map[string]any          `json:"routineTools"`
	SettingKeys  map[string]map[string]any `json:"settingKeys"`
}

var (
	textsOnce sync.Once
	texts     textSet
)

func theTexts() *textSet {
	textsOnce.Do(func() { _ = json.Unmarshal(textsJSON, &texts) })
	return &texts
}

// chatPrompt is the system text for the chat model.
func chatPrompt(harness, paired, planMode, subAgent bool, folder string) string {
	t := theTexts()
	where := ""
	if folder != "" {
		where = " This chat works in the folder " + folder + ": the file tools see only that folder (a relative path starts there, a listing with no path is that folder) and commands start there. Never go outside it."
	}
	if harness {
		s := t.Harness + where
		if subAgent {
			s += t.HarnessLooking
		}
		return s
	}
	base := t.PlainAlone
	if paired {
		base = t.PlainPaired
	}
	s := base + where
	if planMode {
		s += t.PlanSuffix
	}
	if subAgent {
		s += t.HarnessLooking
	}
	return s
}
