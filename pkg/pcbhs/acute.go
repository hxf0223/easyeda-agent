package pcbhs

import (
	"fmt"
	"math"
	"sort"
)

// AcuteFinding reports one sharp-angle, foldback, right-angle, or pad-outlet event.
type AcuteFinding struct {
	Net              string  `json:"net"`
	Layer            int     `json:"layer"`
	X                float64 `json:"x"`
	Y                float64 `json:"y"`
	OpeningDeg       float64 `json:"openingDeg"`
	TurnDeg          float64 `json:"turnDeg"`
	Site             string  `json:"site"` // joint | tap | cross | land
	Contact          string  `json:"contact,omitempty"`
	FirstID          string  `json:"firstId"`
	SecondID         string  `json:"secondId"`
	Status           string  `json:"status"` // rework | inspect
	Reason           string  `json:"reason"`
	EdgeModel        string  `json:"edgeModel,omitempty"`
	TipX             float64 `json:"tipX,omitempty"`
	TipY             float64 `json:"tipY,omitempty"`
	HasTip           bool    `json:"hasTip,omitempty"`
	CopperAreaOnNet  bool    `json:"copperAreaOnNet,omitempty"`
}

// AngleOutlet reports one pair of traces exiting the same land/via boundary.
type AngleOutlet struct {
	Net               string  `json:"net"`
	Layer             int     `json:"layer"`
	Contact           string  `json:"contact"`
	FirstID           string  `json:"firstId"`
	SecondID          string  `json:"secondId"`
	OpeningDeg        float64 `json:"openingDeg"`
	Status            string  `json:"status"` // clear | rework | inspect
	Reason            string  `json:"reason,omitempty"`
	X1                float64 `json:"x1"`
	Y1                float64 `json:"y1"`
	X2                float64 `json:"x2"`
	Y2                float64 `json:"y2"`
	Direction1Deg     float64 `json:"direction1Deg"`
	Direction2Deg     float64 `json:"direction2Deg"`
	RimCenterDistMM   float64 `json:"rimCenterDistanceMm"`
	ArcAtExit         bool    `json:"arcAtExit,omitempty"`
	ExplicitAcuteIn   bool    `json:"explicitAcuteJoint,omitempty"`
}

// UnsupportedItem identifies geometry that could not be analyzed accurately.
type UnsupportedItem struct {
	Kind   string `json:"kind"`
	ID     string `json:"id"`
	Reason string `json:"reason"`
}

// AcuteReport summarizes same-net, same-layer sharp-angle and outlet checks.
type AcuteReport struct {
	Traces      int               `json:"traces"`
	Contacts    int               `json:"contacts"`
	ByJunction  map[string]int    `json:"byJunction"`
	OutletPairs int               `json:"outletPairs"`
	Blocking    int               `json:"blocking"`
	Review      int               `json:"review"`
	ByReason    map[string]int    `json:"byReason"`
	Findings    []AcuteFinding    `json:"findings"`
	Outlets     []AngleOutlet     `json:"outlets,omitempty"`
	Unsupported []UnsupportedItem `json:"unsupported,omitempty"`
	Scope       string            `json:"scope"`
}

const acuteDegTol = 0.001

type hsEdge struct {
	id       string
	net      string
	layer    int
	p, q     Point
	width    float64
	angleDeg float64
	isArc    bool
	u        Point // unit vector for straight edge
	length   float64
	firstDeg float64 // tangent heading at p
	center   Point
	radius   float64
	phiDeg   float64 // heading from center to p
	pts      []Point
	minX     float64
	minY     float64
	maxX     float64
	maxY     float64
}

