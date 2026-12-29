package negotiated

import (
	"strings"
	"testing"
	"time"

	"github.com/zhoushoujianwork/easyeda-agent/pkg/pcbrouting/negotiated/board"
	"github.com/zhoushoujianwork/easyeda-agent/pkg/pcbrouting/negotiated/geom"
	"github.com/zhoushoujianwork/easyeda-agent/pkg/pcbrouting/negotiated/route"
)

func TestChangesExcludesReroutedNets(t *testing.T) {
	plans := []route.PlanNet{{Net: "PA2"}, {Net: "PA3", Failed: true}, {Net: "PA0"}, {Net: "PA1", Failed: true}}
	gains, losses := changes(plans, []string{"PA0", "PA1"})
	if len(gains) != 1 || gains[0] != "PA2" || len(losses) != 1 || losses[0] != "PA1" {
		t.Fatal(gains, losses)
	}
}

func TestFastForwardMixedBlockedGroupWithMovable(t *testing.T) {
	// NEW1 is blocked by movable OLD; NEW2 is unblocked. With --movable OLD,
	// round 0 must skip running level-0 negotiation and immediately expand.
	b, o := crossing(60)
	b.Pads = append(b.Pads,
		board.Pad{Key: "F.1", Net: "NEW2", Layers: 1, X: 20, Y: 20, Rect: geom.Rect{X0: 15, Y0: 15, X1: 25, Y1: 25}},
		board.Pad{Key: "F.2", Net: "NEW2", Layers: 1, X: 100, Y: 20, Rect: geom.Rect{X0: 95, Y0: 15, X1: 105, Y1: 25}},
	)
	var logs []string
	o.Log = func(f string, a ...any) {
		logs = append(logs, strings.TrimSpace(f))
	}
	res, err := Solve(b, []NetSpec{{Net: "NEW"}, {Net: "NEW2"}}, o)
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(logs, "\n")
	if !strings.Contains(joined, "advancing early to movable-net expansion") {
		t.Fatalf("expected early fast-forward log, got:\n%s", joined)
	}
	if len(res.Gained) == 0 || len(res.Violations) > 0 {
		t.Fatalf("expected successful expansion after fast-forward, got gained=%v failed=%v violations=%v", res.Gained, res.Failed, res.Violations)
	}

	// Fallback when no movable net can unblock the blocked pair: unblocked NEW2
	// must still be solved on the final fallback pass.
	bBlocked := b.Clone()
	bBlocked.Segs = append(bBlocked.Segs, board.Seg{Net: "WALL", X1: 120, Y1: 0, X2: 120, Y2: 200, W: 10})
	o.Movable = []string{"DUMMY"}
	bBlocked.Pads = append(bBlocked.Pads,
		board.Pad{Key: "D.1", Net: "DUMMY", Layers: 1, X: 260, Y: 20, Rect: geom.Rect{X0: 255, Y0: 15, X1: 265, Y1: 25}},
		board.Pad{Key: "D.2", Net: "DUMMY", Layers: 1, X: 280, Y: 20, Rect: geom.Rect{X0: 275, Y0: 15, X1: 285, Y1: 25}},
	)
	bBlocked.Segs = append(bBlocked.Segs, board.Seg{Net: "DUMMY", X1: 260, Y1: 20, X2: 280, Y2: 20, W: 6})
	o.Budget = 5 * time.Second
	res2, err := Solve(bBlocked, []NetSpec{{Net: "NEW"}, {Net: "NEW2"}}, o)
	if err != nil {
		t.Fatal(err)
	}
	if len(res2.Gained) != 1 || res2.Gained[0] != "NEW2" || len(res2.Failed) != 1 || res2.Failed[0] != "NEW" {
		t.Fatalf("expected fallback to route unblocked NEW2, got gained=%v failed=%v", res2.Gained, res2.Failed)
	}
}
