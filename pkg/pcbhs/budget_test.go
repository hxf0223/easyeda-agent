package pcbhs

import (
	"math"
	"testing"
)

func TestEvaluateBudget_SeriesLayersDelayAndBranch(t *testing.T) {
	b := test2LayerBoard()
	b.Pads = []Pad{
		{Ref: "U1", Num: "1", Net: "TX_A", Layer: 1, Center: Point{0, 0}, WidthMM: 0.4, HeightMM: 0.4, Shape: "RECT"},
		{Ref: "R1", Num: "1", Net: "TX_A", Layer: 1, Center: Point{2, 0}, WidthMM: 0.4, HeightMM: 0.4, Shape: "RECT"},
		{Ref: "R1", Num: "2", Net: "TX_B", Layer: 1, Center: Point{3, 0}, WidthMM: 0.4, HeightMM: 0.4, Shape: "RECT"},
		{Ref: "U2", Num: "1", Net: "TX_B", Layer: 2, Center: Point{8, 0}, WidthMM: 0.4, HeightMM: 0.4, Shape: "RECT"},
		{Ref: "U1", Num: "2", Net: "REF", Layer: 1, Center: Point{0, 2}, WidthMM: 0.4, HeightMM: 0.4, Shape: "RECT"},
		{Ref: "U2", Num: "2", Net: "REF", Layer: 1, Center: Point{8, 2}, WidthMM: 0.4, HeightMM: 0.4, Shape: "RECT"},
	}
	b.Vias = []Via{
		{ID: "v1", Net: "TX_B", Center: Point{5, 0}, DrillMM: 0.2, DiamMM: 0.4, Mode: "NORMAL"},
	}
	b.Tracks = []Track{
		{ID: "t1", Net: "TX_A", Layer: 1, Start: Point{0, 0}, End: Point{2, 0}, WidthMM: 0.15},
		{ID: "t2", Net: "TX_B", Layer: 1, Start: Point{3, 0}, End: Point{5, 0}, WidthMM: 0.15},
		{ID: "t3", Net: "TX_B", Layer: 2, Start: Point{5, 0}, End: Point{8, 0}, WidthMM: 0.15},
		// Unrouted stub branch off TX_B mid-point.
		{ID: "stub", Net: "TX_B", Layer: 1, Start: Point{4, 0}, End: Point{4, 1.5}, WidthMM: 0.15},
		{ID: "t2b", Net: "TX_B", Layer: 1, Start: Point{4, 0}, End: Point{5, 0}, WidthMM: 0.15},
		{ID: "ref", Net: "REF", Layer: 1, Start: Point{0, 2}, End: Point{8, 2}, WidthMM: 0.15},
	}
	// Replace t2 with split segment at x=4 so branch connects cleanly at graph node.
	b.Tracks[1] = Track{ID: "t2", Net: "TX_B", Layer: 1, Start: Point{3, 0}, End: Point{4, 0}, WidthMM: 0.15}

	lim := 0.5
	rep, err := EvaluateBudget(b, BudgetConfig{
		Basis: "test multi-segment",
		Paths: map[string]PathSpec{
			"TX": {Segments: []PathSegmentSpec{
				{Net: "TX_A", StartPad: "U1.1", EndPad: "R1.1"},
				{Net: "TX_B", StartPad: "R1.2", EndPad: "U2.1"},
			}},
			"REF": {Segments: []PathSegmentSpec{
				{Net: "REF", StartPad: "U1.2", EndPad: "U2.2"},
			}},
		},
		Models: map[string]DelayModel{
			"TX":  {Basis: "test", LayerPsPerMM: map[int]float64{1: 6.0, 2: 6.5}, BarrelPsPerMM: 7.0, ExtraPs: 1.0},
			"REF": {Basis: "test", LayerPsPerMM: map[int]float64{1: 6.0}, BarrelPsPerMM: 7.0, ExtraPs: 0.0},
		},
		Groups: []TimingGroup{
			{Name: "skew-mm", Unit: "mm", Mode: "each", Members: []string{"TX"}, Reference: []string{"REF"}, Limit: &lim, Hard: true},
			{Name: "lead", Unit: "mm", Mode: "series-lead", Members: []string{"TX"}},
			{Name: "branch", Unit: "mm", Mode: "longest-branch", Members: []string{"TX"}},
			{Name: "delay", Unit: "ps", Mode: "each", Members: []string{"TX"}, Reference: []string{"REF"}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Measured != 2 || len(rep.HardViolations) != 1 {
		t.Fatalf("expected TX (7mm + 1.6mm = 8.6mm) vs REF (8.0mm) to violate 0.5mm hard limit, got %+v", rep)
	}
	var tx PathResult
	for _, p := range rep.Paths {
		if p.Path == "TX" {
			tx = p
		}
	}
	if tx.LeadMM == nil || math.Abs(*tx.LeadMM-2.0) > 1e-4 {
		t.Fatalf("expected lead 2.0mm, got %+v", tx.LeadMM)
	}
	if tx.LongestBranchMM == nil || math.Abs(*tx.LongestBranchMM-1.5) > 1e-4 {
		t.Fatalf("expected longest branch 1.5mm, got %+v", tx.LongestBranchMM)
	}
	// XY ps = 4mm*6 + 3mm*6.5 = 43.5; barrel = 1.6*7 = 11.2; extra = 1.0 => 55.7 ps
	if tx.TotalPs == nil || math.Abs(*tx.TotalPs-55.7) > 1e-3 {
		t.Fatalf("expected totalPs=55.7, got %+v", tx.TotalPs)
	}
}

func TestEvaluateBudget_HardUnresolvedAndVariantMismatch(t *testing.T) {
	b := test2LayerBoard()
	b.Pads = []Pad{
		{Ref: "U1", Num: "1", Net: "A", Layer: 1, Center: Point{0, 0}, WidthMM: 0.4, HeightMM: 0.4, Shape: "RECT"},
		{Ref: "U2", Num: "1", Net: "A", Layer: 1, Center: Point{5, 0}, WidthMM: 0.4, HeightMM: 0.4, Shape: "RECT"},
	}
	lim := 1.0
	rep, err := EvaluateBudget(b, BudgetConfig{
		Basis: "missing routed copper",
		Paths: map[string]PathSpec{
			"A": {Variant: "V1", Segments: []PathSegmentSpec{{Net: "A", StartPad: "U1.1", EndPad: "U2.1"}}},
			"B": {Variant: "V2", Segments: []PathSegmentSpec{{Net: "A", StartPad: "U1.1", EndPad: "U2.1"}}},
		},
		Groups: []TimingGroup{
			{Name: "hard-missing", Unit: "mm", Mode: "absolute", Members: []string{"A"}, Limit: &lim, Hard: true},
			{Name: "mixed-var", Unit: "mm", Mode: "each", Members: []string{"A"}, Reference: []string{"B"}, Limit: &lim, Hard: true},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.HardUnresolved) != 2 {
		t.Fatalf("expected 2 hardUnresolved entries, got %+v", rep.HardUnresolved)
	}
}
