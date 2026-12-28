package schreview

import (
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCaptureScreenshots_SafetyInvariants(t *testing.T) {
	dir := t.TempDir()
	svgGood := `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 -500 500 500" width="500" height="500"><line x1="0" y1="0" x2="10" y2="10"/></svg>`
	svgWrongVB := `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 -999 999 999" width="999" height="999"></svg>`
	_ = os.WriteFile(filepath.Join(dir, "page-A__P1.svg"), []byte(svgGood), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "page-B__P1.svg"), []byte(svgWrongVB), 0o644)

	pw, ph := 500.0, 500.0
	model := &Model{
		Components: []Component{
			{UID: "u1", Designator: "U1", Page: "A / P1", PageKey: "A__P1"},
			{UID: "u2", Designator: "R1", Page: "A / P1", PageKey: "A__P1"},
			{UID: "u3", Designator: "C1", Page: "B / P1", PageKey: "B__P1"},
			{UID: "u_bad", Designator: "U9", Page: "A / P1", PageKey: "A__P1"},
		},
		Geometry: &Geometry{
			Pages: map[string]PageGeometry{
				"A__P1": {
					PageName: "P1", SchematicName: "A", PageFileKey: "A__P1",
					PageWidth: &pw, PageHeight: &ph,
					SVGPath: "page-A__P1.svg", SVGViewBox: "0 -500 500 500",
					Components: map[string]ComponentGeometry{
						"u1":    {UID: "u1", Designator: "U1", BBox: &BBox{MinX: 10, MinY: 10, MaxX: 40, MaxY: 40}},
						"u2":    {UID: "u2", Designator: "R1", BBox: &BBox{MinX: 460, MinY: 460, MaxX: 490, MaxY: 490}},
						"u_bad": {UID: "u_bad", Designator: "U9", BBox: &BBox{MinX: math.NaN(), MinY: 0, MaxX: 10, MaxY: 10}},
					},
				},
				"B__P1": {
					PageName: "P1", SchematicName: "B", PageFileKey: "B__P1",
					SVGPath: "page-B__P1.svg", SVGViewBox: "0 -500 500 500", // intentional mismatch vs svgWrongVB
					Components: map[string]ComponentGeometry{
						"u1": {UID: "u1", Designator: "WRONG_DES", BBox: &BBox{MinX: 10, MinY: 10, MaxX: 20, MaxY: 20}},
						"u3": {UID: "u3", Designator: "C1", BBox: &BBox{MinX: 10, MinY: 10, MaxX: 50, MaxY: 50}},
					},
				},
			},
		},
	}

	findings := []Finding{
		// 1. Valid crop across >70% page area: falls back to first component box (u1).
		{ID: "F-001", Severity: "P0", Location: Location{Pages: []string{"A / P1"}, UIDs: []string{"u1", "u2"}, Designators: []string{"U1", "R1"}}},
		// 2. ViewBox mismatch must placeholder (never draw wrong box).
		{ID: "F-002", Severity: "P2", Location: Location{Pages: []string{"B / P1"}, UIDs: []string{"u3"}, Designators: []string{"C1"}}},
		// 3. UID/designator collision on B__P1 rejected; matches A__P1 instead!
		{ID: "F-003", Severity: "P1", Location: Location{Pages: []string{"B / P1"}, UIDs: []string{"u1"}, Designators: []string{"U1"}}},
		// 4. Degenerate NaN bbox must placeholder.
		{ID: "F-004", Severity: "P2", Location: Location{Pages: []string{"A / P1"}, UIDs: []string{"u_bad"}, Designators: []string{"U9"}}},
	}

	out, sum := CaptureScreenshots(model, findings, CaptureOptions{OutDir: dir, MaxScreenshots: 1})
	if sum.Generated != 2 || sum.Failed != 2 {
		t.Fatalf("unexpected capture summary: %+v", sum)
	}
	if out[0].Screenshot.Status != "ok" {
		t.Fatalf("F-001 expected ok, got %+v", out[0].Screenshot)
	}
	svg1, _ := os.ReadFile(filepath.Join(dir, out[0].Screenshot.Path))
	if !strings.Contains(string(svg1), "#DC2626") || !strings.Contains(string(svg1), `viewBox="-30 -80 110 110"`) {
		t.Fatalf("F-001 did not fall back to first box region or missing red rect:\n%s", string(svg1))
	}
	if out[1].Screenshot.Status != "failed" || !strings.Contains(out[1].Screenshot.Reason, "SVG") {
		t.Fatalf("F-002 expected viewBox mismatch placeholder, got %+v", out[1].Screenshot)
	}
	if out[2].Screenshot.Status != "ok" || out[2].Screenshot.Page != "A / P1" {
		t.Fatalf("F-003 should resolve to verified A / P1 instead of colliding B__P1, got %+v", out[2].Screenshot)
	}
	if out[3].Screenshot.Status != "failed" {
		t.Fatalf("F-004 expected failed placeholder for NaN bbox, got %+v", out[3].Screenshot)
	}
}

