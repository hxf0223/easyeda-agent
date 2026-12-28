package schreview

import (
	"embed"
	"encoding/json"
	"strings"
	"sync"
)

//go:embed messages/zh.json messages/en.json
var messagesFS embed.FS

var (
	messagesOnce sync.Once
	messagesZH   map[string]string
	messagesEN   map[string]string
)

func loadMessages() {
	messagesOnce.Do(func() {
		messagesZH = map[string]string{}
		messagesEN = map[string]string{}
		if b, err := messagesFS.ReadFile("messages/zh.json"); err == nil {
			_ = json.Unmarshal(b, &messagesZH)
		}
		if b, err := messagesFS.ReadFile("messages/en.json"); err == nil {
			_ = json.Unmarshal(b, &messagesEN)
		}
	})
}

// Translate returns a localized message template with `{param}` substitution.
// Falls back to English and then the key itself when missing.
func Translate(lang, key string, params map[string]any) string {
	loadMessages()
	table := messagesZH
	if strings.EqualFold(lang, "en") {
		table = messagesEN
	}
	tmpl, ok := table[key]
	if !ok || tmpl == "" {
		tmpl, ok = messagesEN[key]
	}
	if !ok || tmpl == "" {
		tmpl = key
	}
	if len(params) == 0 {
		return tmpl
	}
	out := tmpl
	for k, v := range params {
		out = strings.ReplaceAll(out, "{"+k+"}", FormatParam(v))
	}
	return out
}

// MaterializeFinding fills Title/Observation/Impact/Suggestion on a rule finding from messageKey + params.
func MaterializeFinding(f *Finding, lang string) {
	if f == nil || f.Source != "rule" || f.RuleID == "" {
		return
	}
	if f.Title == "" {
		f.Title = Translate(lang, f.RuleID+".title", f.Params)
	}
	if f.Observation == "" {
		if msg := Translate(lang, f.RuleID+".observation", f.Params); msg != f.RuleID+".observation" {
			f.Observation = msg
		}
	}
	if f.Impact == "" {
		if msg := Translate(lang, f.RuleID+".impact", f.Params); msg != f.RuleID+".impact" {
			f.Impact = msg
		}
	}
	if f.Suggestion == "" {
		if msg := Translate(lang, f.RuleID+".suggestion", f.Params); msg != f.RuleID+".suggestion" {
			f.Suggestion = msg
		}
	}
}
