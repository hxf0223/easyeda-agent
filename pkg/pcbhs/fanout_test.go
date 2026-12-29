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

func TestAssessFanoutGate_SkipPlaneNetsAndEndsCap(t *testing.T) {
	b := test2LayerBoard()
	// 20 GND pads to trigger deduplication and truncation cap on Ends.
	for i := 0; i < 20; i++ {
		b.Pads = append(b.Pads, Pad{
			Ref: "C" + string(rune('A'+i)), Num: "1", Net: "GND", Layer: 1,
			Center: Point{float64(i) * 1.5, 0}, WidthMM: 0.4, HeightMM: 0.4, Shape: "RECT",
		})
	}
	b.Pads = append(b.Pads,
		Pad{Ref: "U1", Num: "1", Net: "SIG", Layer: 1, Center: Point{0, 5}, WidthMM: 0.4, HeightMM: 0.4, Shape: "RECT"},
	)
	b.Vias = []Via{
		{ID: "vg1", Net: "GND", Center: Point{0, 0}, DrillMM: 0.2, DiamMM: 0.4, Mode: "NORMAL"},
		{ID: "vs1", Net: "SIG", Center: Point{0.95, 5}, DrillMM: 0.2, DiamMM: 0.4, Mode: "NORMAL"},
	}
	cfg := testFanoutCfg()
	gateAll, err := AssessFanoutGate(b, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(gateAll.Vias) != 2 || !containsStr(gateAll.Vias[0].Ends, "(+8 more)") {
		t.Fatalf("expected truncated GND ends summary, got %+v", gateAll.Vias)
	}
	cfg.SkipPlaneNets = true
	gateSkip, err := AssessFanoutGate(b, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if gateSkip.SkippedVias != 1 || len(gateSkip.Vias) != 1 || gateSkip.Vias[0].Net != "SIG" {
		t.Fatalf("expected GND via skipped, got %+v", gateSkip)
	}
	cfg.SkipPlaneNets = false
	cfg.Nets = []string{"SIG"}
	gateNet, err := AssessFanoutGate(b, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if gateNet.SkippedVias != 1 || len(gateNet.Vias) != 1 || gateNet.Vias[0].Net != "SIG" {
		t.Fatalf("expected net filter to keep only SIG, got %+v", gateNet)
	}
}

func containsStr(s, sub string) bool {
	return len(s) >= len(sub) && (s == sub || len(sub) == 0 || indexStr(s, sub) >= 0)
}

func indexStr(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}
