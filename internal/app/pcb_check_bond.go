package app

// pcb check — floating-track-island (probe round #1 C-list).
//
// floating-track-island: a connected GROUP of tracks/vias none of whose
// endpoints anchors to a pad — dangling-end's blind spot (members anchor each
// other, so per-endpoint checks stay silent) → WARN per island.
//
// Historical note: this file also carried a `via-bond` ERROR rule built on
// pro-api-sdk#31 ("track↔via does not register as connected on 4-layer/PLANE
// boards"). That was our misdiagnosis — live retest on 2026-07-07 showed
// track↔via DOES register (a via bridge satisfies the ratline in every plane
// state); the original "floating" symptom was STALE pour connectivity, cured by
// `pcb pour-rebuild` + a ratline recompute, not by fill-bonding. The rule was a
// false-positive generator (it flagged junctions DRC reports as connected) and
// has been removed. DRC now owns the real open-net verdict.
//
// Pure functions over list-shaped inputs; live fetches sit at the bottom.

import (
	"fmt"
	"math"
	"sort"
	"strings"
)

// findFloatingTrackIslands finds connected groups of tracks (linked by touching
// endpoints/bodies on the same layer, or bridged by a shared via) in which NO
// track endpoint anchors to a pad — an entire island of copper feeding nothing.
// dangling-end can't see these: every member endpoint is "anchored" by another
// member. Islands under a same-net pour are skipped (the pour bonds them);
// single tracks are left to dangling-end (they'd double-report).
func findFloatingTrackIslands(tracks []pcbTrack, vias []pcbViaP, pads []pcbPadP, pours []pcbPourP, arcs []pcbArc) []pcbCheckFinding {
	return findFloatingTrackIslandsWithAreas(tracks, vias, pads, pours, arcs, nil)
}

func closestPointOnSeg(px, py, ax, ay, bx, by float64) (float64, float64) {
	dx, dy := bx-ax, by-ay
	lenSq := dx*dx + dy*dy
	if lenSq == 0 {
		return ax, ay
	}
	t := ((px-ax)*dx + (py-ay)*dy) / lenSq
	if t < 0 {
		t = 0
	} else if t > 1 {
		t = 1
	}
	return ax + t*dx, ay + t*dy
}

func pcbPadAnchorsTrack(p pcbPadP, t pcbTrack) bool {
	if !padLayerMatches(p.Layer, t.Layer) || t.Net == "" || p.Net != t.Net {
		return false
	}
	contactRadius := pcbCoincEps
	if t.Width > 0 {
		contactRadius += t.Width / 2
	}
	if p.exactClearanceKnown() {
		d, err := pcbExactPadSegmentGap(p, [2]float64{t.X1, t.Y1}, [2]float64{t.X2, t.Y2})
		if err == nil {
			return d <= contactRadius
		}
	}
	qx, qy := closestPointOnSeg(p.X, p.Y, t.X1, t.Y1, t.X2, t.Y2)
	return pcbPadAnchorsPoint(p, qx, qy, t.Layer, t.Net, contactRadius)
}

// copperAreaContainsPointEvenOdd uses the even-odd ray-casting rule so holes
// wound in the same direction as the outer ring are still recognized as voids
// (unlike non-zero winding, which treats a same-winding hole as w=±2 inside).
func copperAreaContainsPointEvenOdd(contours [][][2]float64, pt [2]float64) bool {
	inside := false
	px, py := pt[0], pt[1]
	for _, c := range contours {
		n := len(c)
		for i := 0; i < n; i++ {
			a, b := c[i], c[(i+1)%n]
			if (a[1] > py) != (b[1] > py) {
				xCross := a[0] + (py-a[1])*(b[0]-a[0])/(b[1]-a[1])
				if px < xCross {
					inside = !inside
				}
			}
		}
	}
	return inside
}

func copperAreaBondPointDistance(area pcbCopperArea, point [2]float64) float64 {
	if copperAreaContainsPointEvenOdd(area.Contours, point) {
		return 0
	}
	best := math.Inf(1)
	for _, contour := range area.Contours {
		for i, a := range contour {
			b := contour[(i+1)%len(contour)]
			best = math.Min(best, segPtDist(point[0], point[1], a[0], a[1], b[0], b[1]))
		}
	}
	return best
}

func copperAreaBondSegmentDistance(area pcbCopperArea, a, b [2]float64) float64 {
	if copperAreaContainsPointEvenOdd(area.Contours, a) || copperAreaContainsPointEvenOdd(area.Contours, b) {
		return 0
	}
	best := math.Inf(1)
	for _, contour := range area.Contours {
		for i, p := range contour {
			q := contour[(i+1)%len(contour)]
			best = math.Min(best, segSegDist(a[0], a[1], b[0], b[1], p[0], p[1], q[0], q[1]))
		}
	}
	return best
}

