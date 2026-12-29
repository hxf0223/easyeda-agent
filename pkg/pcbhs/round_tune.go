package pcbhs

import (
	"fmt"
	"math"
	"sort"
)

// RouteLeg is one directed straight line (AngleDeg==0) or circular arc segment in mm.
type RouteLeg struct {
	Start    Point   `json:"start"`
	End      Point   `json:"end"`
	AngleDeg float64 `json:"angleDeg"`
}

// RoundedRoute holds a generated tangent 45° route or round-crest tuning trace.
type RoundedRoute struct {
	Net        string     `json:"net,omitempty"`
	Layer      int        `json:"layer,omitempty"`
	WidthMM    float64    `json:"widthMm,omitempty"`
	Legs       []RouteLeg `json:"legs"`
	Centres    []Point    `json:"centres,omitempty"`
	OffsetMM   float64    `json:"offsetMm"`
	RadiusMM   float64    `json:"radiusMm"`
	Turns      int        `json:"turns"`
	LengthMM   float64    `json:"lengthMm"`
	DiagonalMM float64    `json:"diagonalMm"`
	LongestMM  float64    `json:"longestMm"`
	StraightMM float64    `json:"straightMm"`
}

func roundPt6(p Point) Point {
	return Point{round6(p.X), round6(p.Y)}
}

func moveAlong(p Point, d float64, u Point, k float64) Point {
	return roundPt6(Point{
		X: p.X + d*u.X - k*u.Y,
		Y: p.Y + d*u.Y + k*u.X,
	})
}

func octiUnit(p, q Point) (Point, error) {
	dx, dy := math.Abs(q.X-p.X), math.Abs(q.Y-p.Y)
	m := math.Min(dx, dy)
	if math.Abs(dx-dy) < m {
		m = math.Abs(dx - dy)
	}
	if m > 2e-6 {
		return Point{}, fmt.Errorf("use a rectilinear or 45-degree spine (dx=%g dy=%g)", dx, dy)
	}
	ang := math.Round(math.Atan2(q.Y-p.Y, q.X-p.X)*4/math.Pi) * math.Pi / 4
	return Point{math.Cos(ang), math.Sin(ang)}, nil
}

func sampleLegs(legs []RouteLeg) []Point {
	if len(legs) == 0 {
		return nil
	}
	pts := []Point{legs[0].Start}
	for _, leg := range legs {
		sp := ArcSamplePoints(leg.Start, leg.End, leg.AngleDeg, 3)
		pts = append(pts, sp[1:]...)
	}
	return pts
}

func legsSimple(legs []RouteLeg) bool {
	pts := sampleLegs(legs)
	for i := 0; i < len(pts)-1; i++ {
		for j := i + 2; j < len(pts)-1; j++ {
			if segmentsIntersect(pts[i], pts[i+1], pts[j], pts[j+1]) {
				return false
			}
		}
	}
	return true
}

