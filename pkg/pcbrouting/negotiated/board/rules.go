package board

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"sort"
	"strings"
)

// RuleSet is the part of a project's design rules the solver needs, in mil.
type RuleSet struct {
	MinWidth      float64            // minimum track width of the default track rule
	NetMinWidth   map[string]float64 // nets whose class or own rule asks for more
	PourClearance float64            // copper-to-pour clearance (0 = not given)
}

// WidthFor is the narrowest legal track for a net.
func (r *RuleSet) WidthFor(net string) float64 {
	if r == nil {
		return 0
	}
	if w, ok := r.NetMinWidth[net]; ok {
		return w
	}
	return r.MinWidth
}

const mmPerMil = 0.0254

// mil converts mm to mil, rounded up to 0.01 mil so a converted minimum never undershoots.
func mil(mm float64) float64 { return math.Ceil(mm/mmPerMil*100-1e-6) / 100 }

// toMil converts a positive rule length using the node's explicit unit ("mm" or "mil").
// Missing or unrecognized units fail closed so mil rules are never inflated by 39.37x.
func toMil(v float64, unit, path string) (float64, error) {
	if v <= 0 {
		return 0, nil
	}
	switch unit {
	case "mm":
		return mil(v), nil
	case "mil":
		return math.Ceil(v*100-1e-6) / 100, nil
	default:
		return 0, fmt.Errorf("%s.unit: expected explicit mm or mil, got %q", path, unit)
	}
}

func ruleRefName(ref string) string {
	s := strings.TrimSpace(ref)
	if s == "" || strings.EqualFold(s, "default") {
		return ""
	}
	return s
}

func unwrap(path string) (json.RawMessage, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var env struct {
		Result json.RawMessage `json:"result"`
	}
	if json.Unmarshal(raw, &env) == nil && len(env.Result) > 0 {
		return env.Result, nil
	}
	return raw, nil
}

type netRuleEntry struct {
	Name  string         `json:"name"`
	Track string         `json:"Track"`
	Type  string         `json:"type"`
	Sub   []netRuleEntry `json:"sub"`
}

// LoadEasyEDARules reads the output of `easyeda pcb drc-rules` and, optionally, of
// `easyeda pcb net-class list`.
func LoadEasyEDARules(drcPath, classPath string) (*RuleSet, error) {
	raw, err := unwrap(drcPath)
	if err != nil {
		return nil, err
	}
	type trackRule struct {
		Unit string `json:"unit"`
		Form struct {
			Data map[string]struct {
				MinValue float64 `json:"minValue"`
			} `json:"data"`
		} `json:"form"`
		IsSetDefault bool `json:"isSetDefault"`
	}
	var d struct {
		Rules struct {
			Config struct {
				Physics struct {
					Track map[string]trackRule `json:"Track"`
				} `json:"Physics"`
				Spacing struct {
					Safe map[string]struct {
						Unit         string   `json:"unit"`
						Row          []string `json:"row"`
						IsSetDefault bool     `json:"isSetDefault"`
						Tables       map[string]struct {
							Content [][]float64 `json:"content"`
						} `json:"tables"`
					} `json:"Safe Spacing"`
				} `json:"Spacing"`
			} `json:"config"`
		} `json:"rules"`
		NetRules []netRuleEntry `json:"netRules"`
	}
	if err := json.Unmarshal(raw, &d); err != nil {
		return nil, fmt.Errorf("parse %s: %w", drcPath, err)
	}
	rs := &RuleSet{NetMinWidth: map[string]float64{}}
	minOf := func(name string, t trackRule) (float64, error) {
		w := 0.0
		for _, v := range t.Form.Data { // per layer; take the strictest
			mv, err := toMil(v.MinValue, t.Unit, "rules.config.Physics.Track."+name)
			if err != nil {
				return 0, err
			}
			w = math.Max(w, mv)
		}
		return w, nil
	}
	tracks := d.Rules.Config.Physics.Track
	if len(tracks) == 0 {
		return nil, fmt.Errorf("%s: no track rules found", drcPath)
	}
	trackKeys := make([]string, 0, len(tracks))
	for name := range tracks {
		trackKeys = append(trackKeys, name)
	}
	sort.Strings(trackKeys)
	defaultTrackKey := ""
	for _, name := range trackKeys {
		if tracks[name].IsSetDefault {
			defaultTrackKey = name
			break
		}
	}
	if defaultTrackKey == "" {
		defaultTrackKey = trackKeys[0]
	}
	mv, err := minOf(defaultTrackKey, tracks[defaultTrackKey])
	if err != nil {
		return nil, err
	}
	rs.MinWidth = mv

	safe := d.Rules.Config.Spacing.Safe
	if len(safe) > 0 {
		safeKeys := make([]string, 0, len(safe))
		for name := range safe {
			safeKeys = append(safeKeys, name)
		}
		sort.Strings(safeKeys)
		defaultSafeKey := ""
		for _, name := range safeKeys {
			if safe[name].IsSetDefault {
				defaultSafeKey = name
				break
			}
		}
		if defaultSafeKey == "" {
			defaultSafeKey = safeKeys[0]
		}
		s := safe[defaultSafeKey]
		for i, rowName := range s.Row {
			if rowName != "Copper/Plane Zone" {
				continue
			}
			for _, tb := range s.Tables {
				if i < len(tb.Content) {
					for _, v := range tb.Content[i] {
						mv, err := toMil(v, s.Unit, "rules.config.Spacing.Safe Spacing."+defaultSafeKey)
						if err != nil {
							return nil, err
						}
						rs.PourClearance = math.Max(rs.PourClearance, mv)
					}
				}
			}
		}
	}

	netRules := d.NetRules
	members := map[string][]string{}
	if classPath != "" {
		raw, err = unwrap(classPath)
		if err != nil {
			return nil, err
		}
		var c struct {
			Classes []struct {
				Name string   `json:"name"`
				Nets []string `json:"nets"`
			} `json:"classes"`
			NetRules []netRuleEntry `json:"netRules"`
		}
		if err := json.Unmarshal(raw, &c); err != nil {
			return nil, fmt.Errorf("parse %s: %w", classPath, err)
		}
		for _, cl := range c.Classes {
			members[cl.Name] = cl.Nets
		}
		if len(c.NetRules) > 0 {
			netRules = c.NetRules
		}
	}
	if len(netRules) == 0 {
		return rs, nil
	}
	applyTrack := func(net, ref string) error {
		ref = ruleRefName(ref)
		if net == "" || ref == "" {
			return nil
		}
		t, ok := tracks[ref]
		if !ok {
			return nil
		}
		mv, err := minOf(ref, t)
		if err != nil {
			return err
		}
		rs.NetMinWidth[net] = mv
		return nil
	}
	for pass := 0; pass < 2; pass++ { // classes/sub first, then a net's own rule overrides its class
		for _, nr := range netRules {
			isGroup := nr.Type == "netClass" || len(nr.Sub) > 0
			if isGroup != (pass == 0) {
				continue
			}
			if pass == 0 {
				if len(nr.Sub) > 0 {
					for _, sub := range nr.Sub {
						tr := sub.Track
						if ruleRefName(tr) == "" {
							tr = nr.Track
						}
						if err := applyTrack(sub.Name, tr); err != nil {
							return nil, err
						}
					}
				} else {
					for _, n := range members[nr.Name] {
						if err := applyTrack(n, nr.Track); err != nil {
							return nil, err
						}
					}
				}
				continue
			}
			if err := applyTrack(nr.Name, nr.Track); err != nil {
				return nil, err
			}
		}
	}
	return rs, nil
}