func pcbPadTouchesArea(p pcbPadP, area pcbCopperArea) bool {
	areaNet := strings.TrimSpace(area.Net)
	if areaNet == "" || p.Net != areaNet || !padLayerMatches(p.Layer, area.Layer) || len(area.Contours) == 0 {
		return false
	}
	if copperAreaBondPointDistance(area, [2]float64{p.X, p.Y}) <= pcbCoincEps {
		return true
	}
	if p.exactPolygon() {
		padArea := pcbCopperArea{Contours: p.Contours}
		for _, contour := range p.Contours {
			for _, pt := range contour {
				if copperAreaBondPointDistance(area, pt) <= pcbCoincEps {
					return true
				}
			}
		}
		for _, contour := range area.Contours {
			for i, a := range contour {
				b := contour[(i+1)%len(contour)]
				if copperAreaBondSegmentDistance(padArea, a, b) <= pcbCoincEps {
					return true
				}
			}
		}
		return false
	}
	if p.ShapeOK {
		for _, contour := range area.Contours {
			for i, a := range contour {
				b := contour[(i+1)%len(contour)]
				if d, err := pcbExactPadSegmentGap(p, a, b); err == nil && d <= pcbCoincEps {
					return true
				}
			}
		}
		return false
	}
	for _, contour := range area.Contours {
		for i, a := range contour {
			b := contour[(i+1)%len(contour)]
			qx, qy := closestPointOnSeg(p.X, p.Y, a[0], a[1], b[0], b[1])
			if pcbPadAnchorsPoint(p, qx, qy, area.Layer, areaNet, pcbCoincEps) {
				return true
			}
		}
	}
	return false
}

// findFloatingTrackIslandsWithAreas extends findFloatingTrackIslands with static
// FILL and materialized POURED copper areas, full track-body-to-pad contact,
// and POFV via-in-pad anchoring.
func findFloatingTrackIslandsWithAreas(tracks []pcbTrack, vias []pcbViaP, pads []pcbPadP, pours []pcbPourP, arcs []pcbArc, copperAreas []pcbCopperArea) []pcbCheckFinding {
	return findFloatingTrackIslandsWithPlanes(tracks, vias, pads, pours, nil, arcs, copperAreas)
}

