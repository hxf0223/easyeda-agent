package app

// pcb drc --json — flatten the SDK's nested DRC violation tree into one row per
// violation, with board coordinates in REAL mil.
//
// The raw `pcb.drc.check` result mirrors the UI panel: groups nested by error
// type then net/object-type, with the actual violation leaves at the bottom
// ({errorType, explanation, pos, objs, …}). Two traps this flattener owns so
// callers stop hand-rolling python for them:
//
//   - leaf pos {x,y} is in mil/10 — every coordinate is multiplied by 10 here
//     so the output aligns with `pcb list` / `pcb layout-lint` mil coordinates
//     (cross-checked: a 4mil clearance rule stores clearance=0.40157).
//   - the net is scattered: `net` on Connection leaves, errData.net, or only
//     embedded in the object suffix "(+3V3): C2_2" — normalized to one field.
//
// Pure functions, unit-tested against real leaves captured from the audit log.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"regexp"
	"sort"
	"strings"
)

// drcTimeoutHint decorates a `pcb drc` dispatch error: when the round-trip
// timed out, it appends the one fix that actually works — bring EasyEDA to the
// foreground — because a background/occluded window never finishes the DRC
// canvas recompute and blind retries only pile more
// recompute tasks onto the webview. Non-timeout errors pass through untouched.
func drcTimeoutHint(err error, stderr io.Writer) error {
	if err == nil {
		return nil
	}
	var netErr net.Error
	timedOut := errors.Is(err, context.DeadlineExceeded) ||
		(errors.As(err, &netErr) && netErr.Timeout()) ||
		strings.Contains(err.Error(), "context deadline exceeded") ||
		strings.Contains(err.Error(), "Client.Timeout")
	if timedOut {
		fmt.Fprintln(stderr, "hint: DRC did not return in time — EasyEDA is likely in the BACKGROUND; its canvas recompute never finishes there. Bring the EasyEDA window to the foreground and run `pcb drc` ONCE (do not retry in a loop: each retry piles another recompute onto the webview). For a heavy board, raise --timeout.")
	}
	return err
}

// drcFlatViolation is one flattened DRC violation row.
type drcFlatViolation struct {
	Rule     string   `json:"rule"`               // error class, e.g. "Clearance Error"
	ObjType  string   `json:"objType,omitempty"`  // e.g. "Track to Track", "SMD Pad"
	RuleName string   `json:"ruleName,omitempty"` // rule that fired, e.g. "copperThickness1oz"
	Net      string   `json:"net,omitempty"`
	X        *float64 `json:"x,omitempty"` // mil (leaf pos ×10)
	Y        *float64 `json:"y,omitempty"` // mil
	Layer    string   `json:"layer,omitempty"`
	Objs     []string `json:"objs,omitempty"` // primitiveIds involved
	Message  string   `json:"message,omitempty"`
	Index    string   `json:"globalIndex,omitempty"`
}

// drcFlatReport is the `pcb drc --json` output shape.
type drcFlatReport struct {
	Passed   bool           `json:"passed"`
	Detailed bool           `json:"detailed,omitempty"`
	State    string         `json:"state,omitempty"`
	Total    int            `json:"total"`
	Counts   map[string]int `json:"counts"`
	// NetCounts is the number of distinct nets per rule. Native Connection
	// Errors are one row per missing ratsnest line, so 63 rows can be 26 nets
	// (#310); rows without a net are not counted here.
	NetCounts         map[string]int     `json:"netCounts"`
	FailedItems       *int               `json:"failedItems,omitempty"`
	IntegrityWarnings []string           `json:"integrityWarnings,omitempty"`
	Violations        []drcFlatViolation `json:"violations"`
	Binding           map[string]any     `json:"binding,omitempty"` // Netlist-Error board-binding diagnostic, passed through
}

// suffixNetRe extracts the net name from an object suffix like "(+3V3): C2_2".
var suffixNetRe = regexp.MustCompile(`^\((.+?)\)`)

// flattenDrcResult converts a raw pcb.drc.check result map into the flat report.
func flattenDrcResult(result map[string]any) drcFlatReport {
	report := drcFlatReport{
		Passed:   result["passed"] == true,
		Detailed: result["detailed"] == true,
		State:    asString(result["state"]),
		Counts:   map[string]int{},
		// Empty slice (not nil) so the JSON is always an array.
		Violations: []drcFlatViolation{},
	}
	if fi, ok := asFloatOK(result["failedItems"]); ok && fi >= 0 {
		v := int(fi)
		report.FailedItems = &v
	}
	if rawWarn, ok := result["integrityWarnings"].([]any); ok {
		for _, item := range rawWarn {
			if s := asString(item); s != "" {
				report.IntegrityWarnings = append(report.IntegrityWarnings, s)
			}
		}
	}
	if b, ok := result["binding"].(map[string]any); ok {
		report.Binding = b
	}
	collectDrcLeaves(result["violations"], &report.Violations)

	// Stable order: by error class, then net, then index — diff-friendly output.
	sort.SliceStable(report.Violations, func(i, j int) bool {
		a, b := report.Violations[i], report.Violations[j]
		if a.Rule != b.Rule {
			return a.Rule < b.Rule
		}
		if a.Net != b.Net {
			return a.Net < b.Net
		}
		return a.Index < b.Index
	})
	nets := map[string]map[string]bool{}
	for _, v := range report.Violations {
		report.Counts[v.Rule]++
		if v.Net != "" {
			if nets[v.Rule] == nil {
				nets[v.Rule] = map[string]bool{}
			}
			nets[v.Rule][v.Net] = true
		}
	}
	report.NetCounts = map[string]int{}
	for rule, set := range nets {
		report.NetCounts[rule] = len(set)
	}
	report.Total = len(report.Violations)
	return report
}