// MakeRounded45 converts an open octilinear spine into tangent straight segments
// and 45° circular shoulder arcs (in mm).
func MakeRounded45(spine []Point, widthMM, radiusMM, offsetMM, straightMM float64, maxDiagMM *float64) (RoundedRoute, error) {
	if !finite(widthMM) || !finite(radiusMM) || !finite(straightMM) || !finite(offsetMM) ||
		widthMM < 0.04 || widthMM > 30 || straightMM < 0.0001 {
		return RoundedRoute{}, fmt.Errorf("invalid trace dimensions")
	}
	if radiusMM <= math.Abs(offsetMM)+widthMM/2+2e-6 {
		return RoundedRoute{}, fmt.Errorf("inside radius collapses at width=%v offset=%v radius=%v", widthMM, offsetMM, radiusMM)
	}
	if maxDiagMM != nil && (!finite(*maxDiagMM) || *maxDiagMM <= 0) {
		return RoundedRoute{}, fmt.Errorf("invalid maxDiagMm")
	}
	if len(spine) < 2 {
		return RoundedRoute{}, fmt.Errorf("spine requires at least 2 points")
	}
	p := make([]Point, len(spine))
	for i, q := range spine {
		if !finite(q.X) || !finite(q.Y) || math.Abs(q.X) >= 25000 || math.Abs(q.Y) >= 25000 {
			return RoundedRoute{}, fmt.Errorf("point out of range")
		}
		p[i] = roundPt6(q)
	}
	axes := make([]Point, len(p)-1)
	for i := 0; i < len(p)-1; i++ {
		if Dist(p[i], p[i+1]) < 0.0001 {
			return RoundedRoute{}, fmt.Errorf("zero-length spine segment")
		}
		u, err := octiUnit(p[i], p[i+1])
		if err != nil {
			return RoundedRoute{}, err
		}
		axes[i] = u
	}
	d := radiusMM * math.Tan(math.Pi/8)
	pos := moveAlong(p[0], 0, axes[0], offsetMM)
	var legs []RouteLeg
	var centres []Point
	var diagLens []float64
	straightSum := 0.0
	for i, u := range axes {
		q := p[i+1]
		last := i+1 == len(axes)
		trim := -d
		if last {
			trim = 0
		}
		end := moveAlong(q, trim, u, offsetMM)
		span := Dist(pos, end)
		proj := (end.X-pos.X)*u.X + (end.Y-pos.Y)*u.Y
		if proj < straightMM-2e-6 || span < 0.00005 {
			return RoundedRoute{}, fmt.Errorf("not enough tangent run on segment %d; change lane or radius", i)
		}
		if math.Min(math.Abs(u.X), math.Abs(u.Y)) > 0.5 {
			diagLens = append(diagLens, span)
			if maxDiagMM != nil && span > *maxDiagMM+1e-6 {
				return RoundedRoute{}, fmt.Errorf("diagonal segment %.4f mm exceeds limit %.4f mm", span, *maxDiagMM)
			}
		} else {
			straightSum += span
		}
		legs = append(legs, RouteLeg{Start: pos, End: end, AngleDeg: 0})
		if last {
			break
		}
		v := axes[i+1]
		if math.Abs(dot(u, v)-math.Sqrt(0.5)) > 1e-6 {
			return RoundedRoute{}, fmt.Errorf("use turns of exactly 45 degrees at vertex %d", i+1)
		}
		side := 1.0
		if cross(u, v) < 0 {
			side = -1.0
		}
		centre := moveAlong(q, -d, u, side*radiusMM)
		nextPos := moveAlong(q, d, v, offsetMM)
		if Dist(end, nextPos) < 0.00005 {
			return RoundedRoute{}, fmt.Errorf("collapsed arc at vertex %d", i+1)
		}
		centres = append(centres, centre)
		legs = append(legs, RouteLeg{Start: end, End: nextPos, AngleDeg: 45 * side})
		pos = nextPos
	}
	if !legsSimple(legs) {
		return RoundedRoute{}, fmt.Errorf("self-crossing rounded route")
	}
	totalLen := 0.0
	for _, leg := range legs {
		l, err := ArcLength(leg.Start, leg.End, leg.AngleDeg)
		if err != nil {
			return RoundedRoute{}, err
		}
		totalLen += l
	}
	diagSum, longest := 0.0, 0.0
	for _, dl := range diagLens {
		diagSum += dl
		if dl > longest {
			longest = dl
		}
	}
	return RoundedRoute{
		WidthMM:    widthMM,
		Legs:       legs,
		Centres:    centres,
		OffsetMM:   offsetMM,
		RadiusMM:   radiusMM,
		Turns:      len(centres),
		LengthMM:   round6(totalLen),
		DiagonalMM: round6(diagSum),
		LongestMM:  round6(longest),
		StraightMM: round6(straightSum),
	}, nil
}

