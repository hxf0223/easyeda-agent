package pcbhs

import (
	"math"
	"testing"
)

func TestMakeRounded45AndPair(t *testing.T) {
	spine := []Point{{0, 0}, {4, 0}, {6, 2}, {10, 2}}
	r, err := MakeRounded45(spine, 0.16, 0.6, 0, 0.05, nil)
	if err != nil {
		t.Fatal(err)
	}
	if r.Turns != 2 || len(r.Legs) != 5 {
		t.Fatalf("expected 2 turns / 5 legs, got turns=%d legs=%d", r.Turns, len(r.Legs))
	}

	left, right, err := MakeRoundedPair(spine, 0.14, 0.18, 0.8, 0.05, nil)
	if err != nil {
		t.Fatal(err)
	}
	if left.Turns != 2 || right.Turns != 2 {
		t.Fatalf("expected 2 concentric turns on each leg, got %d / %d", left.Turns, right.Turns)
	}

	// Collapsing inner radius must fail.
	if _, err := MakeRounded45(spine, 0.2, 0.1, 0, 0.05, nil); err == nil {
		t.Fatal("expected small radius collapse error")
	}
}

func TestFitRoundTuneAndVerifyWindow(t *testing.T) {
	jobs := []TuneJob{
		{Name: "D0", Layer: 1, WidthMM: 0.14, Start: Point{0, 0}, End: Point{10, 0}, ExtraMM: 3.0, Side: 1, LeadMM: 0.8, TailMM: 0.8},
		{Name: "D1", Layer: 1, WidthMM: 0.14, Start: Point{0, 2}, End: Point{10, 2}, ExtraMM: 2.0, Side: 1, LeadMM: 0.8, TailMM: 0.8},
	}
	// Reject pitch != 2 * radius.
	bad, err := FitRoundTune(jobs, []float64{0.60}, []float64{0.20}, TuneLimits{MaxHeightMM: 1.5, MinGapMM: 0.20})
	if err != nil || len(bad) != 0 {
		t.Fatalf("expected flat-crest pitch rejected, got len=%d err=%v", len(bad), err)
	}

	sols, err := FitRoundTune(jobs, []float64{0.40, 0.46}, []float64{0.20, 0.23}, TuneLimits{MaxHeightMM: 1.5, MinGapMM: 0.20, PreferredMM: 0.8})
	if err != nil || len(sols) == 0 {
		t.Fatalf("expected round tuning solution, got len=%d err=%v", len(sols), err)
	}
	sol := sols[0]
	for _, it := range sol.Items {
		added := it.Routes[0].LengthMM - 10.0
		if math.Abs(added-it.ExtraMM) > 0.002 {
			t.Fatalf("%s added %.6f mm != target %.6f mm", it.Name, added, it.ExtraMM)
		}
	}

	// Put generated legs onto a Board and verify VerifyTuningWindow + AuditRoundTune.
	b := test2LayerBoard()
	legs := sol.Items[0].Routes[0].Legs
	firstArc, lastArc := "", ""
	for i, leg := range legs {
		id := string(rune('a' + i))
		if leg.AngleDeg == 0 {
			b.Tracks = append(b.Tracks, Track{ID: id, Net: "D0", Layer: 1, Start: leg.Start, End: leg.End, WidthMM: 0.14})
		} else {
			b.Arcs = append(b.Arcs, Arc{ID: id, Net: "D0", Layer: 1, Start: leg.Start, End: leg.End, AngleDeg: leg.AngleDeg, WidthMM: 0.14})
			if firstArc == "" {
				firstArc = id
			}
			lastArc = id
		}
	}
	win, err := VerifyTuningWindow(b, "D0", 1, firstArc, lastArc, 0.5)
	if err != nil {
		t.Fatalf("VerifyTuningWindow failed on generated round tune: %v", err)
	}
	if win.MaxErrorDeg > 0.5 {
		t.Fatalf("unexpected tangent error: %+v", win)
	}
	if flats := AuditRoundTune(b, []string{"D0"}); len(flats) != 0 {
		t.Fatalf("expected zero flat-cap findings on round tune, got %+v", flats)
	}
}

