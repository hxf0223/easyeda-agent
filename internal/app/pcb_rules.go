package app

import (
	"fmt"
	"math"
	"sort"
	"strings"
)

// pcb_rules.go — read the board's LIVE DRC rules (clearance / track width / via)
// and normalize them to mil, so the daemon-side heuristics (route-short,
// auto-place, pour, via-stitch) conform to the board's spec instead of hardcoding
// widths/spacing. The rule object from `pcb.drc.rules`
// (eda.pcb_Drc.getCurrentRuleConfiguration) is deeply nested and untyped; every
// rule table selects the active entry by isSetDefault first, then legacy key,
// then first sorted entry. Every field falls back independently to a JLCPCB
// 2-layer baseline, so a missing path retains that legacy fallback. Present
// numeric rules require explicit units; ambiguous units fail instead of falling back.

const mmToMil = 39.37007874

// pcbNetSizing holds per-net overrides resolved from netRules (in mil).
type pcbNetSizing struct {
	TrackWidthMil    float64 `json:"trackWidthMil,omitempty"`
	TrackWidthMinMil float64 `json:"trackWidthMinMil,omitempty"`
	ViaDiameterMil   float64 `json:"viaDiameterMil,omitempty"`
	ViaDrillMil      float64 `json:"viaDrillMil,omitempty"`
}

// pcbRules is the normalized rule set (all values in mil) the planners consume.
type pcbRules struct {
	clearanceMil           float64 // track↔pad/via safe spacing (the binding routing clearance)
	clearanceTrackTrackMil float64 // track↔track safe spacing; must retain the matrix's object-pair dimension
	trackWidthMil          float64 // default routing track width — used for SIGNAL nets
	powerWidthMil          float64 // design width for POWER/GND nets (wider, for current)
	trackWidthMinMil       float64 // minimum legal track width (clamp floor)
	viaDrillMil            float64 // via hole diameter
	viaDiameterMil         float64 // via outer diameter
	copperToEdgeMil        float64 // routed copper (track/via) → board-outline clearance
	zoneToEdgeMil          float64 // copper/plane zone → board-outline clearance (pour inset floor)
	holeToTrackMil         float64 // drilled hole → track clearance; 0 = not measured
	slotToTrackMil         float64 // slot region → track clearance; 0 = not measured
	holeToHoleMil          float64 // drill edge → drill edge clearance (Other Spacing.hole2Hole); 0 = not measured
	// spacingMil is every measured Safe Spacing cell keyed "Row↔Column" (mil);
	// spacingSource names the rule path and its declared unit.
	spacingMil    map[string]float64
	spacingSource string
	netSizing     map[string]pcbNetSizing // optional per-net Track / Via Size overrides; nil when none
	source        string                  // "live" | "fallback"
	// measured names the fields read from the board rule (pcbRuleField*).
	// "live" means at least one field was read; consumers that must not run
	// on defaults check the exact fields they use.
	measured []string
}

const (
	pcbRuleFieldClearance           = "clearance"
	pcbRuleFieldClearanceTrackTrack = "clearanceTrackTrack"
	pcbRuleFieldTrackWidth          = "trackWidth"
	pcbRuleFieldTrackWidthMin       = "trackWidthMin"
	pcbRuleFieldViaDrill            = "viaDrill"
	pcbRuleFieldViaDiameter         = "viaDiameter"
	pcbRuleFieldCopperToEdge        = "copperToEdge"
	pcbRuleFieldZoneToEdge          = "zoneToEdge"
	pcbRuleFieldHoleToTrack         = "holeToTrack"
	pcbRuleFieldSlotToTrack         = "slotToTrack"
	pcbRuleFieldHoleToHole          = "holeToHole"
)

const pcbSafeSpacingPath = "rules.config.Spacing.Safe Spacing.copperThickness1oz"