// MakeRoundedPair generates left/right concentric tangent 45° routes for a
// differential pair sharing a single centre spine (in travel direction).
func MakeRoundedPair(spine []Point, widthMM, gapMM, radiusMM, straightMM float64, maxDiagMM *float64) (RoundedRoute, RoundedRoute, error) {
	if !finite(gapMM) || gapMM <= 0 || !finite(widthMM) {
		return RoundedRoute{}, RoundedRoute{}, fmt.Errorf("width and positive edge gap required")
	}
	h := (widthMM + gapMM) / 2
	left, err := MakeRounded45(spine, widthMM, radiusMM, h, straightMM, maxDiagMM)
	if err != nil {
		return RoundedRoute{}, RoundedRoute{}, fmt.Errorf("left leg: %w", err)
	}
	right, err := MakeRounded45(spine, widthMM, radiusMM, -h, straightMM, maxDiagMM)
	if err != nil {
		return RoundedRoute{}, RoundedRoute{}, fmt.Errorf("right leg: %w", err)
	}
	minDist := PolylineDistance(sampleLegs(left.Legs), sampleLegs(right.Legs))
	if minDist < widthMM+gapMM-0.00201 {
		return RoundedRoute{}, RoundedRoute{}, fmt.Errorf("pair leg intrusion: min centre dist %.5f < %.5f", minDist, widthMM+gapMM)
	}
	return left, right, nil
}

// ─── Continuous round-crest tuning (pitch == 2 * radius) ─────────────

// TuneJob defines one single-ended or concentric differential tuning segment.
type TuneJob struct {
	Name      string  `json:"name"`
	Net       string  `json:"net,omitempty"`
	Layer     int     `json:"layer"`
	WidthMM   float64 `json:"widthMm"`
	Start     Point   `json:"start"`
	End       Point   `json:"end"`
	ExtraMM   float64 `json:"extraMm"`
	Side      int     `json:"side"` // +1 left, -1 right
	LeadMM    float64 `json:"leadMm"`
	TailMM    float64 `json:"tailMm"`
	LeftNet   string  `json:"leftNet,omitempty"`
	RightNet  string  `json:"rightNet,omitempty"`
	PairGapMM float64 `json:"pairGapMm,omitempty"`
}

// TuneLimits restricts candidate wave generation.
type TuneLimits struct {
	MaxHeightMM float64 `json:"maxHeightMm"`
	MinGapMM    float64 `json:"minGapMm"`
	MaxSpreadMM float64 `json:"maxSpreadMm"`
	PreferredMM float64 `json:"preferredMm,omitempty"`
	MaxLobes    int     `json:"maxLobes,omitempty"`
}

// TuneJobPlan holds one solved wave geometry for a TuneJob.
type TuneJobPlan struct {
	Name     string         `json:"name"`
	Lobes    int            `json:"lobes"`
	HeightMM float64        `json:"heightMm"`
	ExtraMM  float64        `json:"extraMm"`
	Routes   []RoundedRoute `json:"routes"`
}

// TuneSolution holds a matched set of round-crest tuning plans across jobs.
type TuneSolution struct {
	RadiusMM float64       `json:"radiusMm"`
	PitchMM  float64       `json:"pitchMm"`
	SpreadMM float64       `json:"spreadMm"`
	Score    float64       `json:"score"`
	Items    []TuneJobPlan `json:"items"`
}

