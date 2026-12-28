package pcbhs

import "testing"

func TestCheckCopperCorners_ChamferedPassAndRectFail(t *testing.T) {
	b := test2LayerBoard()
	// Chamfered octagon has all interior angles = 135°.
	b.CopperAreas = []CopperArea{
		{
			ID: "oct", Stage: "pour-outline", Net: "GND", Layer: 1,
			Exterior: []Point{
				{1, 0}, {3, 0}, {4, 1}, {4, 3}, {3, 4}, {1, 4}, {0, 3}, {0, 1},
			},
		},
	}
	rep, err := CheckCopperCorners(b, 0.02)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Blocking != 0 || rep.AreasChecked != 1 {
		t.Fatalf("expected chamfered octagon clean, got %+v", rep)
	}

	// Rectangle produces 4 right-angle protruding tips; L-shaped hole produces a notch.
	b.CopperAreas = []CopperArea{
		{
			ID: "rect-hole", Stage: "poured", Net: "GND", Layer: 1,
			Exterior: []Point{{0, 0}, {10, 0}, {10, 10}, {0, 10}},
			Holes: [][]Point{
				{{2, 2}, {2, 6}, {6, 6}, {6, 2}},
			},
		},
		{
			ID: "arc-poly", Stage: "pour-outline", Net: "3V3", Layer: 2,
			Exterior: []Point{{0, 0}, {5, 0}, {5, 5}}, HasArcEdge: true,
		},
	}
	rep, err = CheckCopperCorners(b, 0.02)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Tips != 4 || rep.Notches != 4 || rep.Blocking != 8 {
		t.Fatalf("expected 4 tips + 4 hole notches = 8, got tips=%d notches=%d blocking=%d", rep.Tips, rep.Notches, rep.Blocking)
	}
	if len(rep.Unsupported) != 1 || rep.Unsupported[0].ID != "arc-poly" {
		t.Fatalf("expected arc-edged copper reported unsupported, got %+v", rep.Unsupported)
	}
}