func newHSEdge(id, net string, layer int, p, q Point, width, angleDeg float64) (hsEdge, error) {
	if !finite(p.X) || !finite(p.Y) || !finite(q.X) || !finite(q.Y) || !finite(width) || width <= 0 || !finite(angleDeg) || math.Abs(angleDeg) >= 360 {
		return hsEdge{}, fmt.Errorf("unsupported centreline or width")
	}
	v := sub(q, p)
	chord := math.Hypot(v.X, v.Y)
	if chord < GeomEps {
		return hsEdge{}, fmt.Errorf("zero-length segment")
	}
	e := hsEdge{
		id:       id,
		net:      net,
		layer:    layer,
		p:        p,
		q:        q,
		width:    width,
		angleDeg: angleDeg,
		isArc:    angleDeg != 0,
		u:        Point{v.X / chord, v.Y / chord},
		length:   chord,
		firstDeg: normAngle360(headingDeg(v) - angleDeg/2),
	}
	if e.isArc {
		c, r, err := ArcCenterRadius(p, q, angleDeg)
		if err != nil {
			return hsEdge{}, err
		}
		e.center = c
		e.radius = r
		e.phiDeg = headingDeg(sub(p, c))
		e.pts = ArcSamplePoints(p, q, angleDeg, 3)
	} else {
		e.pts = []Point{p, q}
	}
	e.minX, e.maxX = e.pts[0].X, e.pts[0].X
	e.minY, e.maxY = e.pts[0].Y, e.pts[0].Y
	for _, pt := range e.pts[1:] {
		if pt.X < e.minX {
			e.minX = pt.X
		}
		if pt.X > e.maxX {
			e.maxX = pt.X
		}
		if pt.Y < e.minY {
			e.minY = pt.Y
		}
		if pt.Y > e.maxY {
			e.maxY = pt.Y
		}
	}
	if e.isArc {
		for _, dir := range []Point{{1, 0}, {0, 1}, {-1, 0}, {0, -1}} {
			pt := addScaled(e.center, dir, e.radius)
			if e.on(pt) {
				if pt.X < e.minX {
					e.minX = pt.X
				}
				if pt.X > e.maxX {
					e.maxX = pt.X
				}
				if pt.Y < e.minY {
					e.minY = pt.Y
				}
				if pt.Y > e.maxY {
					e.maxY = pt.Y
				}
			}
		}
	}
	e.minX -= GeomEps
	e.minY -= GeomEps
	e.maxX += GeomEps
	e.maxY += GeomEps
	return e, nil
}

func (e hsEdge) boxOverlaps(o hsEdge) bool {
	return e.minX <= o.maxX && o.minX <= e.maxX && e.minY <= o.maxY && o.minY <= e.maxY
}

func (e hsEdge) on(pt Point) bool {
	if Dist(e.p, pt) <= GeomEps || Dist(e.q, pt) <= GeomEps {
		return true
	}
	if !e.isArc {
		v := sub(pt, e.p)
		return math.Abs(cross(v, e.u)) <= GeomEps && dot(v, e.u) >= -GeomEps && dot(v, e.u) <= e.length+GeomEps
	}
	if math.Abs(Dist(e.center, pt)-e.radius) > GeomEps {
		return false
	}
	d := headingDeg(sub(pt, e.center)) - e.phiDeg
	if e.angleDeg < 0 {
		d = -d
	}
	return normAngle360(d) <= math.Abs(e.angleDeg)+1e-6
}

func (e hsEdge) tangent(pt Point) float64 {
	if !e.isArc {
		return normAngle360(e.firstDeg)
	}
	h := headingDeg(sub(pt, e.center))
	if e.angleDeg > 0 {
		return normAngle360(h + 90)
	}
	return normAngle360(h - 90)
}

func (e hsEdge) rays(pt Point) []float64 {
	if Dist(pt, e.p) <= GeomEps {
		return []float64{normAngle360(e.firstDeg)}
	}
	if Dist(pt, e.q) <= GeomEps {
		return []float64{normAngle360(e.firstDeg + e.angleDeg + 180)}
	}
	t := e.tangent(pt)
	return []float64{t, normAngle360(t + 180)}
}

func edgeRoots(a, b hsEdge) []Point {
	var out []Point
	switch {
	case !a.isArc && !b.isArc:
		det := cross(a.u, b.u)
		if math.Abs(det) > 1e-10 {
			t := cross(sub(b.p, a.p), b.u) / det
			out = append(out, addScaled(a.p, a.u, t))
		}
	case a.isArc && b.isArc:
		v := sub(b.center, a.center)
		d := math.Hypot(v.X, v.Y)
		if d < 1e-10 || d > a.radius+b.radius+1e-9 || d < math.Abs(a.radius-b.radius)-1e-9 {
			return nil
		}
		u := Point{v.X / d, v.Y / d}
		h := (a.radius*a.radius - b.radius*b.radius + d*d) / (2 * d)
		p := addScaled(a.center, u, h)
		k := math.Sqrt(math.Max(0, a.radius*a.radius-h*h))
		perp := Point{-u.Y, u.X}
		out = append(out, addScaled(p, perp, k), addScaled(p, perp, -k))
	default:
		if a.isArc {
			a, b = b, a
		}
		v := sub(b.center, a.p)
		h := dot(v, a.u)
		k := b.radius*b.radius - math.Pow(cross(v, a.u), 2)
		if k < -1e-11 {
			return nil
		}
		u := math.Sqrt(math.Max(0, k))
		out = append(out, addScaled(a.p, a.u, h+u), addScaled(a.p, a.u, h-u))
	}
	return out
}