// defaultPcbRules is the daemon's fallback baseline — a sane seed when the live
// rule is missing or a path can't be read. Values are the DOUBLE-LAYER row of the
// canonical reference .agents/skills/easyeda-agent/references/fab-rules-jlcpcb.json
// ("boardTypeRulesLive", a real JLCEDA export): clear 6 (track↔pad) / signal 10 /
// min 5 / via 0.3mm(12mil)/0.6mm(24mil) / copper-to-edge 10 — the real 2-layer
// default, verified to match ceshi's live rule. NOTE: power is DELIBERATELY wider
// than signal (current capacity) — the board rule only gives a uniform default +
// a minimum; the signal/power split is a design convention (fab reference), not a
// manufacturing rule.
func defaultPcbRules() pcbRules {
	return pcbRules{
		clearanceMil: 6, clearanceTrackTrackMil: 4,
		trackWidthMil: 10, powerWidthMil: 20, trackWidthMinMil: 5,
		viaDrillMil: 12, viaDiameterMil: 24, copperToEdgeMil: 10, zoneToEdgeMil: 10, source: "fallback",
	}
}

// clampWidth floors a width at the rule's minimum legal track width.
func (r pcbRules) clampWidth(w float64) float64 {
	if w < r.trackWidthMinMil {
		return r.trackWidthMinMil
	}
	return w
}

// trackWidthMinForNet returns the net's Track rule minimum width if overridden,
// otherwise the board default minimum track width.
func (r pcbRules) trackWidthMinForNet(net string) float64 {
	if s, ok := r.netSizing[strings.TrimSpace(net)]; ok && s.TrackWidthMinMil > 0 {
		return s.TrackWidthMinMil
	}
	return r.trackWidthMinMil
}

// trackWidthForNet returns the net's Track rule default width if overridden,
// otherwise the board default track width.
func (r pcbRules) trackWidthForNet(net string) float64 {
	if s, ok := r.netSizing[strings.TrimSpace(net)]; ok && s.TrackWidthMil > 0 {
		return s.TrackWidthMil
	}
	return r.trackWidthMil
}

// viaSizeForNet returns the net's Via Size rule outer/drill diameters if
// overridden, otherwise the board defaults.
func (r pcbRules) viaSizeForNet(net string) (diameterMil, drillMil float64) {
	diameterMil, drillMil = r.viaDiameterMil, r.viaDrillMil
	if s, ok := r.netSizing[strings.TrimSpace(net)]; ok {
		if s.ViaDiameterMil > 0 {
			diameterMil = s.ViaDiameterMil
		}
		if s.ViaDrillMil > 0 {
			drillMil = s.ViaDrillMil
		}
	}
	return diameterMil, drillMil
}

func cloneNetSizing(src map[string]pcbNetSizing) map[string]pcbNetSizing {
	if len(src) == 0 {
		return nil
	}
	out := make(map[string]pcbNetSizing, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}

func nonEmptyRuleKey(k, fallback string) string {
	if k != "" {
		return k
	}
	return fallback
}

// selectDefaultRuleEntry picks the active rule table entry deterministically:
// first isSetDefault == true (sorted key order), then legacyKey if present,
// then the first sorted map entry.
func selectDefaultRuleEntry(table any, legacyKey string) (string, map[string]any) {
	m, ok := table.(map[string]any)
	if !ok || len(m) == 0 {
		return "", nil
	}
	keys := make([]string, 0, len(m))
	for k, v := range m {
		if _, isMap := v.(map[string]any); isMap {
			keys = append(keys, k)
		}
	}
	if len(keys) == 0 {
		return "", nil
	}
	sort.Strings(keys)
	for _, k := range keys {
		entry := m[k].(map[string]any)
		if def, ok := entry["isSetDefault"].(bool); ok && def {
			return k, entry
		}
	}
	if legacyKey != "" {
		if entry, ok := m[legacyKey].(map[string]any); ok {
			return legacyKey, entry
		}
	}
	return keys[0], m[keys[0]].(map[string]any)
}

// fetchPcbRules reads the board's live DRC rules via pcb.drc.rules and normalizes
// them; transport errors retain the legacy fallback. Explicit unit errors propagate.
func fetchPcbRules(cfg *appConfig, window string) (pcbRules, error) {
	res, err := requestAction(cfg, "pcb.drc.rules", window, nil)
	if err != nil || res == nil {
		return defaultPcbRules(), nil
	}
	return parsePcbRules(res.Result)
}

// mnav walks nested map[string]any by string keys; returns nil on any miss.
func mnav(v any, keys ...string) any {
	for _, k := range keys {
		m, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		v = m[k]
	}
	return v
}

// asStrSlice coerces a []any of strings to []string (non-strings → "").
func asStrSlice(v any) []string {
	arr, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]string, len(arr))
	for i, e := range arr {
		if s, ok := e.(string); ok {
			out[i] = s
		}
	}
	return out
}

