package app

import (
	"encoding/json"
	"math"
	"os"
	"strings"
	"testing"
)

// usbcFootprintHoleFixture pairs the real TYPE-C-31-M-12 board instance
// (testdata/pcb_polygon_pad) with its native footprint source record, as
// `pcb.footprint.holes` returns it (testdata/pcb_footprint_holes).
func usbcFootprintHoleFixture(t *testing.T) (boardComp, map[string]any) {
	t.Helper()
	raw, err := os.ReadFile("testdata/pcb_polygon_pad/usb-c-component.json")
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	comps := parseBoardComponents(map[string]any{"components": []any{m}})
	if len(comps) != 1 {
		t.Fatalf("fixture component not parsed: %d", len(comps))
	}
	srcRaw, err := os.ReadFile("testdata/pcb_footprint_holes/type-c-31-m-12-footprint.json")
	if err != nil {
		t.Fatal(err)
	}
	var src map[string]any
	if err := json.Unmarshal(srcRaw, &src); err != nil {
		t.Fatal(err)
	}
	return comps[0], src
}

func footprintHolesResult(comp boardComp, src map[string]any) map[string]any {
	return map[string]any{
		"components": []any{map[string]any{"primitiveId": comp.ID, "designator": comp.Designator, "footprintKey": src["key"]}},
		"footprints": []any{src},
	}
}

// #406 ②: the two Ø0.6 mm NPTH pegs of TYPE-C-31-M-12 are footprint fills,
// absent from the pad list; they are placed on the board after the transform
// reproduces all 16 captured pads.
func TestFootprintHolesPlacesUSBCNPTHPegs(t *testing.T) {
	comp, src := usbcFootprintHoleFixture(t)
	holes, problems := parseFootprintHoles(footprintHolesResult(comp, src), []boardComp{comp})
	if len(problems) != 0 || len(holes) != 2 {
		t.Fatalf("holes=%+v problems=%v", holes, problems)
	}
	want := map[string][2]float64{"e55": {comp.X - 114.17, comp.Y + 47.465}, "e56": {comp.X + 114.17, comp.Y + 47.465}}
	for _, h := range holes {
		g := h.HoleGeometry
		if h.Status != "available" || g == nil || h.SourceLayer != 12 || h.Designator != comp.Designator {
			t.Fatalf("hole = %+v", h)
		}
		w := want[h.SourceID]
		if math.Abs(g.CenterX-w[0]) > 1e-3 || math.Abs(g.CenterY-w[1]) > 1e-3 || g.DiameterMil != 23.622 || g.Kind != "ROUND" || g.Plated == nil || *g.Plated {
			t.Fatalf("hole %s geometry = %+v, want center %v Ø23.622 non-plated", h.SourceID, g, w)
		}
	}
}

// Rotated and bottom-side instances: pads and holes move together under the
// same transform (rotation sense verified live at -90°, 2026-12-03).
func TestFootprintHolesFollowRotationAndSide(t *testing.T) {
	base, src := usbcFootprintHoleFixture(t)
	sourcePads := src["pads"].([]any)
	for _, tc := range []struct {
		layer int
		rot   float64
	}{{1, -90}, {1, 180}, {2, 0}, {2, 90}} {
		comp := base
		comp.Layer, comp.Rotation = tc.layer, tc.rot
		comp.Pads = nil
		for _, raw := range sourcePads {
			p := raw.(map[string]any)
			x, y := footprintPlace(comp, p["x"].(float64), p["y"].(float64))
			comp.Pads = append(comp.Pads, boardPad{Number: p["number"].(string), X: x + 0.03, Y: y - 0.03})
		}
		holes, problems := parseFootprintHoles(footprintHolesResult(comp, src), []boardComp{comp})
		if len(problems) != 0 || len(holes) != 2 || holes[0].Status != "available" {
			t.Fatalf("layer %d rot %v: holes=%+v problems=%v", tc.layer, tc.rot, holes, problems)
		}
		x, y := footprintPlace(comp, -114.17, 47.465)
		if g := holes[0].HoleGeometry; math.Abs(g.CenterX-x) > 1e-3 || math.Abs(g.CenterY-y) > 1e-3 {
			t.Fatalf("layer %d rot %v: e55 at (%v,%v), want (%v,%v)", tc.layer, tc.rot, g.CenterX, g.CenterY, x, y)
		}
	}
}

