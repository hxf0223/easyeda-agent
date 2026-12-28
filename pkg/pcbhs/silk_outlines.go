package pcbhs

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"math"
	"os"
	"sort"
	"strings"
)

const (
	silkEps        = 0.00002 // serialization and rounded arc endpoints, mm
	maxSilkArchive = 100 << 20
)

// SilkOutlineShape is one footprint silkscreen stroke or solid fill transformed
// onto the PCB top view in mm. Text/designators are excluded.
type SilkOutlineShape struct {
	Side        string  `json:"side"` // T | B
	CompID      string  `json:"compId"`
	Ref         string  `json:"ref"`
	PrimID      string  `json:"primId"`
	Points      []Point `json:"points"`
	Closed      bool    `json:"closed,omitempty"`
	Filled      bool    `json:"filled,omitempty"`
	HalfWidthMM float64 `json:"halfWidthMm"`
}

// SilkOutlineConflict reports the worst silk-ink collision or clearance violation
// between two distinct components on the same board side.
type SilkOutlineConflict struct {
	Side       string  `json:"side"`
	RefA       string  `json:"refA"`
	RefB       string  `json:"refB"`
	State      string  `json:"state"` // overlap | touch | clearance
	GapMM      float64 `json:"gapMm"`
	XMM        float64 `json:"xMm"`
	YMM        float64 `json:"yMm"`
	Hits       int     `json:"hits"`
	PrimitiveA string  `json:"primitiveA"`
	PrimitiveB string  `json:"primitiveB"`
	IDA        string  `json:"idA"`
	IDB        string  `json:"idB"`
}

// OutlineDrillSpec configures component-outline ink to via-bore checks.
type OutlineDrillSpec struct {
	Basis string  `json:"basis"`
	GapMM float64 `json:"gapMm"`
	Hard  bool    `json:"hard"`
}

// OutlineDrillConflict reports one via drill too close to component outline ink.
type OutlineDrillConflict struct {
	Side      string  `json:"side"`
	Ref       string  `json:"ref"`
	Primitive string  `json:"primitive"`
	Via       string  `json:"via"`
	Net       string  `json:"net"`
	XMM       float64 `json:"xMm"`
	YMM       float64 `json:"yMm"`
	DrillMM   float64 `json:"drillMm"`
	GapMM     float64 `json:"gapMm"`
	LimitMM   float64 `json:"limitMm"`
	State     string  `json:"state"` // contact | clearance
}

// OutlineDrillReport summarizes via-bore to component-outline screening.
type OutlineDrillReport struct {
	Compared      int                    `json:"compared"`
	Unresolved    []string               `json:"unresolved,omitempty"`
	OutlineIssues []string               `json:"outlineIssues,omitempty"`
	Pairs         int                    `json:"pairs"`
	Contacts      int                    `json:"contacts"`
	Hard          bool                   `json:"hard"`
	Hits          []OutlineDrillConflict `json:"hits"`
	Scope         string                 `json:"scope"`
}

// SilkOutlineOptions configures AnalyzeSilkOutlinesFile.
type SilkOutlineOptions struct {
	PCB      string
	MarginMM float64
	WindowMM *[4]float64
	Drills   *OutlineDrillSpec
	Board    *Board
}

// SilkOutlineReport summarizes footprint silkscreen outline checks.
type SilkOutlineReport struct {
	PCB          string                `json:"pcb"`
	SourceSHA256 string                `json:"sourceSha256"`
	Components   int                   `json:"components"`
	Checked      int                   `json:"checked"`
	Skipped      []string              `json:"skipped,omitempty"`
	Issues       []string              `json:"issues,omitempty"`
	MarginMM     float64               `json:"marginMm"`
	Counts       map[string]int        `json:"counts"`
	Pairs        int                   `json:"pairs"`
	Contacts     int                   `json:"contacts"`
	Conflicts    []SilkOutlineConflict `json:"conflicts"`
	Drills       *OutlineDrillReport   `json:"drills,omitempty"`
	Code         int                   `json:"code"` // 0 clean | 2 overlap/touch/hard-drill | 3 clearance/issues
}

// SilkPoseTransform transforms a footprint-local point (mm) into PCB top-view
// mm coordinates. Bottom side (layerID == 2) flips Y before rotating CCW and
// translating by (xMil, yMil) * MilToMM, matching EasyEDA Pro's native format.
func SilkPoseTransform(pt Point, xMil, yMil, angleDeg float64, layerID int) (Point, error) {
	if (layerID != 1 && layerID != 2) || !finite(xMil) || !finite(yMil) || !finite(angleDeg) {
		return Point{}, fmt.Errorf("invalid placement pose (layer=%d)", layerID)
	}
	t := angleDeg * math.Pi / 180
	c, s := math.Cos(t), math.Sin(t)
	m := 1.0
	if layerID == 2 {
		m = -1.0
	}
	return Point{
		X: c*pt.X - s*m*pt.Y + xMil*MilToMM,
		Y: s*pt.X + c*m*pt.Y + yMil*MilToMM,
	}, nil
}

func jsonFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		if finite(n) {
			return n, true
		}
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case json.Number:
		f, err := n.Float64()
		if err == nil && finite(f) {
			return f, true
		}
	}
	return 0, false
}

func parseSilkPath(p []any, filled bool) ([]Point, bool, error) {
	if len(p) == 0 {
		return nil, false, fmt.Errorf("empty path")
	}
	if op, ok := p[0].(string); ok {
		switch op {
		case "CIRCLE":
			if len(p) != 4 {
				return nil, false, fmt.Errorf("invalid circle")
			}
			x, ok1 := jsonFloat(p[1])
			y, ok2 := jsonFloat(p[2])
			r, ok3 := jsonFloat(p[3])
			if !ok1 || !ok2 || !ok3 || r <= 0 {
				return nil, false, fmt.Errorf("invalid circle")
			}
			cx, cy, rm := x*MilToMM, y*MilToMM, r*MilToMM
			seg := int(math.Ceil(math.Sqrt(rm / 0.00002)))
			if seg < 64 {
				seg = 64
			}
			if seg > 256 {
				seg = 256
			}
			pts := make([]Point, seg)
			for i := 0; i < seg; i++ {
				a := 2 * math.Pi * float64(i) / float64(seg)
				pts[i] = Point{cx + rm*math.Cos(a), cy + rm*math.Sin(a)}
			}
			return pts, true, nil
		case "R":
			if len(p) != 6 && len(p) != 7 {
				return nil, false, fmt.Errorf("invalid rectangle")
			}
			x, ok1 := jsonFloat(p[1])
			y, ok2 := jsonFloat(p[2])
			w, ok3 := jsonFloat(p[3])
			h, ok4 := jsonFloat(p[4])
			ang, ok5 := jsonFloat(p[5])
			r := 0.0
			if len(p) == 7 {
				var ok6 bool
				r, ok6 = jsonFloat(p[6])
				if !ok6 {
					return nil, false, fmt.Errorf("invalid rectangle radius")
				}
			}
			if !ok1 || !ok2 || !ok3 || !ok4 || !ok5 || w <= 0 || h <= 0 || r < 0 || r > math.Min(w, h)/2 {
				return nil, false, fmt.Errorf("invalid rectangle")
			}
			xm, ym, wm, hm, rm := x*MilToMM, y*MilToMM, w*MilToMM, h*MilToMM, r*MilToMM
			var pts []Point
			if rm == 0 {
				pts = []Point{{xm, ym - hm}, {xm + wm, ym - hm}, {xm + wm, ym}, {xm, ym}}
			} else {
				corners := []struct {
					c          Point
					start, end float64
				}{
					{Point{xm + wm - rm, ym - hm + rm}, -math.Pi / 2, 0},
					{Point{xm + wm - rm, ym - rm}, 0, math.Pi / 2},
					{Point{xm + rm, ym - rm}, math.Pi / 2, math.Pi},
					{Point{xm + rm, ym - hm + rm}, math.Pi, 1.5 * math.Pi},
				}
				const steps = 12
				for _, cr := range corners {
					for i := 0; i <= steps; i++ {
						a := cr.start + (cr.end-cr.start)*float64(i)/steps
						pts = append(pts, Point{cr.c.X + rm*math.Cos(a), cr.c.Y + rm*math.Sin(a)})
					}
				}
			}
			if ang != 0 {
				ox, oy := xm+wm/2, ym-hm/2
				t := ang * math.Pi / 180
				cs, sn := math.Cos(t), math.Sin(t)
				for i, pt := range pts {
					dx, dy := pt.X-ox, pt.Y-oy
					pts[i] = Point{ox + cs*dx - sn*dy, oy + sn*dx + cs*dy}
				}
			}
			return pts, true, nil
		default:
			return nil, false, fmt.Errorf("unsupported path opcode %s", op)
		}
	}
	if len(p) < 2 {
		return nil, false, fmt.Errorf("path too short")
	}
	x0, ok1 := jsonFloat(p[0])
	y0, ok2 := jsonFloat(p[1])
	if !ok1 || !ok2 {
		return nil, false, fmt.Errorf("invalid path start")
	}
	pts := []Point{{x0 * MilToMM, y0 * MilToMM}}
	for i := 2; i < len(p); {
		angle := 0.0
		if cmd, isStr := p[i].(string); isStr {
			switch cmd {
			case "L":
				i++
			case "ARC":
				if i+1 >= len(p) {
					return nil, false, fmt.Errorf("truncated ARC")
				}
				var okA bool
				angle, okA = jsonFloat(p[i+1])
				if !okA {
					return nil, false, fmt.Errorf("invalid ARC angle")
				}
				i += 2
			default:
				return nil, false, fmt.Errorf("unsupported path opcode %s", cmd)
			}
		}
		if i+1 >= len(p) {
			return nil, false, fmt.Errorf("truncated path coordinate")
		}
		xn, okX := jsonFloat(p[i])
		yn, okY := jsonFloat(p[i+1])
		if !okX || !okY {
			return nil, false, fmt.Errorf("invalid path coordinate")
		}
		q := Point{xn * MilToMM, yn * MilToMM}
		if angle != 0 {
			sampled := ArcSamplePoints(pts[len(pts)-1], q, angle, 2)
			pts = append(pts, sampled[1:]...)
		} else {
			pts = append(pts, q)
		}
		i += 2
	}
	if len(pts) < 2 {
		return nil, false, fmt.Errorf("invalid geometry")
	}
	closed := filled || (len(pts) >= 3 && Dist(pts[0], pts[len(pts)-1]) <= 1e-7)
	if filled {
		if len(pts) < 3 {
			return nil, false, fmt.Errorf("invalid filled polygon")
		}
		pts = cleanRing(pts)
		if len(pts) < 3 {
			return nil, false, fmt.Errorf("degenerate filled polygon")
		}
	} else if closed {
		pts = cleanRing(pts)
	}
	return pts, closed, nil
}