func indexOf(ss []string, target string) int {
	for i, s := range ss {
		if s == target {
			return i
		}
	}
	return -1
}

func asFloatOK(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case int:
		return float64(n), true
	default:
		return 0, false
	}
}

// firstDataEntry pulls the first record out of a `data` node that may be a
// map keyed "1"/"2"/… or a JSON array.
func firstDataEntry(v any) map[string]any {
	switch d := v.(type) {
	case map[string]any:
		if e, ok := d["1"].(map[string]any); ok {
			return e
		}
		keys := make([]string, 0, len(d))
		for k := range d {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if m, ok := d[k].(map[string]any); ok {
				return m
			}
		}
	case []any:
		if len(d) > 0 {
			if m, ok := d[0].(map[string]any); ok {
				return m
			}
		}
	}
	return nil
}

// parsePcbRules extracts clearance/width/via/hole2Hole/netSizing (mil) from a
// pcb.drc.rules result. Each rule table picks isSetDefault first, then legacy
// name, then first sorted entry; each enclosing rule declares mm or mil.
func parsePcbRules(result map[string]any) (pcbRules, error) {
	r := defaultPcbRules()
	cfg, ok := mnav(result, "rules", "config").(map[string]any)
	if !ok {
		return r, nil // fallback
	}
	trackKey, track := selectDefaultRuleEntry(mnav(cfg, "Physics", "Track"), "copperThickness1oz")
	viaKey, via := selectDefaultRuleEntry(mnav(cfg, "Physics", "Via Size"), "viaSize")
	spacingKey, spacing := selectDefaultRuleEntry(mnav(cfg, "Spacing", "Safe Spacing"), "copperThickness1oz")
	otherKey, other := selectDefaultRuleEntry(mnav(cfg, "Spacing", "Other Spacing"), "otherClearance")

	trackPath := "rules.config.Physics.Track." + nonEmptyRuleKey(trackKey, "copperThickness1oz")
	viaPath := "rules.config.Physics.Via Size." + nonEmptyRuleKey(viaKey, "viaSize")
	spacingPath := "rules.config.Spacing.Safe Spacing." + nonEmptyRuleKey(spacingKey, "copperThickness1oz")
	otherPath := "rules.config.Spacing.Other Spacing." + nonEmptyRuleKey(otherKey, "otherClearance")

	trackData := firstDataEntry(mnav(track, "form", "data"))
	trackScale, err := pcbRuleUnitScale(track, trackPath, trackData["defaultValue"], trackData["minValue"], trackData["maxValue"])
	if err != nil {
		return pcbRules{}, err
	}
	viaScale, err := pcbRuleUnitScale(via, viaPath, mnav(via, "form", "viaInnerdiameterDefault"), mnav(via, "form", "viaOuterdiameterDefault"),
		mnav(via, "form", "viaInnerdiameterMin"), mnav(via, "form", "viaInnerdiameterMax"),
		mnav(via, "form", "viaOuterdiameterMin"), mnav(via, "form", "viaOuterdiameterMax"))
	if err != nil {
		return pcbRules{}, err
	}
	var spacingValues []any
	if content, ok := mnav(spacing, "tables", "1", "content").([]any); ok {
		for _, rawRow := range content {
			if row, ok := rawRow.([]any); ok {
				spacingValues = append(spacingValues, row...)
			}
		}
	}
	spacingScale, err := pcbRuleUnitScale(spacing, spacingPath, spacingValues...)
	if err != nil {
		return pcbRules{}, err
	}
	otherScale, err := pcbRuleUnitScale(other, otherPath, mnav(other, "form", "hole2Hole"))
	if err != nil {
		return pcbRules{}, err
	}
	got := false

	// Track width (default + min).
	if trackData != nil {
		if v, ok := asFloatOK(trackData["defaultValue"]); ok && v > 0 {
			r.trackWidthMil = round2(v * trackScale)
			r.measured = append(r.measured, pcbRuleFieldTrackWidth)
			got = true
		}
		if v, ok := asFloatOK(trackData["minValue"]); ok && v > 0 {
			r.trackWidthMinMil = round2(v * trackScale)
			r.measured = append(r.measured, pcbRuleFieldTrackWidthMin)
		}
	}

	// Via drill + diameter.
	if form := mnav(via, "form"); form != nil {
		if v, ok := asFloatOK(mnav(form, "viaInnerdiameterDefault")); ok && v > 0 {
			r.viaDrillMil = round2(v * viaScale)
			r.measured = append(r.measured, pcbRuleFieldViaDrill)
			got = true
		}
		if v, ok := asFloatOK(mnav(form, "viaOuterdiameterDefault")); ok && v > 0 {
			r.viaDiameterMil = round2(v * viaScale)
			r.measured = append(r.measured, pcbRuleFieldViaDiameter)
		}
	}

	// Safe Spacing cells keyed by "Row↔Column" (mil).
	spacingMil := pcbSafeSpacingCells(spacing, spacingScale)
	cell := func(a, b string) (float64, bool) {
		v, ok := spacingMil[a+"↔"+b]
		return v, ok && v > 0
	}

	// Clearance — prefer labeled matrix pairs (Track↔Track, max of Track↔SMD Pad /
	// TH Pad / Via); fall back to lower-triangular indices [0][0]/[1][0] for
	// older matrices lacking row labels.
	var trackTrackMil, trackPadMil float64
	if v, ok := cell("Track", "Track"); ok {
		trackTrackMil = v
	}
	for _, target := range []string{"SMD Pad", "TH Pad", "Via"} {
		if v, ok := cell("Track", target); ok && v > trackPadMil {
			trackPadMil = v
		}
	}
	if trackTrackMil <= 0 || trackPadMil <= 0 {
		if content, ok := mnav(spacing, "tables", "1", "content").([]any); ok && len(content) > 0 {
			if trackTrackMil <= 0 {
				if row0, ok := content[0].([]any); ok && len(row0) > 0 {
					if v, ok := asFloatOK(row0[0]); ok && v > 0 {
						trackTrackMil = round2(v * spacingScale)
					}
				}
			}
			if trackPadMil <= 0 && len(content) > 1 {
				if row1, ok := content[1].([]any); ok && len(row1) > 0 {
					if v, ok := asFloatOK(row1[0]); ok && v > 0 {
						trackPadMil = round2(v * spacingScale)
					}
				}
			}
		}
	}
	if trackTrackMil > 0 {
		r.clearanceTrackTrackMil = trackTrackMil
		r.measured = append(r.measured, pcbRuleFieldClearanceTrackTrack)
		got = true
	}
	if trackPadMil > 0 {
		r.clearanceMil = trackPadMil
		r.measured = append(r.measured, pcbRuleFieldClearance)
		got = true
	} else if trackTrackMil > 0 {
		// Older/smaller matrices may expose only Track↔Track. Keep consumers
		// usable without inventing a less conservative pad rule.
		r.clearanceMil = trackTrackMil
		got = true
	}

	// Board-outline, hole and slot spacing come from the same lower-triangular
	// matrix, located by its row/column labels. Native DRC judges each object
	// pair separately: on JLCEDA defaults Board Outline↔Track is 0.29972mm
	// (11.8mil) while Board Outline↔Copper/Plane Zone is 0.254mm (10mil), so the
	// zone cell must never stand in for routed copper (#309).
	if len(spacingMil) > 0 {
		r.spacingMil = spacingMil
		unit, _ := mnav(spacing, "unit").(string)
		r.spacingSource = spacingPath + " (unit " + unit + ")"
		if v, ok := cell("Board Outline", "Copper/Plane Zone"); ok {
			r.zoneToEdgeMil = v
			r.measured = append(r.measured, pcbRuleFieldZoneToEdge)
		}
		trackOutline, trackOK := cell("Board Outline", "Track")
		viaOutline, viaOK := cell("Board Outline", "Via")
		if trackOK || viaOK {
			r.copperToEdgeMil = math.Max(trackOutline, viaOutline)
			r.measured = append(r.measured, pcbRuleFieldCopperToEdge)
		} else if r.zoneToEdgeMil > 0 {
			// Older matrices without per-object outline cells keep the former
			// zone-derived value; provenance still records zoneToEdge only.
			r.copperToEdgeMil = r.zoneToEdgeMil
		}
		if v, ok := cell("Hole", "Track"); ok {
			r.holeToTrackMil = v
			r.measured = append(r.measured, pcbRuleFieldHoleToTrack)
		}
		if v, ok := cell("Slot Region", "Track"); ok {
			r.slotToTrackMil = v
			r.measured = append(r.measured, pcbRuleFieldSlotToTrack)
		}
	}
	if r.zoneToEdgeMil <= 0 {
		r.zoneToEdgeMil = r.copperToEdgeMil
	}

	// Hole↔Hole wall-to-wall spacing from Other Spacing (fail-closed unit already checked).
	if v, ok := asFloatOK(mnav(other, "form", "hole2Hole")); ok && v > 0 {
		r.holeToHoleMil = round2(v * otherScale)
		r.measured = append(r.measured, pcbRuleFieldHoleToHole)
		got = true
	}

	// Per-net Track / Via Size overrides from netRules (optional).
	netSizing, err := parsePcbNetSizing(cfg, result["netRules"])
	if err != nil {
		return pcbRules{}, err
	}
	r.netSizing = netSizing

	// Power width is a design convention (fab reference), not in the board rule;
	// keep the recommended value but never let it fall below the signal default.
	if r.trackWidthMil > r.powerWidthMil {
		r.powerWidthMil = r.trackWidthMil
	}

	if got {
		r.source = "live"
	} else {
		r.source = "fallback"
	}
	return r, nil
}

