package pcbhs

import "testing"

func test2LayerBoard() *Board {
	return &Board{
		UUID: "b1",
		Layers: []Layer{
			{ID: 1, Name: "TOP", Role: "TOP", ZMM: 0},
			{ID: 2, Name: "BOTTOM", Role: "BOTTOM", ZMM: 1.6},
		},
	}
}

func TestCheckAcuteAngles_Normal45And90(t *testing.T) {
	b := test2LayerBoard()
	b.Tracks = []Track{
		{ID: "t1", Net: "SIG", Layer: 1, Start: Point{0, 0}, End: Point{2, 0}, WidthMM: 0.2},
		{ID: "t2", Net: "SIG", Layer: 1, Start: Point{2, 0}, End: Point{3, 1}, WidthMM: 0.2}, // 135 deg opening
	}
	rep := CheckAcuteAngles(b)
	if rep.Blocking != 0 || rep.Review != 0 {
		t.Fatalf("expected clean 135° bend, got blocking=%d review=%d findings=%+v", rep.Blocking, rep.Review, rep.Findings)
	}
}

func TestCheckAcuteAngles_ExposedAcuteJointAndTap(t *testing.T) {
	b := test2LayerBoard()
	b.Tracks = []Track{
		{ID: "t1", Net: "SIG", Layer: 1, Start: Point{0, 0}, End: Point{2, 0}, WidthMM: 0.2},
		{ID: "t2", Net: "SIG", Layer: 1, Start: Point{2, 0}, End: Point{0.5, 1.5}, WidthMM: 0.2}, // 45° acute opening
	}
	rep := CheckAcuteAngles(b)
	if rep.Blocking != 1 {
		t.Fatalf("expected 1 blocking acute joint, got %d findings=%+v", rep.Blocking, rep.Findings)
	}
	if rep.Findings[0].Reason != "acute-joint" || rep.Findings[0].EdgeModel != "exposed-in-line-model" {
		t.Fatalf("unexpected finding: %+v", rep.Findings[0])
	}

	// T-junction tap at mid-segment with 45° acute angle.
	b2 := test2LayerBoard()
	b2.Tracks = []Track{
		{ID: "trunk", Net: "SIG", Layer: 1, Start: Point{0, 0}, End: Point{4, 0}, WidthMM: 0.2},
		{ID: "tap", Net: "SIG", Layer: 1, Start: Point{2, 0}, End: Point{3, 1}, WidthMM: 0.2},
	}
	rep2 := CheckAcuteAngles(b2)
	if rep2.Blocking != 1 || rep2.ByJunction["tap"] != 1 {
		t.Fatalf("expected blocking tap acute angle, got %+v", rep2)
	}
}

func TestCheckAcuteAngles_PadInsideVsExposedOutlet(t *testing.T) {
	// Large 0.8x0.8mm pad covers the 0.15mm trace wedge apex (0.181, 0.075) => inspect (under-land).
	bCovered := test2LayerBoard()
	bCovered.Pads = []Pad{
		{Ref: "U1", Num: "1", Net: "OSC", Layer: 1, Center: Point{0, 0}, WidthMM: 0.8, HeightMM: 0.8, Shape: "RECT"},
	}
	bCovered.Tracks = []Track{
		{ID: "h", Net: "OSC", Layer: 1, Start: Point{0, 0}, End: Point{3, 0}, WidthMM: 0.15},
		{ID: "d", Net: "OSC", Layer: 1, Start: Point{0, 0}, End: Point{2, 2}, WidthMM: 0.15},
	}
	repCovered := CheckAcuteAngles(bCovered)
	if repCovered.OutletPairs != 1 || repCovered.Review != 1 || repCovered.Blocking != 0 {
		t.Fatalf("expected 1 covered outlet pair (inspect), got outlets=%d blocking=%d review=%d findings=%+v",
			repCovered.OutletPairs, repCovered.Blocking, repCovered.Review, repCovered.Findings)
	}
	if repCovered.Findings[0].Reason != "acute-contact" || repCovered.Findings[0].EdgeModel != "under-land" {
		t.Fatalf("unexpected covered finding: %+v", repCovered.Findings[0])
	}

	// Small 0.25x0.25mm pad leaves the wedge apex (0.181, 0.075) exposed outside copper => blocking rework.
	bExposed := test2LayerBoard()
	bExposed.Pads = []Pad{
		{Ref: "U1", Num: "1", Net: "OSC", Layer: 1, Center: Point{0, 0}, WidthMM: 0.25, HeightMM: 0.25, Shape: "RECT"},
	}
	bExposed.Tracks = bCovered.Tracks
	repExposed := CheckAcuteAngles(bExposed)
	if repExposed.OutletPairs != 1 || repExposed.Blocking != 1 {
		t.Fatalf("expected 1 blocking acute-contact outlet pair, got outlets=%d blocking=%d findings=%+v",
			repExposed.OutletPairs, repExposed.Blocking, repExposed.Findings)
	}
	if repExposed.Findings[0].Reason != "acute-contact" || repExposed.Findings[0].EdgeModel != "exposed-in-line-model" {
		t.Fatalf("expected reason acute-contact/exposed-in-line-model, got %+v", repExposed.Findings[0])
	}
}

func TestCheckAcuteAngles_FoldbackAndUnsupported(t *testing.T) {
	b := test2LayerBoard()
	b.Tracks = []Track{
		{ID: "t1", Net: "SIG", Layer: 1, Start: Point{0, 0}, End: Point{2, 0}, WidthMM: 0.2},
		{ID: "t2", Net: "SIG", Layer: 1, Start: Point{2, 0}, End: Point{1, 0}, WidthMM: 0.2},
		{ID: "t3", Net: "", Layer: 1, Start: Point{5, 0}, End: Point{6, 0}, WidthMM: 0.2},
	}
	rep := CheckAcuteAngles(b)
	if rep.Review == 0 || len(rep.Unsupported) != 1 {
		t.Fatalf("expected foldback review and 1 unsupported netless trace, got %+v", rep)
	}
}
