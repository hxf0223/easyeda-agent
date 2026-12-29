package app

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"sort"
	"strconv"
	"strings"
)

// pcb plan-apply: bring the live board's copper to an offline routing plan and
// prove it got there. The plan replaces the copper of a named set of nets; every
// other net must come out exactly as it went in.
//
// Deleting by primitiveId is not enough on its own: when a track is removed the
// editor may merge its collinear neighbours into a NEW primitive whose id was not
// in the delete list, so it survives (#312). The loop therefore never trusts a
// delete's return value — after each change it reads the board back and compares
// what is there with what should be there, per net and layer, by total length
// AND width-weighted length (a net redrawn along the same path at another width
// has the right length and the wrong copper).

type planApplyTrack struct {
	Net            string
	Layer          int // EasyEDA layer id
	X1, Y1, X2, Y2 float64
	Width          float64
}

type planApplyVia struct {
	Net  string
	X, Y float64
	// HoleMil and DiameterMil are optional (0 = the editor default). They are not
	// part of the via's identity key: reconcile matches by net and position, and
	// callers that need the size proven (pcb fanout) compare it after readback.
	HoleMil, DiameterMil float64
}

type planApplyLiveLine struct {
	ID string
	planApplyTrack
	Locked bool
}

type planApplyLiveVia struct {
	ID string
	planApplyVia
	Locked bool
}

type planApplyState struct {
	Lines []planApplyLiveLine
	Vias  []planApplyLiveVia
	Arcs  map[string]int // arcs per net; plan-apply cannot rewrite arcs
}

// planApplyBoard is the live board as plan-apply needs it. The command backs it
// with typed actions; tests back it with an in-memory board.
type planApplyBoard interface {
	Read() (*planApplyState, error)
	DeleteLines(ids []string) error
	DeleteVias(ids []string) error
	AddLine(t planApplyTrack) error
	AddVia(v planApplyVia) error
}

type planApplyTarget struct {
	Replace map[string]bool // nets whose copper the plan owns
	Lines   []planApplyTrack
	Vias    []planApplyVia
	Skipped []string // plan nets marked failed: they end up with no copper
}

type planApplyMismatch struct {
	Net         string  `json:"net"`
	Layer       int     `json:"layer,omitempty"`
	Kind        string  `json:"kind"` // length | width | coverage-missing | coverage-extra | via-missing | via-extra
	ExpectedMil float64 `json:"expectedMil,omitempty"`
	ActualMil   float64 `json:"actualMil,omitempty"`
	X           float64 `json:"x,omitempty"`
	Y           float64 `json:"y,omitempty"`
}

type planApplyReport struct {
	OK              bool                `json:"ok"`
	DryRun          bool                `json:"dryRun"`
	Reconciled      bool                `json:"reconciled"`
	ReplaceNets     []string            `json:"replaceNets"`
	UnroutedNets    []string            `json:"unroutedNets,omitempty"`
	Passes          int                 `json:"passes"`
	LinesDeleted    int                 `json:"linesDeleted"`
	ViasDeleted     int                 `json:"viasDeleted"`
	LinesCreated    int                 `json:"linesCreated"`
	ViasCreated     int                 `json:"viasCreated"`
	LeftoverSweeps  int                 `json:"leftoverSweeps"` // extra deletes that removed editor-merged tracks
	OtherNetsIntact bool                `json:"otherNetsIntact"`
	Mismatches      []planApplyMismatch `json:"mismatches,omitempty"`
	Next            string              `json:"next,omitempty"`
}

const (
	planApplyLenTol         = 0.5 // mil of total length per net/layer
	planApplyDeleteN        = 40  // ids per delete call
	planApplyMaxSweep       = 3
	planApplyMinLineMil     = 0.1  // drop degenerate micro-segments (< 0.1 mil)
	planApplyMinLineEps     = 1e-6 // IEEE-754 slack so exact 0.1 mil grid segments survive
	planApplyMergeGuardDeg  = 1.5  // near-collinear vertex angle guard (degrees)
	planApplyPremergeDevMil = 0.02 // max deviation from chord for pre-merge (mil)
	planApplyWidthEps       = 0.01 // width match epsilon for pre-merge (mil)
	planApplyCoverTolMil    = 0.3  // continuous per-segment coverage tolerance (mil)
	planApplyCoverEpsMil    = 0.01 // minimum bisection span for coverage check (mil)
	planApplyCoverWidthEps  = 0.1  // width match tolerance for coverage (0.1 mil display rounding)
	planApplyCoverMaxDepth  = 24
	planApplyViaSizeTol     = 0.15 // outer/drill tolerance for via replacement (mil)
)

