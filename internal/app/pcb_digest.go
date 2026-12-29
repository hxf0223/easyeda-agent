package app

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

const (
	pcbDigestMaxBytes   = 4800
	pcbDigestMaxSamples = 10
	pcbDigestMaxMsgRune = 140
	pcbDigestMaxLimits  = 8
)

var (
	hexIDRe  = regexp.MustCompile(`\b[0-9a-fA-F]{12,64}\b`)
	uuidRe   = regexp.MustCompile(`(?i)[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)
	hexRunRe = regexp.MustCompile(`(?i)(^|[^0-9a-f])[0-9a-f]{12,64}([^0-9a-f]|$)`)
)

func sanitizeHexIDs(s string) string {
	cur := uuidRe.ReplaceAllString(s, "<ID>")
	for {
		next := hexRunRe.ReplaceAllString(cur, "${1}<ID>${2}")
		if next == cur {
			return next
		}
		cur = next
	}
}

func hasNonEmptyDrcError(v any) bool {
	if v == nil {
		return false
	}
	switch x := v.(type) {
	case bool:
		return x
	case string:
		return strings.TrimSpace(x) != ""
	case []any:
		return len(x) > 0
	case map[string]any:
		return len(x) > 0
	case float64:
		return x != 0
	case int:
		return x != 0
	default:
		return true
	}
}

func truncateDigestText(s string, max int) string {
	if max <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	if max == 1 {
		return "…"
	}
	return string(r[:max-1]) + "…"
}

func writeFullJSONFile(path string, v any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("create output directory: %w", err)
	}
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Errorf("encode full JSON report: %w", err)
	}
	b = append(b, '\n')
	if err := os.WriteFile(path, b, 0o644); err != nil {
		return fmt.Errorf("write full JSON report %s: %w", path, err)
	}
	return nil
}

// ── DRC digest ───────────────────────────────────────────────────────────────

type drcH2HSummary struct {
	Total    int `json:"total"`
	SameNet  int `json:"sameNet"`
	CrossNet int `json:"crossNet"`
	Unknown  int `json:"unknown"`
}

type drcDigestSample struct {
	Rule    string   `json:"rule"`
	ObjType string   `json:"objType,omitempty"`
	Net     string   `json:"net,omitempty"`
	Net2    string   `json:"net2,omitempty"`
	Layer   string   `json:"layer,omitempty"`
	X       *float64 `json:"x,omitempty"`
	Y       *float64 `json:"y,omitempty"`
	Message string   `json:"message,omitempty"`
}

type drcDigestReport struct {
	Passed           bool              `json:"passed"`
	Detailed         bool              `json:"detailed,omitempty"`
	State            string            `json:"state,omitempty"`
	FailedItems      *int              `json:"failedItems,omitempty"`
	Incomplete       bool              `json:"incomplete,omitempty"`
	IncompleteReason string            `json:"incompleteReason,omitempty"`
	Total            int               `json:"total"`
	Counts           map[string]int    `json:"counts"`
	ByRule           map[string]int    `json:"byRule,omitempty"`
	NetCounts        map[string]int    `json:"netCounts,omitempty"`
	NonH2HCount      int               `json:"nonH2HCount"`
	HoleToHole       *drcH2HSummary    `json:"holeToHole,omitempty"`
	TopViolations    []drcDigestSample `json:"topViolations,omitempty"`
	Binding          map[string]any    `json:"binding,omitempty"`
	FullReportPath   string            `json:"fullReportPath,omitempty"`
}

func detectDrcIncomplete(result map[string]any) (bool, string) {
	if result == nil {
		return true, "missing result object"
	}
	if inc, ok := result["incomplete"].(bool); ok && inc {
		if reason := strings.TrimSpace(asString(result["incompleteReason"])); reason != "" {
			return true, truncateDigestText(sanitizeHexIDs(reason), pcbDigestMaxMsgRune)
		}
		return true, "result.incomplete=true"
	}
	if errVal, hasErr := result["error"]; hasErr && hasNonEmptyDrcError(errVal) {
		return true, truncateDigestText(sanitizeHexIDs(fmt.Sprint(errVal)), pcbDigestMaxMsgRune)
	}
	if strings.Contains(strings.ToUpper(asString(result["code"])), "INCOMPLETE_RESULT") {
		return true, "INCOMPLETE_RESULT"
	}
	if strings.Contains(strings.ToUpper(asString(result["message"])), "INCOMPLETE_RESULT") {
		return true, "INCOMPLETE_RESULT"
	}
	if _, known := result["passed"].(bool); !known {
		return true, "missing boolean passed verdict"
	}
	return false, ""
}

func isHoleToHoleRule(rule, objType string) bool {
	return strings.Contains(strings.ToLower(rule+" "+objType), "hole to hole")
}

func extractNetFromSuffix(suffix string) string {
	if m := suffixNetRe.FindStringSubmatch(suffix); m != nil {
		return strings.TrimSpace(m[1])
	}
	return ""
}

func extractDrcLeafNetPair(leaf map[string]any) (string, string) {
	explanation, _ := leaf["explanation"].(map[string]any)
	var errData map[string]any
	if explanation != nil {
		errData, _ = explanation["errData"].(map[string]any)
	}
	s1 := objSuffix(leaf, "obj1")
	if s1 == "" && errData != nil {
		s1 = asString(errData["obj1Suffix"])
	}
	s2 := objSuffix(leaf, "obj2")
	if s2 == "" && errData != nil {
		s2 = asString(errData["obj2Suffix"])
	}
	return extractNetFromSuffix(s1), extractNetFromSuffix(s2)
}

func collectDrcRawLeaves(node any, out *[]map[string]any) {
	switch n := node.(type) {
	case []any:
		for _, item := range n {
			collectDrcRawLeaves(item, out)
		}
	case map[string]any:
		_, hasErrType := n["errorType"]
		_, isExplMap := n["explanation"].(map[string]any)
		if hasErrType && isExplMap {
			*out = append(*out, n)
			return
		}
		if hasErrType || n["rule"] != nil {
			if _, hasList := n["list"]; !hasList {
				*out = append(*out, n)
				return
			}
		}
		collectDrcRawLeaves(n["list"], out)
	}
}

func sanitizeAny(v any) any {
	switch x := v.(type) {
	case string:
		return sanitizeHexIDs(x)
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[sanitizeHexIDs(k)] = sanitizeAny(val)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, val := range x {
			out[i] = sanitizeAny(val)
		}
		return out
	default:
		return v
	}
}

func sanitizeBindingMap(src map[string]any) map[string]any {
	if len(src) == 0 {
		return nil
	}
	return sanitizeAny(src).(map[string]any)
}

func buildDrcDigest(result map[string]any, fullPath string) drcDigestReport {
	incomplete, reason := detectDrcIncomplete(result)
	passed, _ := result["passed"].(bool)
	d := drcDigestReport{
		Passed:           passed && !incomplete,
		Detailed:         result["detailed"] == true,
		State:            asString(result["state"]),
		Incomplete:       incomplete,
		IncompleteReason: reason,
		Counts:           map[string]int{},
		ByRule:           map[string]int{},
		NetCounts:        map[string]int{},
		FullReportPath:   fullPath,
	}
	if fi, ok := asFloatOK(result["failedItems"]); ok && fi >= 0 {
		v := int(fi)
		d.FailedItems = &v
	}
	if b, ok := result["binding"].(map[string]any); ok {
		d.Binding = sanitizeBindingMap(b)
	}

	var rawLeaves []map[string]any
	collectDrcRawLeaves(result["violations"], &rawLeaves)
	nets := map[string]map[string]bool{}
	var nonH2HSamples, h2hSamples []drcDigestSample
	var h2h drcH2HSummary

	for _, leaf := range rawLeaves {
		flat := flattenDrcAnyLeaf(leaf)
		net1, net2 := extractDrcLeafNetPair(leaf)
		if net1 == "" {
			net1 = flat.Net
		}
		ruleKey := sanitizeHexIDs(flat.Rule)
		objTypeKey := sanitizeHexIDs(flat.ObjType)
		d.Total++
		d.Counts[ruleKey]++
		key := ruleKey
		if objTypeKey != "" {
			key += " / " + objTypeKey
		}
		d.ByRule[key]++
		if flat.Net != "" {
			if nets[ruleKey] == nil {
				nets[ruleKey] = map[string]bool{}
			}
			nets[ruleKey][flat.Net] = true
		}

		sample := drcDigestSample{
			Rule:    ruleKey,
			ObjType: objTypeKey,
			Net:     sanitizeHexIDs(net1),
			Net2:    sanitizeHexIDs(net2),
			Layer:   sanitizeHexIDs(flat.Layer),
			X:       flat.X,
			Y:       flat.Y,
			Message: truncateDigestText(sanitizeHexIDs(flat.Message), pcbDigestMaxMsgRune),
		}

		if isHoleToHoleRule(flat.Rule, flat.ObjType) {
			h2h.Total++
			switch {
			case net1 == "" || net2 == "":
				h2h.Unknown++
			case net1 == net2:
				h2h.SameNet++
			default:
				h2h.CrossNet++
			}
			if len(h2hSamples) < pcbDigestMaxSamples {
				h2hSamples = append(h2hSamples, sample)
			}
		} else {
			d.NonH2HCount++
			if len(nonH2HSamples) < pcbDigestMaxSamples {
				nonH2HSamples = append(nonH2HSamples, sample)
			}
		}
	}

	for rule, set := range nets {
		d.NetCounts[rule] = len(set)
	}
	if h2h.Total > 0 {
		h2hCopy := h2h
		d.HoleToHole = &h2hCopy
	}
	if len(d.ByRule) == 0 {
		d.ByRule = nil
	}
	if len(d.NetCounts) == 0 {
		d.NetCounts = nil
	}
	samples := append([]drcDigestSample(nil), nonH2HSamples...)
	if len(samples) < pcbDigestMaxSamples && len(h2hSamples) > 0 {
		need := pcbDigestMaxSamples - len(samples)
		if need > len(h2hSamples) {
			need = len(h2hSamples)
		}
		samples = append(samples, h2hSamples[:need]...)
	}
	d.TopViolations = samples
	return d
}

func capCountMap(src map[string]int, limit int) map[string]int {
	if len(src) <= limit {
		return src
	}
	type kv struct {
		k string
		v int
	}
	items := make([]kv, 0, len(src))
	for k, v := range src {
		items = append(items, kv{k, v})
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].v != items[j].v {
			return items[i].v > items[j].v
		}
		return items[i].k < items[j].k
	})
	out := make(map[string]int, limit+1)
	other := 0
	for i, it := range items {
		if i < limit {
			out[it.k] = it.v
		} else {
			other += it.v
		}
	}
	if other > 0 {
		out["__other__"] = other
	}
	return out
}

func marshalDrcDigest(d drcDigestReport) ([]byte, error) {
	b, err := json.MarshalIndent(d, "", "  ")
	if err != nil {
		return nil, err
	}
	if len(b) <= pcbDigestMaxBytes {
		return b, nil
	}
	for _, n := range []int{5, 3, 1, 0} {
		if len(d.TopViolations) > n {
			d.TopViolations = d.TopViolations[:n]
		}
		b, err = json.MarshalIndent(d, "", "  ")
		if err != nil {
			return nil, err
		}
		if len(b) <= pcbDigestMaxBytes {
			return b, nil
		}
	}
	d.ByRule = capCountMap(d.ByRule, 20)
	b, err = json.MarshalIndent(d, "", "  ")
	if err != nil {
		return nil, err
	}
	if len(b) <= pcbDigestMaxBytes {
		return b, nil
	}
	d.Binding = nil
	b, err = json.Marshal(d)
	if err != nil {
		return nil, err
	}
	if len(b) <= pcbDigestMaxBytes {
		return b, nil
	}
	d.Counts = capCountMap(d.Counts, 20)
	d.NetCounts = capCountMap(d.NetCounts, 20)
	b, err = json.Marshal(d)
	if err != nil || len(b) <= pcbDigestMaxBytes {
		return b, err
	}
	for _, limit := range []int{10, 5, 0} {
		if limit == 0 {
			d.ByRule = nil
			d.Counts = map[string]int{}
			d.NetCounts = nil
		} else {
			d.ByRule = capCountMap(d.ByRule, limit)
			d.Counts = capCountMap(d.Counts, limit)
			d.NetCounts = capCountMap(d.NetCounts, limit)
		}
		b, err = json.Marshal(d)
		if err != nil || len(b) <= pcbDigestMaxBytes {
			return b, err
		}
	}
	if len(d.IncompleteReason) > 80 {
		d.IncompleteReason = truncateDigestText(d.IncompleteReason, 80)
		b, err = json.Marshal(d)
		if err != nil || len(b) <= pcbDigestMaxBytes {
			return b, err
		}
	}
	if d.FullReportPath != "" {
		d.FullReportPath = "<omitted>"
	}
	return json.Marshal(d)
}

// ── pcb check digest ─────────────────────────────────────────────────────────

type pcbCheckDigestSample struct {
	Type       string `json:"type"`
	Level      string `json:"level"`
	Net        string `json:"net,omitempty"`
	Layer      int    `json:"layer,omitempty"`
	Designator string `json:"designator,omitempty"`
	At         *pcbXY `json:"at,omitempty"`
	Message    string `json:"message,omitempty"`
}

type pcbCheckDigestReport struct {
	Passed         bool                   `json:"passed"`
	Incomplete     bool                   `json:"incomplete"`
	TrackCount     int                    `json:"trackCount"`
	ViaCount       int                    `json:"viaCount"`
	PadCount       int                    `json:"padCount"`
	Summary        pcbCheckSummary        `json:"summary"`
	ByType         map[string]int         `json:"byType,omitempty"`
	TopFindings    []pcbCheckDigestSample `json:"topFindings,omitempty"`
	PreSimCount    int                    `json:"preSimCount,omitempty"`
	Limitations    []string               `json:"limitations,omitempty"`
	FullReportPath string                 `json:"fullReportPath,omitempty"`
}

func checkLevelRank(level string) int {
	switch level {
	case "ERROR":
		return 0
	case "WARN":
		return 1
	case "INFO":
		return 2
	default:
		return 1
	}
}

func buildPcbCheckDigest(rep pcbCheckReport, fullPath string) pcbCheckDigestReport {
	d := pcbCheckDigestReport{
		Passed:         rep.Passed,
		Incomplete:     rep.Incomplete,
		TrackCount:     rep.TrackCount,
		ViaCount:       rep.ViaCount,
		PadCount:       rep.PadCount,
		Summary:        rep.Summary,
		ByType:         map[string]int{},
		FullReportPath: fullPath,
	}
	if rep.PreSim != nil {
		d.PreSimCount = len(rep.PreSim.Findings)
	}
	for _, f := range rep.Findings {
		d.ByType[sanitizeHexIDs(f.Type)]++
	}
	if len(d.ByType) == 0 {
		d.ByType = nil
	}

	sorted := append([]pcbCheckFinding(nil), rep.Findings...)
	sort.SliceStable(sorted, func(i, j int) bool {
		ri, rj := checkLevelRank(sorted[i].Level), checkLevelRank(sorted[j].Level)
		if ri != rj {
			return ri < rj
		}
		if sorted[i].Type != sorted[j].Type {
			return sorted[i].Type < sorted[j].Type
		}
		return sorted[i].Net < sorted[j].Net
	})
	limit := len(sorted)
	if limit > pcbDigestMaxSamples {
		limit = pcbDigestMaxSamples
	}
	for _, f := range sorted[:limit] {
		d.TopFindings = append(d.TopFindings, pcbCheckDigestSample{
			Type:       sanitizeHexIDs(f.Type),
			Level:      sanitizeHexIDs(f.Level),
			Net:        sanitizeHexIDs(f.Net),
			Layer:      f.Layer,
			Designator: sanitizeHexIDs(f.Designator),
			At:         f.At,
			Message:    truncateDigestText(sanitizeHexIDs(f.Message), pcbDigestMaxMsgRune),
		})
	}
	for i, l := range rep.Limitations {
		if i >= pcbDigestMaxLimits {
			break
		}
		d.Limitations = append(d.Limitations, truncateDigestText(sanitizeHexIDs(l), 160))
	}
	return d
}

func marshalPcbCheckDigest(d pcbCheckDigestReport) ([]byte, error) {
	b, err := json.MarshalIndent(d, "", "  ")
	if err != nil {
		return nil, err
	}
	if len(b) <= pcbDigestMaxBytes {
		return b, nil
	}
	for _, n := range []int{5, 3, 1, 0} {
		if len(d.TopFindings) > n {
			d.TopFindings = d.TopFindings[:n]
		}
		b, err = json.MarshalIndent(d, "", "  ")
		if err != nil {
			return nil, err
		}
		if len(b) <= pcbDigestMaxBytes {
			return b, nil
		}
	}
	d.ByType = capCountMap(d.ByType, 20)
	if len(d.Limitations) > 3 {
		d.Limitations = d.Limitations[:3]
	}
	b, err = json.MarshalIndent(d, "", "  ")
	if err != nil {
		return nil, err
	}
	if len(b) <= pcbDigestMaxBytes {
		return b, nil
	}
	d.Limitations = nil
	b, err = json.Marshal(d)
	if err != nil || len(b) <= pcbDigestMaxBytes {
		return b, err
	}
	for _, limit := range []int{10, 5, 0} {
		if limit == 0 {
			d.ByType = nil
		} else {
			d.ByType = capCountMap(d.ByType, limit)
		}
		b, err = json.Marshal(d)
		if err != nil || len(b) <= pcbDigestMaxBytes {
			return b, err
		}
	}
	if d.FullReportPath != "" {
		d.FullReportPath = "<omitted>"
	}
	return json.Marshal(d)
}
