package schreview

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
)

// IgnoreEntry describes a structured project-level rule suppression.
type IgnoreEntry struct {
	RuleID     string `json:"ruleId"`
	Net        string `json:"net,omitempty"`
	Designator string `json:"designator,omitempty"`
	Reason     string `json:"reason,omitempty"`
}

// LoadIgnoreFile loads a JSON array or {"ignore":[...]} object of IgnoreEntry items.
func LoadIgnoreFile(file string) ([]IgnoreEntry, error) {
	if strings.TrimSpace(file) == "" {
		return nil, nil
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, fmt.Errorf("%w: read ignore file %s: %v", ErrInputMissing, file, err)
	}
	var arr []IgnoreEntry
	if err := json.Unmarshal(data, &arr); err == nil {
		return arr, nil
	}
	var wrapper struct {
		Ignore []IgnoreEntry `json:"ignore"`
		Rules  []IgnoreEntry `json:"rules"`
	}
	if err := json.Unmarshal(data, &wrapper); err != nil {
		return nil, fmt.Errorf("%w: parse ignore file %s: %v", ErrParseFailed, file, err)
	}
	out := append(wrapper.Ignore, wrapper.Rules...)
	return out, nil
}

func applyIgnores(findings []Finding, ignoreRules []string, entries []IgnoreEntry) ([]Finding, []IgnoredRule) {
	if len(ignoreRules) == 0 && len(entries) == 0 {
		return findings, nil
	}
	ruleSet := map[string]bool{}
	for _, r := range ignoreRules {
		r = strings.ToUpper(strings.TrimSpace(r))
		if r != "" {
			ruleSet[r] = true
		}
	}
	type agg struct {
		ruleID  string
		count   int
		reasons map[string]bool
		des     map[string]bool
		nets    map[string]bool
	}
	aggs := map[string]*agg{}
	record := func(f Finding, reason string) {
		a, ok := aggs[f.RuleID]
		if !ok {
			a = &agg{
				ruleID:  f.RuleID,
				reasons: map[string]bool{},
				des:     map[string]bool{},
				nets:    map[string]bool{},
			}
			aggs[f.RuleID] = a
		}
		a.count++
		if reason != "" {
			a.reasons[reason] = true
		}
		for _, d := range f.Location.Designators {
			a.des[d] = true
		}
		for _, n := range f.Location.Nets {
			a.nets[n] = true
		}
	}

	matchEntry := func(f Finding) (bool, string) {
		if ruleSet[strings.ToUpper(f.RuleID)] {
			return true, "--ignore-rules"
		}
		for _, e := range entries {
			if e.RuleID != "" && !strings.EqualFold(e.RuleID, f.RuleID) {
				continue
			}
			if e.Net != "" {
				found := false
				for _, n := range f.Location.Nets {
					if strings.EqualFold(n, e.Net) {
						found = true
						break
					}
				}
				if !found {
					continue
				}
			}
			if e.Designator != "" {
				found := false
				for _, d := range f.Location.Designators {
					if strings.EqualFold(d, e.Designator) {
						found = true
						break
					}
				}
				if !found {
					continue
				}
			}
			reason := e.Reason
			if reason == "" {
				reason = "ignore-file"
			}
			return true, reason
		}
		return false, ""
	}

	kept := make([]Finding, 0, len(findings))
	for _, f := range findings {
		if ok, reason := matchEntry(f); ok {
			record(f, reason)
			continue
		}
		kept = append(kept, f)
	}
	if len(aggs) == 0 {
		return kept, nil
	}
	keys := make([]string, 0, len(aggs))
	for k := range aggs {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]IgnoredRule, 0, len(keys))
	for _, k := range keys {
		a := aggs[k]
		out = append(out, IgnoredRule{
			RuleID:      a.ruleID,
			Count:       a.count,
			Reason:      strings.Join(sortedKeys(a.reasons), "; "),
			Designators: sortedKeys(a.des),
			Nets:        sortedKeys(a.nets),
		})
	}
	return kept, out
}

func sortedKeys(m map[string]bool) []string {
	if len(m) == 0 {
		return nil
	}
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