type planApplyNL struct {
	Net   string
	Layer int
}

type planApplyPt struct {
	X, Y float64
}

func planApplyRound(v float64) float64 {
	r := math.Round(v*10) / 10
	if r == 0 {
		return 0
	}
	return r
}

func planApplyPtKey(x, y float64) string {
	return fmt.Sprintf("%.1f,%.1f", planApplyRound(x), planApplyRound(y))
}

func planApplyViaKey(v planApplyVia) string {
	return fmt.Sprintf("%s|%.1f|%.1f", v.Net, planApplyRound(v.X), planApplyRound(v.Y))
}

// normalizePlanApplyLines performs straight-line C-1 normalization before
// writing: snap endpoints to 0.1 mil, drop segments shorter than 0.1 mil, and
// pre-merge degree-2 same-net same-layer same-width near-collinear (< 1.5°)
// vertices whose deviation from the chord is <= 0.02 mil, never crossing a
// same-net via. Never inserts fillet arcs (C-2): plan-apply is straight-line only.
func normalizePlanApplyLines(lines []planApplyTrack, vias []planApplyVia) []planApplyTrack {
	viaPts := make(map[string]bool, len(vias))
	for _, v := range vias {
		viaPts[planApplyViaKey(v)] = true
	}

	var order []planApplyNL
	groups := map[planApplyNL][]planApplyTrack{}
	for _, l := range lines {
		s := planApplyTrack{
			Net:   l.Net,
			Layer: l.Layer,
			X1:    planApplyRound(l.X1),
			Y1:    planApplyRound(l.Y1),
			X2:    planApplyRound(l.X2),
			Y2:    planApplyRound(l.Y2),
			Width: l.Width,
		}
		if math.Hypot(s.X2-s.X1, s.Y2-s.Y1) < planApplyMinLineMil-planApplyMinLineEps {
			continue
		}
		k := planApplyNL{Net: s.Net, Layer: s.Layer}
		if _, ok := groups[k]; !ok {
			order = append(order, k)
		}
		groups[k] = append(groups[k], s)
	}

	cosGuard := math.Cos(planApplyMergeGuardDeg * math.Pi / 180)
	var out []planApplyTrack
	for _, k := range order {
		segs := groups[k]
		// Track all original vertices absorbed into each merged segment so
		// chained pre-merges can never drift past planApplyPremergeDevMil.
		interior := make([][]planApplyPt, len(segs))
		for {
			deg := map[string]int{}
			incident := map[string][]int{}
			for i, s := range segs {
				ka := planApplyPtKey(s.X1, s.Y1)
				kb := planApplyPtKey(s.X2, s.Y2)
				deg[ka]++
				deg[kb]++
				incident[ka] = append(incident[ka], i)
				incident[kb] = append(incident[kb], i)
			}
			var candidates []string
			for ptKey, d := range deg {
				if d == 2 {
					candidates = append(candidates, ptKey)
				}
			}
			sort.Strings(candidates)
			merged := false
			for _, ptKey := range candidates {
				idxs := incident[ptKey]
				if len(idxs) != 2 || idxs[0] == idxs[1] {
					continue
				}
				i, j := idxs[0], idxs[1]
				s1, s2 := segs[i], segs[j]
				if math.Abs(s1.Width-s2.Width) > planApplyWidthEps {
					continue
				}
				var a, b, c planApplyPt
				if planApplyPtKey(s1.X1, s1.Y1) == ptKey {
					b = planApplyPt{s1.X1, s1.Y1}
					a = planApplyPt{s1.X2, s1.Y2}
				} else {
					b = planApplyPt{s1.X2, s1.Y2}
					a = planApplyPt{s1.X1, s1.Y1}
				}
				if viaPts[fmt.Sprintf("%s|%.1f|%.1f", k.Net, planApplyRound(b.X), planApplyRound(b.Y))] {
					continue
				}
				if planApplyPtKey(s2.X1, s2.Y1) == ptKey {
					c = planApplyPt{s2.X2, s2.Y2}
				} else {
					c = planApplyPt{s2.X1, s2.Y1}
				}
				if planApplyPtKey(a.X, a.Y) == planApplyPtKey(c.X, c.Y) {
					continue
				}
				dx1, dy1 := b.X-a.X, b.Y-a.Y
				dx2, dy2 := c.X-b.X, c.Y-b.Y
				l1, l2 := math.Hypot(dx1, dy1), math.Hypot(dx2, dy2)
				if l1 < planApplyMinLineMil-planApplyMinLineEps || l2 < planApplyMinLineMil-planApplyMinLineEps {
					continue
				}
				cosTheta := (dx1*dx2 + dy1*dy2) / (l1 * l2)
				if cosTheta <= cosGuard {
					continue
				}
				candPts := make([]planApplyPt, 0, len(interior[i])+1+len(interior[j]))
				candPts = append(candPts, interior[i]...)
				candPts = append(candPts, b)
				candPts = append(candPts, interior[j]...)
				drifts := false
				for _, pt := range candPts {
					if segPtDist(pt.X, pt.Y, a.X, a.Y, c.X, c.Y) > planApplyPremergeDevMil {
						drifts = true
						break
					}
				}
				if drifts {
					continue
				}
				keep := i
				drop := j
				if j < i {
					keep, drop = j, i
				}
				segs[keep] = planApplyTrack{
					Net:   k.Net,
					Layer: k.Layer,
					X1:    a.X,
					Y1:    a.Y,
					X2:    c.X,
					Y2:    c.Y,
					Width: s1.Width,
				}
				interior[keep] = candPts
				segs = append(segs[:drop], segs[drop+1:]...)
				interior = append(interior[:drop], interior[drop+1:]...)
				merged = true
				break
			}
			if !merged {
				break
			}
		}
		out = append(out, segs...)
	}
	return out
}

