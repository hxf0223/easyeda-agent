package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func buildDenseSixLayerDrcResult() map[string]any {
	var h2hLeaves []any
	for i := 0; i < 1700; i++ {
		id1 := fmt.Sprintf("aabbccdd%08x", i*2)
		id2 := fmt.Sprintf("11223344%08x", i*2+1)
		var s1, s2 string
		switch {
		case i < 1000:
			s1, s2 = "(GND): via", "(GND): via"
		case i < 1500:
			s1, s2 = "(+5V): via", "(GND): via"
		default:
			s1, s2 = "via", "via"
		}
		h2hLeaves = append(h2hLeaves, map[string]any{
			"errorType":    "Clearance Error",
			"errorObjType": "Hole to Hole",
			"ruleName":     "otherClearance",
			"objs":         []any{id1, id2},
			"obj1":         map[string]any{"suffix": s1},
			"obj2":         map[string]any{"suffix": s2},
			"pos":          map[string]any{"x": float64(i), "y": float64(-i)},
			"explanation": map[string]any{
				"str":   "{obj1} " + id1 + " to {obj2} " + id2 + " hole distance too small",
				"param": map[string]any{},
			},
		})
	}
	nonH2H := []any{
		map[string]any{
			"errorType":    "Clearance Error",
			"errorObjType": "Track to Track",
			"ruleName":     "aioSpacing",
			"layer":        "Top Layer",
			"objs":         []any{"deadbeefcafebabe", "0123456789abcdef0123456789abcdef"},
			"obj1":         map[string]any{"suffix": "(+5V): track"},
			"obj2":         map[string]any{"suffix": "(GND): track"},
			"pos":          map[string]any{"x": 12.5, "y": -8.25},
			"explanation": map[string]any{
				"str":   "{obj1} deadbeefcafebabe to {obj2} 0123456789abcdef0123456789abcdef distance 3.8mil",
				"param": map[string]any{},
			},
		},
	}
	return map[string]any{
		"passed":  false,
		"binding": map[string]any{"boardName": "6L_AIO", "note": "ref abcdef0123456789"},
		"violations": []any{
			map[string]any{"name": "Hole to Hole", "list": h2hLeaves},
			map[string]any{"name": "Clearance Error", "list": nonH2H},
		},
	}
}

func TestBuildDrcDigest_DenseSixLayerSanitizedAndBounded(t *testing.T) {
	fullPath := filepath.Join(t.TempDir(), "drc-full.json")
	raw := buildDenseSixLayerDrcResult()
	d := buildDrcDigest(raw, fullPath)
	b, err := marshalDrcDigest(d)
	if err != nil {
		t.Fatal(err)
	}
	if len(b) >= 5000 {
		t.Fatalf("digest too large: %d bytes (must be <5KB)", len(b))
	}
	if hexIDRe.Match(b) {
		t.Fatalf("digest leaked hex ID: %s", string(b))
	}
	if d.Passed || d.Incomplete {
		t.Fatalf("unexpected verdict flags: passed=%v incomplete=%v", d.Passed, d.Incomplete)
	}
	if d.Total != 1701 || d.NonH2HCount != 1 {
		t.Fatalf("counts mismatch: total=%d nonH2H=%d", d.Total, d.NonH2HCount)
	}
	if d.HoleToHole == nil || d.HoleToHole.Total != 1700 || d.HoleToHole.SameNet != 1000 || d.HoleToHole.CrossNet != 500 || d.HoleToHole.Unknown != 200 {
		t.Fatalf("H2H split mismatch: %+v", d.HoleToHole)
	}
	if len(d.TopViolations) == 0 || d.TopViolations[0].ObjType != "Track to Track" {
		t.Fatalf("non-H2H violation should be prioritized first: %+v", d.TopViolations)
	}
	if d.FullReportPath != fullPath {
		t.Fatalf("fullReportPath mismatch: %q", d.FullReportPath)
	}
}