// ParseSilkPrimitive decodes a native EasyEDA footprint silkscreen record
// (LINE, ARC, POLY, or SOLID single-contour FILL) in footprint-local mm.
func ParseSilkPrimitive(kind string, obj map[string]any) (pts []Point, closed, filled bool, halfW float64, err error) {
	switch kind {
	case "FILL":
		style, _ := obj["fillStyle"].(string)
		if style != "" && style != "SOLID" {
			return nil, false, false, 0, fmt.Errorf("composite/hatched fill")
		}
		rawPath, ok := obj["path"].([]any)
		if !ok || len(rawPath) == 0 {
			return nil, false, false, 0, fmt.Errorf("missing fill path")
		}
		if _, nested := rawPath[0].([]any); nested {
			if len(rawPath) != 1 {
				return nil, false, false, 0, fmt.Errorf("composite/hatched fill")
			}
			rawPath = rawPath[0].([]any)
		}
		pts, closed, err = parseSilkPath(rawPath, true)
		return pts, closed, true, 0, err
	case "POLY":
		rawPath, ok := obj["path"].([]any)
		if !ok {
			return nil, false, false, 0, fmt.Errorf("missing poly path")
		}
		w, okW := jsonFloat(obj["width"])
		if !okW || w <= 0 {
			return nil, false, false, 0, fmt.Errorf("missing stroke width")
		}
		pts, closed, err = parseSilkPath(rawPath, false)
		return pts, closed, false, (w * MilToMM) / 2, err
	case "LINE", "ARC":
		sx, ok1 := jsonFloat(obj["startX"])
		sy, ok2 := jsonFloat(obj["startY"])
		ex, ok3 := jsonFloat(obj["endX"])
		ey, ok4 := jsonFloat(obj["endY"])
		w, okW := jsonFloat(obj["width"])
		if !ok1 || !ok2 || !ok3 || !ok4 || !okW || w <= 0 {
			return nil, false, false, 0, fmt.Errorf("missing line/arc geometry or width")
		}
		var path []any
		if kind == "ARC" {
			ang, okA := jsonFloat(obj["angle"])
			if !okA {
				return nil, false, false, 0, fmt.Errorf("missing arc angle")
			}
			path = []any{sx, sy, "ARC", ang, ex, ey}
		} else {
			path = []any{sx, sy, "L", ex, ey}
		}
		pts, closed, err = parseSilkPath(path, false)
		return pts, closed, false, (w * MilToMM) / 2, err
	default:
		return nil, false, false, 0, fmt.Errorf("unsupported silk %s", kind)
	}
}

func shapeSegs(s SilkOutlineShape) [][2]Point {
	if len(s.Points) == 0 {
		return nil
	}
	if len(s.Points) == 1 {
		return [][2]Point{{s.Points[0], s.Points[0]}}
	}
	n := len(s.Points) - 1
	if s.Closed {
		n = len(s.Points)
	}
	segs := make([][2]Point, n)
	for i := 0; i < n; i++ {
		segs[i] = [2]Point{s.Points[i], s.Points[(i+1)%len(s.Points)]}
	}
	return segs
}

func closestPtsSegSeg(a, b, c, d Point) (float64, Point, Point) {
	if segmentsIntersect(a, b, c, d) {
		p := intersectApprox(a, b, c, d)
		return 0, p, p
	}
	bestD := math.Inf(1)
	var bestP, bestQ Point
	check := func(p, x, y Point, swap bool) {
		dx, dy := y.X-x.X, y.Y-x.Y
		l2 := dx*dx + dy*dy
		t := 0.0
		if l2 > 0 {
			t = ((p.X-x.X)*dx + (p.Y-x.Y)*dy) / l2
			if t < 0 {
				t = 0
			} else if t > 1 {
				t = 1
			}
		}
		q := Point{x.X + t*dx, x.Y + t*dy}
		dist := Dist(p, q)
		if dist < bestD {
			bestD = dist
			if swap {
				bestP, bestQ = q, p
			} else {
				bestP, bestQ = p, q
			}
		}
	}
	check(a, c, d, false)
	check(b, c, d, false)
	check(c, a, b, true)
	check(d, a, b, true)
	return bestD, bestP, bestQ
}