func planApplySegPt(seg planApplyTrack, t float64) (float64, float64) {
	return seg.X1 + (seg.X2-seg.X1)*t, seg.Y1 + (seg.Y2-seg.Y1)*t
}

// planApplySegCovered verifies continuously (not just by point sampling) that
// every point of seg lies within tol of at least one same-net, same-layer,
// matching-width candidate segment. Uses convexity for single-candidate spans
// and 1-Lipschitz bisection across host-split or host-merged multi-segment spans.
func planApplySegCovered(seg planApplyTrack, candidates []planApplyTrack, tol float64) bool {
	var cands []planApplyTrack
	for _, c := range candidates {
		if c.Net == seg.Net && c.Layer == seg.Layer && math.Abs(c.Width-seg.Width) <= planApplyCoverWidthEps {
			cands = append(cands, c)
		}
	}
	if len(cands) == 0 {
		return false
	}
	segLen := math.Hypot(seg.X2-seg.X1, seg.Y2-seg.Y1)
	var cover func(ta, tb float64, depth int) bool
	cover = func(ta, tb float64, depth int) bool {
		ax, ay := planApplySegPt(seg, ta)
		bx, by := planApplySegPt(seg, tb)
		da, db := math.Inf(1), math.Inf(1)
		for _, c := range cands {
			dca := segPtDist(ax, ay, c.X1, c.Y1, c.X2, c.Y2)
			dcb := segPtDist(bx, by, c.X1, c.Y1, c.X2, c.Y2)
			if dca <= tol && dcb <= tol {
				return true
			}
			if dca < da {
				da = dca
			}
			if dcb < db {
				db = dcb
			}
		}
		if da > tol || db > tol {
			return false
		}
		subLen := (tb - ta) * segLen
		if (da+db+subLen)/2 <= tol || subLen <= planApplyCoverEpsMil || depth >= planApplyCoverMaxDepth {
			return true
		}
		tm := (ta + tb) / 2
		return cover(ta, tm, depth+1) && cover(tm, tb, depth+1)
	}
	return cover(0, 1, 0)
}

