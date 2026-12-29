package negotiated

import (
	"testing"
	"time"

	"github.com/zhoushoujianwork/easyeda-agent/pkg/pcbrouting/negotiated/board"
	"github.com/zhoushoujianwork/easyeda-agent/pkg/pcbrouting/negotiated/geom"
	"github.com/zhoushoujianwork/easyeda-agent/pkg/pcbrouting/negotiated/route"
)

func TestReserveUnroutedFinePitchEscapesProtectsNeighbourExit(t *testing.T) {
	b := &board.Board{
		DualLayer: true,
		MinX:      0, MinY: 0, MaxX: 300, MaxY: 200,
		Outline: []geom.Pt{{X: 0, Y: 0}, {X: 300, Y: 0}, {X: 300, Y: 200}, {X: 0, Y: 200}},
	}
	addPad := func(comp, num, net string, x, y, w, h float64) {
		b.Pads = append(b.Pads, board.Pad{
			Key: comp + "." + num, Comp: comp, Net: net, Layers: 1, X: x, Y: y,
			Rect: geom.Rect{X0: x - w/2, Y0: y - h/2, X1: x + w/2, Y1: y + h/2},
		})
	}
	// QFN-style 4-pad row on the right edge of U1 (pitch 20 mil <= 32 mil).
	addPad("U1", "1", "SIG_A", 100, 70, 24, 10)
	addPad("U1", "2", "SIG_B", 100, 90, 24, 10) // unrouted neighbour to protect
	addPad("U1", "3", "SIG_C", 100, 110, 24, 10)
	addPad("U1", "4", "GND", 100, 130, 24, 10)
	// Far pads to satisfy >=2 pads per net.
	addPad("R1", "1", "SIG_A", 250, 100, 20, 20)
	addPad("R2", "1", "SIG_B", 250, 150, 20, 20)
	addPad("R3", "1", "SIG_C", 250, 50, 20, 20)
	addPad("R4", "1", "GND", 250, 175, 20, 20)
	b.InnerPlaneNets = []string{"GND"}

	// Mark SIG_C already connected by a track stub so it must NOT get a guard.
	b.Segs = []board.Seg{{Layer: 0, Net: "SIG_C", X1: 100, Y1: 110, X2: 120, Y2: 110, W: 5}}

	guards := ReserveUnroutedFinePitchEscapes(b, map[string]bool{"SIG_A": true}, 25, 5, 6)
	if len(guards) != 1 {
		t.Fatalf("expected exactly 1 guard (for unrouted SIG_B), got %d: %+v", len(guards), guards)
	}
	g := guards[0]
	if g.Net != "SIG_B" || g.Layers != 1 || g.Kind != "keepout" {
		t.Fatalf("unexpected guard: %+v", g)
	}
	if g.Rect.X0 != 112 || g.Rect.X1 != 137 {
		t.Fatalf("expected guard extending +25 mil from U1.2 right edge (112..137), got %+v", g.Rect)
	}

	// Verify routing SIG_A with the guard keeps SIG_A clear of SIG_B's escape stub.
	bWithGuard := b.Clone()
	bWithGuard.Blocks = append(bWithGuard.Blocks, guards...)
	r := route.DefaultRules()
	r.Width = 5
	r.Clr = 6
	r.ClrTT = 5
	r.NoTrack = 2
	res, err := Solve(bWithGuard, []NetSpec{{Net: "SIG_A"}}, Options{Rules: r, Seeds: 1, Budget: 5 * time.Second})
	if err != nil || len(res.Failed) != 0 || len(res.Violations) != 0 {
		t.Fatalf("expected SIG_A to route cleanly around SIG_B escape guard: err=%v failed=%v violations=%v", err, res.Failed, res.Violations)
	}
	for _, sg := range res.Plans[0].Lines {
		if geom.SegRect(geom.Pt{X: sg.X1, Y: sg.Y1}, geom.Pt{X: sg.X2, Y: sg.Y2}, g.Rect) < 0 {
			t.Fatalf("SIG_A crossed protected SIG_B escape guard %+v: seg=%+v", g.Rect, sg)
		}
	}
}