func TestAuditRoundTune_DetectsFlatCrest(t *testing.T) {
	b := test2LayerBoard()
	// Classic flat-top trapezoidal lobe: +90 -> straight up -> -90 -> FLAT TOP -> -90 -> straight down -> +90.
	b.Tracks = []Track{
		{ID: "in", Net: "D0", Layer: 1, Start: Point{0, 0}, End: Point{1, 0}, WidthMM: 0.14},
		{ID: "up", Net: "D0", Layer: 1, Start: Point{1.2, 0.2}, End: Point{1.2, 1.0}, WidthMM: 0.14},
		{ID: "flat", Net: "D0", Layer: 1, Start: Point{1.4, 1.2}, End: Point{2.4, 1.2}, WidthMM: 0.14},
		{ID: "dn", Net: "D0", Layer: 1, Start: Point{2.6, 1.0}, End: Point{2.6, 0.2}, WidthMM: 0.14},
		{ID: "out", Net: "D0", Layer: 1, Start: Point{2.8, 0}, End: Point{4, 0}, WidthMM: 0.14},
	}
	b.Arcs = []Arc{
		{ID: "a1", Net: "D0", Layer: 1, Start: Point{1, 0}, End: Point{1.2, 0.2}, AngleDeg: 90, WidthMM: 0.14},
		{ID: "a2", Net: "D0", Layer: 1, Start: Point{1.2, 1.0}, End: Point{1.4, 1.2}, AngleDeg: -90, WidthMM: 0.14},
		{ID: "a3", Net: "D0", Layer: 1, Start: Point{2.4, 1.2}, End: Point{2.6, 1.0}, AngleDeg: -90, WidthMM: 0.14},
		{ID: "a4", Net: "D0", Layer: 1, Start: Point{2.6, 0.2}, End: Point{2.8, 0}, AngleDeg: 90, WidthMM: 0.14},
	}
	flats := AuditRoundTune(b, []string{"D0"})
	if len(flats) != 1 || flats[0].Review != "possible-flat" {
		t.Fatalf("expected 1 possible-flat finding, got %+v", flats)
	}
	if _, err := VerifyTuningWindow(b, "D0", 1, "a1", "a4", 0.5); err == nil {
		t.Fatal("expected VerifyTuningWindow to reject flat crest")
	}
}

