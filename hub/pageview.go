package hub

import (
	"encoding/json"
	"fmt"
	"strings"
)

// What the decision model sees of a web page. A browser tool answers with JSON that lists the page's fields first and its text last, and the decision model was given the first 300
// characters of it: always the same fields. Prices stood on the page while it searched on, clicked and read again, 35 steps long. Now it is told what a person would notice: what is new
// on the page, what the fields hold, what can be pressed, and then the text.

const lastLen = 1200 // what the decision model reads of the last result

type pageEl struct {
	Ref                     int
	Tag, Type, Label, Value string
}

type pageView struct {
	title, url, text string
	els              []pageEl
	news             string // the lines that were not on the page at the step before
}

// pageOf reads the answer of a browser tool; nil when it holds no page.
func pageOf(tool, text string, was *pageView) *pageView {
	if !strings.HasPrefix(tool, "browser_") {
		return nil
	}
	var m map[string]any
	if json.Unmarshal([]byte(text), &m) != nil {
		return nil
	}
	if a := asMap(m["after"]); a != nil {
		m = a
	}
	body, isText := m["text"].(string)
	if !isText {
		return nil
	}
	p := &pageView{title: str(m["title"]), url: str(m["url"]), text: strings.TrimSpace(body)}
	for _, e := range asList(m["elements"]) {
		x := asMap(e)
		label := strings.TrimSpace(reSpace.ReplaceAllString(orDefault(str(x["label"]), str(x["placeholder"])), " "))
		if ref := int(num(x["ref"])); ref > 0 && len(p.els) < 80 {
			p.els = append(p.els, pageEl{ref, str(x["tag"]), str(x["type"]), clipRunes(label, 60), clipRunes(str(x["value"]), 60)})
		}
	}
	if was != nil && was.url == p.url {
		old := map[string]bool{}
		for _, l := range strings.Split(was.text, "\n") {
			old[strings.TrimSpace(l)] = true
		}
		var news []string
		for _, l := range strings.Split(p.text, "\n") {
			if l = strings.TrimSpace(l); l != "" && !old[l] {
				news = append(news, l)
			}
		}
		p.news = strings.Join(news, " | ")
	}
	return p
}

func (e pageEl) field() bool {
	return e.Tag == "select" || e.Tag == "textarea" || e.Tag == "input" && !contains([]string{"button", "submit", "checkbox", "radio", "image", "reset", "file"}, e.Type)
}

// says is the page in a few words, the news first.
func (p *pageView) says() string {
	var fields, press []string
	for _, e := range p.els {
		switch {
		case e.field() && len(fields) < 12:
			kind := ""
			if e.Tag == "select" {
				kind = " (list)"
			}
			fields = append(fields, fmt.Sprintf("%s%s = %q", clipRunes(e.Label, 30), kind, e.Value))
		case !e.field() && e.Label != "" && len(press) < 14:
			press = append(press, clipRunes(e.Label, 30))
		}
	}
	s := ""
	if p.news != "" {
		s = "New on the page: " + clipRunes(p.news, 400) + ". "
	}
	s += fmt.Sprintf("Page %q.", clipRunes(p.title, 60))
	if len(fields) > 0 {
		s += " Fields: " + strings.Join(fields, "; ") + "."
	}
	if len(press) > 0 {
		s += " Can be pressed: " + strings.Join(press, "; ") + "."
	}
	return s + " Text: " + reSpace.ReplaceAllString(p.text, " ")
}

// same: the page shows what it showed before, fields and all.
func (p *pageView) same(q *pageView) bool {
	if p == nil || q == nil || p.url != q.url || p.text != q.text || len(p.els) != len(q.els) {
		return false
	}
	for i := range p.els {
		if p.els[i] != q.els[i] {
			return false
		}
	}
	return true
}

func (p *pageView) hasList() bool {
	for _, e := range p.els {
		if e.Tag == "select" {
			return true
		}
	}
	return false
}

func (p *pageView) fieldCount() int {
	n := 0
	for _, e := range p.els {
		if e.field() {
			n++
		}
	}
	return n
}

// pageTools are the tools the page itself calls for: a list is chosen from, not clicked, and several fields are filled in one step.
func (p *pageView) pageTools() []string {
	if p == nil {
		return nil
	}
	var out []string
	if p.hasList() {
		out = append(out, "browser_select")
	}
	if p.fieldCount() > 1 {
		out = append(out, "browser_fill")
	}
	return out
}

// presses are what the page offers to click, by ref, for the decision model to pick from; nil when there is too little or too much to choose well.
func (p *pageView) presses() map[string]any {
	if p == nil {
		return nil
	}
	out := map[string]any{}
	for _, e := range p.els {
		if !e.field() && e.Label != "" {
			out[fmt.Sprint(e.Ref)] = e.Tag + ": " + e.Label
		}
	}
	if len(out) == 0 || len(out) > 40 {
		return nil
	}
	return out
}