// buildRoundTuneLegs builds tangent straight + quarter-arc legs for one
// continuous round-crest wave train (pitch == 2*r, N lobes, amplitude H >= 2r).
// For differential pairs, d=offset shifts concentrically around every arc
// centre (entry/valley radius r-d, crest radius r+d) so both legs keep exact
// equal length and constant spacing 2*|d|. Semicircles (180°) are emitted as
// two 90° arcs for native API compatibility.
func buildRoundTuneLegs(start, end Point, widthMM, r, offset, height float64, side, lobes int, lead float64) ([]RouteLeg, float64, error) {
	v := sub(end, start)
	span := math.Hypot(v.X, v.Y)
	if span < 1e-6 {
		return nil, 0, fmt.Errorf("zero-length tuning baseline")
	}
	u := Point{v.X / span, v.Y / span}
	n := Point{-u.Y * float64(side), u.X * float64(side)}
	// World mapping keeps offset explicit per segment/arc so arcs stay concentric.
	toWorld := func(s, t float64) Point {
		return roundPt6(Point{
			X: start.X + s*u.X + t*n.X,
			Y: start.Y + s*u.Y + t*n.Y,
		})
	}
	d := offset
	if r-math.Abs(d) <= widthMM/2+1e-6 {
		return nil, 0, fmt.Errorf("inner arc radius %.6f collapses for width=%v offset=%v", r-math.Abs(d), widthMM, d)
	}
	if lobes < 1 {
		return nil, 0, fmt.Errorf("lobes must be >= 1")
	}
	if height < 2*r-1e-9 {
		return nil, 0, fmt.Errorf("height %v < 2*radius %v", height, 2*r)
	}
	var legs []RouteLeg
	addLine := func(a, b Point) {
		if Dist(a, b) > 1e-6 {
			legs = append(legs, RouteLeg{Start: a, End: b, AngleDeg: 0})
		}
	}
	addArc := func(a, b Point, ang float64) {
		if Dist(a, b) > 1e-6 {
			legs = append(legs, RouteLeg{Start: a, End: b, AngleDeg: ang})
		}
	}
	// Entry arc rotates heading toward +n (sign = +side).
	sign := float64(side)
	addLine(toWorld(0, d), toWorld(lead, d))
	s := lead
	legH := height - 2*r
	for k := 0; k < lobes; k++ {
		if k == 0 {
			// Entry 90° arc centred at (s, r), radius r-d.
			addArc(toWorld(s, d), toWorld(s+r-d, r), 90*sign)
		}
		// Up leg at s+r-d.
		addLine(toWorld(s+r-d, r), toWorld(s+r-d, r+legH))
		// Top semicircle centred at (s+2r, r+legH), radius r+d, split into two 90° arcs.
		addArc(toWorld(s+r-d, r+legH), toWorld(s+2*r, 2*r+legH+d), -90*sign)
		addArc(toWorld(s+2*r, 2*r+legH+d), toWorld(s+3*r+d, r+legH), -90*sign)
		// Down leg at s+3r+d.
		addLine(toWorld(s+3*r+d, r+legH), toWorld(s+3*r+d, r))
		if k < lobes-1 {
			// Valley semicircle centred at (s+4r, r), radius r-d, split into two 90° arcs.
			addArc(toWorld(s+3*r+d, r), toWorld(s+4*r, d), 90*sign)
			addArc(toWorld(s+4*r, d), toWorld(s+5*r-d, r), 90*sign)
			s += 4 * r
		} else {
			// Exit quarter arc centred at (s+4r, r), radius r-d, back to baseline t=d.
			addArc(toWorld(s+3*r+d, r), toWorld(s+4*r, d), 90*sign)
			s += 4 * r
		}
	}
	addLine(toWorld(s, d), toWorld(span, d))
	// Compute exact added length over baseline.
	total := 0.0
	for _, leg := range legs {
		l, err := ArcLength(leg.Start, leg.End, leg.AngleDeg)
		if err != nil {
			return nil, 0, err
		}
		total += l
	}
	return legs, round6(total - span), nil
}