// planApplySums is total length and width-weighted length per net/layer.
func planApplySums(lines []planApplyTrack) (length, weighted map[planApplyNL]float64) {
	length, weighted = map[planApplyNL]float64{}, map[planApplyNL]float64{}
	for _, l := range lines {
		k := planApplyNL{l.Net, l.Layer}
		d := math.Hypot(l.X2-l.X1, l.Y2-l.Y1)
		length[k] += d
		weighted[k] += d * l.Width
	}
	return
}

// planApplyOtherSig fingerprints the copper plan-apply must not touch.
func planApplyOtherSig(st *planApplyState, replace map[string]bool) string {
	var keys []string
	for _, l := range st.Lines {
		if replace[l.Net] {
			continue
		}
		a := fmt.Sprintf("%.1f,%.1f", planApplyRound(l.X1), planApplyRound(l.Y1))
		b := fmt.Sprintf("%.1f,%.1f", planApplyRound(l.X2), planApplyRound(l.Y2))
		if a > b {
			a, b = b, a
		}
		keys = append(keys, fmt.Sprintf("L|%s|%d|%.1f|%s|%s", l.Net, l.Layer, planApplyRound(l.Width), a, b))
	}
	for _, v := range st.Vias {
		if !replace[v.Net] {
			keys = append(keys, "V|"+planApplyViaKey(v.planApplyVia))
		}
	}
	sort.Strings(keys)
	return strings.Join(keys, "\n")
}

// planApplyDiff compares the replace nets on the board with the target.
func planApplyDiff(st *planApplyState, t *planApplyTarget) (off map[planApplyNL]bool, viaDel []planApplyLiveVia, viaAdd []planApplyVia, mm []planApplyMismatch) {
	off = map[planApplyNL]bool{}
	var live []planApplyTrack
	for _, l := range st.Lines {
		if t.Replace[l.Net] {
			live = append(live, l.planApplyTrack)
		}
	}
	wantLen, wantW := planApplySums(t.Lines)
	gotLen, gotW := planApplySums(live)
	wantByNL := map[planApplyNL][]planApplyTrack{}
	for _, l := range t.Lines {
		k := planApplyNL{l.Net, l.Layer}
		wantByNL[k] = append(wantByNL[k], l)
	}
	liveByNL := map[planApplyNL][]planApplyTrack{}
	for _, l := range live {
		k := planApplyNL{l.Net, l.Layer}
		liveByNL[k] = append(liveByNL[k], l)
	}
	seen := map[planApplyNL]bool{}
	for _, m := range []map[planApplyNL]float64{wantLen, gotLen} {
		for k := range m {
			if seen[k] {
				continue
			}
			seen[k] = true
			switch {
			case math.Abs(wantLen[k]-gotLen[k]) > planApplyLenTol:
				off[k] = true
				mm = append(mm, planApplyMismatch{Net: k.Net, Layer: k.Layer, Kind: "length", ExpectedMil: planApplyRound(wantLen[k]), ActualMil: planApplyRound(gotLen[k])})
			case math.Abs(wantW[k]-gotW[k]) > planApplyLenTol*math.Max(1, wantLen[k]/10):
				off[k] = true
				// report the mean width, which is what a reader can act on
				mm = append(mm, planApplyMismatch{Net: k.Net, Layer: k.Layer, Kind: "width", ExpectedMil: planApplyRound(wantW[k] / math.Max(wantLen[k], 1e-9)), ActualMil: planApplyRound(gotW[k] / math.Max(gotLen[k], 1e-9))})
			default:
				wantSegs := wantByNL[k]
				liveSegs := liveByNL[k]
				for _, tl := range wantSegs {
					if !planApplySegCovered(tl, liveSegs, planApplyCoverTolMil) {
						off[k] = true
						mm = append(mm, planApplyMismatch{Net: k.Net, Layer: k.Layer, Kind: "coverage-missing", X: planApplyRound(tl.X1), Y: planApplyRound(tl.Y1)})
						break
					}
				}
				for _, ll := range liveSegs {
					if !planApplySegCovered(ll, wantSegs, planApplyCoverTolMil) {
						off[k] = true
						mm = append(mm, planApplyMismatch{Net: k.Net, Layer: k.Layer, Kind: "coverage-extra", X: planApplyRound(ll.X1), Y: planApplyRound(ll.Y1)})
						break
					}
				}
			}
		}
	}
	want := map[string]planApplyVia{}
	for _, v := range t.Vias {
		want[planApplyViaKey(v)] = v
	}
	have := map[string]bool{}
	// Add size-mismatch check for vias when both plan and live sizes are known.
	for _, v := range st.Vias {
		if !t.Replace[v.Net] {
			continue
		}
		k := planApplyViaKey(v.planApplyVia)
		w, ok := want[k]
		if !ok || have[k] { // not in the plan, or a duplicate on the same spot
			viaDel = append(viaDel, v)
			mm = append(mm, planApplyMismatch{Net: v.Net, Kind: "via-extra", X: v.X, Y: v.Y})
			continue
		}
		if w.DiameterMil > 0 && v.DiameterMil > 0 && math.Abs(w.DiameterMil-v.DiameterMil) > planApplyViaSizeTol {
			viaDel = append(viaDel, v)
			viaAdd = append(viaAdd, w)
			mm = append(mm, planApplyMismatch{Net: v.Net, Kind: "via-diameter", ExpectedMil: planApplyRound(w.DiameterMil), ActualMil: planApplyRound(v.DiameterMil), X: v.X, Y: v.Y})
			have[k] = true
			continue
		}
		if w.HoleMil > 0 && v.HoleMil > 0 && math.Abs(w.HoleMil-v.HoleMil) > planApplyViaSizeTol {
			viaDel = append(viaDel, v)
			viaAdd = append(viaAdd, w)
			mm = append(mm, planApplyMismatch{Net: v.Net, Kind: "via-hole", ExpectedMil: planApplyRound(w.HoleMil), ActualMil: planApplyRound(v.HoleMil), X: v.X, Y: v.Y})
			have[k] = true
			continue
		}
		have[k] = true
	}
	for k, v := range want {
		if !have[k] {
			viaAdd = append(viaAdd, v)
			mm = append(mm, planApplyMismatch{Net: v.Net, Kind: "via-missing", X: v.X, Y: v.Y})
		}
	}
	sort.Slice(viaAdd, func(i, j int) bool { return planApplyViaKey(viaAdd[i]) < planApplyViaKey(viaAdd[j]) })
	sort.Slice(mm, func(i, j int) bool {
		if mm[i].Net != mm[j].Net {
			return mm[i].Net < mm[j].Net
		}
		if mm[i].Layer != mm[j].Layer {
			return mm[i].Layer < mm[j].Layer
		}
		return mm[i].Kind < mm[j].Kind
	})
	return
}

