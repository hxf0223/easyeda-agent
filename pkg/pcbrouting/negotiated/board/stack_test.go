package board

import (
	"os"
	"path/filepath"
	"testing"
)

func TestTwoLayerInput(t *testing.T) {
	f := filepath.Join(t.TempDir(), "dump.json")
	load := func(copper string) (*Board, error) {
		raw := `{"copperLayers":2,"rules":{"clearanceTrackTrackMil":6},"outline":{"points":[[0,0],[100,0],[100,100]]},"components":[{"pads":[{"layer":12}]}],"copper":` + copper + "}"
		if err := os.WriteFile(f, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		return LoadEasyEDA(f)
	}
	b, err := load("{}")
	if err != nil || !b.DualLayer || b.TrackClearance != 6 || b.Pads[0].Layers != 3 {
		t.Fatal(b, err)
	}
	if _, err := load(`{"lines":[{"layer":16}]}`); err == nil {
		t.Fatal("accepted inner copper")
	}
}

func TestFourLayerPureInnerPlaneProjection(t *testing.T) {
	base := `{"copperLayers":4,"rules":{"clearanceTrackTrackMil":5},"outline":{"points":[[0,0],[100,0],[100,100]]},`
	// Valid 4-layer board: outer pads/lines on L1/L2, full pours on L15 (GND) and L16 (3V3).
	raw := base + `"components":[{"designator":"U1","pads":[{"padNumber":"1","net":"A","layer":1},{"padNumber":"2","net":"GND","layer":12}]}],"copper":{"lines":[{"layer":1,"net":"A"}],"pours":[{"layer":15,"net":"GND"},{"layer":16,"net":"3V3"},{"layer":15,"net":"GND"}]}}`
	b, err := ParseEasyEDAWithOptions([]byte(raw), ParseOptions{SignalLayers: []int{1, 2}})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !b.DualLayer || b.Pads[1].Layers != 3 || len(b.Planes) != 0 {
		t.Fatalf("unexpected projection: dual=%v padLayers=%d planes=%+v", b.DualLayer, b.Pads[1].Layers, b.Planes)
	}
	if len(b.InnerPlaneNets) != 2 || b.InnerPlaneNets[0] != "3V3" || b.InnerPlaneNets[1] != "GND" {
		t.Fatalf("unexpected InnerPlaneNets: %v", b.InnerPlaneNets)
	}
	// Reject inner-layer track.
	badLine := base + `"components":[],"copper":{"lines":[{"layer":15,"net":"A"}]}}`
	if _, err := ParseEasyEDAWithOptions([]byte(badLine), ParseOptions{SignalLayers: []int{1, 2}}); err == nil {
		t.Fatal("accepted inner track in 2L projection")
	}
	// Reject inner-layer-only pad.
	badPad := base + `"components":[{"designator":"U1","pads":[{"padNumber":"1","net":"A","layer":15}]}],"copper":{}}`
	if _, err := ParseEasyEDAWithOptions([]byte(badPad), ParseOptions{SignalLayers: []int{1, 2}}); err == nil {
		t.Fatal("accepted inner pad in 2L projection")
	}
	// Reject invalid signal layer spec.
	if _, err := ParseEasyEDAWithOptions([]byte(raw), ParseOptions{SignalLayers: []int{1, 15}}); err == nil {
		t.Fatal("accepted non-1,2 signal layers")
	}
}

func TestRoundCopperRequiresPlainCircle(t *testing.T) {
	raw := []byte(`{"copperLayers":2,"outline":{"points":[[0,0],[100,0],[100,100]]},"components":[{"pads":[
 {"shape":["ELLIPSE",20,20],"rotation":90,"specialPad":[]},
 {"shape":["ELLIPSE",20,18]},
 {"shape":["ELLIPSE",20,20],"specialPadPresent":true},
 {"shape":["ELLIPSE",20,20],"specialPad":[1]},
 {"shape":["RECT",20,20]},
 {"shape":["ELLIPSE",0,0]}
 ]}]}`)
	b, err := ParseEasyEDA(raw)
	if err != nil || len(b.Pads) != 6 {
		t.Fatal(b, err)
	}
	for i, p := range b.Pads {
		want := 0.
		if i == 0 {
			want = 10
		}
		if p.Radius != want {
			t.Fatalf("pad %d radius %g", i, p.Radius)
		}
	}
}