// collectDrcLeaves walks the nested group tree ({count,list,name,…} at every
// level) and appends one row per violation leaf. A leaf is any node carrying
// errorType + explanation; everything else recurses through maps and arrays,
// which keeps the walk robust to the panel's varying nesting depth.
func collectDrcLeaves(node any, out *[]drcFlatViolation) {
	switch n := node.(type) {
	case []any:
		for _, item := range n {
			collectDrcLeaves(item, out)
		}
	case map[string]any:
		_, hasErrType := n["errorType"]
		_, isExplMap := n["explanation"].(map[string]any)
		if hasErrType && isExplMap {
			*out = append(*out, flattenDrcLeaf(n))
			return
		}
		if hasErrType || n["rule"] != nil {
			// checkDetailed (V4.1.140+) returns flat violation objects without a nested explanation map.
			if _, hasList := n["list"]; !hasList {
				*out = append(*out, flattenDetailedDrcLeaf(n))
				return
			}
		}
		collectDrcLeaves(n["list"], out)
	}
}

func drcLayerIDName(id int) string {
	switch {
	case id == 1:
		return "TopLayer"
	case id == 2:
		return "BottomLayer"
	case id == 12:
		return "Multi-Layer"
	case id >= 15 && id <= 44:
		return fmt.Sprintf("Inner%d", id-14)
	default:
		return fmt.Sprintf("Layer%d", id)
	}
}

// flattenDrcAnyLeaf projects either a classic nested DRC leaf or a flat
// checkDetailed violation row.
func flattenDrcAnyLeaf(leaf map[string]any) drcFlatViolation {
	if _, isExplMap := leaf["explanation"].(map[string]any); isExplMap {
		return flattenDrcLeaf(leaf)
	}
	return flattenDetailedDrcLeaf(leaf)
}

// flattenDetailedDrcLeaf handles flat violations emitted by V4.1.140+
// eda.pcb_Drc.checkDetailed({includeGroups:true}) where `position` is already
// in mil, objects sit in obj1/obj1Type/obj2/obj2Type, layers in layerIds, and
// clearance/minDistance are mil/10.
func flattenDetailedDrcLeaf(n map[string]any) drcFlatViolation {
	rule := asString(n["errorType"])
	if rule == "" {
		rule = asString(n["rule"])
	}
	obj1 := asString(n["obj1"])
	obj2 := asString(n["obj2"])
	obj1Type := asString(n["obj1Type"])
	obj2Type := asString(n["obj2Type"])
	objType := asString(n["errorObjType"])
	if objType == "" {
		objType = asString(n["objType"])
	}
	if objType == "" {
		switch {
		case obj1Type != "" && obj2Type != "":
			objType = obj1Type + " to " + obj2Type
		case obj1Type != "":
			objType = obj1Type
		case obj2Type != "":
			objType = obj2Type
		}
	}
	layer := asString(n["layer"])
	if layer == "" {
		if rawIDs, ok := n["layerIds"].([]any); ok && len(rawIDs) > 0 {
			names := make([]string, 0, len(rawIDs))
			for _, raw := range rawIDs {
				if id, okID := asFloatOK(raw); okID {
					names = append(names, drcLayerIDName(int(id)))
				}
			}
			layer = strings.Join(names, ",")
		}
	}
	v := drcFlatViolation{
		Rule:     rule,
		ObjType:  objType,
		RuleName: asString(n["ruleName"]),
		Net:      asString(n["net"]),
		Layer:    layer,
		Index:    asString(n["globalIndex"]),
	}
	if rawObjs, ok := n["objs"].([]any); ok {
		for _, o := range rawObjs {
			if id := asString(o); id != "" {
				v.Objs = append(v.Objs, id)
			}
		}
	}
	if len(v.Objs) == 0 {
		if obj1 != "" {
			v.Objs = append(v.Objs, obj1)
		}
		if obj2 != "" {
			v.Objs = append(v.Objs, obj2)
		}
	}
	// checkDetailed `position` is already in mil (do NOT multiply by 10).
	if pos, ok := n["position"].(map[string]any); ok {
		if x, okX := asFloatOK(pos["x"]); okX {
			if y, okY := asFloatOK(pos["y"]); okY {
				xm, ym := round2(x), round2(y)
				v.X, v.Y = &xm, &ym
			}
		}
	} else if pos, ok := n["pos"].(map[string]any); ok {
		if x, okX := asFloatOK(pos["x"]); okX {
			if y, okY := asFloatOK(pos["y"]); okY {
				xm, ym := round2(x*10), round2(y*10)
				v.X, v.Y = &xm, &ym
			}
		}
	}
	msg := asString(n["message"])
	if msg == "" {
		expl := asString(n["explanation"])
		minDist, hasMin := asFloatOK(n["minDistance"])
		clr, hasClr := asFloatOK(n["clearance"])
		if hasMin && hasClr {
			p1 := strings.TrimSpace(obj1Type + " " + obj1)
			p2 := strings.TrimSpace(obj2Type + " " + obj2)
			label := expl
			if label == "" {
				label = rule
			}
			if p1 != "" || p2 != "" {
				msg = fmt.Sprintf("%s (%s to %s, dist=%.2fmil < rule=%.2fmil)", label, p1, p2, minDist*10, clr*10)
			} else {
				msg = fmt.Sprintf("%s (dist=%.2fmil < rule=%.2fmil)", label, minDist*10, clr*10)
			}
		} else {
			msg = expl
		}
	}
	v.Message = msg
	return v
}