func planApplyChunks(ids []string, fn func([]string) error) error {
	for i := 0; i < len(ids); i += planApplyDeleteN {
		if err := fn(ids[i:min(i+planApplyDeleteN, len(ids))]); err != nil {
			return err
		}
	}
	return nil
}

// runPlanApply drives the board to the target. It returns a report even on
// failure; err is non-nil whenever the board could not be proven to match.
func runPlanApply(b planApplyBoard, t *planApplyTarget, maxPasses int, dryRun bool) (*planApplyReport, error) {
	norm := *t
	norm.Lines = normalizePlanApplyLines(t.Lines, t.Vias)
	t = &norm
	rep := &planApplyReport{DryRun: dryRun, UnroutedNets: append([]string(nil), t.Skipped...)}
	for n := range t.Replace {
		rep.ReplaceNets = append(rep.ReplaceNets, n)
	}
	sort.Strings(rep.ReplaceNets)
	sort.Strings(rep.UnroutedNets)
	st, err := b.Read()
	if err != nil {
		return rep, err
	}
	for _, n := range rep.ReplaceNets {
		if st.Arcs[n] > 0 {
			return rep, fmt.Errorf("net %s has %d arc track(s); plan-apply only rewrites straight tracks — remove or convert the arcs first", n, st.Arcs[n])
		}
	}
	baseline := planApplyOtherSig(st, t.Replace)
	rep.OtherNetsIntact = true
	for pass := 0; ; pass++ {
		off, viaDel, viaAdd, mm := planApplyDiff(st, t)
		rep.Mismatches = mm
		if len(mm) == 0 {
			rep.Reconciled = true
			break
		}
		if dryRun {
			for _, l := range st.Lines {
				if off[planApplyNL{l.Net, l.Layer}] {
					rep.LinesDeleted++
				}
			}
			for _, l := range t.Lines {
				if off[planApplyNL{l.Net, l.Layer}] {
					rep.LinesCreated++
				}
			}
			rep.ViasDeleted, rep.ViasCreated = len(viaDel), len(viaAdd)
			break
		}
		if pass >= maxPasses {
			break
		}
		rep.Passes = pass + 1
		var locked []string
		for _, l := range st.Lines {
			if l.Locked && off[planApplyNL{l.Net, l.Layer}] {
				locked = append(locked, l.Net)
			}
		}
		for _, v := range viaDel {
			if v.Locked {
				locked = append(locked, v.Net)
			}
		}
		if len(locked) > 0 {
			sort.Strings(locked)
			return rep, fmt.Errorf("copper to replace is locked (first net: %s); unlock it explicitly, e.g. `easyeda pcb track-lock --all --unlock`, then run plan-apply again", locked[0])
		}
		// clear every net/layer that is off; sweep again for tracks the editor merged while we deleted
		for sweep := 0; sweep <= planApplyMaxSweep; sweep++ {
			var ids []string
			for _, l := range st.Lines {
				if off[planApplyNL{l.Net, l.Layer}] {
					ids = append(ids, l.ID)
				}
			}
			if len(ids) == 0 {
				break
			}
			if sweep == planApplyMaxSweep {
				return rep, fmt.Errorf("%d track(s) of the nets being replaced keep reappearing after %d delete sweeps", len(ids), planApplyMaxSweep)
			}
			if sweep > 0 {
				rep.LeftoverSweeps++
			}
			if err := planApplyChunks(ids, b.DeleteLines); err != nil {
				return rep, err
			}
			rep.LinesDeleted += len(ids)
			if st, err = b.Read(); err != nil {
				return rep, err
			}
		}
		var vids []string
		for _, v := range viaDel {
			vids = append(vids, v.ID)
		}
		if err := planApplyChunks(vids, b.DeleteVias); err != nil {
			return rep, err
		}
		rep.ViasDeleted += len(vids)
		for _, l := range t.Lines {
			if off[planApplyNL{l.Net, l.Layer}] {
				if err := b.AddLine(l); err != nil {
					return rep, err
				}
				rep.LinesCreated++
			}
		}
		for _, v := range viaAdd {
			if err := b.AddVia(v); err != nil {
				return rep, err
			}
			rep.ViasCreated++
		}
		if st, err = b.Read(); err != nil {
			return rep, err
		}
	}
	if !dryRun && planApplyOtherSig(st, t.Replace) != baseline {
		rep.OtherNetsIntact = false
		return rep, fmt.Errorf("copper outside the replaced nets changed while applying; inspect the board before saving")
	}
	if dryRun {
		rep.OK = true
		return rep, nil
	}
	if !rep.Reconciled {
		return rep, fmt.Errorf("board does not match the plan after %d pass(es): %d mismatch(es), first: net %s %s", rep.Passes, len(rep.Mismatches), rep.Mismatches[0].Net, rep.Mismatches[0].Kind)
	}
	rep.OK = true
	rep.Next = "not saved: run `easyeda pcb pour-rebuild`, `easyeda pcb save`, `easyeda doc reload`, then `easyeda pcb drc`"
	return rep, nil
}

