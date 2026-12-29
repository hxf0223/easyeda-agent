package app

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zhoushoujianwork/easyeda-agent/pkg/pcbhs"
)

func writeTempJSON(t *testing.T, dir, name string, v any) string {
	t.Helper()
	p := filepath.Join(dir, name)
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, raw, 0600); err != nil {
		t.Fatal(err)
	}
	return p
}

func sampleHSSnapshot() *boardSnapshot {
	return &boardSnapshot{
		Project:      "hs-test",
		CopperLayers: 2,
		Outline: &boardOutline{
			BBox:   layoutBBox{MinX: -200, MinY: -200, MaxX: 1000, MaxY: 600},
			Source: "bbox",
		},
		Components: []boardComp{
			{
				ID: "c1", Designator: "U1", Layer: 1, X: 0, Y: 0,
				Availability: map[string]string{"pads": "available"},
				Pads: []boardPad{
					{ID: "p1", Number: "1", Net: "SIG", Layer: 1, X: 0, Y: 0, W: 20, H: 16, Shape: []any{"RECT", 20.0, 16.0, 0.0}},
				},
			},
			{
				ID: "c2", Designator: "U2", Layer: 1, X: 400, Y: 0,
				Availability: map[string]string{"pads": "available"},
				Pads: []boardPad{
					{ID: "p2", Number: "1", Net: "SIG", Layer: 1, X: 400, Y: 0, W: 20, H: 16, Shape: []any{"RECT", 20.0, 16.0, 0.0}},
				},
			},
		},
		Copper: &boardCopperSnapshot{
			Availability: map[string]string{
				"routing": "available", "vias": "available", "pours": "available", "poured": "available", "fills": "available",
			},
			Lines: []any{
				map[string]any{"primitiveId": "t1", "net": "SIG", "layer": 1.0, "startX": 0.0, "startY": 0.0, "endX": 200.0, "endY": 0.0, "lineWidth": 6.0},
				// 45° acute bend back toward x=100, y=100 => blocking acid-trap!
				map[string]any{"primitiveId": "t2", "net": "SIG", "layer": 1.0, "startX": 200.0, "startY": 0.0, "endX": 100.0, "endY": 100.0, "lineWidth": 6.0},
			},
			Arcs: []any{},
			Vias: []any{},
			Pours: []any{
				map[string]any{
					"primitiveId": "pour1", "net": "GND", "layer": 2.0,
					"source": []any{"R", 0.0, 200.0, 400.0, 200.0},
				},
			},
			Poured: []any{},
			Fills:  []any{},
		},
	}
}