// flattenDrcLeaf projects one violation leaf into a flat row.
func flattenDrcLeaf(leaf map[string]any) drcFlatViolation {
	v := drcFlatViolation{
		Rule:     asString(leaf["errorType"]),
		ObjType:  asString(leaf["errorObjType"]),
		RuleName: asString(leaf["ruleName"]),
		Layer:    asString(leaf["layer"]),
		Index:    asString(leaf["globalIndex"]),
	}

	explanation, _ := leaf["explanation"].(map[string]any)
	var errData map[string]any
	if explanation != nil {
		errData, _ = explanation["errData"].(map[string]any)
	}

	// Net: leaf.net → errData.net → "(NET)" prefix of an object suffix.
	v.Net = asString(leaf["net"])
	if v.Net == "" && errData != nil {
		v.Net = asString(errData["net"])
	}
	obj1Suffix := objSuffix(leaf, "obj1")
	obj2Suffix := objSuffix(leaf, "obj2")
	if v.Net == "" {
		for _, suffix := range []string{obj1Suffix, obj2Suffix} {
			if m := suffixNetRe.FindStringSubmatch(suffix); m != nil {
				v.Net = m[1]
				break
			}
		}
	}

	// Coordinates: leaf pos {x,y} in mil/10 → mil (A5).
	if pos, ok := leaf["pos"].(map[string]any); ok {
		if x, okX := asFloatOK(pos["x"]); okX {
			if y, okY := asFloatOK(pos["y"]); okY {
				xm, ym := round2(x*10), round2(y*10)
				v.X, v.Y = &xm, &ym
			}
		}
	}

	// Involved primitive ids.
	if objs, ok := leaf["objs"].([]any); ok {
		for _, o := range objs {
			if id := asString(o); id != "" {
				v.Objs = append(v.Objs, id)
			}
		}
	}

	// Message: the explanation template with {obj1}/{obj2} bound to the real
	// object suffixes and the remaining {placeholders} filled from param.
	if explanation != nil {
		msg := asString(explanation["str"])
		fill := map[string]string{"obj1": obj1Suffix, "obj2": obj2Suffix}
		if param, ok := explanation["param"].(map[string]any); ok {
			for k, val := range param {
				if _, bound := fill[k]; bound && fill[k] != "" {
					continue // real object suffix beats the generic param label
				}
				fill[k] = asString(val)
			}
		}
		for k, val := range fill {
			if val != "" {
				msg = strings.ReplaceAll(msg, "{"+k+"}", val)
			}
		}
		v.Message = msg
	}
	return v
}

// objSuffix reads leaf.<key>.suffix ("(+3V3): C2_2"), tolerating absence.
func objSuffix(leaf map[string]any, key string) string {
	if obj, ok := leaf[key].(map[string]any); ok {
		return asString(obj["suffix"])
	}
	return ""
}

// drcRuleSummary renders "Connection Error 63 row(s) across 26 net(s); …" in
// rule order, so a failing verdict says how many nets, not just how many rows.
func drcRuleSummary(r drcFlatReport) string {
	rules := make([]string, 0, len(r.Counts))
	for rule := range r.Counts {
		rules = append(rules, rule)
	}
	sort.Strings(rules)
	parts := make([]string, 0, len(rules))
	for _, rule := range rules {
		part := fmt.Sprintf("%s %d row(s)", rule, r.Counts[rule])
		if n, ok := r.NetCounts[rule]; ok {
			part += fmt.Sprintf(" across %d net(s)", n)
		}
		parts = append(parts, part)
	}
	return strings.Join(parts, "; ")
}