// A transform that does not reproduce the captured pads (here: the pose says
// 90° but the pads were captured at 0°) never yields a hole position.
func TestFootprintHolesUnverifiedTransformStaysUnknown(t *testing.T) {
	comp, src := usbcFootprintHoleFixture(t)
	comp.Rotation = 90
	holes, problems := parseFootprintHoles(footprintHolesResult(comp, src), []boardComp{comp})
	if len(problems) != 0 || len(holes) != 2 {
		t.Fatalf("holes=%+v problems=%v", holes, problems)
	}
	for _, h := range holes {
		if h.Status != "unknown" || h.HoleGeometry != nil || !strings.Contains(h.Reason, "does not reproduce captured pad") {
			t.Fatalf("unverified placement must stay unknown: %+v", h)
		}
	}
}

func TestFootprintHolesReportsUnreadableAndUndecodedSources(t *testing.T) {
	comp, src := usbcFootprintHoleFixture(t)
	unreadable := map[string]any{"key": src["key"], "status": "unknown", "reason": "getFootprintFileByFootprintUuid timed out"}
	holes, problems := parseFootprintHoles(footprintHolesResult(comp, unreadable), []boardComp{comp})
	if len(holes) != 0 || len(problems) != 1 || !strings.Contains(problems[0], "timed out") {
		t.Fatalf("unreadable source: holes=%+v problems=%v", holes, problems)
	}

	unreadable["reasonCode"] = "unsupported-format"
	unreadable["reason"] = "system library returned a V2 array log"
	_, problems = parseFootprintHoles(footprintHolesResult(comp, unreadable), []boardComp{comp})
	if len(problems) != 1 || !strings.Contains(problems[0], "unsupported-format") {
		t.Fatalf("reason code must identify the failure kind: %v", problems)
	}

	src["fills"] = []any{map[string]any{"id": "e9", "layer": 12.0, "path": []any{[]any{0.0, 0.0, "L", 10.0, 0.0, 10.0, 10.0}}}}
	holes, problems = parseFootprintHoles(footprintHolesResult(comp, src), []boardComp{comp})
	if len(problems) != 0 || len(holes) != 1 || holes[0].Status != "unknown" || !strings.Contains(holes[0].Reason, "only a CIRCLE") {
		t.Fatalf("non-circular fill: holes=%+v problems=%v", holes, problems)
	}

	other := comp
	other.ID, other.Designator = "other", "J2"
	_, problems = parseFootprintHoles(footprintHolesResult(comp, src), []boardComp{comp, other})
	if len(problems) != 1 || !strings.Contains(problems[0], "J2") {
		t.Fatalf("component missing from inventory must be reported: %v", problems)
	}
}

// #448: a standard optical mark point is one SMD pad and no footprint fill.
// A readable empty source must stay a clean zero-hole conclusion, not a
// board-wide unknown caused only by the source's format/version.
func TestFootprintHolesNoFillFootprintIsNotAProblem(t *testing.T) {
	comp, _ := usbcFootprintHoleFixture(t)
	comp.Pads = []boardPad{{Number: "1", X: comp.X, Y: comp.Y, Layer: 1}}
	comp.Layer, comp.Rotation = 1, 0
	src := map[string]any{
		"key": "73fd41b301874c8da0eb9ddda973ba19|0819f05c4eef4c71ace90d822a990e87",
		"status": "available", "sourceKind": "project-epro2",
		"pads":  []any{map[string]any{"number": "1", "x": 0.0, "y": 0.0, "layer": 1.0}},
		"fills": []any{},
	}
	holes, problems := parseFootprintHoles(footprintHolesResult(comp, src), []boardComp{comp})
	if len(holes) != 0 || len(problems) != 0 {
		t.Fatalf("zero-hole footprint: holes=%+v problems=%v", holes, problems)
	}
}