func pcbRuleRefName(v any) string {
	s, ok := v.(string)
	if !ok {
		return ""
	}
	s = strings.TrimSpace(s)
	if s == "" || strings.EqualFold(s, "default") {
		return ""
	}
	return s
}

// parsePcbNetSizing expands netRules (netClass/group `sub` entries first, then
// per-net overrides) against Physics.Track and Physics["Via Size"]. Referenced
// rules with positive numeric values must declare an explicit mm/mil unit.
func parsePcbNetSizing(cfg map[string]any, rawNetRules any) (map[string]pcbNetSizing, error) {
	items, ok := rawNetRules.([]any)
	if !ok || len(items) == 0 {
		return nil, nil
	}
	trackTable, _ := mnav(cfg, "Physics", "Track").(map[string]any)
	viaTable, _ := mnav(cfg, "Physics", "Via Size").(map[string]any)

	type resolvedTrack struct {
		def, min float64
		ok       bool
	}
	type resolvedVia struct {
		dia, drill float64
		ok         bool
	}
	trackCache := map[string]resolvedTrack{}
	viaCache := map[string]resolvedVia{}

	lookupTrack := func(name string) (resolvedTrack, error) {
		if c, ok := trackCache[name]; ok {
			return c, nil
		}
		node, ok := trackTable[name].(map[string]any)
		if !ok {
			trackCache[name] = resolvedTrack{}
			return resolvedTrack{}, nil
		}
		d := firstDataEntry(mnav(node, "form", "data"))
		if d == nil {
			trackCache[name] = resolvedTrack{}
			return resolvedTrack{}, nil
		}
		scale, err := pcbRuleUnitScale(node, "rules.config.Physics.Track."+name, d["defaultValue"], d["minValue"], d["maxValue"])
		if err != nil {
			return resolvedTrack{}, err
		}
		var out resolvedTrack
		if v, ok := asFloatOK(d["defaultValue"]); ok && v > 0 {
			out.def = round2(v * scale)
			out.ok = true
		}
		if v, ok := asFloatOK(d["minValue"]); ok && v > 0 {
			out.min = round2(v * scale)
			out.ok = true
		}
		trackCache[name] = out
		return out, nil
	}
	lookupVia := func(name string) (resolvedVia, error) {
		if c, ok := viaCache[name]; ok {
			return c, nil
		}
		node, ok := viaTable[name].(map[string]any)
		if !ok {
			viaCache[name] = resolvedVia{}
			return resolvedVia{}, nil
		}
		form := mnav(node, "form")
		if form == nil {
			viaCache[name] = resolvedVia{}
			return resolvedVia{}, nil
		}
		scale, err := pcbRuleUnitScale(node, "rules.config.Physics.Via Size."+name,
			mnav(form, "viaInnerdiameterDefault"), mnav(form, "viaOuterdiameterDefault"),
			mnav(form, "viaInnerdiameterMin"), mnav(form, "viaInnerdiameterMax"),
			mnav(form, "viaOuterdiameterMin"), mnav(form, "viaOuterdiameterMax"))
		if err != nil {
			return resolvedVia{}, err
		}
		var out resolvedVia
		if v, ok := asFloatOK(mnav(form, "viaOuterdiameterDefault")); ok && v > 0 {
			out.dia = round2(v * scale)
			out.ok = true
		}
		if v, ok := asFloatOK(mnav(form, "viaInnerdiameterDefault")); ok && v > 0 {
			out.drill = round2(v * scale)
			out.ok = true
		}
		viaCache[name] = out
		return out, nil
	}

	out := map[string]pcbNetSizing{}
	apply := func(net string, trackRef, viaRef string) error {
		net = strings.TrimSpace(net)
		if net == "" {
			return nil
		}
		s := out[net]
		changed := false
		if trackRef != "" {
			tr, err := lookupTrack(trackRef)
			if err != nil {
				return err
			}
			if tr.ok {
				if tr.def > 0 {
					s.TrackWidthMil = tr.def
				}
				if tr.min > 0 {
					s.TrackWidthMinMil = tr.min
				}
				changed = true
			}
		}
		if viaRef != "" {
			vr, err := lookupVia(viaRef)
			if err != nil {
				return err
			}
			if vr.ok {
				if vr.dia > 0 {
					s.ViaDiameterMil = vr.dia
				}
				if vr.drill > 0 {
					s.ViaDrillMil = vr.drill
				}
				changed = true
			}
		}
		if changed {
			out[net] = s
		}
		return nil
	}

	// Pass 0: netClass / equalLength groups carrying `sub` member entries.
	for _, raw := range items {
		item, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		subs, ok := item["sub"].([]any)
		if !ok || len(subs) == 0 {
			continue
		}
		parentTrack := pcbRuleRefName(item["Track"])
		parentVia := pcbRuleRefName(item["Via Size"])
		for _, rawSub := range subs {
			sub, ok := rawSub.(map[string]any)
			if !ok {
				continue
			}
			subTrack := pcbRuleRefName(sub["Track"])
			if subTrack == "" {
				subTrack = parentTrack
			}
			subVia := pcbRuleRefName(sub["Via Size"])
			if subVia == "" {
				subVia = parentVia
			}
			if err := apply(asString(sub["name"]), subTrack, subVia); err != nil {
				return nil, err
			}
		}
	}
	// Pass 1: standalone net entries override any inherited class values.
	for _, raw := range items {
		item, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if asString(item["type"]) != "net" {
			continue
		}
		if err := apply(asString(item["name"]), pcbRuleRefName(item["Track"]), pcbRuleRefName(item["Via Size"])); err != nil {
			return nil, err
		}
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

// pcbSafeSpacingCells maps each measured lower-triangular cell to
// "Row↔Column" in mil. Row labels index content rows; column labels index the
// entries within a row (row i holds columns 0..i), so a pair (a,b) is stored
// once under the later row. Both orderings are emitted for direct lookup.
func pcbSafeSpacingCells(ss any, scale float64) map[string]float64 {
	rows := asStrSlice(mnav(ss, "row"))
	cols := asStrSlice(mnav(ss, "column"))
	if len(cols) == 0 {
		cols = rows
	}
	content, ok := mnav(ss, "tables", "1", "content").([]any)
	if !ok {
		return nil
	}
	out := map[string]float64{}
	for i, rawRow := range content {
		row, ok := rawRow.([]any)
		if !ok || i >= len(rows) || rows[i] == "" {
			continue
		}
		for j, rawValue := range row {
			if j >= len(cols) || cols[j] == "" {
				continue
			}
			v, ok := asFloatOK(rawValue)
			if !ok || !allFinite(v) || v < 0 {
				continue
			}
			mil := round2(v * scale)
			out[rows[i]+"↔"+cols[j]] = mil
			out[cols[j]+"↔"+rows[i]] = mil
		}
	}
	return out
}

// Positive numeric rule fields require a unit. Missing fields retain the
// existing per-field fallback, but an ambiguous explicit rule must fail closed.
func pcbRuleUnitScale(node any, path string, values ...any) (float64, error) {
	for _, value := range values {
		if n, ok := asFloatOK(value); ok && n > 0 {
			switch mnav(node, "unit") {
			case "mm":
				return mmToMil, nil
			case "mil":
				return 1, nil
			default:
				return 0, fmt.Errorf("%s.unit: expected explicit mm or mil, got %v", path, mnav(node, "unit"))
			}
		}
	}
	return 1, nil
}