func TestPcbHsCLI_AcuteCornersRoundAndCheck(t *testing.T) {
	dir := t.TempDir()
	boardPath := writeTempJSON(t, dir, "board.json", sampleHSSnapshot())

	// acute => exit 2 (blocking)
	var out, errBuf bytes.Buffer
	code := Run([]string{"pcb", "hs", "acute", "--board", boardPath, "--json"}, &out, &errBuf)
	if code != 2 {
		t.Fatalf("expected exit 2 for acute angle, got %d stdout=%s stderr=%s", code, out.String(), errBuf.String())
	}
	var acute pcbhs.AcuteReport
	if err := json.Unmarshal(out.Bytes(), &acute); err != nil {
		t.Fatal(err)
	}
	if acute.Blocking != 1 {
		t.Fatalf("expected 1 blocking acute angle, got %+v", acute)
	}

	// corners => exit 2 (4 right-angle corners on pour1)
	out.Reset()
	errBuf.Reset()
	code = Run([]string{"pcb", "hs", "corners", "--board", boardPath, "--json"}, &out, &errBuf)
	if code != 2 {
		t.Fatalf("expected exit 2 for rect pour corners, got %d stdout=%s stderr=%s", code, out.String(), errBuf.String())
	}

	// combined check => exit 2, verdict=fail
	out.Reset()
	errBuf.Reset()
	code = Run([]string{"pcb", "hs", "check", "--board", boardPath, "--json"}, &out, &errBuf)
	if code != 2 {
		t.Fatalf("expected exit 2 for combined check, got %d stdout=%s stderr=%s", code, out.String(), errBuf.String())
	}

	// round => generates strict easyeda-apply rounded45 playbook in mil
	specPath := writeTempJSON(t, dir, "round.json", map[string]any{
		"mode": "rounded45", "net": "SIG", "layer": 1, "widthMm": 0.16, "radiusMm": 0.6,
		"spine": []map[string]float64{{"x": 0, "y": 0}, {"x": 4, "y": 0}, {"x": 6, "y": 2}},
	})
	pbPath := filepath.Join(dir, "round.playbook.json")
	out.Reset()
	errBuf.Reset()
	code = Run([]string{"pcb", "hs", "round", "--from", specPath, "--playbook", pbPath, "--json"}, &out, &errBuf)
	if code != 0 {
		t.Fatalf("expected exit 0 for round, got %d stdout=%s stderr=%s", code, out.String(), errBuf.String())
	}
	loadedPB, _, err := loadPlaybook(pbPath)
	if err != nil {
		t.Fatalf("exported playbook must pass loadPlaybook (DisallowUnknownFields): %v", err)
	}
	if loadedPB.Version != 1 || loadedPB.Meta.Name != "pcb-hs-round" || len(loadedPB.Steps) != 3 {
		t.Fatalf("unexpected exported playbook: %+v", loadedPB)
	}
	if errs := preflight(loadedPB, loadedPB.Vars); len(errs) != 0 {
		t.Fatalf("exported playbook failed preflight: %v", errs)
	}

	// fanout-propose
	cfgPath := writeTempJSON(t, dir, "fanout.json", pcbhs.FanoutConfig{
		RingGapMM: 0.05, DrillGapMM: 0.15, CopperGapMM: 0.12,
		HoleCopperMM: 0.20, HoleHoleMM: 0.20, StepMM: 0.025, SearchMM: 0.50,
	})
	out.Reset()
	errBuf.Reset()
	code = Run([]string{"pcb", "hs", "fanout-propose", "--board", boardPath, "--pad", "U1.1", "--config", cfgPath, "--bends", "--json"}, &out, &errBuf)
	if code != 0 {
		t.Fatalf("expected exit 0 for fanout-propose, got %d stdout=%s stderr=%s", code, out.String(), errBuf.String())
	}
	var fp struct {
		Count int `json:"count"`
	}
	if err := json.Unmarshal(out.Bytes(), &fp); err != nil || fp.Count == 0 {
		t.Fatalf("expected fanout candidates, got count=%d err=%v out=%s", fp.Count, err, out.String())
	}

	// fanout-gate (no vias => exit 0)
	out.Reset()
	errBuf.Reset()
	code = Run([]string{"pcb", "hs", "fanout-gate", "--board", boardPath, "--config", cfgPath, "--json"}, &out, &errBuf)
	if code != 0 {
		t.Fatalf("expected exit 0 for fanout-gate with no vias, got %d stdout=%s stderr=%s", code, out.String(), errBuf.String())
	}

	// tune-audit (no arcs => exit 0)
	out.Reset()
	errBuf.Reset()
	code = Run([]string{"pcb", "hs", "tune-audit", "--board", boardPath, "--nets", "SIG", "--json"}, &out, &errBuf)
	if code != 0 {
		t.Fatalf("expected exit 0 for tune-audit with no flat crests, got %d stdout=%s stderr=%s", code, out.String(), errBuf.String())
	}

	// budget (U1.1 -> U2.1 is broken at (200,0)->(100,100), so hard group enters hardUnresolved => exit 2)
	lim := 10.0
	budgetCfgPath := writeTempJSON(t, dir, "budget.json", pcbhs.BudgetConfig{
		Basis: "cli budget test",
		Paths: map[string]pcbhs.PathSpec{
			"SIG": {Segments: []pcbhs.PathSegmentSpec{{Net: "SIG", StartPad: "U1.1", EndPad: "U2.1"}}},
		},
		Groups: []pcbhs.TimingGroup{
			{Name: "sig-len", Unit: "mm", Mode: "absolute", Members: []string{"SIG"}, Limit: &lim, Hard: true},
		},
	})
	out.Reset()
	errBuf.Reset()
	code = Run([]string{"pcb", "hs", "budget", "--board", boardPath, "--config", budgetCfgPath, "--json"}, &out, &errBuf)
	if code != 2 {
		t.Fatalf("expected exit 2 for hard-unresolved budget, got %d stdout=%s stderr=%s", code, out.String(), errBuf.String())
	}
	var bg pcbhs.BudgetReport
	if err := json.Unmarshal(out.Bytes(), &bg); err != nil || len(bg.HardUnresolved) != 1 {
		t.Fatalf("expected 1 hardUnresolved entry, got %+v err=%v", bg, err)
	}

	// round mode=tune with concentric differential pair
	tuneSpecPath := writeTempJSON(t, dir, "tune.json", map[string]any{
		"mode": "tune", "layer": 1, "widthMm": 0.14,
		"pitchesMm": []float64{0.90}, "radiiMm": []float64{0.45},
		"limits": map[string]any{"maxHeightMm": 2.0, "minGapMm": 0.20, "preferredMm": 1.3},
		"jobs": []map[string]any{{
			"name": "DIFF", "layer": 1, "widthMm": 0.14,
			"start": map[string]float64{"x": 0, "y": 0}, "end": map[string]float64{"x": 12, "y": 0},
			"extraMm": 3.0, "side": 1, "leadMm": 1.0, "tailMm": 1.0,
			"leftNet": "DP", "rightNet": "DN", "pairGapMm": 0.18,
		}},
	})
	tunePBPath := filepath.Join(dir, "tune.playbook.json")
	out.Reset()
	errBuf.Reset()
	code = Run([]string{"pcb", "hs", "round", "--from", tuneSpecPath, "--playbook", tunePBPath, "--json"}, &out, &errBuf)
	if code != 0 {
		t.Fatalf("expected exit 0 for round mode=tune, got %d stdout=%s stderr=%s", code, out.String(), errBuf.String())
	}
	loadedTunePB, _, err := loadPlaybook(tunePBPath)
	if err != nil || loadedTunePB.Version != 1 || len(loadedTunePB.Steps) == 0 {
		t.Fatalf("unexpected tune playbook: %+v err=%v", loadedTunePB, err)
	}
	if errs := preflight(loadedTunePB, loadedTunePB.Vars); len(errs) != 0 {
		t.Fatalf("tune playbook failed preflight: %v", errs)
	}
}