func edgeJoints(a, b hsEdge) []Point {
	cands := []Point{a.p, a.q, b.p, b.q}
	cands = append(cands, edgeRoots(a, b)...)
	var matches []Point
	for _, pt := range cands {
		if !a.on(pt) || !b.on(pt) {
			continue
		}
		dup := false
		for _, m := range matches {
			if Dist(pt, m) <= GeomEps {
				dup = true
				break
			}
		}
		if !dup {
			matches = append(matches, pt)
		}
	}
	return matches
}

type landContact struct {
	label  string
	net    string
	layer  int // 0 for via / multi-layer pad
	pad    *Pad
	viaC   Point
	viaR   float64
	isVia  bool
	ring   []Point
	minX   float64
	minY   float64
	maxX   float64
	maxY   float64
}

func (c landContact) contains(pt Point, eps float64) bool {
	if c.isVia {
		return Dist(c.viaC, pt) <= c.viaR+eps
	}
	return PadContainsPoint(*c.pad, pt, eps)
}

func (c landContact) boundaryDist(pt Point) float64 {
	if c.isVia {
		return math.Abs(Dist(c.viaC, pt) - c.viaR)
	}
	return PolygonBoundaryDist(pt, c.ring)
}

func (c landContact) boxOverlapsEdge(e hsEdge) bool {
	return c.minX-GeomEps <= e.maxX && e.minX <= c.maxX+GeomEps &&
		c.minY-GeomEps <= e.maxY && e.minY <= c.maxY+GeomEps
}

type landExit struct {
	edgeIdx int
	pt      Point
	dirDeg  float64
}

// landOutlets finds where edge e crosses out of land contact c and returns the
// outward tangent direction at each boundary crossing.
func landOutlets(e hsEdge, c landContact) []landExit {
	if !c.boxOverlapsEdge(e) {
		return nil
	}
	// Sample finely along edge (exact for straight edges via intersection roots;
	// fine polyline for arcs) to catch boundary crossings reliably.
	pts := e.pts
	if !e.isArc {
		pts = subdivideLineWithLand(e.p, e.q, c)
	}
	if len(pts) < 2 {
		return nil
	}
	var out []landExit
	for i := 0; i < len(pts)-1; i++ {
		a, b := pts[i], pts[i+1]
		aIn := c.contains(a, 1e-7)
		bIn := c.contains(b, 1e-7)
		if aIn == bIn {
			continue
		}
		// Binary search the crossing point along the short sub-segment.
		lo, hi := 0.0, 1.0
		for it := 0; it < 28; it++ {
			mid := (lo + hi) / 2
			mp := Point{a.X + mid*(b.X-a.X), a.Y + mid*(b.Y-a.Y)}
			if c.contains(mp, 0) == aIn {
				lo = mid
			} else {
				hi = mid
			}
		}
		t := (lo + hi) / 2
		crossPt := Point{a.X + t*(b.X-a.X), a.Y + t*(b.Y-a.Y)}
		// Ensure outward direction points away from the inside half.
		outTarget := b
		if !aIn {
			outTarget = a
		}
		if Dist(outTarget, crossPt) <= GeomEps {
			continue
		}
		tanDeg := e.tangent(crossPt)
		if AngleDiff(tanDeg, headingDeg(sub(outTarget, crossPt))) > 90 {
			tanDeg = normAngle360(tanDeg + 180)
		}
		out = append(out, landExit{edgeIdx: -1, pt: crossPt, dirDeg: tanDeg})
	}
	return out
}

