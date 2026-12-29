package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// planApplyFake is an in-memory board. With mergeOnDelete it reproduces the
// editor behaviour behind #312: deleting a track makes two collinear neighbours
// of the same net merge into ONE new primitive with a new id.
type planApplyFake struct {
	lines         []planApplyLiveLine
	vias          []planApplyLiveVia
	arcs          map[string]int
	next          int
	mergeOnDelete bool
	dropWidth     float64 // when > 0, AddLine stores this width instead (a write that lands wrong)
	writes        int
}

func (f *planApplyFake) id() string { f.next++; return fmt.Sprintf("p%d", f.next) }

func (f *planApplyFake) Read() (*planApplyState, error) {
	return &planApplyState{Lines: append([]planApplyLiveLine(nil), f.lines...), Vias: append([]planApplyLiveVia(nil), f.vias...), Arcs: f.arcs}, nil
}

func (f *planApplyFake) DeleteLines(ids []string) error {
	del := map[string]bool{}
	for _, id := range ids {
		del[id] = true
	}
	var kept []planApplyLiveLine
	removed := false
	for _, l := range f.lines {
		if del[l.ID] {
			removed = true
			continue
		}
		kept = append(kept, l)
	}
	f.lines = kept
	if removed && f.mergeOnDelete {
		f.merge()
	}
	return nil
}

// merge joins the first pair of collinear same-net same-layer tracks that share an end point.
func (f *planApplyFake) merge() {
	for i := range f.lines {
		for j := range f.lines {
			a, b := f.lines[i], f.lines[j]
			if i == j || a.Net != b.Net || a.Layer != b.Layer || a.X2 != b.X1 || a.Y2 != b.Y1 {
				continue
			}
			if (a.X2-a.X1)*(b.Y2-b.Y1) != (a.Y2-a.Y1)*(b.X2-b.X1) {
				continue
			}
			m := planApplyLiveLine{ID: f.id(), planApplyTrack: planApplyTrack{Net: a.Net, Layer: a.Layer, X1: a.X1, Y1: a.Y1, X2: b.X2, Y2: b.Y2, Width: a.Width}}
			var out []planApplyLiveLine
			for k, l := range f.lines {
				if k != i && k != j {
					out = append(out, l)
				}
			}
			f.lines = append(out, m)
			return
		}
	}
}

func (f *planApplyFake) DeleteVias(ids []string) error {
	del := map[string]bool{}
	for _, id := range ids {
		del[id] = true
	}
	var kept []planApplyLiveVia
	for _, v := range f.vias {
		if !del[v.ID] {
			kept = append(kept, v)
		}
	}
	f.vias = kept
	return nil
}

func (f *planApplyFake) AddLine(t planApplyTrack) error {
	f.writes++
	if f.dropWidth > 0 {
		t.Width = f.dropWidth
	}
	f.lines = append(f.lines, planApplyLiveLine{ID: f.id(), planApplyTrack: t})
	return nil
}

func (f *planApplyFake) AddVia(v planApplyVia) error {
	f.writes++
	f.vias = append(f.vias, planApplyLiveVia{ID: f.id(), planApplyVia: v})
	return nil
}

func (f *planApplyFake) line(net string, layer int, x1, y1, x2, y2, w float64) {
	f.lines = append(f.lines, planApplyLiveLine{ID: f.id(), planApplyTrack: planApplyTrack{Net: net, Layer: layer, X1: x1, Y1: y1, X2: x2, Y2: y2, Width: w}})
}

func planApplyTestTarget() *planApplyTarget {
	return &planApplyTarget{
		Replace: map[string]bool{"A": true},
		Lines:   []planApplyTrack{{Net: "A", Layer: 1, X1: 0, Y1: 0, X2: 100, Y2: 0, Width: 5}, {Net: "A", Layer: 2, X1: 100, Y1: 0, X2: 100, Y2: 80, Width: 5}},
		Vias:    []planApplyVia{{Net: "A", X: 100, Y: 0}},
	}
}

