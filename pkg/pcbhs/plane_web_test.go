package pcbhs

import "testing"

func TestCheckPlaneWeb_PassThinMergedAndCompare(t *testing.T) {
	b := test2LayerBoard()
	b.Vias = []Via{
		{ID: "v1", Net: "D0", Center: Point{2, 2}, DrillMM: 0.2, DiamMM: 0.4, Mode: "NORMAL"},
		{ID: "v2", Net: "D1", Center: Point{2.8, 2}, DrillMM: 0.2, DiamMM: 0.4, Mode: "NORMAL"}, // raw=0.40mm
		{ID: "g1", Net: "GND", Center: Point{2.4, 2}, DrillMM: 0.2, DiamMM: 0.4, Mode: "NORMAL"},
	}
	b.Pads = []Pad{
		{Ref: "U1", Num: "1", Net: "GND", Layer: 1, Center: Point{0, 0}, WidthMM: 0.5, HeightMM: 0.5, Shape: "RECT"},
	}
	rep, err := CheckPlaneWeb(b, []PlaneWebWindow{
		{
			Name: "w1", Basis: "BGA field", Layer: 2, Net: "GND",
			BoxMM: [4]float64{1, 1, 5, 5}, MinWebMM: 0.12, RadialMM: 0.10, CompareMM: []float64{0.16, 0.21}, Hard: true,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Below != 0 || len(rep.Blocking) != 0 {
		t.Fatalf("expected primary scenario radial=0.10 (web=0.20 >= 0.12) clean, got %+v", rep)
	}
	// compareMm: 0.16 => web=0.08 (thin), 0.21 => web=-0.02 (merged) => trialBelow=2
	if rep.TrialBelow != 2 {
		t.Fatalf("expected trialBelow=2, got %d rows=%+v", rep.TrialBelow, rep.Rows)
	}
	sc := rep.Windows["w1"].Scenarios
	if len(sc) != 3 || sc[1].Below != 1 || sc[1].Merged != 0 || sc[2].Merged != 1 {
		t.Fatalf("unexpected scenarios: %+v", sc)
	}

	// Hard window with through-hole pad inside box => unresolved & blocking.
	b.Pads = append(b.Pads, Pad{
		Ref: "J1", Num: "1", Net: "D2", Layer: 12, Center: Point{3, 3}, WidthMM: 1.0, HeightMM: 1.0, Shape: "CIRCLE", HasHole: true,
	})
	rep2, err := CheckPlaneWeb(b, []PlaneWebWindow{
		{
			Name: "w-pth", Basis: "PTH conflict", Layer: 2, Net: "GND",
			BoxMM: [4]float64{1, 1, 5, 5}, MinWebMM: 0.12, RadialMM: 0.10, Hard: true,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep2.Unresolved) != 1 || len(rep2.Blocking) != 1 {
		t.Fatalf("expected unresolved + blocking due to PTH pad, got %+v", rep2)
	}
}