// FitRoundTune solves continuous round-crest tuning waves across jobs, strictly
// enforcing pitch == 2 * radius (rejecting any flat-crest/trapezoidal pitch).
func FitRoundTune(jobs []TuneJob, pitchesMM, radiiMM []float64, limits TuneLimits) ([]TuneSolution, error) {
	if len(jobs) == 0 {
		return nil, fmt.Errorf("no tuning jobs supplied")
	}
	if len(pitchesMM) == 0 || len(radiiMM) == 0 {
		return nil, fmt.Errorf("supply positive pitches and radii")
	}
	maxLobes := limits.MaxLobes
	if maxLobes <= 0 {
		maxLobes = 32
	}
	seenR := map[float64]bool{}
	var solutions []TuneSolution
	for _, r := range radiiMM {
		if !finite(r) || r <= 0 || seenR[r] {
			continue
		}
		seenR[r] = true
		matchedPitch := false
		for _, p := range pitchesMM {
			if finite(p) && math.Abs(p-2*r) < 1e-9 {
				matchedPitch = true
				break
			}
		}
		if !matchedPitch {
			continue
		}
		pitch := 2 * r
		// Choose optimal lobe count per job minimizing deviation from preferred height.
		items := make([]TuneJobPlan, 0, len(jobs))
		feasible := true
		minH, maxH := math.Inf(1), 0.0
		for _, job := range jobs {
			if !finite(job.ExtraMM) || job.ExtraMM < 0 || !finite(job.WidthMM) || job.WidthMM <= 0 {
				return nil, fmt.Errorf("invalid tune job %s", job.Name)
			}
			side := job.Side
			if side != 1 && side != -1 {
				side = 1
			}
			isPair := job.LeftNet != "" && job.RightNet != ""
			// Ensure pitch respects edge gap and width (plus pair spacing for diffs).
			gap := pitch - job.WidthMM
			if isPair {
				gap = pitch - (job.WidthMM + job.PairGapMM) - job.WidthMM
				if r <= (job.WidthMM+job.PairGapMM)/2+job.WidthMM/2+1e-6 {
					feasible = false
					break
				}
			}
			if gap < limits.MinGapMM-1e-9 {
				feasible = false
				break
			}
			avail := Dist(job.Start, job.End) - job.LeadMM - job.TailMM
			if avail < 4*r-1e-9 {
				feasible = false
				break
			}
			bestLobes := -1
			bestH := 0.0
			bestScore := math.Inf(1)
			// Per lobe added length deltaL = 2H - (8 - 2*pi)*r => H = deltaL/2 + (4 - pi)*r.
			for lobes := 1; lobes <= maxLobes; lobes++ {
				neededSpan := float64(4*lobes) * r
				if neededSpan > avail+1e-9 {
					break
				}
				h := job.ExtraMM/(2*float64(lobes)) + (4-math.Pi)*r
				if h < 2*r-1e-9 || (limits.MaxHeightMM > 0 && h > limits.MaxHeightMM+1e-9) {
					continue
				}
				target := limits.PreferredMM
				if target <= 0 {
					target = 2.5 * r
				}
				sc := math.Abs(h - target)
				if sc < bestScore {
					bestScore = sc
					bestLobes = lobes
					bestH = h
				}
			}
			if bestLobes < 1 {
				feasible = false
				break
			}
			if bestH < minH {
				minH = bestH
			}
			if bestH > maxH {
				maxH = bestH
			}
			var routes []RoundedRoute
			if isPair {
				off := (job.WidthMM + job.PairGapMM) / 2
				lLegs, lExtra, err := buildRoundTuneLegs(job.Start, job.End, job.WidthMM, r, off, bestH, side, bestLobes, job.LeadMM)
				if err != nil {
					feasible = false
					break
				}
				rLegs, _, err := buildRoundTuneLegs(job.Start, job.End, job.WidthMM, r, -off, bestH, side, bestLobes, job.LeadMM)
				if err != nil {
					feasible = false
					break
				}
				routes = []RoundedRoute{
					{Net: job.LeftNet, Layer: job.Layer, WidthMM: job.WidthMM, Legs: lLegs, OffsetMM: off, RadiusMM: r, LengthMM: round6(Dist(job.Start, job.End) + lExtra)},
					{Net: job.RightNet, Layer: job.Layer, WidthMM: job.WidthMM, Legs: rLegs, OffsetMM: -off, RadiusMM: r, LengthMM: round6(Dist(job.Start, job.End) + lExtra)},
				}
			} else {
				legs, extra, err := buildRoundTuneLegs(job.Start, job.End, job.WidthMM, r, 0, bestH, side, bestLobes, job.LeadMM)
				if err != nil {
					feasible = false
					break
				}
				routeNet := job.Net
				if routeNet == "" {
					routeNet = job.Name
				}
				routes = []RoundedRoute{
					{Net: routeNet, Layer: job.Layer, WidthMM: job.WidthMM, Legs: legs, OffsetMM: 0, RadiusMM: r, LengthMM: round6(Dist(job.Start, job.End) + extra)},
				}
			}
			items = append(items, TuneJobPlan{
				Name: job.Name, Lobes: bestLobes, HeightMM: round6(bestH), ExtraMM: job.ExtraMM, Routes: routes,
			})
		}
		if !feasible || len(items) != len(jobs) {
			continue
		}
		spread := maxH - minH
		if limits.MaxSpreadMM > 0 && spread > limits.MaxSpreadMM+1e-9 {
			continue
		}
		score := spread
		if limits.PreferredMM > 0 {
			for _, it := range items {
				score += math.Abs(it.HeightMM - limits.PreferredMM)
			}
		}
		solutions = append(solutions, TuneSolution{
			RadiusMM: r, PitchMM: pitch, SpreadMM: round6(spread), Score: round6(score), Items: items,
		})
	}
	sort.Slice(solutions, func(i, j int) bool {
		return solutions[i].Score < solutions[j].Score
	})
	return solutions, nil
}

