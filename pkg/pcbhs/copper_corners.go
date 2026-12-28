package pcbhs

import (
	"fmt"
	"math"
)

// CopperCornerFinding reports one right/acute protruding copper tip or inward
// re-entrant notch on a copper polygon ring.
type CopperCornerFinding struct {
	Stage      string  `json:"stage"`
	Layer      int     `json:"layer"`
	Net        string  `json:"net"`
	AreaID     string  `json:"areaId,omitempty"`
	Ring       int     `json:"ring"` // 0=exterior, >=1=interior hole
	Vertex     int     `json:"vertex"`
	Kind       string  `json:"kind"` // tip | notch
	XMM        float64 `json:"xMm"`
	YMM        float64 `json:"yMm"`
	OpeningDeg float64 `json:"openingDeg"`
	CopperDeg  float64 `json:"copperDeg"`
	InMM       float64 `json:"inMm"`
	OutMM      float64 `json:"outMm"`
}

// CopperCornerReport summarizes copper polygon corner inspection.
type CopperCornerReport struct {
	AreasChecked int                   `json:"areasChecked"`
	ToleranceDeg float64               `json:"toleranceDeg"`
	Tips         int                   `json:"tips"`
	Notches      int                   `json:"notches"`
	Blocking     int                   `json:"blocking"`
	Findings     []CopperCornerFinding `json:"findings"`
	Unsupported  []UnsupportedItem     `json:"unsupported,omitempty"`
	Scope        string                `json:"scope"`
}

// CheckCopperCorners inspects exterior and interior rings of all polygonal
// copper areas for right or acute corners (copper-side angle <= 90° or >= 270°).
// No short-edge length filtering is applied.
func CheckCopperCorners(b *Board, toleranceDeg float64) (CopperCornerReport, error) {
	if !finite(toleranceDeg) || toleranceDeg < 0 || toleranceDeg >= 45 {
		return CopperCornerReport{}, fmt.Errorf("invalid angular tolerance %v (expected [0, 45))", toleranceDeg)
	}
	rep := CopperCornerReport{
		ToleranceDeg: toleranceDeg,
		Findings:     []CopperCornerFinding{},
		Scope:        "Polygonal copper areas (exterior + interior holes) in mm without short-edge length filters. Arc-edged regions are listed in unsupported and require native tangent or CAM review.",
	}
	for _, area := range b.CopperAreas {
		if area.HasArcEdge {
			rep.Unsupported = append(rep.Unsupported, UnsupportedItem{
				Kind:   "copper-area",
				ID:     area.ID,
				Reason: "contains ARC edges; verify native tangent corners or CAM",
			})
			continue
		}
		if len(area.Exterior) < 3 {
			rep.Unsupported = append(rep.Unsupported, UnsupportedItem{
				Kind:   "copper-area",
				ID:     area.ID,
				Reason: "empty or degenerate exterior ring",
			})
			continue
		}
		rep.AreasChecked++
		rings := make([][]Point, 0, 1+len(area.Holes))
		rings = append(rings, area.Exterior)
		rings = append(rings, area.Holes...)
		for ringIdx, raw := range rings {
			pts := cleanRing(raw)
			if len(pts) < 3 {
				if ringIdx > 0 {
					rep.Unsupported = append(rep.Unsupported, UnsupportedItem{
						Kind:   "copper-hole",
						ID:     fmt.Sprintf("%s#hole%d", area.ID, ringIdx),
						Reason: "degenerate interior ring",
					})
				}
				continue
			}
			sign := 1.0
			if PolygonSignedArea(pts) < 0 {
				sign = -1.0
			}
			if ringIdx > 0 {
				sign = -sign
			}
			for i := range pts {
				prev := pts[(i-1+len(pts))%len(pts)]
				curr := pts[i]
				next := pts[(i+1)%len(pts)]
				u := sub(curr, prev)
				v := sub(next, curr)
				turn := sign * (math.Atan2(cross(u, v), dot(u, v)) * 180 / math.Pi)
				if math.Abs(turn) < 90-toleranceDeg {
					continue
				}
				kind := "tip"
				if turn < 0 {
					kind = "notch"
					rep.Notches++
				} else {
					rep.Tips++
				}
				rep.Findings = append(rep.Findings, CopperCornerFinding{
					Stage:      area.Stage,
					Layer:      b.LayerRank(area.Layer),
					Net:        area.Net,
					AreaID:     area.ID,
					Ring:       ringIdx,
					Vertex:     i,
					Kind:       kind,
					XMM:        round6(curr.X),
					YMM:        round6(curr.Y),
					OpeningDeg: round6(180 - math.Abs(turn)),
					CopperDeg:  round6(180 - turn),
					InMM:       round6(Dist(prev, curr)),
					OutMM:      round6(Dist(curr, next)),
				})
			}
		}
	}
	rep.Blocking = len(rep.Findings)
	return rep, nil
}

func cleanRing(raw []Point) []Point {
	pts := make([]Point, 0, len(raw))
	for _, p := range raw {
		if len(pts) == 0 || pts[len(pts)-1] != p {
			pts = append(pts, p)
		}
	}
	for len(pts) > 1 && pts[0] == pts[len(pts)-1] {
		pts = pts[:len(pts)-1]
	}
	return pts
}