func intersectApprox(a, b, c, d Point) Point {
	r, s := sub(b, a), sub(d, c)
	det := cross(r, s)
	if math.Abs(det) > 1e-12 {
		t := cross(sub(c, a), s) / det
		return addScaled(a, r, t)
	}
	return Point{(math.Max(math.Min(a.X, b.X), math.Min(c.X, d.X)) + math.Min(math.Max(a.X, b.X), math.Max(c.X, d.X))) / 2,
		(math.Max(math.Min(a.Y, b.Y), math.Min(c.Y, d.Y)) + math.Min(math.Max(a.Y, b.Y), math.Max(c.Y, d.Y))) / 2}
}

func shapeBBox(s SilkOutlineShape) (minX, minY, maxX, maxY float64) {
	minX, maxX = s.Points[0].X, s.Points[0].X
	minY, maxY = s.Points[0].Y, s.Points[0].Y
	for _, p := range s.Points[1:] {
		if p.X < minX {
			minX = p.X
		}
		if p.X > maxX {
			maxX = p.X
		}
		if p.Y < minY {
			minY = p.Y
		}
		if p.Y > maxY {
			maxY = p.Y
		}
	}
	return
}

func silkPairDistance(a, b SilkOutlineShape) (float64, Point, Point) {
	if a.Filled && len(a.Points) >= 3 {
		for _, p := range b.Points {
			if PointInPolygon(p, a.Points) {
				return 0, p, p
			}
		}
	}
	if b.Filled && len(b.Points) >= 3 {
		for _, p := range a.Points {
			if PointInPolygon(p, b.Points) {
				return 0, p, p
			}
		}
	}
	sa, sb := shapeSegs(a), shapeSegs(b)
	best := math.Inf(1)
	var bp, bq Point
	for _, e1 := range sa {
		for _, e2 := range sb {
			d, p, q := closestPtsSegSeg(e1[0], e1[1], e2[0], e2[1])
			if d < best {
				best, bp, bq = d, p, q
				if best == 0 {
					return 0, bp, bq
				}
			}
		}
	}
	return best, bp, bq
}

// CheckSilkOutlineConflicts compares silkscreen outlines belonging to distinct
// components on each side (T / B), returning deduplicated worst-case pairs.
func CheckSilkOutlineConflicts(shapes []SilkOutlineShape, marginMM float64) ([]SilkOutlineConflict, error) {
	if !finite(marginMM) || marginMM < 0 {
		return nil, fmt.Errorf("expected nonnegative marginMm, got %v", marginMM)
	}
	type pairKey struct {
		side, a, b string
	}
	type entry struct {
		conflict SilkOutlineConflict
		rawGap   float64
		i, j     int
	}
	best := map[pairKey]entry{}

	for _, side := range []string{"T", "B"} {
		var ids []int
		for i, s := range shapes {
			if s.Side == side && len(s.Points) > 0 {
				ids = append(ids, i)
			}
		}
		sort.Slice(ids, func(x, y int) bool {
			a, b := shapes[ids[x]], shapes[ids[y]]
			if a.Ref != b.Ref {
				return a.Ref < b.Ref
			}
			if a.CompID != b.CompID {
				return a.CompID < b.CompID
			}
			return a.PrimID < b.PrimID
		})
		type bbox struct{ x0, y0, x1, y1 float64 }
		boxes := make([]bbox, len(ids))
		for k, idx := range ids {
			x0, y0, x1, y1 := shapeBBox(shapes[idx])
			boxes[k] = bbox{x0, y0, x1, y1}
		}
		for n := 0; n < len(ids); n++ {
			i := ids[n]
			a := shapes[i]
			ba := boxes[n]
			for m := n + 1; m < len(ids); m++ {
				j := ids[m]
				b := shapes[j]
				if a.CompID == b.CompID {
					continue
				}
				bb := boxes[m]
				pad := a.HalfWidthMM + b.HalfWidthMM + marginMM + silkEps
				if ba.x1+pad < bb.x0 || bb.x1+pad < ba.x0 || ba.y1+pad < bb.y0 || bb.y1+pad < ba.y0 {
					continue
				}
				d, p, q := silkPairDistance(a, b)
				gap := d - a.HalfWidthMM - b.HalfWidthMM
				if gap > silkEps && gap >= marginMM-1e-9 {
					continue
				}
				state := "clearance"
				if gap < -silkEps || (a.HalfWidthMM == 0 && b.HalfWidthMM == 0 && d == 0) {
					state = "overlap"
				} else if gap <= silkEps {
					state = "touch"
				}
				key := pairKey{side, a.CompID, b.CompID}
				prev, exists := best[key]
				hits := 1
				if exists {
					hits = prev.conflict.Hits + 1
					if prev.rawGap < gap || (prev.rawGap == gap && (prev.conflict.State <= state)) {
						prev.conflict.Hits = hits
						best[key] = prev
						continue
					}
				}
				ratio := 0.5
				if d >= silkEps {
					ratio = (d + a.HalfWidthMM - b.HalfWidthMM) / (2 * d)
					if ratio < 0 {
						ratio = 0
					} else if ratio > 1 {
						ratio = 1
					}
				}
				mx := round6(p.X + (q.X-p.X)*ratio)
				my := round6(p.Y + (q.Y-p.Y)*ratio)
				gapOut := gap
				if gapOut < 0 {
					gapOut = 0
				}
				best[key] = entry{
					conflict: SilkOutlineConflict{
						Side: side, RefA: a.Ref, RefB: b.Ref, State: state,
						GapMM: round6(gapOut), XMM: mx, YMM: my, Hits: hits,
						PrimitiveA: a.PrimID, PrimitiveB: b.PrimID,
						IDA: a.CompID, IDB: b.CompID,
					},
					rawGap: gap, i: i, j: j,
				}
			}
		}
	}
	out := make([]SilkOutlineConflict, 0, len(best))
	for _, e := range best {
		out = append(out, e.conflict)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Side != out[j].Side {
			return out[i].Side < out[j].Side
		}
		if out[i].RefA != out[j].RefA {
			return out[i].RefA < out[j].RefA
		}
		return out[i].RefB < out[j].RefB
	})
	return out, nil
}