func TestPcbHsCLI_PlaneWebSilkOutlinesAndImpedance(t *testing.T) {
	dir := t.TempDir()
	snap := sampleHSSnapshot()
	snap.Copper.Vias = []any{
		map[string]any{"primitiveId": "v1", "net": "D0", "x": 100.0, "y": 100.0, "holeDiameter": 8.0, "diameter": 16.0},
		map[string]any{"primitiveId": "v2", "net": "D1", "x": 124.0, "y": 100.0, "holeDiameter": 8.0, "diameter": 16.0},
	}
	boardPath := writeTempJSON(t, dir, "board.json", snap)

	// plane-web: pitch=24mil (0.6096mm), od=16mil (0.4064mm), raw=0.2032mm, radial=0.10 => web=0.0032 < 0.12 => blocking (exit 2)
	pwCfg := writeTempJSON(t, dir, "pw.json", map[string]any{
		"planeWeb": []map[string]any{{
			"name": "w1", "basis": "cli test", "layer": 2, "net": "GND",
			"boxMm": []float64{0, 0, 10, 10}, "minWebMm": 0.12, "radialMm": 0.10, "hard": true,
		}},
	})
	var out, errBuf bytes.Buffer
	code := Run([]string{"pcb", "hs", "plane-web", "--board", boardPath, "--config", pwCfg, "--json"}, &out, &errBuf)
	if code != 2 {
		t.Fatalf("expected exit 2 for thin plane web, got %d stdout=%s stderr=%s", code, out.String(), errBuf.String())
	}

	// silk-outlines: synthetic .epro2 with overlapping footprints + SVG + drills
	eproPath := filepath.Join(dir, "silk.epro2")
	var lines []string
	add := func(typ string, id any, v map[string]any) {
		h, _ := json.Marshal(map[string]any{"type": typ, "id": id})
		b, _ := json.Marshal(v)
		lines = append(lines, string(h)+"||"+string(b)+"|")
	}
	add("DOCHEAD", nil, map[string]any{"docType": "FOOTPRINT", "uuid": "FP1"})
	add("POLY", "p1", map[string]any{"layerId": 3, "width": 4, "path": []any{0, 0, "L", 40, 0}})
	add("DOCHEAD", nil, map[string]any{"docType": "PCB", "uuid": "hs-test"})
	add("COMPONENT", "c1", map[string]any{"x": 0, "y": 0, "layerId": 1, "angle": 0})
	add("ATTR", "a1", map[string]any{"parentId": "c1", "key": "Footprint", "value": "FP1"})
	add("ATTR", "a2", map[string]any{"parentId": "c1", "key": "Designator", "value": "U1"})
	add("COMPONENT", "c2", map[string]any{"x": 0, "y": 2, "layerId": 1, "angle": 0})
	add("ATTR", "a3", map[string]any{"parentId": "c2", "key": "Footprint", "value": "FP1"})
	add("ATTR", "a4", map[string]any{"parentId": "c2", "key": "Designator", "value": "U2"})
	f, err := os.Create(eproPath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	w, err := zw.Create("case.epru")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.Write([]byte(strings.Join(lines, "\n")))
	_ = zw.Close()
	_ = f.Close()

	drillsCfg := writeTempJSON(t, dir, "drills.json", pcbhs.OutlineDrillSpec{Basis: "outline-to-drill", GapMM: 0.10, Hard: false})
	svgPath := filepath.Join(dir, "silk.svg")
	out.Reset()
	errBuf.Reset()
	code = Run([]string{"pcb", "hs", "silk-outlines", "--project", eproPath, "--board", boardPath, "--drills", drillsCfg, "--svg", svgPath, "--json"}, &out, &errBuf)
	if code != 2 {
		t.Fatalf("expected exit 2 for overlapping silk outlines, got %d stdout=%s stderr=%s", code, out.String(), errBuf.String())
	}
	if st, err := os.Stat(svgPath); err != nil || st.Size() == 0 {
		t.Fatalf("expected non-empty SVG at %s, err=%v", svgPath, err)
	}

	// impedance: single object
	impSingle := writeTempJSON(t, dir, "imp-one.json", pcbhs.ImpedanceSpec{
		W: 0.16, H: 0.0994, T: 0.035, Er: 4.1, Mask: 0.015, MaskEr: 3.8, Step: 0.004,
	})
	out.Reset()
	errBuf.Reset()
	code = Run([]string{"pcb", "hs", "impedance", "--from", impSingle, "--json"}, &out, &errBuf)
	if code != 0 {
		t.Fatalf("expected exit 0 for impedance single, got %d stderr=%s", code, errBuf.String())
	}
	var ir pcbhs.ImpedanceResult
	if err := json.Unmarshal(out.Bytes(), &ir); err != nil || math.Abs(ir.Ohm-50.4072) > 0.01 {
		t.Fatalf("unexpected impedance result: %+v err=%v", ir, err)
	}

	// impedance: array
	gap := 0.18
	impArr := writeTempJSON(t, dir, "imp-arr.json", []pcbhs.ImpedanceSpec{
		{W: 0.16, H: 0.0994, T: 0.035, Er: 4.1, Mask: 0.015, MaskEr: 3.8, Step: 0.004},
		{W: 0.18, Gap: &gap, H: 0.0994, T: 0.035, Er: 4.1, Mask: 0.015, MaskEr: 3.8, Step: 0.004, Mode: "odd"},
	})
	out.Reset()
	errBuf.Reset()
	code = Run([]string{"pcb", "hs", "impedance", "--from", impArr, "--json"}, &out, &errBuf)
	if code != 0 {
		t.Fatalf("expected exit 0 for impedance array, got %d stderr=%s", code, errBuf.String())
	}
	var irs []pcbhs.ImpedanceResult
	if err := json.Unmarshal(out.Bytes(), &irs); err != nil || len(irs) != 2 || math.Abs(irs[1].Ohm-85.0237) > 0.01 {
		t.Fatalf("unexpected impedance array: %+v err=%v", irs, err)
	}

	// check with planeWeb + silkProject integrated
	jobCfg := writeTempJSON(t, dir, "job.json", map[string]any{
		"planeWeb": []map[string]any{{
			"name": "w1", "basis": "cli test", "layer": 2, "net": "GND",
			"boxMm": []float64{0, 0, 10, 10}, "minWebMm": 0.12, "radialMm": 0.10, "hard": true,
		}},
		"silkProject": eproPath,
	})
	out.Reset()
	errBuf.Reset()
	code = Run([]string{"pcb", "hs", "check", "--board", boardPath, "--config", jobCfg, "--json"}, &out, &errBuf)
	if code != 2 {
		t.Fatalf("expected exit 2 for integrated check, got %d stdout=%s stderr=%s", code, out.String(), errBuf.String())
	}
	var combined map[string]any
	if err := json.Unmarshal(out.Bytes(), &combined); err != nil {
		t.Fatal(err)
	}
	if combined["planeWeb"] == nil || combined["silkOutlines"] == nil {
		t.Fatalf("expected planeWeb and silkOutlines in combined report: %+v", combined)
	}
}

func TestPcbHsAdapter_SkipsNonCopperFillsAndBindsDocumentUUID(t *testing.T) {
	snap := &boardSnapshot{
		CopperLayers: 2,
		Capture: &pcbCaptureEvidence{
			DocumentUUID: "pcb-doc-uuid-123",
		},
		Project: "project-name-fallback",
		Copper: &boardCopperSnapshot{
			Availability: map[string]string{
				"routing": "available", "vias": "available", "pours": "available",
				"poured": "available", "fills": "available",
			},
			Fills: []any{
				map[string]any{"primitiveId": "f1", "layer": 1, "net": "GND", "source": []any{float64(0), float64(0), "L", float64(100), float64(0), "L", float64(100), float64(100), "L", float64(0), float64(100)}},
				map[string]any{"primitiveId": "m1", "layer": 5, "net": "", "source": []any{float64(0), float64(0), "L", float64(100), float64(0), "L", float64(100), float64(100), "L", float64(0), float64(100)}},
				map[string]any{"primitiveId": "m2", "layer": 6, "net": "", "source": []any{float64(0), float64(0), "L", float64(100), float64(0), "L", float64(100), float64(100), "L", float64(0), float64(100)}},
			},
		},
	}
	b, notes, err := snapshotToHSBoard(snap)
	if err != nil {
		t.Fatal(err)
	}
	if b.UUID != "pcb-doc-uuid-123" {
		t.Fatalf("expected Board.UUID from capture.documentUuid, got %q", b.UUID)
	}
	if len(b.CopperAreas) != 1 || b.CopperAreas[0].ID != "f1" {
		t.Fatalf("expected only copper fill f1, got %+v", b.CopperAreas)
	}
	joined := strings.Join(notes, "; ")
	if !strings.Contains(joined, "skipped 2 non-copper fill(s) on layer(s) [5 6]") {
		t.Fatalf("expected non-copper fill skip note, got %q", joined)
	}
	rep, err := pcbhs.CheckCopperCorners(b, 0.02)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range rep.Findings {
		if f.Layer == 0 {
			t.Fatalf("non-copper fill leaked into corner findings: %+v", f)
		}
	}
}

func TestPcbHsCLI_RoundTuneJobNetPlaybook(t *testing.T) {
	dir := t.TempDir()
	specPath := writeTempJSON(t, dir, "tune-single.json", map[string]any{
		"mode":      "tune",
		"pitchesMm": []float64{0.90},
		"radiiMm":   []float64{0.45},
		"limits":    map[string]any{"maxHeightMm": 2.5, "minGapMm": 0.20, "preferredMm": 1.3},
		"jobs": []map[string]any{{
			"name": "usb_dp_tune", "net": "USB_DP", "layer": 2, "widthMm": 0.24,
			"start": map[string]float64{"x": 0, "y": 0}, "end": map[string]float64{"x": 10, "y": 0},
			"extraMm": 2.0, "side": 1, "leadMm": 0.8, "tailMm": 0.8,
		}},
	})
	pbPath := filepath.Join(dir, "tune-single.pb.json")
	var out, errBuf bytes.Buffer
	code := Run([]string{"pcb", "hs", "round", "--from", specPath, "--playbook", pbPath, "--json"}, &out, &errBuf)
	if code != 0 {
		t.Fatalf("expected exit 0, got %d stdout=%s stderr=%s", code, out.String(), errBuf.String())
	}
	loadedPB, _, err := loadPlaybook(pbPath)
	if err != nil {
		t.Fatalf("loadPlaybook failed: %v", err)
	}
	if errs := preflight(loadedPB, loadedPB.Vars); len(errs) != 0 {
		t.Fatalf("preflight failed: %v", errs)
	}
	if len(loadedPB.Steps) == 0 {
		t.Fatal("expected generated playbook steps")
	}
	wantWidth := round4Mil(0.24)
	for _, st := range loadedPB.Steps {
		if got := st.Payload["net"]; got != "USB_DP" {
			t.Fatalf("step %s net=%v, want USB_DP", st.ID, got)
		}
		if got := st.Payload["layer"]; got != float64(2) {
			t.Fatalf("step %s layer=%v, want 2", st.ID, got)
		}
		if got, ok := st.Payload["lineWidth"].(float64); !ok || math.Abs(got-wantWidth) > 1e-6 {
			t.Fatalf("step %s lineWidth=%v, want %v", st.ID, st.Payload["lineWidth"], wantWidth)
		}
	}
}
