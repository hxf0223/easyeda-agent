package app

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

// The foreign-net pad is near the track, but outside its centerline/body. This
// isolates the live rule-based clearance finding from the pure track-over-pad
// rule and from WARN-level findings that previously masked the exit-code bug.
func newClearanceCheckFixture(t *testing.T, foreignPadY float64, mutate ...func(map[string]map[string]any)) *appConfig {
	t.Helper()
	return newClearanceCheckFixtureWithHook(t, foreignPadY, nil, mutate...)
}

// newClearanceCheckFixtureWithHook adds an optional per-response hook so tests
// can inject failed actions or one-shot identity/response changes without
// affecting the broad fixture used by existing live-rule tests.
func newClearanceCheckFixtureWithHook(t *testing.T, foreignPadY float64, hook func(action string, call int, response map[string]any), mutate ...func(map[string]map[string]any)) *appConfig {
	t.Helper()
	fixtureReloadID := newFixtureReloadID()
	pad := func(id, number, net string, x, y float64) map[string]any {
		return map[string]any{"primitiveId": id, "padNumber": number, "net": net, "layer": 1, "x": x, "y": y, "shape": []any{"ELLIPSE", 10, 10}, "rotation": 0, "width": 10, "height": 10}
	}
	components := []any{
		map[string]any{"primitiveId": "r1", "designator": "R1", "name": "resistor", "layer": 1, "x": 50, "y": 0, "rotation": 0, "pads": []any{pad("p1", "1", "N1", 0, 0), pad("p2", "2", "N1", 100, 0)}},
		map[string]any{"primitiveId": "r2", "designator": "R2", "name": "resistor", "layer": 1, "x": 50, "y": foreignPadY, "rotation": 0, "pads": []any{pad("p3", "1", "OTHER", 50, foreignPadY)}},
	}
	results := map[string]map[string]any{
		"pcb.components.list": {"components": components},
		"pcb.line.list":       {"lines": []any{map[string]any{"primitiveId": "track", "net": "N1", "layer": 1, "startX": 0, "startY": 0, "endX": 100, "endY": 0, "lineWidth": 8}}, "arcs": []any{}, "arcsAvailable": true},
		"pcb.via.list":        {"vias": []any{}},
		"pcb.silk.list":       {"texts": []any{}},
		"pcb.constraint.list": {"differentialPairs": []any{}},
		"pcb.report":          {"nets": []any{}, "differentialPairs": []any{}, "equalLengthNetGroups": []any{}},
		"pcb.drc.rules":       ceshiRuleResult(),
		"pcb.fill.list":       {"fills": []any{}},
		"pcb.outline.get":     {"bbox": map[string]any{"minX": -1000, "minY": -1000, "maxX": 1000, "maxY": 1000}},
		"pcb.layers.list":     {"copperLayerCount": 2, "layers": []any{}},
		"pcb.region.list":     {"regions": []any{}},
		"pcb.pour.list":       {"pours": []any{}},
		"pcb.poured.list":     {"poured": []any{}},
		// No authored zone claims are involved in this copper-only fixture.
		"project.current": {"uuid": "project", "name": "fixture"},
	}
	for _, change := range mutate {
		change(results)
	}
	actionCalls := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			_, _ = w.Write([]byte(`{"service":"easyeda-agent","windows":[{"windowId":"w1"}]}`))
			return
		}
		var request struct {
			Action string `json:"action"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			return
		}
		actionCalls[request.Action]++
		result, exists := results[request.Action]
		if !exists && request.Action == "pcb.footprint.holes" {
			// Default zero-hole available inventory for existing fixtures that do
			// not specify footprint drills explicitly.
			fpComps, fpSrcs := []any{}, []any{}
			if rawComps, ok := results["pcb.components.list"]["components"].([]any); ok {
				for _, rc := range rawComps {
					cm, ok := rc.(map[string]any)
					if !ok {
						continue
					}
					id, _ := cm["primitiveId"].(string)
					des, _ := cm["designator"].(string)
					key := "fp|" + id
					srcPads := []any{}
					if rawPads, ok := cm["pads"].([]any); ok {
						for _, rp := range rawPads {
							pm, ok := rp.(map[string]any)
							if !ok {
								continue
							}
							srcPads = append(srcPads, map[string]any{
								"number": pm["padNumber"], "x": pm["x"], "y": pm["y"], "layer": pm["layer"],
							})
						}
					}
					fpComps = append(fpComps, map[string]any{"primitiveId": id, "designator": des, "footprintKey": key})
					fpSrcs = append(fpSrcs, map[string]any{"key": key, "status": "available", "pads": srcPads, "fills": []any{}})
				}
			}
			result = map[string]any{"components": fpComps, "footprints": fpSrcs}
			exists = true
		}
		if !exists {
			t.Errorf("unexpected action %s", request.Action)
		}
		response := map[string]any{
			"pcbReloadId": fixtureReloadID, "id": "req-" + request.Action, "windowId": "w1", "createdAt": "2026-12-28T10:00:00Z", "ok": true,
			"context": map[string]any{"projectUuid": "project", "projectName": "fixture", "documentUuid": "board", "documentType": "pcb", "tabId": "tab"},
			"result":  result,
		}
		if hook != nil {
			hook(request.Action, actionCalls[request.Action], response)
		}
		_ = json.NewEncoder(w).Encode(response)
	}))
	t.Cleanup(srv.Close)
	host, port, _ := strings.Cut(strings.TrimPrefix(srv.URL, "http://"), ":")
	return &appConfig{host: host, ports: port + "-" + port}
}

func TestPcbCheckLiveClearanceStrictExit(t *testing.T) {
	for _, tc := range []struct {
		name        string
		foreignPadY float64
		strict      bool
		wantError   bool
		wantCount   int
	}{
		{"clearance error blocks strict", 10, true, true, 1},
		{"clearance error remains informational", 10, false, false, 1},
		{"safe spacing passes strict", 20, true, false, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := newClearanceCheckFixture(t, tc.foreignPadY)
			var stdout, stderr bytes.Buffer
			err := runPcbCheck(cfg, "w1", 3, nil, tc.strict, true, &stdout, &stderr)
			if (err != nil) != tc.wantError {
				t.Fatalf("error=%v stderr=%s", err, stderr.String())
			}
			var report pcbCheckReport
			if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
				t.Fatalf("report decode=%v stdout=%s", err, stdout.String())
			}
			if report.Summary.Errors != tc.wantCount || report.Summary.Clearance != tc.wantCount || report.Summary.Warnings != 0 || report.Summary.Total != tc.wantCount {
				t.Fatalf("summary=%+v findings=%+v", report.Summary, report.Findings)
			}
			if report.Passed != (tc.wantCount == 0) {
				t.Fatalf("passed=%t summary=%+v", report.Passed, report.Summary)
			}
			for _, finding := range report.Findings {
				if finding.Type != "clearance" || finding.Level != "ERROR" {
					t.Fatalf("fixture did not isolate live clearance: %+v", finding)
				}
			}
		})
	}
}

func TestPcbCheckCoverageStrictExit(t *testing.T) {
	for _, tc := range []struct {
		name     string
		result   map[string]any
		complete bool
	}{
		{"known empty", map[string]any{"components": []any{}}, true},
		{"missing component inventory", map[string]any{}, false},
		{"missing pad inventory", map[string]any{"components": []any{map[string]any{"primitiveId": "c1", "designator": "J1"}}}, false},
		{"explicit failed inventory with retained pad", map[string]any{"components": []any{map[string]any{"primitiveId": "c1", "designator": "J1", "pads": []any{}, "availability": map[string]any{"pads": "unavailable"}, "captureErrors": map[string]any{"pads": map[string]any{"code": "getter-threw", "message": "injected inventory failure"}}}}}, false},
		{"unsupported source shape", map[string]any{"components": []any{map[string]any{"primitiveId": "c1", "designator": "J1", "pads": []any{map[string]any{"primitiveId": "p1", "padNumber": "1", "net": "N1", "layer": 1, "x": 0, "y": 0, "rotation": 0, "shape": []any{"POLYGON", []any{0, 0, 10, 0, 10, 10}}, "specialPad": nil}}}}}, false},
		{"legacy extent only", map[string]any{"components": []any{map[string]any{"primitiveId": "c1", "designator": "J1", "pads": []any{map[string]any{"primitiveId": "p1", "padNumber": "1", "net": "N1", "layer": 1, "x": 0, "y": 0, "width": 10, "height": 10}}}}}, false},
		{"special getter unavailable cannot use base shape", map[string]any{"components": []any{map[string]any{"primitiveId": "c1", "designator": "J1", "pads": []any{map[string]any{"primitiveId": "p1", "padNumber": "1", "net": "N1", "layer": 1, "x": 0, "y": 0, "shape": []any{"RECT", 10, 10, 0}, "width": 10, "height": 10, "availability": map[string]any{"shape": "available", "specialPad": "unavailable"}, "captureErrors": map[string]any{"specialPad": map[string]any{"code": "getter-threw", "message": "injected special failure"}}}}}}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := newClearanceCheckFixture(t, 20, func(results map[string]map[string]any) {
				results["pcb.components.list"] = tc.result
				results["pcb.line.list"] = map[string]any{"lines": []any{}, "arcs": []any{}, "arcsAvailable": true}
			})
			var out, diagnostic bytes.Buffer
			err := runPcbCheck(cfg, "w1", 3, nil, true, true, &out, &diagnostic)
			if (err == nil) != tc.complete {
				t.Fatalf("complete=%v err=%v output=%s diagnostics=%s", tc.complete, err, out.String(), diagnostic.String())
			}
			var report pcbCheckReport
			if err := json.Unmarshal(out.Bytes(), &report); err != nil {
				t.Fatal(err)
			}
			if report.Incomplete == tc.complete || report.Coverage.Complete != tc.complete {
				t.Fatalf("coverage=%+v incomplete=%v", report.Coverage, report.Incomplete)
			}
			if !tc.complete && report.Passed {
				t.Fatal("incomplete report advertised passed")
			}
			if !tc.complete && len(report.Limitations) == 0 {
				t.Fatal("incomplete report lost its reasons")
			}
			out.Reset()
			if err := runPcbCheck(cfg, "w1", 3, nil, false, false, &out, &diagnostic); err != nil {
				t.Fatalf("ordinary diagnostic was gated: %v", err)
			}
			if !tc.complete && strings.Contains(out.String(), "✓ no DFM issues") {
				t.Fatalf("unknown inventory rendered as clean: %s", out.String())
			}
		})
	}
}

func TestPcbCheckDoesNotCertifyMissingCopperInventory(t *testing.T) {
	for _, tc := range []struct {
		name, action, field string
		value               any
		wantReport          bool
	}{
		{"tracks null", "pcb.line.list", "lines", nil, false},
		{"vias null", "pcb.via.list", "vias", nil, false},
		{"tracks malformed", "pcb.line.list", "lines", []any{nil}, false},
		{"arcs null", "pcb.line.list", "arcs", nil, true},
		{"arcs getter unavailable", "pcb.line.list", "arcsAvailable", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := newClearanceCheckFixture(t, 20, func(results map[string]map[string]any) {
				results["pcb.components.list"] = map[string]any{"components": []any{}}
				results["pcb.line.list"] = map[string]any{"lines": []any{}, "arcs": []any{}, "arcsAvailable": true}
				results[tc.action][tc.field] = tc.value
			})
			var out, diagnostic bytes.Buffer
			if err := runPcbCheck(cfg, "w1", 3, nil, true, true, &out, &diagnostic); err == nil {
				t.Fatalf("strict check certified missing copper: %s", out.String())
			}
			if tc.wantReport {
				var report pcbCheckReport
				if err := json.Unmarshal(out.Bytes(), &report); err != nil {
					t.Fatal(err)
				}
				if report.Passed || !report.Incomplete || len(report.Limitations) == 0 {
					t.Fatalf("incomplete copper report=%+v", report)
				}
			}
		})
	}
}

func TestPcbPlanningPadsRejectPartialInventoryAndPose(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(map[string]any, map[string]any)
	}{
		{"missing pose", func(c, p map[string]any) { delete(p, "rotation") }},
		{"partial inventory", func(c, p map[string]any) { c["availability"] = map[string]any{"pads": "unavailable"} }},
		{"capture failed", func(c, p map[string]any) {
			p["availability"] = map[string]any{"specialPad": "unavailable"}
			p["captureErrors"] = map[string]any{"specialPad": map[string]any{"code": "getter-threw", "message": "cannot read special geometry"}}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := newClearanceCheckFixture(t, 20, func(results map[string]map[string]any) {
				pad := map[string]any{"primitiveId": "p1", "padNumber": "1", "net": "GND", "layer": 1, "x": 10, "y": 20, "rotation": 0, "shape": []any{"RECT", 20, 10, 0}, "width": 20, "height": 10}
				component := map[string]any{"primitiveId": "c1", "designator": "J1", "pads": []any{pad}, "availability": map[string]any{"pads": "available"}}
				tc.mutate(component, pad)
				results["pcb.components.list"] = map[string]any{"components": []any{component}}
			})
			if pads, err := fetchPcbPads(cfg, "w1"); err == nil {
				t.Fatalf("planning accepted partial geometry/inventory: %+v", pads)
			}
			if _, coverage, err := fetchPcbPadsWithCoverage(cfg, "w1"); err != nil || coverage.Complete {
				t.Fatalf("read-only observation incorrectly gated or certified: coverage=%+v err=%v", coverage, err)
			}
		})
	}
}

// Live ceshi 2026-11-21 (EDA 4.1.105): native DRC flagged a track 11 mil from
// the outline center line ("should be >= 11.8mil") while pcb check passed it,
// because it measured to the rendered bbox, which adds half the 10 mil outline
// stroke. The edge check must use centerlineBBox like native DRC.
func TestPcbCheckCopperNearEdgeUsesOutlineCenterline(t *testing.T) {
	// Track N1 runs x 0..100 at y 0, width 8 → copper edge at x=104.
	outline := func(results map[string]map[string]any) {
		results["pcb.outline.get"] = map[string]any{
			"bbox":           map[string]any{"minX": -1005, "minY": -1005, "maxX": 120, "maxY": 1005},
			"centerlineBBox": map[string]any{"minX": -1000, "minY": -1000, "maxX": 115, "maxY": 1000},
			"lineWidth":      10,
		}
	}
	cfg := newClearanceCheckFixture(t, 20, outline)
	var stdout, stderr bytes.Buffer
	if err := runPcbCheck(cfg, "w1", 3, nil, false, true, &stdout, &stderr); err != nil {
		t.Fatalf("check: %v stderr=%s", err, stderr.String())
	}
	var report pcbCheckReport
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if report.Summary.CopperNearEdge != 1 {
		t.Fatalf("11 mil gap to the center line must be flagged under the 11.8 mil rule: summary=%+v findings=%+v", report.Summary, report.Findings)
	}
}

func TestPcbCheckReportsUnknownStaticFillAndAnchorsKnownFill(t *testing.T) {
	cfg := newClearanceCheckFixture(t, 20, func(results map[string]map[string]any) {
		results["pcb.components.list"] = map[string]any{
			"components": []any{
				map[string]any{
					"primitiveId": "u1", "designator": "U1", "name": "ic", "layer": 1, "x": 0, "y": 0, "rotation": 0,
					"pads": []any{
						map[string]any{"primitiveId": "p1", "padNumber": "1", "net": "+5V", "layer": 1, "x": 0, "y": 0, "shape": []any{"RECT", 20, 20, 0}, "rotation": 0, "width": 20, "height": 20},
						map[string]any{"primitiveId": "p2", "padNumber": "2", "net": "+5V", "layer": 1, "x": 200, "y": 0, "shape": []any{"RECT", 20, 20, 0}, "rotation": 0, "width": 20, "height": 20},
					},
				},
			},
		}
		results["pcb.line.list"] = map[string]any{
			"lines": []any{
				map[string]any{"primitiveId": "t1", "net": "+5V", "layer": 1, "startX": 0, "startY": 0, "endX": 60, "endY": 0, "lineWidth": 6},
			},
			"arcs": []any{}, "arcsAvailable": true,
		}
		results["pcb.fill.list"] = map[string]any{
			"fills": []any{
				map[string]any{
					"primitiveId": "f1", "net": "+5V", "layer": 1, "geometryAvailable": true,
					"source": []any{40.0, -20.0, "L", 220.0, -20.0, 220.0, 20.0, 40.0, 20.0},
				},
				map[string]any{
					"primitiveId": "f-unknown", "net": "", "layer": 1, "geometryAvailable": true,
					"source": []any{300.0, 0.0, "L", 320.0, 0.0, 320.0, 20.0, 300.0, 20.0},
				},
			},
		}
	})
	var stdout, stderr bytes.Buffer
	if err := runPcbCheck(cfg, "w1", 3, nil, false, true, &stdout, &stderr); err != nil {
		t.Fatalf("check: %v stderr=%s", err, stderr.String())
	}
	var report pcbCheckReport
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if report.Summary.DanglingEnds != 0 || report.Summary.PowerNotPoured != 0 {
		t.Fatalf("known static FILL should clear dangling-end and power-not-poured: summary=%+v findings=%+v", report.Summary, report.Findings)
	}
	if !strings.Contains(strings.Join(report.Limitations, "\n"), "empty netName") {
		t.Fatalf("unknown-net static FILL must be noted in limitations: %v", report.Limitations)
	}
}

func TestPcbCheckFlagsTrackAndViaNearFootprintNPTHHole(t *testing.T) {
	comp, src := usbcFootprintHoleFixture(t)
	rawCompBytes, err := json.Marshal(map[string]any{
		"primitiveId": comp.ID,
		"designator":  comp.Designator,
		"name":        comp.Name,
		"layer":       comp.Layer,
		"x":           comp.X,
		"y":           comp.Y,
		"rotation":    comp.Rotation,
		"pads":        []any{},
	})
	if err != nil {
		t.Fatal(err)
	}
	var rawComp map[string]any
	_ = json.Unmarshal(rawCompBytes, &rawComp)
	// Reuse original captured pads verbatim from fixture file.
	origRaw, err := os.ReadFile("testdata/pcb_polygon_pad/usb-c-component.json")
	if err != nil {
		t.Fatal(err)
	}
	_ = json.Unmarshal(origRaw, &rawComp)

	pegX, pegY := comp.X-114.17, comp.Y+47.465
	cfg := newClearanceCheckFixture(t, 20, func(results map[string]map[string]any) {
		results["pcb.outline.get"] = map[string]any{
			"bbox": map[string]any{"minX": comp.X - 500, "minY": comp.Y - 500, "maxX": comp.X + 500, "maxY": comp.Y + 500},
		}
		results["pcb.drc.rules"] = map[string]any{
			"rules": map[string]any{
				"config": map[string]any{
					"Physics": mnav(ceshiRuleResult(), "rules", "config", "Physics"),
					"Spacing": map[string]any{
						"Safe Spacing": map[string]any{
							"copperThickness1oz": map[string]any{
								"unit": "mm",
								"row":  []any{"Track", "SMD Pad", "Copper/Plane Zone", "Board Outline", "Hole"},
								"tables": map[string]any{
									"1": map[string]any{
										"content": []any{
											[]any{0.10199878},
											[]any{0.15200122, 0.15200122},
											[]any{0.254, 0.254, 0.254},
											[]any{0.29972, 0.29972, 0.254, 0.29972},
											[]any{0.17526, 0.17526, 0.17526, 0.17526, 0.17526}, // Hole↔Track ≈ 6.9 mil
										},
									},
								},
							},
						},
					},
				},
			},
		}
		results["pcb.components.list"] = map[string]any{"components": []any{rawComp}}
		results["pcb.footprint.holes"] = footprintHolesResult(comp, src)
		results["pcb.line.list"] = map[string]any{
			"lines": []any{
				// Bottom track running 18 mil right of peg e55 center: 18 - 11.811 - 3 = 3.19 mil < 6.9 mil.
				map[string]any{"primitiveId": "t-peg", "net": "DP", "layer": 2, "startX": pegX + 18, "startY": pegY - 40, "endX": pegX + 18, "endY": pegY + 40, "lineWidth": 6},
			},
			"arcs": []any{}, "arcsAvailable": true,
		}
		results["pcb.via.list"] = map[string]any{
			"vias": []any{
				// Via 26 mil left of peg e55 center: 26 - 11.811 - 12 = 2.19 mil < 6.9 mil.
				map[string]any{"primitiveId": "v-peg", "net": "GND", "x": pegX - 26, "y": pegY, "holeDiameter": 12, "diameter": 24},
			},
		}
	})
	var stdout, stderr bytes.Buffer
	err = runPcbCheck(cfg, "w1", 3, nil, true, true, &stdout, &stderr)
	if err == nil {
		t.Fatalf("expected strict pcb check failure for track+via near NPTH peg: stdout=%s", stdout.String())
	}
	var report pcbCheckReport
	if decErr := json.Unmarshal(stdout.Bytes(), &report); decErr != nil {
		t.Fatalf("decode report: %v", decErr)
	}
	if report.Summary.Clearance < 2 {
		t.Fatalf("expected clearance findings for both track and via near NPTH peg, got summary=%+v findings=%+v", report.Summary, report.Findings)
	}
	joined := ""
	for _, f := range report.Findings {
		joined += f.Message + "\n"
	}
	if !strings.Contains(joined, "footprint NPTH drill") {
		t.Fatalf("expected footprint NPTH drill finding message, got:\n%s", joined)
	}
}

func TestPcbCheckMarksIncompleteOnUnknownFootprintHole(t *testing.T) {
	comp, src := usbcFootprintHoleFixture(t)
	origRaw, err := os.ReadFile("testdata/pcb_polygon_pad/usb-c-component.json")
	if err != nil {
		t.Fatal(err)
	}
	var rawComp map[string]any
	_ = json.Unmarshal(origRaw, &rawComp)
	// Break source transform verification by marking the footprint source unknown.
	badSrc := map[string]any{
		"key":    src["key"],
		"status": "unknown",
		"reason": "unreadable footprint source",
	}
	cfg := newClearanceCheckFixture(t, 20, func(results map[string]map[string]any) {
		results["pcb.components.list"] = map[string]any{"components": []any{rawComp}}
		results["pcb.footprint.holes"] = map[string]any{
			"components": []any{map[string]any{"primitiveId": comp.ID, "designator": comp.Designator, "footprintKey": src["key"]}},
			"footprints": []any{badSrc},
		}
	})
	var stdout, stderr bytes.Buffer
	if err := runPcbCheck(cfg, "w1", 3, nil, false, true, &stdout, &stderr); err != nil {
		t.Fatalf("check failed unexpectedly: %v stderr=%s", err, stderr.String())
	}
	var report pcbCheckReport
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !report.Incomplete {
		t.Fatalf("expected incomplete=true when pcb.footprint.holes reports unreadable source: %+v", report)
	}
}