// ── plan file ────────────────────────────────────────────────────────────────

// planApplyFileVia decodes either legacy [x, y], 4-tuple [x, y, dia, hole], or
// object {"x":..,"y":..,"diameter":..,"holeDiameter":..} entries.
type planApplyFileVia struct {
	X, Y        float64
	DiameterMil float64
	HoleMil     float64
}

func (v *planApplyFileVia) UnmarshalJSON(raw []byte) error {
	trimmed := strings.TrimSpace(string(raw))
	if strings.HasPrefix(trimmed, "[") {
		var arr []float64
		if err := json.Unmarshal(raw, &arr); err != nil {
			return fmt.Errorf("via array must contain finite numbers: %w", err)
		}
		if len(arr) != 2 && len(arr) != 4 {
			return fmt.Errorf("via array must have 2 [x,y] or 4 [x,y,diameter,hole] numbers, got %d", len(arr))
		}
		for _, n := range arr {
			if !allFinite(n) {
				return fmt.Errorf("via array contains non-finite coordinate or size")
			}
		}
		v.X, v.Y = arr[0], arr[1]
		if len(arr) == 4 {
			v.DiameterMil, v.HoleMil = arr[2], arr[3]
		}
	} else {
		var obj struct {
			X            *float64 `json:"x"`
			Y            *float64 `json:"y"`
			Diameter     *float64 `json:"diameter"`
			DiameterMil  *float64 `json:"diameterMil"`
			HoleDiameter *float64 `json:"holeDiameter"`
			HoleMil      *float64 `json:"holeMil"`
			DrillMil     *float64 `json:"drillMil"`
		}
		if err := json.Unmarshal(raw, &obj); err != nil {
			return fmt.Errorf("via object invalid: %w", err)
		}
		if obj.X == nil || obj.Y == nil || !allFinite(*obj.X, *obj.Y) {
			return fmt.Errorf("via object requires finite x and y")
		}
		v.X, v.Y = *obj.X, *obj.Y
		for _, p := range []*float64{obj.Diameter, obj.DiameterMil} {
			if p != nil {
				v.DiameterMil = *p
				break
			}
		}
		for _, p := range []*float64{obj.HoleDiameter, obj.HoleMil, obj.DrillMil} {
			if p != nil {
				v.HoleMil = *p
				break
			}
		}
	}
	if !allFinite(v.DiameterMil, v.HoleMil) || v.DiameterMil < 0 || v.HoleMil < 0 {
		return fmt.Errorf("via diameter/hole must be finite and non-negative")
	}
	if v.DiameterMil > 0 && v.HoleMil > 0 && v.DiameterMil <= v.HoleMil {
		return fmt.Errorf("via diameter %.2f must exceed hole %.2f", v.DiameterMil, v.HoleMil)
	}
	return nil
}