func TestCaptureScreenshots_HighFanoutPowerNetFallback(t *testing.T) {
	dir := t.TempDir()
	svg := `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 -500 500 500" width="500" height="500"></svg>`
	_ = os.WriteFile(filepath.Join(dir, "page-S__LOAD.svg"), []byte(svg), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "page-S__POWER.svg"), []byte(svg), 0o644)

	var netPins []NetPinRef
	var comps []Component
	loadComps := map[string]ComponentGeometry{}
	pwrComps := map[string]ComponentGeometry{}
	for i := 1; i <= 15; i++ {
		uid := "r_" + string(rune('a'+i-1))
		des := "R" + string(rune('0'+i%10))
		cat := "resistor"
		if i == 15 {
			uid, des, cat = "u_reg", "U_REG", "regulator"
		}
		comps = append(comps, Component{UID: uid, Designator: des, Category: cat})
		netPins = append(netPins, NetPinRef{UID: uid, Designator: des, Pin: "1"})
		if i <= 13 {
			loadComps[uid] = ComponentGeometry{UID: uid, Designator: des, BBox: &BBox{MinX: 10, MinY: 10, MaxX: 30, MaxY: 30}}
		} else {
			pwrComps[uid] = ComponentGeometry{UID: uid, Designator: des, BBox: &BBox{MinX: 20, MinY: 20, MaxX: 60, MaxY: 60}}
		}
	}

	model := &Model{
		Components: comps,
		Nets: []Net{
			{Name: "+8V", IsPower: true, PinCount: len(netPins), Pins: netPins},
		},
		Geometry: &Geometry{
			Pages: map[string]PageGeometry{
				"S__LOAD": {
					PageName: "LOAD", SchematicName: "S", PageFileKey: "S__LOAD",
					SVGPath: "page-S__LOAD.svg", SVGViewBox: "0 -500 500 500",
					Components: loadComps,
				},
				"S__POWER": {
					PageName: "POWER", SchematicName: "S", PageFileKey: "S__POWER",
					SVGPath: "page-S__POWER.svg", SVGViewBox: "0 -500 500 500",
					Components: pwrComps,
				},
				"__current__": {
					PageName: "LOAD", SchematicName: "S", PageFileKey: "S__LOAD",
					SVGPath: "page-S__LOAD.svg", SVGViewBox: "0 -500 500 500",
					Components: loadComps,
				},
			},
		},
	}

	findings := []Finding{
		{ID: "F-007", Severity: "P2", RuleID: "R007", Location: Location{Nets: []string{"+8V"}}},
	}
	out, sum := CaptureScreenshots(model, findings, CaptureOptions{OutDir: dir, MaxScreenshots: 10})
	if sum.Generated != 1 || sum.Failed != 0 {
		t.Fatalf("expected high-fanout power net crop to succeed, got %+v", sum)
	}
	if out[0].Screenshot.Status != "ok" || out[0].Screenshot.Page != "S / POWER" {
		t.Fatalf("expected representative source page S / POWER, got %+v", out[0].Screenshot)
	}
	cropBytes, _ := os.ReadFile(filepath.Join(dir, out[0].Screenshot.Path))
	if !strings.Contains(string(cropBytes), `data-uid="u_reg"`) {
		t.Fatalf("expected regulator u_reg red box in cropped SVG, got:\n%s", string(cropBytes))
	}
}