// pcb dump --include-copper records footprintHoles; a board whose footprints
// carry no hole fills is "available" with none, a failed read stays unknown.
func TestBoardSnapshotFootprintHolesAvailability(t *testing.T) {
	cfg := captureFixture(t, func(action string, response map[string]any) {
		if action == "pcb.footprint.holes" {
			response["result"] = map[string]any{"components": []any{}, "footprints": []any{}}
		}
	})
	s, err := fetchBoardSnapshot(cfg, "window", boardSnapshotOpts{withCopper: true})
	if err != nil || s.Availability["footprintHoles"] != "available" || len(s.FootprintHoles) != 0 {
		t.Fatalf("err=%v availability=%v holes=%v", err, s.Availability, s.FootprintHoles)
	}

	cfg = captureFixture(t, func(action string, response map[string]any) {
		if action == "pcb.footprint.holes" {
			response["ok"], response["result"] = false, nil
			response["error"] = map[string]any{"code": "UNKNOWN_ACTION", "message": "old connector"}
		}
	})
	s, err = fetchBoardSnapshot(cfg, "window", boardSnapshotOpts{withCopper: true})
	if err != nil || s.Availability["footprintHoles"] != "unknown" || !strings.Contains(strings.Join(s.Partial, "\n"), "footprint holes unreadable") {
		t.Fatalf("err=%v availability=%v partial=%v", err, s.Availability, s.Partial)
	}
}

func m2StandoffFixture(t *testing.T) (boardComp, map[string]any) {
	t.Helper()
	raw, err := os.ReadFile("testdata/pcb_footprint_holes/m2-4-2.5-component.json")
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	comps := parseBoardComponents(map[string]any{"components": []any{m}})
	if len(comps) != 1 {
		t.Fatalf("fixture component not parsed: %d", len(comps))
	}
	srcRaw, err := os.ReadFile("testdata/pcb_footprint_holes/m2-4-2.5-footprint.json")
	if err != nil {
		t.Fatal(err)
	}
	var src map[string]any
	if err := json.Unmarshal(srcRaw, &src); err != nil {
		t.Fatal(err)
	}
	return comps[0], src
}

// D-11: M2*4*2.5 (C9900010428) encodes its Multi-layer drill fill as a flat
// 1-D array ["CIRCLE", x, y, r] instead of nested [["CIRCLE", x, y, r]].
func TestFootprintHolesDecodesFlatCircleM2Standoff(t *testing.T) {
	base, src := m2StandoffFixture(t)
	// Base 0° instance uses the exact captured coordinates.
	holes, problems := parseFootprintHoles(footprintHolesResult(base, src), []boardComp{base})
	if len(problems) != 0 || len(holes) != 1 {
		t.Fatalf("holes=%+v problems=%v", holes, problems)
	}
	h := holes[0]
	if h.Status != "available" || h.SourceID != "e13" || h.SourceLayer != 12 || h.HoleGeometry == nil {
		t.Fatalf("hole = %+v", h)
	}
	g := h.HoleGeometry
	if g.Kind != "ROUND" || g.Plated == nil || *g.Plated || g.DiameterMil != 110.236 ||
		math.Abs(g.CenterX-170) > 1e-3 || math.Abs(g.CenterY-1010) > 1e-3 {
		t.Fatalf("unexpected M2 hole geometry: %+v", g)
	}

	sourcePads := src["pads"].([]any)
	for _, tc := range []struct {
		layer int
		rot   float64
	}{{1, 90}, {1, 180}, {1, 270}, {2, 0}, {2, 90}} {
		comp := base
		comp.Layer, comp.Rotation = tc.layer, tc.rot
		comp.Pads = nil
		for _, raw := range sourcePads {
			p := raw.(map[string]any)
			x, y := footprintPlace(comp, p["x"].(float64), p["y"].(float64))
			comp.Pads = append(comp.Pads, boardPad{Number: p["number"].(string), X: x, Y: y, Layer: tc.layer})
		}
		holes, problems = parseFootprintHoles(footprintHolesResult(comp, src), []boardComp{comp})
		if len(problems) != 0 || len(holes) != 1 || holes[0].Status != "available" {
			t.Fatalf("layer %d rot %v: holes=%+v problems=%v", tc.layer, tc.rot, holes, problems)
		}
		wx, wy := footprintPlace(comp, -0.072, -0.058)
		if hg := holes[0].HoleGeometry; math.Abs(hg.CenterX-wx) > 1e-3 || math.Abs(hg.CenterY-wy) > 1e-3 {
			t.Fatalf("layer %d rot %v: got (%v,%v), want (%v,%v)", tc.layer, tc.rot, hg.CenterX, hg.CenterY, wx, wy)
		}
	}
}