// findFloatingTrackIslandsWithPlanes additionally treats groups connected to a
// bound inner PLANE layer (directly or through a same-net via) as anchored.
func findFloatingTrackIslandsWithPlanes(tracks []pcbTrack, vias []pcbViaP, pads []pcbPadP, pours []pcbPourP, planes []pcbPlaneLayer, arcs []pcbArc, copperAreas []pcbCopperArea) []pcbCheckFinding {
	nt := len(tracks)
	if nt < 2 {
		return nil
	}

	var areas []pcbCopperArea
	for _, a := range copperAreas {
		if netPathCopperLayer(a.Layer) && strings.TrimSpace(a.Net) != "" && len(a.Contours) > 0 {
			areas = append(areas, a)
		}
	}
	na := len(areas)
	total := nt + na

	parent := make([]int, total)
	for i := range parent {
		parent[i] = i
	}
	var find func(int) int
	find = func(a int) int {
		for parent[a] != a {
			parent[a] = parent[parent[a]]
			a = parent[a]
		}
		return a
	}
	union := func(a, b int) { parent[find(a)] = find(b) }

	touchesTrack := func(a, b pcbTrack) bool {
		if a.Layer != b.Layer {
			return false
		}
		for _, ep := range [][2]float64{{a.X1, a.Y1}, {a.X2, a.Y2}} {
			if segPtDist(ep[0], ep[1], b.X1, b.Y1, b.X2, b.Y2) <= pcbCoincEps {
				return true
			}
		}
		for _, ep := range [][2]float64{{b.X1, b.Y1}, {b.X2, b.Y2}} {
			if segPtDist(ep[0], ep[1], a.X1, a.Y1, a.X2, a.Y2) <= pcbCoincEps {
				return true
			}
		}
		return false
	}
	touchesVia := func(t pcbTrack, v pcbViaP) bool {
		r := v.Dia/2 + pcbCoincEps
		return math.Hypot(t.X1-v.X, t.Y1-v.Y) <= r ||
			math.Hypot(t.X2-v.X, t.Y2-v.Y) <= r ||
			segPtDist(v.X, v.Y, t.X1, t.Y1, t.X2, t.Y2) <= v.Dia/2
	}

	for i := range nt {
		for j := i + 1; j < nt; j++ {
			if touchesTrack(tracks[i], tracks[j]) {
				union(i, j)
			}
		}
	}
	// Track ↔ same-net same-layer copper area (static FILL / materialized POURED).
	for i, t := range tracks {
		net := strings.TrimSpace(t.Net)
		if net == "" {
			continue
		}
		tol := t.Width/2 + pcbCoincEps
		aPt := [2]float64{t.X1, t.Y1}
		bPt := [2]float64{t.X2, t.Y2}
		for j, area := range areas {
			if area.Layer != t.Layer || strings.TrimSpace(area.Net) != net {
				continue
			}
			if copperAreaBondSegmentDistance(area, aPt, bPt) <= tol {
				union(i, nt+j)
			}
		}
	}
	// Via bridges: all tracks and same-net copper areas touching the same via
	// join one component — the via conducts across layers (pro-api-sdk#31).
	viaNodes := make([]int, len(vias))
	for vi, v := range vias {
		first := -1
		for i, t := range tracks {
			if !touchesVia(t, v) {
				continue
			}
			if first < 0 {
				first = i
			} else {
				union(first, i)
			}
		}
		vNet := strings.TrimSpace(v.Net)
		if vNet != "" {
			vr := v.Dia/2 + pcbCoincEps
			vp := [2]float64{v.X, v.Y}
			for j, area := range areas {
				if strings.TrimSpace(area.Net) != vNet {
					continue
				}
				if copperAreaBondPointDistance(area, vp) <= vr {
					if first < 0 {
						first = nt + j
					} else {
						union(first, nt+j)
					}
				}
			}
		}
		viaNodes[vi] = first
	}
	// Arc bridges: beautify (走线美化) rounds a corner into track→arc→track, so the
	// two tracks meeting an arc's endpoints are one electrical group. Same-layer only.
	touchesArcEnd := func(t pcbTrack, a pcbArc) bool {
		if t.Layer != a.Layer {
			return false
		}
		for _, ep := range [][2]float64{{t.X1, t.Y1}, {t.X2, t.Y2}} {
			if math.Hypot(ep[0]-a.X1, ep[1]-a.Y1) <= pcbCoincEps || math.Hypot(ep[0]-a.X2, ep[1]-a.Y2) <= pcbCoincEps {
				return true
			}
		}
		return false
	}
	for _, a := range arcs {
		first := -1
		for i, t := range tracks {
			if !touchesArcEnd(t, a) {
				continue
			}
			if first < 0 {
				first = i
			} else {
				union(first, i)
			}
		}
	}

	// pour nets per layer (same-net pour bonds the island to real copper).
	pourNetLayer := map[string]map[int]bool{}
	for _, p := range pours {
		net := strings.TrimSpace(p.Net)
		if net == "" {
			continue
		}
		if pourNetLayer[net] == nil {
			pourNetLayer[net] = map[int]bool{}
		}
		pourNetLayer[net][p.Layer] = true
	}

	// bound inner PLANE nets (only explicitly bound nets — blind planes stay unknown).
	planeNets := map[string]bool{}
	planeNetLayer := map[string]map[int]bool{}
	for _, pl := range planes {
		for _, n := range pl.Nets {
			net := strings.TrimSpace(n)
			if net == "" {
				continue
			}
			planeNets[net] = true
			if planeNetLayer[net] == nil {
				planeNetLayer[net] = map[int]bool{}
			}
			planeNetLayer[net][pl.Layer] = true
		}
	}

	groupTracks := map[int][]int{}
	for i := range nt {
		root := find(i)
		groupTracks[root] = append(groupTracks[root], i)
	}
	groupAreas := map[int][]int{}
	for j := range na {
		root := find(nt + j)
		groupAreas[root] = append(groupAreas[root], j)
	}
	groupVias := map[int][]int{}
	for vi, node := range viaNodes {
		if node < 0 {
			continue
		}
		root := find(node)
		groupVias[root] = append(groupVias[root], vi)
	}

	var out []pcbCheckFinding
	for root, idxs := range groupTracks {
		if len(idxs) < 2 {
			continue // single floating track = dangling-end territory
		}
		anchoredToPad := false
		underPour := false
		var ids []string
		var sx, sy float64
		net := tracks[idxs[0]].Net
		for _, i := range idxs {
			t := tracks[i]
			ids = append(ids, t.ID)
			sx += (t.X1 + t.X2) / 2
			sy += (t.Y1 + t.Y2) / 2
			for _, ep := range [][2]float64{{t.X1, t.Y1}, {t.X2, t.Y2}} {
				for _, p := range pads {
					if pcbPadAnchorsPoint(p, ep[0], ep[1], t.Layer, t.Net, t.Width/2+pcbCoincEps) {
						anchoredToPad = true
					}
				}
			}
			if !anchoredToPad {
				for _, p := range pads {
					if pcbPadAnchorsTrack(p, t) {
						anchoredToPad = true
						break
					}
				}
			}
			if t.Net != "" && (pourNetLayer[t.Net][t.Layer] || planeNetLayer[t.Net][t.Layer]) {
				underPour = true
			}
		}
		// Inner PLANE anchor via a same-net through via belonging to this group.
		if !anchoredToPad && !underPour && len(planeNets) > 0 {
			for _, vi := range groupVias[root] {
				if vNet := strings.TrimSpace(vias[vi].Net); vNet != "" && planeNets[vNet] {
					underPour = true
					break
				}
			}
		}
		// POFV via-in-pad anchor: a through via belonging to this component that
		// lands inside a same-net pad anchors the entire group.
		if !anchoredToPad && !underPour {
			for _, vi := range groupVias[root] {
				v := vias[vi]
				vNet := strings.TrimSpace(v.Net)
				if vNet == "" {
					continue
				}
				vr := v.Dia/2 + pcbCoincEps
				for _, p := range pads {
					if p.Net != vNet {
						continue
					}
					if pcbPadAnchorsPoint(p, v.X, v.Y, p.Layer, vNet, vr) {
						anchoredToPad = true
						break
					}
				}
				if anchoredToPad {
					break
				}
			}
		}
		// Copper area anchor (static FILL / materialized POURED touching a pad
		// or sitting under a same-net pour).
		if !anchoredToPad && !underPour {
			for _, aj := range groupAreas[root] {
				area := areas[aj]
				if area.Net != "" && pourNetLayer[area.Net][area.Layer] {
					underPour = true
					break
				}
				for _, p := range pads {
					if pcbPadTouchesArea(p, area) {
						anchoredToPad = true
						break
					}
				}
				if anchoredToPad {
					break
				}
			}
		}
		if anchoredToPad || underPour {
			continue
		}
		sort.Strings(ids)
		out = append(out, pcbCheckFinding{
			Type: "floating-track-island", Level: "WARN", Net: net,
			Layer: tracks[idxs[0]].Layer, Primitives: ids,
			At:      &pcbXY{round2(sx / float64(len(idxs))), round2(sy / float64(len(idxs)))},
			Message: fmt.Sprintf("island of %d connected track(s) anchors to NO pad — an entire floating copper group (dangling-end can't see it: members anchor each other); wire it to a pad or delete it (`pcb track-delete --ids …`)", len(idxs)),
		})
	}
	// Largest islands first; equal sizes by their smallest primitive id (ids are
	// sorted), so the same board always lists islands in the same order.
	sort.Slice(out, func(i, j int) bool {
		if len(out[i].Primitives) != len(out[j].Primitives) {
			return len(out[i].Primitives) > len(out[j].Primitives)
		}
		return out[i].Primitives[0] < out[j].Primitives[0]
	})
	return out
}