// CheckSilkOutlineDrills checks normal through-via drill bores against
// component outline ink edges (both T and B sides, ignoring tenting).
func CheckSilkOutlineDrills(shapes []SilkOutlineShape, vias []Via, spec OutlineDrillSpec, outlineIssues []string) (OutlineDrillReport, error) {
	if strings.TrimSpace(spec.Basis) == "" || !finite(spec.GapMM) || spec.GapMM < 0 {
		return OutlineDrillReport{}, fmt.Errorf("outline drills require non-empty basis and nonnegative gapMm")
	}
	type dKey struct {
		side, compID, viaID string
	}
	records := map[dKey]OutlineDrillConflict{}
	var unresolved []string
	seen := map[string]bool{}
	compared := 0
	for _, v := range vias {
		if seen[v.ID] {
			return OutlineDrillReport{}, fmt.Errorf("duplicate drill id %s", v.ID)
		}
		seen[v.ID] = true
		mode := v.Mode
		if mode == "" {
			mode = "NORMAL"
		}
		if mode != "NORMAL" || !finite(v.DrillMM) || v.DrillMM <= 0 {
			unresolved = append(unresolved, v.ID)
			continue
		}
		compared++
		for _, s := range shapes {
			if len(s.Points) == 0 {
				continue
			}
			d, _, _ := silkPairDistance(s, SilkOutlineShape{Points: []Point{v.Center}})
			gap := d - v.DrillMM/2 - s.HalfWidthMM
			if gap > silkEps && gap >= spec.GapMM-1e-9 {
				continue
			}
			key := dKey{s.Side, s.CompID, v.ID}
			if prev, ok := records[key]; ok && prev.GapMM <= gap {
				continue
			}
			state := "clearance"
			if gap <= silkEps {
				state = "contact"
			}
			records[key] = OutlineDrillConflict{
				Side: s.Side, Ref: s.Ref, Primitive: s.PrimID, Via: v.ID, Net: v.Net,
				XMM: round6(v.Center.X), YMM: round6(v.Center.Y), DrillMM: round6(v.DrillMM),
				GapMM: round6(gap), LimitMM: spec.GapMM, State: state,
			}
		}
	}
	hits := make([]OutlineDrillConflict, 0, len(records))
	contacts := 0
	for _, r := range records {
		if r.State == "contact" {
			contacts++
		}
		hits = append(hits, r)
	}
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].Side != hits[j].Side {
			return hits[i].Side < hits[j].Side
		}
		if hits[i].Ref != hits[j].Ref {
			return hits[i].Ref < hits[j].Ref
		}
		return hits[i].Via < hits[j].Via
	})
	return OutlineDrillReport{
		Compared: compared, Unresolved: unresolved, OutlineIssues: outlineIssues,
		Pairs: len(hits), Contacts: contacts, Hard: spec.Hard, Hits: hits,
		Scope: "Normal via bore to component outline ink. Includes tented vias. No text, pad drills, slots, tooling or actual mask check.",
	}, nil
}