func subdivideLineWithLand(a, b Point, c landContact) []Point {
	ts := []float64{0, 1}
	dx, dy := b.X-a.X, b.Y-a.Y
	l2 := dx*dx + dy*dy
	if l2 == 0 {
		return []Point{a, b}
	}
	if c.isVia {
		fx, fy := a.X-c.viaC.X, a.Y-c.viaC.Y
		bb := 2 * (fx*dx + fy*dy)
		cc := fx*fx + fy*fy - c.viaR*c.viaR
		disc := bb*bb - 4*l2*cc
		if disc >= 0 {
			sq := math.Sqrt(disc)
			for _, t := range []float64{(-bb - sq) / (2 * l2), (-bb + sq) / (2 * l2)} {
				if t > 1e-9 && t < 1-1e-9 {
					ts = append(ts, t)
				}
			}
		}
	} else {
		for i := range c.ring {
			p1, p2 := c.ring[i], c.ring[(i+1)%len(c.ring)]
			r := sub(p2, p1)
			det := cross(Point{dx, dy}, r)
			if math.Abs(det) <= 1e-12 {
				continue
			}
			t := cross(sub(p1, a), r) / det
			u := cross(sub(p1, a), Point{dx, dy}) / det
			if t > 1e-9 && t < 1-1e-9 && u >= -1e-9 && u <= 1+1e-9 {
				ts = append(ts, t)
			}
		}
	}
	sort.Float64s(ts)
	// Add midpoints between consecutive roots so aIn/bIn clearly marks inside/outside.
	pts := make([]Point, 0, len(ts)*2)
	for i := 0; i < len(ts); i++ {
		if i > 0 && ts[i]-ts[i-1] < 1e-9 {
			continue
		}
		if i > 0 {
			tm := (ts[i-1] + ts[i]) / 2
			pts = append(pts, Point{a.X + tm*dx, a.Y + tm*dy})
		}
		pts = append(pts, Point{a.X + ts[i]*dx, a.Y + ts[i]*dy})
	}
	return pts
}

func rayApex(p Point, degA float64, q Point, degB float64) (Point, bool) {
	u := Point{math.Cos(degA * math.Pi / 180), math.Sin(degA * math.Pi / 180)}
	v := Point{math.Cos(degB * math.Pi / 180), math.Sin(degB * math.Pi / 180)}
	det := cross(u, v)
	if math.Abs(det) < 1e-7 {
		return Point{}, false
	}
	h := cross(sub(q, p), v) / det
	k := cross(sub(q, p), u) / det
	if math.Max(h, k) > GeomEps {
		return Point{}, false
	}
	return addScaled(p, u, h), true
}

func wedgeModel(edges []hsEdge, i, j int, pt Point, theta float64, contacts []landContact) (string, Point, bool) {
	e, f := edges[i], edges[j]
	if e.isArc || f.isArc {
		return "curved-check-cam", Point{}, false
	}
	h := math.Sin(theta * math.Pi / 180)
	if h <= 1e-7 {
		return "coincident", Point{}, false
	}
	var fallback string
	var fallbackPt Point
	var hasFallback bool
	for _, a := range e.rays(pt) {
		for _, b := range f.rays(pt) {
			if math.Abs(AngleDiff(a, b)-theta) > acuteDegTol {
				continue
			}
			u := Point{math.Cos(a * math.Pi / 180), math.Sin(a * math.Pi / 180)}
			v := Point{math.Cos(b * math.Pi / 180), math.Sin(b * math.Pi / 180)}
			q := addScaled(addScaled(pt, u, f.width/(2*h)), v, e.width/(2*h))
			onE := dot(sub(q, e.p), e.u) >= -GeomEps && dot(sub(q, e.q), e.u) <= GeomEps
			onF := dot(sub(q, f.p), f.u) >= -GeomEps && dot(sub(q, f.q), f.u) <= GeomEps
			if !onE || !onF {
				continue
			}
			coveredByLand := false
			for _, c := range contacts {
				if c.net == e.net && (c.layer == 0 || c.layer == e.layer) && c.contains(q, 0) {
					coveredByLand = true
					break
				}
			}
			if coveredByLand {
				if !hasFallback {
					fallback, fallbackPt, hasFallback = "under-land", q, true
				}
				continue
			}
			coveredByTrace := false
			for idx, g := range edges {
				if idx == i || idx == j || g.net != e.net || g.layer != e.layer {
					continue
				}
				d := PolylineDistance([]Point{q}, g.pts)
				if d < g.width/2-GeomEps {
					coveredByTrace = true
					break
				}
			}
			if coveredByTrace {
				if !hasFallback {
					fallback, fallbackPt, hasFallback = "under-other-trace", q, true
				}
				continue
			}
			return "exposed-in-line-model", q, true
		}
	}
	if hasFallback {
		return fallback, fallbackPt, true
	}
	return "beyond-segment", Point{}, false
}