// filterDanglingEndsAnchoredByCopper drops dangling-end findings whose free
// track endpoint actually lands inside/on a same-net same-layer copper area
// (static FILL or materialized POURED).
func filterDanglingEndsAnchoredByCopper(findings []pcbCheckFinding, tracks []pcbTrack, areas []pcbCopperArea) ([]pcbCheckFinding, int) {
	if len(findings) == 0 || len(areas) == 0 {
		return findings, 0
	}
	trackByID := make(map[string]pcbTrack, len(tracks))
	for _, t := range tracks {
		if t.ID != "" {
			trackByID[t.ID] = t
		}
	}
	var validAreas []pcbCopperArea
	for _, a := range areas {
		if netPathCopperLayer(a.Layer) && strings.TrimSpace(a.Net) != "" && len(a.Contours) > 0 {
			validAreas = append(validAreas, a)
		}
	}
	if len(validAreas) == 0 {
		return findings, 0
	}
	out := make([]pcbCheckFinding, 0, len(findings))
	removed := 0
	for _, f := range findings {
		if f.Type == "dangling-end" && f.At != nil && strings.TrimSpace(f.Net) != "" {
			tol := pcbCoincEps
			if len(f.Primitives) > 0 {
				if t, ok := trackByID[f.Primitives[0]]; ok && t.Width > 0 {
					tol += t.Width / 2
				}
			}
			pt := [2]float64{f.At.X, f.At.Y}
			fNet := strings.TrimSpace(f.Net)
			anchored := false
			for _, a := range validAreas {
				if a.Layer == f.Layer && strings.TrimSpace(a.Net) == fNet && copperAreaBondPointDistance(a, pt) <= tol {
					anchored = true
					break
				}
			}
			if anchored {
				removed++
				continue
			}
		}
		out = append(out, f)
	}
	return out, removed
}