func TestPlanApplyReplacesNetAndLeavesOthers(t *testing.T) {
	f := &planApplyFake{}
	f.line("A", 1, 0, 0, 40, 40, 8)     // old route of A
	f.line("KEEP", 1, 0, 50, 90, 50, 8) // must survive untouched
	f.vias = append(f.vias, planApplyLiveVia{ID: "v-old", planApplyVia: planApplyVia{Net: "A", X: 40, Y: 40}}, planApplyLiveVia{ID: "v-keep", planApplyVia: planApplyVia{Net: "KEEP", X: 90, Y: 50}})
	rep, err := runPlanApply(f, planApplyTestTarget(), 3, false)
	if err != nil || !rep.OK || !rep.Reconciled || !rep.OtherNetsIntact {
		t.Fatalf("err=%v report=%+v", err, rep)
	}
	if rep.LinesDeleted != 1 || rep.LinesCreated != 2 || rep.ViasDeleted != 1 || rep.ViasCreated != 1 || rep.Passes != 1 {
		t.Fatalf("counts: %+v", rep)
	}
	keep := 0
	for _, l := range f.lines {
		if l.Net == "KEEP" && l.Width == 8 {
			keep++
		}
	}
	if keep != 1 || len(f.lines) != 3 || len(f.vias) != 2 {
		t.Fatalf("board after apply: %d lines %d vias keep=%d", len(f.lines), len(f.vias), keep)
	}
	// a second run has nothing to do
	writes := f.writes
	rep, err = runPlanApply(f, planApplyTestTarget(), 3, false)
	if err != nil || rep.Passes != 0 || f.writes != writes {
		t.Fatalf("idempotent rerun wrote again: err=%v report=%+v", err, rep)
	}
}

// #312: the stem of a T is stored as two tracks; deleting the branch makes the
// editor merge them into a new primitive that no id list collected before knew.
func TestPlanApplySweepsTracksMergedDuringDelete(t *testing.T) {
	f := &planApplyFake{mergeOnDelete: true}
	f.line("A", 1, 0, 0, 30, 0, 5)   // stem, first half
	f.line("A", 1, 30, 0, 45, 0, 5)  // stem, second half
	f.line("A", 1, 30, 0, 30, 20, 5) // branch
	rep, err := runPlanApply(f, planApplyTestTarget(), 3, false)
	if err != nil || !rep.Reconciled {
		t.Fatalf("err=%v report=%+v", err, rep)
	}
	for _, l := range f.lines {
		if l.Net == "A" && l.Layer == 1 && l.X2 == 45 {
			t.Fatalf("merged leftover survived: %+v", l)
		}
	}
	if len(f.lines) != 2 {
		t.Fatalf("want exactly the plan's 2 tracks, got %d", len(f.lines))
	}
}

// A net already drawn along the plan's path at another width has the right
// length; only the width-weighted comparison catches it.
func TestPlanApplyCatchesSamePathWrongWidth(t *testing.T) {
	f := &planApplyFake{}
	f.line("A", 1, 0, 0, 100, 0, 10)
	f.line("A", 2, 100, 0, 100, 80, 10)
	f.vias = append(f.vias, planApplyLiveVia{ID: "v", planApplyVia: planApplyVia{Net: "A", X: 100, Y: 0}})
	rep, err := runPlanApply(f, planApplyTestTarget(), 3, true)
	if err != nil || rep.Reconciled || len(rep.Mismatches) != 2 || rep.Mismatches[0].Kind != "width" || rep.LinesDeleted != 2 || rep.LinesCreated != 2 {
		t.Fatalf("dry run should report two width mismatches: err=%v report=%+v", err, rep)
	}
	if f.writes != 0 || len(f.lines) != 2 {
		t.Fatal("dry run changed the board")
	}
	rep, err = runPlanApply(f, planApplyTestTarget(), 3, false)
	if err != nil || !rep.Reconciled {
		t.Fatalf("err=%v report=%+v", err, rep)
	}
	for _, l := range f.lines {
		if l.Width != 5 {
			t.Fatalf("track kept the old width: %+v", l)
		}
	}
}