// ─── Post-route round-tuning audit & window tangent check ────────────

// FlatCapFinding reports a straight segment sitting between like-direction arcs
// (candidate flat-crest / trapezoidal tuning).
type FlatCapFinding struct {
	Net     string  `json:"net"`
	Layer   int     `json:"layer"`
	Review  string  `json:"review"` // possible-flat | inspect-turn
	StartID string  `json:"startId"`
	EndID   string  `json:"endId"`
	Start   Point   `json:"start"`
	End     Point   `json:"end"`
	FlatMM  float64 `json:"flatMm"`
	TurnDeg float64 `json:"turnDeg"`
}

// TuningWindowReport summarizes VerifyTuningWindow results.
type TuningWindowReport struct {
	TurnsDeg          []float64 `json:"turnsDeg"`
	MaxErrorDeg       float64   `json:"maxErrorDeg"`
	LengthMM          float64   `json:"lengthMm"`
	CheckExternalEnds bool      `json:"checkExternalEnds"`
}

type pathStep struct {
	id       string
	a, z     Point
	angleDeg float64
	lengthMM float64
}

type chainKey struct {
	net   string
	layer int
}

type ptKey struct {
	x, y int64
}

func makePtKey(p Point) ptKey {
	return ptKey{int64(math.Round(p.X * 1e4)), int64(math.Round(p.Y * 1e4))}
}

