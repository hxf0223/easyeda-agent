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