func TestPlanApplyFailsClosed(t *testing.T) {
	// writes that land at the wrong width never reconcile
	f := &planApplyFake{dropWidth: 9}
	rep, err := runPlanApply(f, planApplyTestTarget(), 2, false)
	if err == nil || rep.OK || rep.Reconciled || rep.Passes != 2 || !strings.Contains(err.Error(), "does not match the plan") {
		t.Fatalf("want a reconcile failure after 2 passes: err=%v report=%+v", err, rep)
	}
	// locked copper is refused, not unlocked behind the user's back
	f = &planApplyFake{}
	f.line("A", 1, 0, 0, 40, 40, 8)
	f.lines[0].Locked = true
	if _, err = runPlanApply(f, planApplyTestTarget(), 3, false); err == nil || !strings.Contains(err.Error(), "locked") || len(f.lines) != 1 {
		t.Fatalf("locked copper: err=%v lines=%d", err, len(f.lines))
	}
	// arcs on a net to replace are refused
	f = &planApplyFake{arcs: map[string]int{"A": 1}}
	if _, err = runPlanApply(f, planApplyTestTarget(), 3, false); err == nil || !strings.Contains(err.Error(), "arc") {
		t.Fatalf("arcs: err=%v", err)
	}
}

func TestLoadPlanApplyTarget(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "plan.json")
	write := func(s string) {
		if err := os.WriteFile(path, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	lm, err := parsePlanApplyLayerMap("0=1, 1=2,2=16")
	if err != nil || lm[2] != 16 {
		t.Fatalf("layer map: %v %v", lm, err)
	}
	if _, err := parsePlanApplyLayerMap("0=top"); err == nil {
		t.Fatal("bad layer map accepted")
	}
	write(`[{"net":"A","width":5,"lines":[{"Layer":2,"X1":0,"Y1":0,"X2":10,"Y2":0},{"Layer":0,"X1":3,"Y1":3,"X2":3,"Y2":3}],"vias":[[10,0],[10,0]]},
	        {"net":"B","width":5,"failed":true,"lines":[],"vias":[]}]`)
	tg, err := loadPlanApplyTarget(path, lm, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(tg.Lines) != 1 || tg.Lines[0].Layer != 16 || len(tg.Vias) != 1 || !tg.Replace["A"] || !tg.Replace["B"] || len(tg.Skipped) != 1 {
		t.Fatalf("target: %+v", tg)
	}
	if _, err := loadPlanApplyTarget(path, lm, []string{"A"}); err == nil || !strings.Contains(err.Error(), "not in --replace-nets") {
		t.Fatalf("plan net outside --replace-nets accepted: %v", err)
	}
	if tg, err = loadPlanApplyTarget(path, lm, []string{"A", "B", "OLD"}); err != nil || !tg.Replace["OLD"] {
		t.Fatalf("extra replace net: %v", err)
	}
	if _, err := loadPlanApplyTarget(path, map[int]int{0: 1}, nil); err == nil || !strings.Contains(err.Error(), "--layer-map") {
		t.Fatalf("unmapped layer accepted: %v", err)
	}
	write(`[{"net":"A","width":0,"lines":[{"Layer":0,"X1":0,"Y1":0,"X2":10,"Y2":0}]}]`)
	if _, err := loadPlanApplyTarget(path, lm, nil); err == nil || !strings.Contains(err.Error(), "no width") {
		t.Fatalf("zero width accepted: %v", err)
	}
}

func TestPlanApplyNormalizesStraightLinesWithoutArcs(t *testing.T) {
	lines := []planApplyTrack{
		// Snap 0.1 mil + near-collinear (< 1.5° and <= 0.02 mil deviation) -> merge into 1 segment.
		{Net: "M", Layer: 1, X1: 0.02, Y1: 0.01, X2: 50.0, Y2: 0.0, Width: 5},
		{Net: "M", Layer: 1, X1: 50.0, Y1: 0.0, X2: 100.04, Y2: 0.0, Width: 5},
		// Degenerate micro-segment (< 0.1 mil) -> dropped.
		{Net: "M", Layer: 1, X1: 10.0, Y1: 10.0, X2: 10.04, Y2: 10.04, Width: 5},
		// T-junction (degree 3 at 50,0) -> must NOT merge.
		{Net: "TJ", Layer: 1, X1: 0, Y1: 0, X2: 50, Y2: 0, Width: 5},
		{Net: "TJ", Layer: 1, X1: 50, Y1: 0, X2: 100, Y2: 0, Width: 5},
		{Net: "TJ", Layer: 1, X1: 50, Y1: 0, X2: 50, Y2: 20, Width: 5},
		// Via anchor at (50,0) -> must NOT merge across via.
		{Net: "V", Layer: 1, X1: 0, Y1: 0, X2: 50, Y2: 0, Width: 5},
		{Net: "V", Layer: 1, X1: 50, Y1: 0, X2: 100, Y2: 0, Width: 5},
		// Width change at (50,0) -> must NOT merge.
		{Net: "W", Layer: 1, X1: 0, Y1: 0, X2: 50, Y2: 0, Width: 5},
		{Net: "W", Layer: 1, X1: 50, Y1: 0, X2: 100, Y2: 0, Width: 8},
		// 45° bend -> must NOT merge.
		{Net: "B45", Layer: 1, X1: 0, Y1: 0, X2: 50, Y2: 0, Width: 5},
		{Net: "B45", Layer: 1, X1: 50, Y1: 0, X2: 100, Y2: 50, Width: 5},
		// Small angle (~1.15° < 1.5°) but deviation 0.1 mil > 0.02 mil -> must NOT merge.
		{Net: "DEV", Layer: 1, X1: 0, Y1: 0, X2: 5, Y2: 0.1, Width: 5},
		{Net: "DEV", Layer: 1, X1: 5, Y1: 0.1, X2: 10, Y2: 0, Width: 5},
	}
	vias := []planApplyVia{{Net: "V", X: 50.01, Y: -0.02}}

	got := normalizePlanApplyLines(lines, vias)
	countByNet := map[string]int{}
	for _, s := range got {
		countByNet[s.Net]++
	}
	if countByNet["M"] != 1 {
		t.Fatalf("expected M merged to 1 segment without micro-seg, got %d (%+v)", countByNet["M"], got)
	}
	for _, net := range []string{"TJ", "V", "W", "B45", "DEV"} {
		want := 2
		if net == "TJ" {
			want = 3
		}
		if countByNet[net] != want {
			t.Fatalf("net %s should keep %d segments, got %d", net, want, countByNet[net])
		}
	}
	// Verify snapped coordinates of merged M segment.
	for _, s := range got {
		if s.Net == "M" && (s.X1 != 0 || s.Y1 != 0 || s.X2 != 100 || s.Y2 != 0) {
			t.Fatalf("unexpected snapped M coords: %+v", s)
		}
	}
}

func TestPlanApplyDetectsShiftedCopperWithSameLengthAndWidth(t *testing.T) {
	f := &planApplyFake{}
	// Same net/layer/length/width as target, but shifted 20 mil in Y.
	f.line("A", 1, 0, 20, 100, 20, 5)
	f.line("A", 2, 100, 0, 100, 80, 5)
	f.vias = append(f.vias, planApplyLiveVia{ID: "v", planApplyVia: planApplyVia{Net: "A", X: 100, Y: 0}})

	rep, err := runPlanApply(f, planApplyTestTarget(), 3, true)
	if err != nil || rep.Reconciled {
		t.Fatalf("dry run must report shifted copper mismatch: err=%v rep=%+v", err, rep)
	}
	var kinds []string
	for _, m := range rep.Mismatches {
		kinds = append(kinds, m.Kind)
	}
	if strings.Join(kinds, ",") != "coverage-extra,coverage-missing" {
		t.Fatalf("unexpected mismatch kinds: %+v", rep.Mismatches)
	}
	if f.writes != 0 {
		t.Fatal("dry run modified board")
	}

	rep, err = runPlanApply(f, planApplyTestTarget(), 3, false)
	if err != nil || !rep.OK || !rep.Reconciled {
		t.Fatalf("apply should replace shifted copper and reconcile: err=%v rep=%+v", err, rep)
	}
	if len(f.lines) != 2 {
		t.Fatalf("want 2 tracks after replacing shifted copper, got %+v", f.lines)
	}
}

func TestPlanApplyAcceptsHostSplitAndMergedTracks(t *testing.T) {
	// Target has 100 mil on L1; host split it into two 50 mil tracks.
	f := &planApplyFake{}
	f.line("A", 1, 0, 0, 50, 0, 5)
	f.line("A", 1, 50, 0, 100, 0, 5)
	f.line("A", 2, 100, 0, 100, 80, 5)
	f.vias = append(f.vias, planApplyLiveVia{ID: "v", planApplyVia: planApplyVia{Net: "A", X: 100, Y: 0}})

	rep, err := runPlanApply(f, planApplyTestTarget(), 3, false)
	if err != nil || !rep.Reconciled || rep.Passes != 0 {
		t.Fatalf("split tracks covering target should reconcile with 0 writes: err=%v rep=%+v", err, rep)
	}

	// Target has two 50 mil tracks; host merged them into one 100 mil track.
	tg := planApplyTestTarget()
	tg.Lines = []planApplyTrack{
		{Net: "A", Layer: 1, X1: 0, Y1: 0, X2: 50, Y2: 0, Width: 5},
		{Net: "A", Layer: 1, X1: 50, Y1: 0, X2: 100, Y2: 0, Width: 5},
		{Net: "A", Layer: 2, X1: 100, Y1: 0, X2: 100, Y2: 80, Width: 5},
	}
	f2 := &planApplyFake{}
	f2.line("A", 1, 0, 0, 100, 0, 5)
	f2.line("A", 2, 100, 0, 100, 80, 5)
	f2.vias = append(f2.vias, planApplyLiveVia{ID: "v", planApplyVia: planApplyVia{Net: "A", X: 100, Y: 0}})

	rep, err = runPlanApply(f2, tg, 3, false)
	if err != nil || !rep.Reconciled || rep.Passes != 0 {
		t.Fatalf("merged track covering split target should reconcile with 0 writes: err=%v rep=%+v", err, rep)
	}
}

func TestPlanApplyKeepsExactPointOneMilSegments(t *testing.T) {
	lines := []planApplyTrack{
		{Net: "G1", Layer: 1, X1: 0.2, Y1: 0, X2: 0.3, Y2: 0, Width: 5},
		{Net: "G2", Layer: 1, X1: 10.2, Y1: 0, X2: 10.3, Y2: 0, Width: 5},
		{Net: "G3", Layer: 1, X1: 100.2, Y1: 0, X2: 100.3, Y2: 0, Width: 5},
	}
	got := normalizePlanApplyLines(lines, nil)
	if len(got) != 3 {
		t.Fatalf("IEEE-754 subtraction dropped valid 0.1 mil segments: got %d (%+v)", len(got), got)
	}
}

func TestPlanApplyPremergeIsDeterministicAndBoundsChainedDrift(t *testing.T) {
	// Shallow parabolic chain of 20 segments curving gently upward by ~0.1 mil total:
	// each single vertex sits well within 0.02 mil of its neighbors' chord, yet a
	// single straight chord from start to end exceeds 0.02 mil.
	var origPts []planApplyPt
	var lines []planApplyTrack
	const n = 20
	for i := 0; i <= n; i++ {
		tVal := float64(i) / n
		x := planApplyRound(tVal * 400)
		// Max sagitta ~0.2 mil at mid-span, each step angle ~0.1 deg.
		y := planApplyRound(0.8 * tVal * (1 - tVal))
		origPts = append(origPts, planApplyPt{X: x, Y: y})
	}
	for i := 0; i < n; i++ {
		lines = append(lines, planApplyTrack{
			Net: "ARCISH", Layer: 1,
			X1: origPts[i].X, Y1: origPts[i].Y,
			X2: origPts[i+1].X, Y2: origPts[i+1].Y,
			Width: 5,
		})
	}

	first := normalizePlanApplyLines(lines, nil)
	if len(first) <= 1 {
		t.Fatalf("chained micro-bend collapsed into 1 chord despite >0.02 mil total drift: %+v", first)
	}
	for _, pt := range origPts {
		best := math.Inf(1)
		for _, s := range first {
			if d := segPtDist(pt.X, pt.Y, s.X1, s.Y1, s.X2, s.Y2); d < best {
				best = d
			}
		}
		if best > planApplyPremergeDevMil+1e-6 {
			t.Fatalf("vertex %+v drifted %.4f mil > %.2f mil from merged result", pt, best, planApplyPremergeDevMil)
		}
	}
	for iter := 0; iter < 10; iter++ {
		again := normalizePlanApplyLines(lines, nil)
		if len(again) != len(first) {
			t.Fatalf("non-deterministic merge count on iter %d: %d vs %d", iter, len(again), len(first))
		}
		for i := range first {
			if again[i] != first[i] {
				t.Fatalf("non-deterministic merge output on iter %d seg %d: %+v vs %+v", iter, i, again[i], first[i])
			}
		}
	}
}

func TestLoadPlanApplyTargetViaFormatsAndValidation(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "vias.json")
	lm := map[int]int{0: 1, 1: 2}
	raw := `[
		{"net":"A","width":5,"viaDiameter":22,"viaDrill":12,"lines":[],"vias":[
			[10, 20],
			[30, 40, 20, 10],
			{"x": 50, "y": 60, "diameter": 26, "holeDiameter": 14}
		]},
		{"net":"B","width":5,"lines":[],"vias":[[70, 80]]}
	]`
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	tg, err := loadPlanApplyTarget(path, lm, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(tg.Vias) != 4 {
		t.Fatalf("want 4 vias, got %+v", tg.Vias)
	}
	want := [][2]float64{{22, 12}, {20, 10}, {26, 14}, {0, 0}}
	for i, w := range want {
		if tg.Vias[i].DiameterMil != w[0] || tg.Vias[i].HoleMil != w[1] {
			t.Fatalf("via[%d] = %+v, want dia=%v hole=%v", i, tg.Vias[i], w[0], w[1])
		}
	}
	// Invalid size (diameter <= hole) is rejected.
	if err := os.WriteFile(path, []byte(`[{"net":"A","width":5,"lines":[],"vias":[[10,20,12,12]]}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadPlanApplyTarget(path, lm, nil); err == nil {
		t.Fatal("expected diameter <= hole rejection")
	}
}

func TestPlanApplyViaFallbackAndLiveRulePropagation(t *testing.T) {
	// Live daemon returns 22/12 Via Size rule and records pcb.via.create payload.
	var createdPayload map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			fmt.Fprint(w, `{"service":"easyeda-agent","status":"ok","windows":[{"windowId":"w1","context":{"projectUuid":"proj-1","projectName":"test","documentType":"pcb"}}]}`)
			return
		}
		var req struct {
			Action  string         `json:"action"`
			Payload map[string]any `json:"payload"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		ctx := `"context":{"projectUuid":"proj-1","projectName":"test","documentType":"pcb"}`
		switch req.Action {
		case "pcb.line.list":
			fmt.Fprintf(w, `{"ok":true,%s,"result":{"lines":[],"arcs":[],"arcsAvailable":true}}`, ctx)
		case "pcb.via.list":
			vias := `[]`
			if createdPayload != nil {
				vias = fmt.Sprintf(`[{"primitiveId":"v1","net":"A","x":10,"y":20,"diameter":%v,"holeDiameter":%v,"locked":false}]`,
					createdPayload["diameter"], createdPayload["holeDiameter"])
			}
			fmt.Fprintf(w, `{"ok":true,%s,"result":{"vias":%s}}`, ctx, vias)
		case "pcb.drc.rules":
			fmt.Fprintf(w, `{"ok":true,%s,"result":{"rules":{"config":{"Physics":{"Via Size":{"viaSize":{"isSetDefault":true,"unit":"mil","form":{"viaOuterdiameterDefault":22,"viaInnerdiameterDefault":12}}}}}}}}`, ctx)
		case "pcb.via.create":
			createdPayload = req.Payload
			fmt.Fprintf(w, `{"ok":true,%s,"result":{"primitiveId":"v1"}}`, ctx)
		default:
			fmt.Fprintf(w, `{"ok":true,%s,"result":{}}`, ctx)
		}
	}))
	defer srv.Close()
	host, port, _ := strings.Cut(strings.TrimPrefix(srv.URL, "http://"), ":")
	cfg := &appConfig{host: host, ports: port + "-" + port}

	dir := t.TempDir()
	planPath := filepath.Join(dir, "plan.json")
	if err := os.WriteFile(planPath, []byte(`[{"net":"A","width":5,"lines":[],"vias":[[10,20]]}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	win := "w1"
	cmd := newPcbPlanApplyCmd(cfg, &win, &stdout, &stderr)
	cmd.SetArgs([]string{"--plan", planPath, "--project-uuid", "proj-1"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("plan-apply failed: %v\nout=%s", err, stdout.String())
	}
	if createdPayload["diameter"] != 22.0 || createdPayload["holeDiameter"] != 12.0 {
		t.Fatalf("expected pcb.via.create to receive 22/12 from live rule, got %+v", createdPayload)
	}

	// Unmeasured Via Size rule must fail closed when neither plan nor CLI supplies sizes.
	tg := &planApplyTarget{Replace: map[string]bool{"A": true}, Vias: []planApplyVia{{Net: "A", X: 10, Y: 20}}}
	if err := applyPlanViaFallback(tg, 0, 0, func(string) (float64, float64, error) { return 0, 0, nil }); err == nil {
		t.Fatal("expected fail-closed when via size is missing")
	}
	// CLI override wins when plan omits size.
	if err := applyPlanViaFallback(tg, 20, 10, nil); err != nil || tg.Vias[0].DiameterMil != 20 || tg.Vias[0].HoleMil != 10 {
		t.Fatalf("CLI override failed: err=%v via=%+v", err, tg.Vias[0])
	}
}

func TestPlanApplyDiffReplacesMismatchedViaSize(t *testing.T) {
	f := &planApplyFake{}
	f.vias = []planApplyLiveVia{{ID: "v-old", planApplyVia: planApplyVia{Net: "A", X: 100, Y: 0, DiameterMil: 24, HoleMil: 12}}}
	tg := &planApplyTarget{
		Replace: map[string]bool{"A": true},
		Vias:    []planApplyVia{{Net: "A", X: 100, Y: 0, DiameterMil: 22, HoleMil: 12}},
	}
	rep, err := runPlanApply(f, tg, 2, false)
	if err != nil || !rep.OK || !rep.Reconciled || rep.ViasDeleted != 1 || rep.ViasCreated != 1 {
		t.Fatalf("expected 24/12 via replaced by 22/12, got err=%v rep=%+v", err, rep)
	}
	if len(f.vias) != 1 || f.vias[0].DiameterMil != 22 || f.vias[0].HoleMil != 12 {
		t.Fatalf("unexpected live vias after replace: %+v", f.vias)
	}
}