func TestPcbDrcCommandDigestAndOutFullAndIncomplete(t *testing.T) {
	drcResult := buildDenseSixLayerDrcResult()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			_, _ = w.Write([]byte(`{"service":"easyeda-agent","windows":[{"windowId":"w1"}]}`))
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": drcResult})
	}))
	defer srv.Close()
	host, port, _ := strings.Cut(strings.TrimPrefix(srv.URL, "http://"), ":")
	cfg := &appConfig{host: host, ports: port + "-" + port}

	fullPath := filepath.Join(t.TempDir(), "nested", "drc-full.json")
	var out, stderr bytes.Buffer
	cmd := newPcbCmd(cfg, &out, &stderr)
	cmd.SilenceErrors, cmd.SilenceUsage = true, true
	cmd.SetArgs([]string{"drc", "--window", "w1", "--digest", "--out-full", fullPath})
	err := cmd.Execute()
	if err == nil {
		t.Fatal("expected non-zero verdict error for passed:false")
	}
	if out.Len() >= 5000 {
		t.Fatalf("stdout digest too large: %d bytes", out.Len())
	}
	if hexIDRe.Match(out.Bytes()) {
		t.Fatalf("stdout digest leaked hex ID: %s", out.String())
	}
	fullBytes, rerr := os.ReadFile(fullPath)
	if rerr != nil || len(fullBytes) < 10000 {
		t.Fatalf("expected full report written to %s (len=%d err=%v)", fullPath, len(fullBytes), rerr)
	}

	// INCOMPLETE_RESULT and missing passed verdict must both be flagged and fail.
	for _, tc := range []struct {
		name string
		res  map[string]any
	}{
		{"incomplete-flag", map[string]any{"passed": true, "incomplete": true, "incompleteReason": "rule engine failed"}},
		{"incomplete-code", map[string]any{"passed": true, "code": "INCOMPLETE_RESULT"}},
		{"missing-passed", map[string]any{"violations": []any{}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := buildDrcDigest(tc.res, "")
			if !d.Incomplete || d.Passed {
				t.Fatalf("expected incomplete=true passed=false, got %+v", d)
			}
			if err := pcbDrcVerdictError(tc.res); err == nil {
				t.Fatalf("expected non-nil verdict error for %s", tc.name)
			}
		})
	}
}

func TestPcbCheckDigestAndOutFull(t *testing.T) {
	rep := pcbCheckReport{
		Passed:     false,
		TrackCount: 1200,
		ViaCount:   1485,
		PadCount:   983,
		Findings:   []pcbCheckFinding{},
		Limitations: []string{
			"omitted detail referencing deadbeefcafebabe0123456789abcdef",
		},
	}
	for i := 0; i < 60; i++ {
		lvl := "INFO"
		if i == 55 {
			lvl = "ERROR"
		} else if i >= 40 {
			lvl = "WARN"
		}
		id := fmt.Sprintf("feedface%08x", i)
		rep.Findings = append(rep.Findings, pcbCheckFinding{
			Type:       "via-in-pad",
			Level:      lvl,
			Net:        "GND",
			Layer:      1,
			Primitives: []string{id},
			At:         &pcbXY{float64(i), float64(-i)},
			Message:    "primitive " + id + " sits inside pad copper",
		})
	}
	tallyPcbCheckLevels(&rep)
	fullPath := filepath.Join(t.TempDir(), "check-full.json")
	if err := writeFullJSONFile(fullPath, rep); err != nil {
		t.Fatal(err)
	}
	d := buildPcbCheckDigest(rep, fullPath)
	b, err := marshalPcbCheckDigest(d)
	if err != nil {
		t.Fatal(err)
	}
	if len(b) >= 5000 {
		t.Fatalf("check digest too large: %d bytes", len(b))
	}
	if hexIDRe.Match(b) {
		t.Fatalf("check digest leaked hex ID: %s", string(b))
	}
	if len(d.TopFindings) != pcbDigestMaxSamples || d.TopFindings[0].Level != "ERROR" || d.TopFindings[1].Level != "WARN" {
		t.Fatalf("expected ERROR then WARN first, got %+v", d.TopFindings)
	}
	if d.ByType["via-in-pad"] != 60 || d.Summary.Errors != 1 || d.Summary.Warnings != 19 || d.Summary.Infos != 40 {
		t.Fatalf("unexpected digest summary: byType=%v summary=%+v", d.ByType, d.Summary)
	}
	if _, err := os.Stat(fullPath); err != nil {
		t.Fatalf("full report missing: %v", err)
	}

	// Verify CLI wiring via runPcbCheckWithOptions preserves --strict exit.
	cfg := newClearanceCheckFixture(t, 10)
	liveFull := filepath.Join(t.TempDir(), "live-check.json")
	var out, stderr bytes.Buffer
	err = runPcbCheckWithOptions(cfg, "w1", 3, nil, true, false, pcbCheckOptions{
		DisablePreSim: true,
		Digest:        true,
		OutFullPath:   liveFull,
	}, &out, &stderr)
	if err == nil {
		t.Fatal("expected --strict error for clearance finding")
	}
	if hexIDRe.Match(out.Bytes()) || out.Len() >= 5000 {
		t.Fatalf("live check digest invalid (len=%d): %s", out.Len(), out.String())
	}
	if _, serr := os.Stat(liveFull); serr != nil {
		t.Fatalf("live check --out-full missing: %v", serr)
	}
}

func TestDetectDrcIncompleteIgnoresEmptyErrorValues(t *testing.T) {
	for _, tc := range []struct {
		name string
		res  map[string]any
	}{
		{"empty-string", map[string]any{"passed": true, "error": ""}},
		{"whitespace-string", map[string]any{"passed": true, "error": "   "}},
		{"false-bool", map[string]any{"passed": true, "error": false}},
		{"nil-value", map[string]any{"passed": true, "error": nil}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := buildDrcDigest(tc.res, "")
			if d.Incomplete || !d.Passed {
				t.Fatalf("empty error should not mark incomplete: %+v", d)
			}
			if err := pcbDrcVerdictError(tc.res); err != nil {
				t.Fatalf("unexpected verdict error for %s: %v", tc.name, err)
			}
		})
	}
}

