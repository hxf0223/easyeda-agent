package pcbhs

import (
	"os"
	"path/filepath"
	"testing"
)

func testFanoutCfg() FanoutConfig {
	return FanoutConfig{
		RingGapMM:    0.05,
		DrillGapMM:   0.15,
		CopperGapMM:  0.12,
		HoleCopperMM: 0.20,
		HoleHoleMM:   0.20,
		StepMM:       0.025,
		SearchMM:     0.60,
	}
}

func TestProposeNearFanoutAndGateCloserSample(t *testing.T) {
	b := test2LayerBoard()
	b.Outline = &Outline{MinX: -5, MinY: -5, MaxX: 15, MaxY: 15}
	b.Pads = []Pad{
		{Ref: "U1", Num: "1", Net: "SIG", Layer: 1, Center: Point{0, 0}, WidthMM: 0.6, HeightMM: 0.4, Shape: "RECT"},
		{Ref: "U2", Num: "1", Net: "SIG", Layer: 1, Center: Point{10, 0}, WidthMM: 0.6, HeightMM: 0.4, Shape: "RECT"},
	}
	// Place a transition via deliberately far (gap ~0.45mm > min 0.05mm).
	b.Vias = []Via{
		{ID: "v1", Net: "SIG", Center: Point{0.95, 0}, DrillMM: 0.2, DiamMM: 0.4, Mode: "NORMAL"},
	}
	b.Tracks = []Track{
		{ID: "t1", Net: "SIG", Layer: 1, Start: Point{0, 0}, End: Point{0.95, 0}, WidthMM: 0.15},
		{ID: "t2", Net: "SIG", Layer: 2, Start: Point{0.95, 0}, End: Point{10, 0}, WidthMM: 0.15},
	}
	cfg := testFanoutCfg()
	cands, err := ProposeNearFanout(b, "U1.1", 0.15, 0.2, 0.4, cfg, true, map[string]bool{"v1": true, "t1": true})
	if err != nil || len(cands) == 0 {
		t.Fatalf("expected near fanout candidates, got len=%d err=%v", len(cands), err)
	}
	if cands[0].RingGapMM > 0.08 {
		t.Fatalf("expected closest ring gap near 0.05mm, got %+v", cands[0])
	}

	gate, err := AssessFanoutGate(b, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if gate.Blocked != 1 || gate.ByReason["closer_sample"] != 1 {
		t.Fatalf("expected closer_sample block, got %+v", gate)
	}
}

func TestAssessFanoutGate_MidRouteAndProof(t *testing.T) {
	b := test2LayerBoard()
	b.Pads = []Pad{
		{Ref: "U1", Num: "1", Net: "SIG", Layer: 1, Center: Point{0, 0}, WidthMM: 0.5, HeightMM: 0.5, Shape: "RECT"},
		{Ref: "U2", Num: "1", Net: "SIG", Layer: 1, Center: Point{10, 0}, WidthMM: 0.5, HeightMM: 0.5, Shape: "RECT"},
	}
	// Via outside searchMM from both pads.
	b.Vias = []Via{
		{ID: "v1", Net: "SIG", Center: Point{5, 0}, DrillMM: 0.2, DiamMM: 0.4, Mode: "NORMAL"},
	}
	b.Tracks = []Track{
		{ID: "t1", Net: "SIG", Layer: 1, Start: Point{0, 0}, End: Point{5, 0}, WidthMM: 0.15},
		{ID: "t2", Net: "SIG", Layer: 2, Start: Point{5, 0}, End: Point{10, 0}, WidthMM: 0.15},
	}
	cfg := testFanoutCfg()
	gate, err := AssessFanoutGate(b, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if gate.Blocked != 1 || gate.ByReason["outside_search"] != 1 {
		t.Fatalf("expected outside_search block, got %+v", gate)
	}

	// Attach a valid geometry-bound proof => status turns documented (review, not blocked).
	tmp := t.TempDir()
	ev := filepath.Join(tmp, "proof.txt")
	if err := os.WriteFile(ev, []byte("tried both ends"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg.Proofs = &FanoutProofFile{
		GeometrySHA256: gate.GeometrySHA256,
		Vias: []FanoutProof{{
			Net: "SIG", XYMM: [2]float64{5, 0}, State: "outside_search",
			Reason: "blocked by keepouts", ReturnPath: "adjacent GND via", Reviewer: "eng",
			Conclusion: "NO_CLOSER_LEGAL",
			Source:     FanoutProofEnd{Pad: "U1.1", Obstacle: "shield", TriedMM: [][2]float64{{1, 0}}},
			Load:       FanoutProofEnd{Pad: "U2.1", Obstacle: "cap", TriedMM: [][2]float64{{9, 0}}},
		}},
	}
	gate2, err := AssessFanoutGate(b, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if gate2.Blocked != 0 || gate2.Review != 1 || gate2.Vias[0].Result != "documented" {
		t.Fatalf("expected documented proof to clear block, got %+v", gate2)
	}

	// Changing board geometry invalidates proof hash.
	cfg.Proofs.GeometrySHA256 = "stale-hash"
	gate3, err := AssessFanoutGate(b, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if gate3.Blocked != 1 {
		t.Fatalf("expected stale proof hash to stay blocked, got %+v", gate3)
	}
}