func readSilkArchive(path string) ([]byte, string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, "", err
	}
	sum := sha256.Sum256(raw)
	digest := hex.EncodeToString(sum[:])
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		// Treat as plain .epru or .epcb2 text.
		return raw, digest, nil
	}
	var match *zip.File
	for _, f := range zr.File {
		if strings.HasSuffix(strings.ToLower(f.Name), ".epru") {
			if match != nil {
				return nil, "", fmt.Errorf("expected one project .epru in archive")
			}
			match = f
		}
	}
	if match == nil {
		return nil, "", fmt.Errorf("expected one project .epru in archive")
	}
	if match.UncompressedSize64 > maxSilkArchive {
		return nil, "", fmt.Errorf("project .epru exceeds 100 MiB limit")
	}
	rc, err := match.Open()
	if err != nil {
		return nil, "", err
	}
	defer rc.Close()
	data, err := io.ReadAll(io.LimitReader(rc, maxSilkArchive+1))
	if err != nil {
		return nil, "", err
	}
	if len(data) > maxSilkArchive {
		return nil, "", fmt.Errorf("project .epru exceeds 100 MiB limit")
	}
	return data, digest, nil
}

// RenderSilkOutlinesSVG renders a side-by-side top-view SVG of T/B silkscreen
// outlines with conflicting ink in red and conflict markers in cyan.
func RenderSilkOutlinesSVG(shapes []SilkOutlineShape, conflicts []SilkOutlineConflict, window *[4]float64) string {
	if len(shapes) == 0 {
		return ""
	}
	bad := map[string]bool{}
	for _, c := range conflicts {
		bad[c.Side+"|"+c.IDA+"|"+c.PrimitiveA] = true
		bad[c.Side+"|"+c.IDB+"|"+c.PrimitiveB] = true
	}
	var x0, y0, x1, y1 float64
	if window != nil {
		x0, y0, x1, y1 = window[0], window[1], window[2], window[3]
	} else {
		first := true
		for _, s := range shapes {
			for _, p := range s.Points {
				if first {
					x0, x1, y0, y1 = p.X, p.X, p.Y, p.Y
					first = false
					continue
				}
				if p.X < x0 {
					x0 = p.X
				}
				if p.X > x1 {
					x1 = p.X
				}
				if p.Y < y0 {
					y0 = p.Y
				}
				if p.Y > y1 {
					y1 = p.Y
				}
			}
		}
	}
	w, h := x1-x0+4, y1-y0+4
	var sb strings.Builder
	fmt.Fprintf(&sb, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %.4f %.4f" width="1800">`, 2*w, h+3)
	sb.WriteString(`<rect width="100%" height="100%" fill="#101921"/>`)
	for idx, side := range []string{"T", "B"} {
		fmt.Fprintf(&sb, `<text x="%.4f" y="2" font-size="1.3" fill="#fff">%s / TOP VIEW / mm</text>`, float64(idx)*w+1, side)
		fmt.Fprintf(&sb, `<g transform="translate(%.4f,%.4f) scale(1,-1)">`, float64(idx)*w+2-x0, 5+y1)
		for _, s := range shapes {
			if s.Side != side || len(s.Points) == 0 {
				continue
			}
			var pts strings.Builder
			for k, p := range s.Points {
				if k > 0 {
					pts.WriteByte(' ')
				}
				fmt.Fprintf(&pts, "%.5f,%.5f", p.X, p.Y)
			}
			if s.Closed && !s.Filled && len(s.Points) > 1 {
				fmt.Fprintf(&pts, " %.5f,%.5f", s.Points[0].X, s.Points[0].Y)
			}
			color := "#facc55"
			if bad[s.Side+"|"+s.CompID+"|"+s.PrimID] {
				color = "#ff5a55"
			}
			label := html.EscapeString(s.Ref + " / " + s.PrimID)
			if s.Filled {
				fmt.Fprintf(&sb, `<polygon points="%s" fill="%s"><title>%s</title></polygon>`, pts.String(), color, label)
			} else {
				fmt.Fprintf(&sb, `<polyline points="%s" fill="none" stroke="%s" stroke-width="%.5f" stroke-linecap="round" stroke-linejoin="round"><title>%s</title></polyline>`, pts.String(), color, 2*s.HalfWidthMM, label)
			}
		}
		for _, c := range conflicts {
			if c.Side != side {
				continue
			}
			label := html.EscapeString(fmt.Sprintf("%s / %s %s %g mm", c.RefA, c.RefB, c.State, c.GapMM))
			fmt.Fprintf(&sb, `<circle cx="%.5f" cy="%.5f" r="0.29" stroke="#67e2ff" fill="none" stroke-width="0.045"><title>%s</title></circle>`, c.XMM, c.YMM, label)
		}
		sb.WriteString(`</g>`)
	}
	sb.WriteString(`</svg>`)
	return sb.String()
}

// AnalyzeSilkOutlinesFile parses an EasyEDA Pro .epro2/.epru/.epcb2 archive,
// checks component silkscreen outline collisions (ignoring text/designators),
// optionally checks via-bore clearances, and returns the report and SVG.
func AnalyzeSilkOutlinesFile(path string, opts SilkOutlineOptions) (SilkOutlineReport, string, error) {
	if !finite(opts.MarginMM) || opts.MarginMM < 0 {
		return SilkOutlineReport{}, "", fmt.Errorf("expected nonnegative marginMm")
	}
	if opts.WindowMM != nil {
		w := *opts.WindowMM
		if !finite(w[0]) || !finite(w[1]) || !finite(w[2]) || !finite(w[3]) || !(w[0] < w[2] && w[1] < w[3]) {
			return SilkOutlineReport{}, "", fmt.Errorf("invalid window bounds")
		}
	}
	data, digest, err := readSilkArchive(path)
	if err != nil {
		return SilkOutlineReport{}, "", err
	}
	type rawRec struct {
		kind string
		id   string
		body map[string]any
	}
	libs := map[string][]rawRec{}
	boards := map[string][]rawRec{}
	curDoc := ""
	curUUID := ""
	text := strings.TrimPrefix(string(data), "\xef\xbb\xbf")
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		hRaw, bodyRaw, ok := strings.Cut(line, "||")
		if !ok {
			return SilkOutlineReport{}, "", fmt.Errorf("unsupported EasyEDA source row")
		}
		var hdr map[string]any
		if err := json.Unmarshal([]byte(hRaw), &hdr); err != nil {
			return SilkOutlineReport{}, "", fmt.Errorf("invalid source header: %w", err)
		}
		kind, _ := hdr["type"].(string)
		id, _ := hdr["id"].(string)
		bodyStr := strings.TrimRight(bodyRaw, "|\r")
		if kind == "DOCHEAD" {
			var head map[string]any
			if err := json.Unmarshal([]byte(bodyStr), &head); err != nil {
				return SilkOutlineReport{}, "", fmt.Errorf("invalid DOCHEAD: %w", err)
			}
			curDoc, _ = head["docType"].(string)
			curUUID, _ = head["uuid"].(string)
			if curDoc == "FOOTPRINT" {
				if _, dup := libs[curUUID]; dup {
					return SilkOutlineReport{}, "", fmt.Errorf("duplicate footprint id %s", curUUID)
				}
				libs[curUUID] = []rawRec{}
			} else if curDoc == "PCB" {
				if _, dup := boards[curUUID]; dup {
					return SilkOutlineReport{}, "", fmt.Errorf("duplicate PCB id %s", curUUID)
				}
				boards[curUUID] = []rawRec{}
			}
			continue
		}
		if curDoc == "PCB" && kind != "COMPONENT" && kind != "ATTR" {
			continue
		}
		if curDoc == "FOOTPRINT" {
			switch kind {
			case "ATTR", "STRING", "TEXT", "LAYER", "LAYER_PHYS", "ACTIVE_LAYER", "NET", "CANVAS", "META":
				continue
			}
		} else if curDoc != "PCB" {
			continue
		}
		if bodyStr == "" {
			continue
		}
		var obj map[string]any
		if err := json.Unmarshal([]byte(bodyStr), &obj); err != nil {
			return SilkOutlineReport{}, "", fmt.Errorf("invalid %s body: %w", kind, err)
		}
		if curDoc == "FOOTPRINT" {
			lid, _ := jsonFloat(obj["layerId"])
			if int(lid) != 3 && int(lid) != 4 {
				continue
			}
			libs[curUUID] = append(libs[curUUID], rawRec{kind: kind, id: id, body: obj})
		} else {
			boards[curUUID] = append(boards[curUUID], rawRec{kind: kind, id: id, body: obj})
		}
	}
	pcbID := opts.PCB
	if pcbID == "" && opts.Board != nil && opts.Board.UUID != "" {
		if _, ok := boards[opts.Board.UUID]; ok {
			pcbID = opts.Board.UUID
		}
	}
	if pcbID == "" && len(boards) == 1 {
		for k := range boards {
			pcbID = k
		}
	}
	pcbRows, ok := boards[pcbID]
	if !ok {
		return SilkOutlineReport{}, "", fmt.Errorf("PCB %q not found in archive", pcbID)
	}
	comps := map[string]map[string]any{}
	attrs := map[string]map[string]string{}
	for _, r := range pcbRows {
		switch r.kind {
		case "ATTR":
			k, _ := r.body["key"].(string)
			if k == "Designator" || k == "Footprint" {
				pid, _ := r.body["parentId"].(string)
				val, _ := r.body["value"].(string)
				if attrs[pid] == nil {
					attrs[pid] = map[string]string{}
				}
				attrs[pid][k] = val
			}
		case "COMPONENT":
			if _, dup := comps[r.id]; dup {
				return SilkOutlineReport{}, "", fmt.Errorf("duplicate component %s", r.id)
			}
			comps[r.id] = r.body
		}
	}
	if len(comps) == 0 {
		return SilkOutlineReport{}, "", fmt.Errorf("no components on selected PCB")
	}

	type localPrim struct {
		layerID int
		primID  string
		pts     []Point
		closed  bool
		filled  bool
		halfW   float64
	}
	localCache := map[string][]localPrim{}
	var shapes []SilkOutlineShape
	var issues []string
	var skipped []string
	checkedSet := map[string]bool{}
	compIDs := make([]string, 0, len(comps))
	for cid := range comps {
		compIDs = append(compIDs, cid)
	}
	sort.Strings(compIDs)
	for _, cid := range compIDs {
		v := comps[cid]
		ref := attrs[cid]["Designator"]
		if ref == "" {
			ref = cid
		}
		fp := attrs[cid]["Footprint"]
		x, okX := jsonFloat(v["x"])
		y, okY := jsonFloat(v["y"])
		lid, okL := jsonFloat(v["layerId"])
		ang := 0.0
		if v["angle"] != nil {
			ang, _ = jsonFloat(v["angle"])
		}
		if !okX || !okY || !okL {
			issues = append(issues, ref+": missing placement coordinates")
			continue
		}
		if opts.WindowMM != nil {
			w := *opts.WindowMM
			xm, ym := x*MilToMM, y*MilToMM
			if !(w[0] <= xm && xm <= w[2] && w[1] <= ym && ym <= w[3]) {
				skipped = append(skipped, ref)
				continue
			}
		}
		if fpPrimitives, exists := v["footprintPrimitives"]; exists && fpPrimitives == false {
			issues = append(issues, ref+": no usable footprint silk")
			continue
		}
		recs, ok := libs[fp]
		if !ok || len(recs) == 0 {
			issues = append(issues, ref+": no usable footprint silk")
			continue
		}
		if _, cached := localCache[fp]; !cached {
			var parsed []localPrim
			for _, rec := range recs {
				pts, closed, filled, hw, perr := ParseSilkPrimitive(rec.kind, rec.body)
				if perr != nil {
					issues = append(issues, fmt.Sprintf("%s/%s: %v", fp, rec.id, perr))
					continue
				}
				fl, _ := jsonFloat(rec.body["layerId"])
				parsed = append(parsed, localPrim{
					layerID: int(fl), primID: rec.id,
					pts: pts, closed: closed, filled: filled, halfW: hw,
				})
			}
			localCache[fp] = parsed
		}
		layerID := int(lid)
		for _, lp := range localCache[fp] {
			sideLayer := lp.layerID
			if layerID == 2 {
				sideLayer = 7 - lp.layerID
			}
			side := "T"
			if sideLayer == 4 {
				side = "B"
			}
			txPts := make([]Point, len(lp.pts))
			poseErr := false
			for idx, pt := range lp.pts {
				tp, terr := SilkPoseTransform(pt, x, y, ang, layerID)
				if terr != nil {
					issues = append(issues, fmt.Sprintf("%s: %v", ref, terr))
					poseErr = true
					break
				}
				txPts[idx] = tp
			}
			if poseErr {
				continue
			}
			checkedSet[cid] = true
			shapes = append(shapes, SilkOutlineShape{
				Side: side, CompID: cid, Ref: ref, PrimID: lp.primID,
				Points: txPts, Closed: lp.closed, Filled: lp.filled, HalfWidthMM: lp.halfW,
			})
		}
	}
	if len(shapes) == 0 {
		issues = append(issues, "No footprint ink in scope")
	}
	conflicts, err := CheckSilkOutlineConflicts(shapes, opts.MarginMM)
	if err != nil {
		return SilkOutlineReport{}, "", err
	}
	counts := map[string]int{}
	for _, c := range conflicts {
		counts[c.State]++
	}
	contacts := counts["overlap"] + counts["touch"]
	code := 0
	if contacts > 0 {
		code = 2
	} else if len(conflicts) > 0 || len(issues) > 0 {
		code = 3
	}
	rep := SilkOutlineReport{
		PCB: pcbID, SourceSHA256: digest, Components: len(comps), Checked: len(checkedSet),
		Skipped: skipped, Issues: issues, MarginMM: opts.MarginMM, Counts: counts,
		Pairs: len(conflicts), Contacts: contacts, Conflicts: conflicts, Code: code,
	}
	if opts.Drills != nil {
		if opts.Board == nil || opts.WindowMM != nil {
			return SilkOutlineReport{}, "", fmt.Errorf("drill check requires full bound board snapshot without window")
		}
		dr, derr := CheckSilkOutlineDrills(shapes, opts.Board.Vias, *opts.Drills, issues)
		if derr != nil {
			return SilkOutlineReport{}, "", derr
		}
		rep.Drills = &dr
		if dr.Pairs > 0 || len(dr.Unresolved) > 0 || len(dr.OutlineIssues) > 0 {
			if contacts > 0 || dr.Hard {
				rep.Code = 2
			} else if rep.Code == 0 {
				rep.Code = 3
			}
		}
	}
	svg := RenderSilkOutlinesSVG(shapes, conflicts, opts.WindowMM)
	return rep, svg, nil
}