func TestFitRoundTune_DifferentialConcentric(t *testing.T) {
	const (
		width   = 0.14
		pairGap = 0.18
		extra   = 3.0
		span    = 12.0
	)
	jobs := []TuneJob{
		{
			Name: "DIFF", Layer: 1, WidthMM: width,
			Start: Point{0, 0}, End: Point{span, 0},
			ExtraMM: extra, Side: 1, LeadMM: 1.0, TailMM: 1.0,
			LeftNet: "DP", RightNet: "DN", PairGapMM: pairGap,
		},
	}
	sols, err := FitRoundTune(jobs, []float64{0.90}, []float64{0.45}, TuneLimits{
		MaxHeightMM: 2.0, MinGapMM: 0.20, PreferredMM: 1.3,
	})
	if err != nil || len(sols) == 0 {
		t.Fatalf("expected concentric differential tuning solution, got len=%d err=%v", len(sols), err)
	}
	routes := sols[0].Items[0].Routes
	if len(routes) != 2 {
		t.Fatalf("expected 2 pair routes, got %d", len(routes))
	}
	left, right := routes[0], routes[1]
	if math.Abs(left.LengthMM-right.LengthMM) >= 0.001 {
		t.Fatalf("concentric pair length mismatch: left=%.6f right=%.6f", left.LengthMM, right.LengthMM)
	}
	for _, rt := range routes {
		added := rt.LengthMM - span
		if math.Abs(added-extra) > 0.002 {
			t.Fatalf("%s added %.6f mm != target %.6f mm", rt.Net, added, extra)
		}
	}
	minDist := PolylineDistance(sampleLegs(left.Legs), sampleLegs(right.Legs))
	wantDist := width + pairGap
	if minDist < wantDist-0.005 {
		t.Fatalf("differential legs overlap or intrude: minDist=%.6f < %.6f", minDist, wantDist-0.005)
	}

	b := test2LayerBoard()
	for _, rt := range routes {
		firstArc, lastArc := "", ""
		for i, leg := range rt.Legs {
			id := rt.Net + "_" + string(rune('a'+i))
			if leg.AngleDeg == 0 {
				b.Tracks = append(b.Tracks, Track{ID: id, Net: rt.Net, Layer: 1, Start: leg.Start, End: leg.End, WidthMM: width})
			} else {
				b.Arcs = append(b.Arcs, Arc{ID: id, Net: rt.Net, Layer: 1, Start: leg.Start, End: leg.End, AngleDeg: leg.AngleDeg, WidthMM: width})
				if firstArc == "" {
					firstArc = id
				}
				lastArc = id
			}
		}
		win, err := VerifyTuningWindow(b, rt.Net, 1, firstArc, lastArc, 0.5)
		if err != nil {
			t.Fatalf("VerifyTuningWindow(%s) failed: %v", rt.Net, err)
		}
		if win.MaxErrorDeg > 0.5 {
			t.Fatalf("VerifyTuningWindow(%s) tangent error: %+v", rt.Net, win)
		}
	}
	if flats := AuditRoundTune(b, []string{"DP", "DN"}); len(flats) != 0 {
		t.Fatalf("expected zero flat-cap findings on differential concentric tune, got %+v", flats)
	}
}

func TestFitRoundTune_SingleEndedJobNetAndLayerWidth(t *testing.T) {
	jobs := []TuneJob{
		{
			Name: "usb_dp_tune", Net: "USB_DP", Layer: 2, WidthMM: 0.24,
			Start: Point{0, 0}, End: Point{10, 0}, ExtraMM: 2.0, Side: 1, LeadMM: 0.8, TailMM: 0.8,
		},
		{
			Name: "D0", Layer: 1, WidthMM: 0.14,
			Start: Point{0, 3}, End: Point{10, 3}, ExtraMM: 2.0, Side: 1, LeadMM: 0.8, TailMM: 0.8,
		},
		{
			Name: "DIFF", Layer: 15, WidthMM: 0.14,
			Start: Point{0, 6}, End: Point{12, 6}, ExtraMM: 2.0, Side: 1, LeadMM: 1.0, TailMM: 1.0,
			LeftNet: "DP", RightNet: "DN", PairGapMM: 0.18,
		},
	}
	sols, err := FitRoundTune(jobs, []float64{0.90}, []float64{0.45}, TuneLimits{
		MaxHeightMM: 2.5, MinGapMM: 0.20, PreferredMM: 1.3,
	})
	if err != nil || len(sols) == 0 {
		t.Fatalf("expected round tuning solution, got len=%d err=%v", len(sols), err)
	}
	items := sols[0].Items
	if len(items) != 3 {
		t.Fatalf("expected 3 job plans, got %d", len(items))
	}
	r0 := items[0].Routes[0]
	if r0.Net != "USB_DP" || r0.Layer != 2 || r0.WidthMM != 0.24 {
		t.Fatalf("expected job.Net=USB_DP, Layer=2, WidthMM=0.24, got %+v", r0)
	}
	r1 := items[1].Routes[0]
	if r1.Net != "D0" || r1.Layer != 1 || r1.WidthMM != 0.14 {
		t.Fatalf("expected fallback Net=D0, Layer=1, WidthMM=0.14, got %+v", r1)
	}
	for _, rt := range items[2].Routes {
		if rt.Layer != 15 || rt.WidthMM != 0.14 {
			t.Fatalf("expected differential route Layer=15, WidthMM=0.14, got %+v", rt)
		}
	}
}