func TestDigestSanitizesUUIDsPrefixedIDsNestedBindingsAndHardCapsSize(t *testing.T) {
	const sampleUUID = "123e4567-e89b-12d3-a456-426614174000"
	const prefixedID = "via_0123456789abcdef"
	const keyHexID = "deadbeefcafebabe"
	raw := map[string]any{
		"passed": false,
		"binding": map[string]any{
			"nested": map[string]any{"uuid": sampleUUID, "items": []any{prefixedID}},
		},
		"violations": []any{
			map[string]any{
				"list": []any{
					map[string]any{
						"errorType":    "Rule_" + keyHexID,
						"errorObjType": "Check " + sampleUUID,
						"obj1":         map[string]any{"suffix": "(VCC): " + prefixedID},
						"obj2":         map[string]any{"suffix": "(GND): a1b2c3d4e5f6"},
						"explanation": map[string]any{
							"str":   prefixedID + " vs " + sampleUUID + " and a1b2c3d4e5f6_b1b2c3d4e5f6",
							"param": map[string]any{},
						},
					},
				},
			},
		},
	}
	d := buildDrcDigest(raw, strings.Repeat("dir/", 1500)+"drc.json")
	b, err := marshalDrcDigest(d)
	if err != nil {
		t.Fatal(err)
	}
	if len(b) > pcbDigestMaxBytes {
		t.Fatalf("digest exceeded hard cap: %d > %d", len(b), pcbDigestMaxBytes)
	}
	out := string(b)
	for _, re := range []*regexp.Regexp{hexIDRe, uuidRe, hexRunRe} {
		if re.MatchString(out) {
			t.Fatalf("digest leaked identifier matching %s: %s", re, out)
		}
	}
	if strings.Contains(out, sampleUUID) || strings.Contains(out, "0123456789abcdef") || strings.Contains(out, keyHexID) {
		t.Fatalf("digest leaked raw id substring: %s", out)
	}

	// Extreme pcb check digest must also hard-cap <= pcbDigestMaxBytes.
	var bigFindings []pcbCheckFinding
	for i := 0; i < 60; i++ {
		bigFindings = append(bigFindings, pcbCheckFinding{
			Type:    fmt.Sprintf("custom-%02d-%s", i, strings.Repeat("rule", 40)),
			Level:   "WARN",
			Message: "detail " + sampleUUID + " " + prefixedID,
		})
	}
	rep := pcbCheckReport{Findings: bigFindings}
	tallyPcbCheckLevels(&rep)
	cb, err := marshalPcbCheckDigest(buildPcbCheckDigest(rep, strings.Repeat("p/", 2600)+"c.json"))
	if err != nil {
		t.Fatal(err)
	}
	if len(cb) > pcbDigestMaxBytes {
		t.Fatalf("check digest exceeded hard cap: %d > %d", len(cb), pcbDigestMaxBytes)
	}
	if hexRunRe.Match(cb) || uuidRe.Match(cb) {
		t.Fatalf("check digest leaked identifier: %s", string(cb))
	}
}

func TestBuildDrcDigest_DetailedV4140ClassifiesHoleToHole(t *testing.T) {
	raw := map[string]any{
		"passed":      false,
		"detailed":    true,
		"state":       "failed",
		"failedItems": 0,
		"violations": []any{
			map[string]any{
				"errorType":   "Other Spacing",
				"explanation": "otherClearance",
				"layerIds":    []any{float64(12)},
				"obj1":        "e48",
				"obj1Type":    "Hole",
				"obj2":        "e47",
				"obj2Type":    "Hole",
				"clearance":   1.18,
				"minDistance": 0.954,
				"position":    map[string]any{"x": -219.4869, "y": -623.96555},
			},
			map[string]any{
				"errorType": "Netlist Error",
				"ruleName":  "Import Changes",
			},
		},
	}
	d := buildDrcDigest(raw, "")
	if !d.Detailed || d.State != "failed" || d.FailedItems == nil || *d.FailedItems != 0 {
		t.Fatalf("unexpected detailed digest header: %+v", d)
	}
	if d.Total != 2 || d.NonH2HCount != 1 || d.HoleToHole == nil || d.HoleToHole.Total != 1 {
		t.Fatalf("expected 1 H2H and 1 non-H2H, got %+v", d)
	}
	if len(d.TopViolations) != 2 || d.TopViolations[1].Layer != "Multi-Layer" || d.TopViolations[1].ObjType != "Hole to Hole" {
		t.Fatalf("unexpected detailed digest samples: %+v", d.TopViolations)
	}
}