func reconstructChains(b *Board, filter map[string]bool) map[chainKey][][]pathStep {
	type rawSeg struct {
		id       string
		net      string
		layer    int
		a, z     Point
		angleDeg float64
		lengthMM float64
	}
	byKey := map[chainKey][]rawSeg{}
	add := func(id, net string, layer int, a, z Point, ang float64) {
		if net == "" || !b.HasCopperLayer(layer) {
			return
		}
		if filter != nil && !filter[net] {
			return
		}
		l, err := ArcLength(a, z, ang)
		if err != nil {
			return
		}
		k := chainKey{net, layer}
		byKey[k] = append(byKey[k], rawSeg{id, net, layer, a, z, ang, l})
	}
	for _, t := range b.Tracks {
		add(t.ID, t.Net, t.Layer, t.Start, t.End, 0)
	}
	for _, a := range b.Arcs {
		add(a.ID, a.Net, a.Layer, a.Start, a.End, a.AngleDeg)
	}
	out := map[chainKey][][]pathStep{}
	for k, segs := range byKey {
		adj := map[ptKey][]int{}
		for i, s := range segs {
			adj[makePtKey(s.a)] = append(adj[makePtKey(s.a)], i)
			adj[makePtKey(s.z)] = append(adj[makePtKey(s.z)], i)
		}
		used := make([]bool, len(segs))
		// Walk non-branching chains starting from degree != 2 nodes first.
		var starts []ptKey
		for pk, inc := range adj {
			if len(inc) != 2 {
				starts = append(starts, pk)
			}
		}
		walk := func(startPK ptKey, firstIdx int) []pathStep {
			var chain []pathStep
			curPK := startPK
			idx := firstIdx
			for {
				used[idx] = true
				s := segs[idx]
				if makePtKey(s.a) == curPK {
					chain = append(chain, pathStep{s.id, s.a, s.z, s.angleDeg, s.lengthMM})
					curPK = makePtKey(s.z)
				} else {
					chain = append(chain, pathStep{s.id, s.z, s.a, -s.angleDeg, s.lengthMM})
					curPK = makePtKey(s.a)
				}
				inc := adj[curPK]
				if len(inc) != 2 {
					break
				}
				nextIdx := inc[0]
				if nextIdx == idx {
					nextIdx = inc[1]
				}
				if used[nextIdx] {
					break
				}
				idx = nextIdx
			}
			return chain
		}
		for _, pk := range starts {
			for _, idx := range adj[pk] {
				if !used[idx] {
					out[k] = append(out[k], walk(pk, idx))
				}
			}
		}
		for i := range segs {
			if !used[i] {
				out[k] = append(out[k], walk(makePtKey(segs[i].a), i))
			}
		}
	}
	return out
}

// AuditRoundTune screens continuous paths for straight caps between like-direction
// arcs (possible flat-crest / trapezoidal tuning).
func AuditRoundTune(b *Board, nets []string) []FlatCapFinding {
	var filter map[string]bool
	if len(nets) > 0 {
		filter = map[string]bool{}
		for _, n := range nets {
			if n != "" {
				filter[n] = true
			}
		}
	}
	chains := reconstructChains(b, filter)
	var hits []FlatCapFinding
	for k, seqs := range chains {
		for _, seq := range seqs {
			var arcIdx []int
			for i, s := range seq {
				if s.angleDeg != 0 {
					arcIdx = append(arcIdx, i)
				}
			}
			for m := 0; m+1 < len(arcIdx); m++ {
				i, j := arcIdx[m], arcIdx[m+1]
				a, c := seq[i].angleDeg, seq[j].angleDeg
				if j == i+1 || a*c <= 0 {
					continue
				}
				leftOpp := m > 0 && seq[arcIdx[m-1]].angleDeg*a < 0
				rightOpp := m+2 < len(arcIdx) && seq[arcIdx[m+2]].angleDeg*c < 0
				if !leftOpp && !rightOpp {
					continue
				}
				flat := 0.0
				for x := i + 1; x < j; x++ {
					flat += seq[x].lengthMM
				}
				if flat <= 1e-5 {
					continue
				}
				prev := 0
				if m > 0 {
					prev = arcIdx[m-1] + 1
				}
				nxt := len(seq)
				if m+2 < len(arcIdx) {
					nxt = arcIdx[m+2]
				}
				lLen, rLen := 0.0, 0.0
				for x := prev; x < i; x++ {
					lLen += seq[x].lengthMM
				}
				for x := j + 1; x < nxt; x++ {
					rLen += seq[x].lengthMM
				}
				match := math.Abs(a-c) < 0.01 && (leftOpp || m == 0) && (rightOpp || m+2 == len(arcIdx))
				sym := math.Max(lLen, rLen) > 0 && math.Min(lLen, rLen) >= 0.7*math.Max(lLen, rLen)
				review := "inspect-turn"
				if math.Abs(a+c) >= 179.99 || (match && sym && ((leftOpp && rightOpp) || flat < math.Min(lLen, rLen))) {
					review = "possible-flat"
				}
				hits = append(hits, FlatCapFinding{
					Net: k.net, Layer: b.LayerRank(k.layer), Review: review,
					StartID: seq[i].id, EndID: seq[j].id,
					Start: seq[i+1].a, End: seq[j-1].z,
					FlatMM: round6(flat), TurnDeg: round6(math.Abs(a + c)),
				})
			}
		}
	}
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].Net != hits[j].Net {
			return hits[i].Net < hits[j].Net
		}
		if hits[i].Layer != hits[j].Layer {
			return hits[i].Layer < hits[j].Layer
		}
		return hits[i].StartID < hits[j].StartID
	})
	return hits
}