// CheckAcuteAngles inspects all same-net, same-layer track/arc pairs for sharp
// angles (joints, T-taps, crossings) and checks land/via boundary outlet pairs.
func CheckAcuteAngles(b *Board) AcuteReport {
	var edges []hsEdge
	var unsupported []UnsupportedItem
	var contacts []landContact
	planeNets := map[string]bool{}
	for _, area := range b.CopperAreas {
		if area.Net != "" {
			planeNets[area.Net] = true
		}
	}
	for _, t := range b.Tracks {
		if !b.HasCopperLayer(t.Layer) {
			continue
		}
		if t.Net == "" {
			unsupported = append(unsupported, UnsupportedItem{Kind: "trace", ID: t.ID, Reason: "unassigned"})
			continue
		}
		e, err := newHSEdge(t.ID, t.Net, t.Layer, t.Start, t.End, t.WidthMM, 0)
		if err != nil {
			unsupported = append(unsupported, UnsupportedItem{Kind: "trace", ID: t.ID, Reason: err.Error()})
			continue
		}
		edges = append(edges, e)
	}
	for _, a := range b.Arcs {
		if !b.HasCopperLayer(a.Layer) {
			continue
		}
		if a.Net == "" {
			unsupported = append(unsupported, UnsupportedItem{Kind: "arc", ID: a.ID, Reason: "unassigned"})
			continue
		}
		e, err := newHSEdge(a.ID, a.Net, a.Layer, a.Start, a.End, a.WidthMM, a.AngleDeg)
		if err != nil {
			unsupported = append(unsupported, UnsupportedItem{Kind: "arc", ID: a.ID, Reason: err.Error()})
			continue
		}
		edges = append(edges, e)
	}
	for i := range b.Pads {
		p := b.Pads[i]
		if p.Net == "" {
			continue
		}
		ok, reason := PadSupported(p)
		if !ok {
			unsupported = append(unsupported, UnsupportedItem{Kind: "pad", ID: p.Label(), Reason: reason})
			continue
		}
		ring := PadPolygon(p)
		if len(ring) < 3 {
			unsupported = append(unsupported, UnsupportedItem{Kind: "pad", ID: p.Label(), Reason: "empty polygon"})
			continue
		}
		minX, maxX := ring[0].X, ring[0].X
		minY, maxY := ring[0].Y, ring[0].Y
		for _, pt := range ring[1:] {
			if pt.X < minX {
				minX = pt.X
			}
			if pt.X > maxX {
				maxX = pt.X
			}
			if pt.Y < minY {
				minY = pt.Y
			}
			if pt.Y > maxY {
				maxY = pt.Y
			}
		}
		layer := p.Layer
		if p.IsMultiLayer() {
			layer = 0
		}
		padCopy := p
		contacts = append(contacts, landContact{
			label: p.Label(), net: p.Net, layer: layer, pad: &padCopy,
			ring: ring, minX: minX, maxX: maxX, minY: minY, maxY: maxY,
		})
	}
	type viaKey struct {
		net     string
		x, y, d int64
	}
	viaSeen := map[viaKey]bool{}
	for _, v := range b.Vias {
		if v.Net == "" {
			continue
		}
		mode := v.Mode
		if mode == "" {
			mode = "NORMAL"
		}
		if mode != "NORMAL" && mode != "SUTURE" || v.DiamMM <= 0 || !finite(v.DiamMM) {
			unsupported = append(unsupported, UnsupportedItem{Kind: "via", ID: v.ID, Reason: "verify layer span or diameter"})
			continue
		}
		if mode != "NORMAL" {
			unsupported = append(unsupported, UnsupportedItem{Kind: "via", ID: v.ID, Reason: "verify stitching span"})
		}
		vk := viaKey{v.Net, int64(math.Round(v.Center.X * 1e5)), int64(math.Round(v.Center.Y * 1e5)), int64(math.Round(v.DiamMM * 1e5))}
		if viaSeen[vk] {
			continue
		}
		viaSeen[vk] = true
		r := v.DiamMM / 2
		contacts = append(contacts, landContact{
			label: "via " + v.ID, net: v.Net, layer: 0, isVia: true,
			viaC: v.Center, viaR: r,
			minX: v.Center.X - r, maxX: v.Center.X + r,
			minY: v.Center.Y - r, maxY: v.Center.Y + r,
		})
	}

	makeRow := func(i, j int, pt Point, theta float64, site, status, reason, contact string) AcuteFinding {
		e, f := edges[i], edges[j]
		edgeModel := ""
		var tip Point
		hasTip := false
		if status == "rework" {
			edgeModel, tip, hasTip = wedgeModel(edges, i, j, pt, theta, contacts)
			if edgeModel == "under-land" || edgeModel == "under-other-trace" || edgeModel == "beyond-segment" {
				status = "inspect"
			}
		}
		return AcuteFinding{
			Net: e.net, Layer: b.LayerRank(e.layer), X: round6(pt.X), Y: round6(pt.Y),
			OpeningDeg: round6(theta), TurnDeg: round6(180 - theta),
			Site: site, Contact: contact, FirstID: e.id, SecondID: f.id,
			Status: status, Reason: reason, EdgeModel: edgeModel,
			TipX: round6(tip.X), TipY: round6(tip.Y), HasTip: hasTip,
			CopperAreaOnNet: planeNets[e.net],
		}
	}

	type insideKey struct {
		k, i, j int
	}
	type insideHit struct {
		pt    Point
		theta float64
		site  string
	}
	inside := map[insideKey][]insideHit{}
	confirmed := map[insideKey]bool{}
	byJunction := map[string]int{}
	var findings []AcuteFinding
	var outlets []AngleOutlet

	for i := 0; i < len(edges); i++ {
		e := edges[i]
		for j := i + 1; j < len(edges); j++ {
			f := edges[j]
			if e.net != f.net || e.layer != f.layer || !e.boxOverlaps(f) {
				continue
			}
			for _, pt := range edgeJoints(e, f) {
				xr := e.rays(pt)
				yr := f.rays(pt)
				theta := 360.0
				for _, r1 := range xr {
					for _, r2 := range yr {
						if d := AngleDiff(r1, r2); d < theta {
							theta = d
						}
					}
				}
				site := "joint"
				switch len(xr) * len(yr) {
				case 2:
					site = "tap"
				case 4:
					site = "cross"
				}
				byJunction[site]++
				if theta > 90+acuteDegTol || (theta >= 90-acuteDegTol && site != "joint") {
					continue
				}
				var hitContacts []int
				for k, c := range contacts {
					if c.net == e.net && (c.layer == 0 || c.layer == e.layer) && c.contains(pt, GeomEps) {
						hitContacts = append(hitContacts, k)
					}
				}
				switch {
				case theta <= acuteDegTol:
					label := ""
					for idx, k := range hitContacts {
						if idx > 0 {
							label += " "
						}
						label += contacts[k].label
					}
					findings = append(findings, makeRow(i, j, pt, theta, site, "inspect", "foldback-or-overlap", label))
				case theta >= 90-acuteDegTol:
					if len(hitContacts) == 0 {
						findings = append(findings, makeRow(i, j, pt, theta, site, "inspect", "right-angle", ""))
					}
				case len(hitContacts) > 0:
					for _, k := range hitContacts {
						key := insideKey{k, i, j}
						inside[key] = append(inside[key], insideHit{pt: pt, theta: theta, site: site})
					}
				default:
					findings = append(findings, makeRow(i, j, pt, theta, site, "rework", "acute-joint", ""))
				}
			}
		}
	}

	// Evaluate boundary outlet pairs per land/via contact and copper layer.
	for k, c := range contacts {
		byLayer := map[int][]landExit{}
		for i, e := range edges {
			if e.net != c.net || (c.layer != 0 && c.layer != e.layer) {
				continue
			}
			for _, ex := range landOutlets(e, c) {
				ex.edgeIdx = i
				byLayer[e.layer] = append(byLayer[e.layer], ex)
			}
		}
		for _, grp := range byLayer {
			for a := 0; a < len(grp); a++ {
				for bIdx := a + 1; bIdx < len(grp); bIdx++ {
					ex1, ex2 := grp[a], grp[bIdx]
					if ex1.edgeIdx == ex2.edgeIdx {
						continue
					}
					i, j := ex1.edgeIdx, ex2.edgeIdx
					if i > j {
						i, j = j, i
						ex1, ex2 = ex2, ex1
					}
					e, f := edges[i], edges[j]
					theta := AngleDiff(ex1.dirDeg, ex2.dirDeg)
					key := insideKey{k, i, j}
					hits := inside[key]
					d := Dist(ex1.pt, ex2.pt)
					gap := d - (e.width+f.width)/2
					apex, hasApex := rayApex(ex1.pt, ex1.dirDeg, ex2.pt, ex2.dirDeg)
					meets := hasApex && c.boundaryDist(apex) >= 0 && (c.contains(apex, GeomEps) || c.boundaryDist(apex) <= GeomEps)
					curved := e.isArc || f.isArc
					status, reason := "clear", ""
					z := Point{(ex1.pt.X + ex2.pt.X) / 2, (ex1.pt.Y + ex2.pt.Y) / 2}
					if theta > acuteDegTol && theta < 90-acuteDegTol {
						if len(hits) > 0 && !curved {
							status, reason = "rework", "acute-contact"
							best := hits[0]
							for _, h := range hits[1:] {
								if h.theta < best.theta {
									best = h
								}
							}
							z = best.pt
							confirmed[key] = true
						} else if (meets && gap <= GeomEps) || (len(hits) > 0 && curved) {
							status, reason = "inspect", "check-curved-or-split-exits"
							if meets {
								z = apex
							}
						} else if meets {
							status, reason = "inspect", "separate-land-exits"
							z = apex
						}
					} else if theta <= acuteDegTol && gap <= GeomEps {
						status, reason = "inspect", "parallel-merged-exits"
					}
					fRow := makeRow(i, j, z, theta, "land", status, reason, c.label)
					outlets = append(outlets, AngleOutlet{
						Net: fRow.Net, Layer: fRow.Layer, Contact: c.label,
						FirstID: fRow.FirstID, SecondID: fRow.SecondID,
						OpeningDeg: fRow.OpeningDeg, Status: fRow.Status, Reason: reason,
						X1: round6(ex1.pt.X), Y1: round6(ex1.pt.Y),
						X2: round6(ex2.pt.X), Y2: round6(ex2.pt.Y),
						Direction1Deg: round6(ex1.dirDeg), Direction2Deg: round6(ex2.dirDeg),
						RimCenterDistMM: round6(d), ArcAtExit: curved, ExplicitAcuteIn: len(hits) > 0,
					})
					if reason != "" {
						findings = append(findings, fRow)
					}
				}
			}
		}
	}

	for key, hits := range inside {
		if confirmed[key] {
			continue
		}
		for _, h := range hits {
			findings = append(findings, makeRow(key.i, key.j, h.pt, h.theta, h.site, "inspect", "inside-contact-check-exits", contacts[key.k].label))
		}
	}

	sort.Slice(findings, func(i, j int) bool {
		a, c := findings[i], findings[j]
		if a.Net != c.Net {
			return a.Net < c.Net
		}
		if a.Layer != c.Layer {
			return a.Layer < c.Layer
		}
		if a.X != c.X {
			return a.X < c.X
		}
		if a.Y != c.Y {
			return a.Y < c.Y
		}
		if a.FirstID != c.FirstID {
			return a.FirstID < c.FirstID
		}
		return a.SecondID < c.SecondID
	})
	byReason := map[string]int{}
	blocking, review := 0, 0
	for _, f := range findings {
		byReason[f.Reason]++
		if f.Status == "rework" {
			blocking++
		} else {
			review++
		}
	}
	return AcuteReport{
		Traces:      len(edges),
		Contacts:    len(contacts),
		ByJunction:  byJunction,
		OutletPairs: len(outlets),
		Blocking:    blocking,
		Review:      review,
		ByReason:    byReason,
		Findings:    findings,
		Outlets:     outlets,
		Unsupported: unsupported,
		Scope:       "Same-net, same-layer line/arc centrelines in mm. Outgoing tangents; notch tip uses finite straight-edge model. Pours/fills excluded. Curved outlets, split exits and unsupported shapes require CAM review.",
	}
}
