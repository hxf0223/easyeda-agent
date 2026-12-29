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

func TestCheckCopperCorners_InnerFullBoardPlaneRectIsAdvisory(t *testing.T) {
	b := &Board{
		UUID: "b4",
		Layers: []Layer{
			{ID: 1, Name: "TOP", Role: "TOP"},
			{ID: 15, Name: "IN1", Role: "SIGNAL"},
			{ID: 16, Name: "IN2", Role: "SIGNAL"},
			{ID: 2, Name: "BOTTOM", Role: "BOTTOM"},
		},
		Outline: &Outline{MinX: 0, MinY: 0, MaxX: 66.04, MaxY: 29.972},
		CopperAreas: []CopperArea{
			{ID: "gnd-in1", Stage: "pour-outline", Net: "GND", Layer: 15,
				Exterior: []Point{{0.508, 0.508}, {65.532, 0.508}, {65.532, 29.464}, {0.508, 29.464}}},
			{ID: "v33-in2", Stage: "pour-outline", Net: "3V3", Layer: 16,
				Exterior: []Point{{0.508, 0.508}, {65.532, 0.508}, {65.532, 29.464}, {0.508, 29.464}}},
		},
	}
	rep, err := CheckCopperCorners(b, 0.02)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Advisory != 8 || rep.Blocking != 0 || rep.Tips != 0 || rep.Notches != 0 {
		t.Fatalf("expected 8 advisory and 0 blocking on full-board inner rect pours, got %+v", rep)
	}
	for _, f := range rep.Findings {
		if !f.Advisory {
			t.Fatalf("expected finding advisory=true: %+v", f)
		}
	}

	// Small local inner-layer patch stays blocking.
	b.CopperAreas = []CopperArea{
		{ID: "patch", Stage: "pour-outline", Net: "3V3", Layer: 15,
			Exterior: []Point{{10, 10}, {15, 10}, {15, 15}, {10, 15}}},
	}
	rep, err = CheckCopperCorners(b, 0.02)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Blocking != 4 || rep.Advisory != 0 {
		t.Fatalf("expected local inner patch blocking=4, got %+v", rep)
	}

	// Full-board inner pour with interior rectangular hole: exterior=4 advisory, hole=4 blocking.
	b.CopperAreas = []CopperArea{
		{ID: "with-hole", Stage: "poured", Net: "GND", Layer: 15,
			Exterior: []Point{{0.5, 0.5}, {65.5, 0.5}, {65.5, 29.5}, {0.5, 29.5}},
			Holes:    [][]Point{{{10, 10}, {10, 15}, {15, 15}, {15, 10}}}},
	}
	rep, err = CheckCopperCorners(b, 0.02)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Advisory != 4 || rep.Notches != 4 || rep.Blocking != 4 {
		t.Fatalf("expected 4 advisory + 4 hole blocking, got %+v", rep)
	}

	// Outer-layer full-board rectangular pour stays blocking.
	b.CopperAreas = []CopperArea{
		{ID: "outer-gnd", Stage: "pour-outline", Net: "GND", Layer: 1,
			Exterior: []Point{{0.5, 0.5}, {65.5, 0.5}, {65.5, 29.5}, {0.5, 29.5}}},
	}
	rep, err = CheckCopperCorners(b, 0.02)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Blocking != 4 || rep.Advisory != 0 {
		t.Fatalf("expected outer-layer full rect pour blocking=4, got %+v", rep)
	}

	// Inner-layer non-rectangular/acute corner stays blocking.
	b.CopperAreas = []CopperArea{
		{ID: "acute-in", Stage: "pour-outline", Net: "GND", Layer: 15,
			Exterior: []Point{{0, 0}, {65, 0}, {65, 29}, {30, 29}, {28, 15}, {26, 29}, {0, 29}}},
	}
	rep, err = CheckCopperCorners(b, 0.02)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Blocking == 0 || rep.Advisory != 0 {
		t.Fatalf("expected non-rectangular inner pour corners blocking with 0 advisory, got %+v", rep)
	}
}