func TestFootprintHolesDecodesMultiDisjointCirclesAndTwoArcCircle(t *testing.T) {
	comp, src := usbcFootprintHoleFixture(t)
	src["fills"] = []any{
		map[string]any{
			"id": "e70", "layer": 12.0,
			"path": []any{
				[]any{"CIRCLE", -100.0, 0.0, 10.0},
				[]any{"CIRCLE", 100.0, 0.0, 12.5},
			},
		},
		map[string]any{
			"id": "e71", "layer": 47.0,
			"path": []any{0.0, -20.0, "ARC", 180.0, 0.0, 20.0, "ARC", 180.0, 0.0, -20.0},
		},
	}
	holes, problems := parseFootprintHoles(footprintHolesResult(comp, src), []boardComp{comp})
	if len(problems) != 0 || len(holes) != 3 {
		t.Fatalf("holes=%+v problems=%v", holes, problems)
	}
	if holes[0].SourceID != "e70#0" || holes[0].Status != "available" || holes[0].HoleGeometry.DiameterMil != 20 {
		t.Fatalf("unexpected hole[0]: %+v", holes[0])
	}
	if holes[1].SourceID != "e70#1" || holes[1].Status != "available" || holes[1].HoleGeometry.DiameterMil != 25 {
		t.Fatalf("unexpected hole[1]: %+v", holes[1])
	}
	if holes[2].SourceID != "e71" || holes[2].SourceLayer != 47 || holes[2].Status != "available" || holes[2].HoleGeometry.DiameterMil != 40 {
		t.Fatalf("unexpected hole[2]: %+v", holes[2])
	}
}

func TestFootprintHolesRejectsConcentricAndReportsStructuredDiagnostics(t *testing.T) {
	comp, src := usbcFootprintHoleFixture(t)
	// Concentric ring must stay unknown instead of becoming two independent drills.
	src["fills"] = []any{
		map[string]any{
			"id": "e80", "layer": 12.0,
			"path": []any{
				[]any{"CIRCLE", 0.0, 0.0, 30.0},
				[]any{"CIRCLE", 0.0, 0.0, 15.0},
			},
		},
		map[string]any{
			"id": "e81", "layer": 12.0,
			"path": []any{
				[]any{0.0, 0.0, "L", 10.0, 0.0, 10.0, 10.0},
				[]any{0.0, 0.0, "ARC", 90.0, 5.0, 5.0},
			},
		},
	}
	holes, problems := parseFootprintHoles(footprintHolesResult(comp, src), []boardComp{comp})
	if len(problems) != 0 || len(holes) != 2 {
		t.Fatalf("holes=%+v problems=%v", holes, problems)
	}
	if holes[0].Status != "unknown" || !strings.Contains(holes[0].Reason, "overlapping/concentric") {
		t.Fatalf("expected concentric rejection, got %+v", holes[0])
	}
	if holes[1].Status != "unknown" || !strings.Contains(holes[1].Reason, "contours=2") || !strings.Contains(holes[1].Reason, "L,ARC") {
		t.Fatalf("expected structured contour/token diagnostics, got %+v", holes[1])
	}
}