type planApplyFileNet struct {
	Net         string  `json:"net"`
	Width       float64 `json:"width"`
	ViaDiameter float64 `json:"viaDiameter,omitempty"`
	ViaDrill    float64 `json:"viaDrill,omitempty"`
	Failed      bool    `json:"failed"`
	Lines       []struct {
		Layer          int
		X1, Y1, X2, Y2 float64
	} `json:"lines"`
	Vias []planApplyFileVia `json:"vias"`
}

// applyPlanViaFallback fills missing via sizes on target using optional CLI
// overrides first and then the board's live Via Size rule lookup. Fails closed
// if any via still lacks valid outer/drill dimensions (dia > hole > 0).
func applyPlanViaFallback(target *planApplyTarget, cliDia, cliHole float64, ruleLookup func(net string) (dia, hole float64, err error)) error {
	if target == nil || len(target.Vias) == 0 {
		return nil
	}
	if !allFinite(cliDia, cliHole) || cliDia < 0 || cliHole < 0 {
		return fmt.Errorf("--via-diameter and --via-hole must be finite and non-negative")
	}
	if cliDia > 0 && cliHole > 0 && cliDia <= cliHole {
		return fmt.Errorf("--via-diameter (%.2f) must exceed --via-hole (%.2f)", cliDia, cliHole)
	}
	for i := range target.Vias {
		v := &target.Vias[i]
		if v.DiameterMil <= 0 && cliDia > 0 {
			v.DiameterMil = cliDia
		}
		if v.HoleMil <= 0 && cliHole > 0 {
			v.HoleMil = cliHole
		}
		if (v.DiameterMil <= 0 || v.HoleMil <= 0) && ruleLookup != nil {
			dia, hole, err := ruleLookup(v.Net)
			if err != nil {
				return err
			}
			if v.DiameterMil <= 0 {
				v.DiameterMil = dia
			}
			if v.HoleMil <= 0 {
				v.HoleMil = hole
			}
		}
		if !allFinite(v.DiameterMil, v.HoleMil) || v.DiameterMil <= 0 || v.HoleMil <= 0 || v.DiameterMil <= v.HoleMil {
			return fmt.Errorf("net %s via at (%.1f, %.1f) lacks valid diameter/hole (got %.2f/%.2f mil); specify sizes in plan JSON, pass --via-diameter/--via-hole, or configure live Via Size rules",
				v.Net, v.X, v.Y, v.DiameterMil, v.HoleMil)
		}
	}
	return nil
}

