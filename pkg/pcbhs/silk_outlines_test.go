package pcbhs

import (
	"archive/zip"
	"encoding/json"
	"encoding/xml"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func silkStroke(compID string, y float64, side, primID string, halfW float64) SilkOutlineShape {
	return SilkOutlineShape{
		Side: side, CompID: compID, Ref: compID, PrimID: primID,
		Points: []Point{{0, y}, {1, y}}, HalfWidthMM: halfW,
	}
}

func TestSilkOutlines_GeometryParity(t *testing.T) {
	// Parallel ink: overlap / touch / clearance / pass.
	c1, err := CheckSilkOutlineConflicts([]SilkOutlineShape{silkStroke("a", 0, "T", "p", 0.05), silkStroke("b", 0.098, "T", "p", 0.05)}, 0)
	if err != nil || len(c1) != 1 || c1[0].State != "overlap" {
		t.Fatalf("expected overlap, got %+v err=%v", c1, err)
	}
	c2, _ := CheckSilkOutlineConflicts([]SilkOutlineShape{silkStroke("a", 0, "T", "p", 0.05), silkStroke("b", 0.10, "T", "p", 0.05)}, 0)
	if len(c2) != 1 || c2[0].State != "touch" {
		t.Fatalf("expected touch, got %+v", c2)
	}
	c3, _ := CheckSilkOutlineConflicts([]SilkOutlineShape{silkStroke("a", 0, "T", "p", 0.05), silkStroke("b", 0.199, "T", "p", 0.05)}, 0.10)
	if len(c3) != 1 || c3[0].State != "clearance" || math.Abs(c3[0].GapMM-0.099) > 1e-4 {
		t.Fatalf("expected clearance 0.099, got %+v", c3)
	}
	c4, _ := CheckSilkOutlineConflicts([]SilkOutlineShape{silkStroke("a", 0, "T", "p", 0.05), silkStroke("b", 0.20, "T", "p", 0.05)}, 0.10)
	if len(c4) != 0 {
		t.Fatalf("expected clean at exact margin, got %+v", c4)
	}

	// Same component ignored, opposite side ignored, dedup counts hits=2.
	pair := []SilkOutlineShape{
		silkStroke("a", 0, "T", "p1", 0.05),
		silkStroke("a", 0, "T", "p2", 0.05),
		silkStroke("b", 0, "B", "p1", 0.05),
	}
	if got, _ := CheckSilkOutlineConflicts(pair, 0.10); len(got) != 0 {
		t.Fatalf("expected no conflicts, got %+v", got)
	}
	if got, _ := CheckSilkOutlineConflicts(append(pair, silkStroke("b", 0, "T", "p2", 0.05)), 0.10); len(got) != 1 || got[0].Hits != 2 {
		t.Fatalf("expected 1 deduped conflict with hits=2, got %+v", got)
	}

	// ARC path crossing (matches upstream test_arc_and_crossing).
	pts, closed, filled, hw, err := ParseSilkPrimitive("POLY", map[string]any{
		"path": []any{0, 0, "ARC", 180, 100, 0}, "width": 4,
	})
	if err != nil {
		t.Fatal(err)
	}
	minY := pts[0].Y
	for _, p := range pts {
		if p.Y < minY {
			minY = p.Y
		}
	}
	if math.Abs(minY-(-1.27)) > 1e-3 {
		t.Fatalf("expected arc minY=-1.27, got %v", minY)
	}
	arcShape := SilkOutlineShape{Side: "T", CompID: "a", Ref: "a", PrimID: "k", Points: pts, Closed: closed, Filled: filled, HalfWidthMM: hw}
	other := SilkOutlineShape{Side: "T", CompID: "b", Ref: "b", PrimID: "k", Points: []Point{{1.27, -1.6}, {1.27, -1.12}}, HalfWidthMM: 0.05}
	if got, _ := CheckSilkOutlineConflicts([]SilkOutlineShape{arcShape, other}, 0); len(got) != 1 || got[0].State != "overlap" {
		t.Fatalf("expected arc overlap, got %+v", got)
	}
	inside := SilkOutlineShape{Side: "T", CompID: "b", Ref: "b", PrimID: "k", Points: []Point{{1.27, 0}}, HalfWidthMM: 0.05}
	if got, _ := CheckSilkOutlineConflicts([]SilkOutlineShape{arcShape, inside}, 0); len(got) != 0 {
		t.Fatalf("expected open arc center point clean, got %+v", got)
	}

	// CIRCLE + SOLID FILL overlap.
	cPts, cClosed, cFilled, cHW, err := ParseSilkPrimitive("POLY", map[string]any{"path": []any{"CIRCLE", 0, 0, 50}, "width": 6})
	if err != nil {
		t.Fatal(err)
	}
	fPts, fClosed, fFilled, fHW, err := ParseSilkPrimitive("FILL", map[string]any{"path": []any{[]any{45, 0, "L", 60, 0, 60, 10, 45, 10, 45, 0}}})
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := CheckSilkOutlineConflicts([]SilkOutlineShape{
		{Side: "B", CompID: "u", Ref: "U", PrimID: "k", Points: cPts, Closed: cClosed, Filled: cFilled, HalfWidthMM: cHW},
		{Side: "B", CompID: "v", Ref: "V", PrimID: "a", Points: fPts, Closed: fClosed, Filled: fFilled, HalfWidthMM: fHW},
	}, 0); len(got) != 1 {
		t.Fatalf("expected circle+fill conflict, got %+v", got)
	}

	// Bottom side flip before rotation (matches upstream test_flip_before_rotation).
	p, err := SilkPoseTransform(Point{3, 4}, 100, 200, 90, 2)
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(p.X-6.54) > 1e-6 || math.Abs(p.Y-8.08) > 1e-6 {
		t.Fatalf("expected (6.54, 8.08), got (%v, %v)", p.X, p.Y)
	}
}

func writeSilkFixtureArchive(t *testing.T, path string, visible bool, unknown bool) {
	t.Helper()
	var lines []string
	add := func(typ string, id any, v map[string]any) {
		h, _ := json.Marshal(map[string]any{"type": typ, "id": id})
		b, _ := json.Marshal(v)
		lines = append(lines, string(h)+"||"+string(b)+"|")
	}
	add("DOCHEAD", nil, map[string]any{"docType": "FOOTPRINT", "uuid": "CAP"})
	add("POLY", "p", map[string]any{"layerId": 3, "width": 4, "path": []any{0, 0, "L", 40, 0}})
	add("STRING", "txt", map[string]any{"layerId": 3, "text": "C500", "x": 0, "y": 0})
	if unknown {
		add("POLY", "z", map[string]any{"layerId": 3, "width": 4, "path": []any{"???"}})
	}
	add("DOCHEAD", nil, map[string]any{"docType": "PCB", "uuid": "PCB1"})
	for k, y := range []float64{0, 3, 12} {
		uid := "id" + string(rune('0'+k))
		name := "C50" + string(rune('6'+k))
		add("COMPONENT", uid, map[string]any{"x": 0, "y": y, "layerId": 1, "angle": 0})
		add("ATTR", uid+"a", map[string]any{"parentId": uid, "key": "Footprint", "value": "CAP"})
		add("ATTR", uid+"b", map[string]any{"parentId": uid, "key": "Designator", "value": name, "layerId": 3, "x": 0, "y": 0, "valueVisible": visible})
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	zw := zip.NewWriter(f)
	w, err := zw.Create("test.epru")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte(strings.Join(lines, "\n"))); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestAnalyzeSilkOutlinesFile_ArchiveDrillsAndSVG(t *testing.T) {
	dir := t.TempDir()
	epro := filepath.Join(dir, "case.epro2")
	writeSilkFixtureArchive(t, epro, true, false)
	repVis, svg, err := AnalyzeSilkOutlinesFile(epro, SilkOutlineOptions{MarginMM: 0.10})
	if err != nil {
		t.Fatal(err)
	}
	if repVis.Code != 2 || len(repVis.Conflicts) != 1 || repVis.Conflicts[0].RefB != "C507" {
		t.Fatalf("unexpected visible report: %+v", repVis)
	}
	var xmlCheck any
	if err := xml.Unmarshal([]byte(svg), &xmlCheck); err != nil {
		t.Fatalf("invalid SVG XML: %v", err)
	}

	// Visibility toggle must not change outline results.
	writeSilkFixtureArchive(t, epro, false, false)
	repHid, _, err := AnalyzeSilkOutlinesFile(epro, SilkOutlineOptions{MarginMM: 0.10})
	if err != nil {
		t.Fatal(err)
	}
	if repHid.Code != repVis.Code || len(repHid.Conflicts) != len(repVis.Conflicts) {
		t.Fatalf("designator visibility changed result: vis=%+v hid=%+v", repVis, repHid)
	}

	// Drill conflict against outline ink.
	b := test2LayerBoard()
	b.UUID = "PCB1"
	b.Vias = []Via{{ID: "v1", Net: "GND", Center: Point{0.5, 0.05}, DrillMM: 0.2, DiamMM: 0.4, Mode: "NORMAL"}}
	repDrill, _, err := AnalyzeSilkOutlinesFile(epro, SilkOutlineOptions{
		MarginMM: 0.10, Board: b,
		Drills: &OutlineDrillSpec{Basis: "outline-to-drill", GapMM: 0.10, Hard: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	if repDrill.Drills == nil || repDrill.Drills.Contacts == 0 || repDrill.Code != 2 {
		t.Fatalf("expected hard drill contact, got %+v", repDrill.Drills)
	}

	// Unsupported opcode inside window => code 3.
	writeSilkFixtureArchive(t, epro, true, true)
	win := [4]float64{-0.1, -0.1, 2, 0.01}
	repUnk, _, err := AnalyzeSilkOutlinesFile(epro, SilkOutlineOptions{MarginMM: 0.10, WindowMM: &win})
	if err != nil {
		t.Fatal(err)
	}
	if len(repUnk.Issues) == 0 || repUnk.Code != 3 {
		t.Fatalf("expected code 3 with issues, got %+v", repUnk)
	}
}