// VerifyTuningWindow verifies a complete lobe or wave train between native IDs
// firstID and lastID (inclusive), rejecting flat crests, disconnects, or
// non-tangent joins above tangentDeg.
func VerifyTuningWindow(b *Board, net string, layer int, firstID, lastID string, tangentDeg float64) (TuningWindowReport, error) {
	if !finite(tangentDeg) || tangentDeg < 0 || tangentDeg >= 45 {
		return TuningWindowReport{}, fmt.Errorf("invalid tangent tolerance %v", tangentDeg)
	}
	chains := reconstructChains(b, map[string]bool{net: true})
	seqs := chains[chainKey{net, layer}]
	for _, seq := range seqs {
		fi, li := -1, -1
		for idx, s := range seq {
			if s.id == firstID {
				fi = idx
			}
			if s.id == lastID {
				li = idx
			}
		}
		if fi < 0 || li < 0 {
			continue
		}
		if fi > li {
			fi, li = li, fi
		}
		win := seq[fi : li+1]
		if win[0].angleDeg == 0 || win[len(win)-1].angleDeg == 0 {
			return TuningWindowReport{}, fmt.Errorf("missing shoulder arc at window end")
		}
		var turns []float64
		straight := false
		totalLen := 0.0
		for _, s := range win {
			totalLen += s.lengthMM
			if s.angleDeg == 0 {
				straight = true
				continue
			}
			if len(turns) > 0 && s.angleDeg*turns[len(turns)-1] > 0 {
				if straight {
					return TuningWindowReport{}, fmt.Errorf("straight segment between like turns at crest or valley")
				}
				turns[len(turns)-1] += s.angleDeg
			} else {
				turns = append(turns, s.angleDeg)
			}
			straight = false
		}
		if len(turns) < 3 || len(turns)%2 == 0 {
			return TuningWindowReport{}, fmt.Errorf("incomplete round compensation (got %d turns)", len(turns))
		}
		maxErr := 0.0
		lo := fi - 1
		if lo < 0 {
			lo = 0
		}
		hi := li + 2
		if hi > len(seq) {
			hi = len(seq)
		}
		local := seq[lo:hi]
		for m := 0; m+1 < len(local); m++ {
			left, right := local[m], local[m+1]
			if Dist(left.z, right.a) > 1e-4 {
				return TuningWindowReport{}, fmt.Errorf("disconnected tuning between %s and %s", left.id, right.id)
			}
			h := headingDeg(sub(left.z, left.a)) + left.angleDeg/2
			k := headingDeg(sub(right.z, right.a)) - right.angleDeg/2
			if d := AngleDiff(h, k); d > maxErr {
				maxErr = d
			}
		}
		if maxErr > tangentDeg {
			return TuningWindowReport{}, fmt.Errorf("non-tangent tuning join: %.6f deg > %.6f deg", maxErr, tangentDeg)
		}
		return TuningWindowReport{
			TurnsDeg:          turns,
			MaxErrorDeg:       round6(maxErr),
			LengthMM:          round6(totalLen),
			CheckExternalEnds: fi == 0 || li == len(seq)-1,
		}, nil
	}
	return TuningWindowReport{}, fmt.Errorf("unresolved tuning endpoints %q..%q or branch inside window", firstID, lastID)
}