// parsePlanApplyLayerMap reads "0=1,1=2,2=16": plan layer index → EasyEDA layer id.
func parsePlanApplyLayerMap(s string) (map[int]int, error) {
	m := map[int]int{}
	for _, part := range strings.Split(s, ",") {
		kv := strings.SplitN(strings.TrimSpace(part), "=", 2)
		if len(kv) != 2 {
			return nil, fmt.Errorf("--layer-map entry %q is not index=layerId", part)
		}
		k, err1 := strconv.Atoi(strings.TrimSpace(kv[0]))
		v, err2 := strconv.Atoi(strings.TrimSpace(kv[1]))
		if err1 != nil || err2 != nil || v <= 0 {
			return nil, fmt.Errorf("--layer-map entry %q is not index=layerId", part)
		}
		m[k] = v
	}
	return m, nil
}

// loadPlanApplyTarget reads a routing plan (one entry per net: width, straight
// lines on plan layer indices, via centres) and the nets whose copper it replaces.
// With replace empty the plan's own nets are replaced.
func loadPlanApplyTarget(path string, layerMap map[int]int, replace []string) (*planApplyTarget, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var nets []planApplyFileNet
	if err := json.Unmarshal(raw, &nets); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	if len(nets) == 0 {
		return nil, fmt.Errorf("%s: plan has no nets", path)
	}
	t := &planApplyTarget{Replace: map[string]bool{}}
	inPlan := map[string]bool{}
	for _, n := range nets {
		if strings.TrimSpace(n.Net) == "" {
			return nil, fmt.Errorf("%s: a plan entry has no net name", path)
		}
		if inPlan[n.Net] {
			return nil, fmt.Errorf("%s: net %s appears twice", path, n.Net)
		}
		inPlan[n.Net] = true
		if n.Failed {
			t.Skipped = append(t.Skipped, n.Net)
			continue
		}
		if len(n.Lines) > 0 && n.Width <= 0 {
			return nil, fmt.Errorf("%s: net %s has tracks but no width", path, n.Net)
		}
		for _, l := range n.Lines {
			id, ok := layerMap[l.Layer]
			if !ok {
				return nil, fmt.Errorf("%s: net %s uses plan layer %d, which --layer-map does not cover", path, n.Net, l.Layer)
			}
			if l.X1 == l.X2 && l.Y1 == l.Y2 {
				continue
			}
			t.Lines = append(t.Lines, planApplyTrack{Net: n.Net, Layer: id, X1: l.X1, Y1: l.Y1, X2: l.X2, Y2: l.Y2, Width: n.Width})
		}
		seen := map[string]bool{}
		for _, v := range n.Vias {
			dia, hole := v.DiameterMil, v.HoleMil
			if dia == 0 {
				dia = n.ViaDiameter
			}
			if hole == 0 {
				hole = n.ViaDrill
			}
			if !allFinite(dia, hole) || dia < 0 || hole < 0 || (dia > 0 && hole > 0 && dia <= hole) {
				return nil, fmt.Errorf("%s: net %s has invalid via size %.2f/%.2f", path, n.Net, dia, hole)
			}
			pv := planApplyVia{Net: n.Net, X: v.X, Y: v.Y, DiameterMil: dia, HoleMil: hole}
			if k := planApplyViaKey(pv); !seen[k] {
				seen[k] = true
				t.Vias = append(t.Vias, pv)
			}
		}
	}
	if len(replace) == 0 {
		for n := range inPlan {
			t.Replace[n] = true
		}
		return t, nil
	}
	for _, n := range replace {
		if strings.TrimSpace(n) == "" {
			return nil, fmt.Errorf("--replace-nets contains an empty net name")
		}
		t.Replace[n] = true
	}
	for n := range inPlan {
		if !t.Replace[n] {
			return nil, fmt.Errorf("plan net %s is not in --replace-nets; its old copper would stay next to the new", n)
		}
	}
	return t, nil
}
