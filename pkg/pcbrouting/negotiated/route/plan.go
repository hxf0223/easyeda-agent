package route

import (
	"math"

	"github.com/zhoushoujianwork/easyeda-agent/pkg/pcbrouting/negotiated/geom"
)

// Line is one straight track piece on a layer index.
type Line struct {
	Layer          int
	X1, Y1, X2, Y2 float64
}

// PlanNet is the copper to add for one net.
type PlanNet struct {
	Net         string       `json:"net"`
	Width       float64      `json:"width"`
	ViaDiameter float64      `json:"viaDiameter,omitempty"`
	ViaDrill    float64      `json:"viaDrill,omitempty"`
	Lines       []Line       `json:"lines"`
	Vias        [][2]float64 `json:"vias"`
	Failed      bool         `json:"failed"`
	Join        bool         `json:"join,omitempty"`
	Pads        []string     `json:"pads,omitempty"` // for a join net: the pads this plan hooks up
}

type pt3 struct {
	x, y float64
	l    int
}

func emit(pts []pt3, out *[]Line) {
	var q []pt3
	for _, p := range pts {
		if n := len(q); n > 0 && math.Abs(q[n-1].x-p.x) < 1e-6 && math.Abs(q[n-1].y-p.y) < 1e-6 {
			continue
		}
		q = append(q, p)
	}
	for i := 1; i < len(q)-1; {
		a, b, c := q[i-1], q[i], q[i+1]
		cross := (b.x-a.x)*(c.y-b.y) - (b.y-a.y)*(c.x-b.x)
		dot := (b.x-a.x)*(c.x-b.x) + (b.y-a.y)*(c.y-b.y)
		if math.Abs(cross) < 1e-6 && dot > 0 {
			q = append(q[:i], q[i+1:]...)
		} else {
			i++
		}
	}
	for i := 0; i+1 < len(q); i++ {
		*out = append(*out, Line{q[i].l, q[i].x, q[i].y, q[i+1].x, q[i+1].y})
	}
}

// cellLegal reports whether p's track map permits net nid at the grid cell nearest e.
func cellLegal(p *Problem, nid int16, e pt3) bool {
	i := int(math.Round((e.x - p.X0) / p.Rules.Grid))
	j := int(math.Round((e.y - p.Y0) / p.Rules.Grid))
	if i < 0 || i >= p.NX || j < 0 || j >= p.NY {
		return false
	}
	o := p.St[e.l][j*p.NX+i]
	return o == 0 || o == nid
}

func isCollinearSameDir(a, b, c pt3) bool {
	ux, uy := b.x-a.x, b.y-a.y
	vx, vy := c.x-b.x, c.y-b.y
	if math.Hypot(ux, uy) < 1e-6 || math.Hypot(vx, vy) < 1e-6 {
		return false
	}
	cross := ux*vy - uy*vx
	dot := ux*vx + uy*vy
	return math.Abs(cross) < 1e-5 && dot > 0
}

// octilinearPadJoin connects from -> to (one pad center, one grid cell inside pd.Rect)
// using a 0°/45°/90° elbow contained in pd.Rect whenever legal, preferring the elbow
// whose final segment continues collinearly into next (so emit merges them cleanly).
func octilinearPadJoin(p *Problem, nid int16, pd *PadCells, from, to pt3, next *pt3, preferDiagFirst bool) []pt3 {
	dx := to.x - from.x
	dy := to.y - from.y
	adx, ady := math.Abs(dx), math.Abs(dy)
	if adx < 1e-6 || ady < 1e-6 || math.Abs(adx-ady) < 1e-6 {
		return []pt3{from, to}
	}
	m := math.Min(adx, ady)
	sx, sy := 1.0, 1.0
	if dx < 0 {
		sx = -1
	}
	if dy < 0 {
		sy = -1
	}
	var orthoFirst pt3
	if adx > ady {
		orthoFirst = pt3{to.x - sx*m, from.y, from.l}
	} else {
		orthoFirst = pt3{from.x, to.y - sy*m, from.l}
	}
	diagFirst := pt3{from.x + sx*m, from.y + sy*m, from.l}

	cands := [2]pt3{orthoFirst, diagFirst}
	if preferDiagFirst {
		cands = [2]pt3{diagFirst, orthoFirst}
	}
	if next != nil && next.l == from.l {
		if isCollinearSameDir(cands[1], to, *next) && !isCollinearSameDir(cands[0], to, *next) {
			cands[0], cands[1] = cands[1], cands[0]
		}
	}
	for _, e := range cands {
		if pd.Rect.Contains(geom.Pt{X: e.x, Y: e.y}) && cellLegal(p, nid, e) {
			return []pt3{from, e, to}
		}
	}
	return []pt3{from, to}
}

// ToPlan converts grid paths into track segments and vias, joining path ends to pad centres.
func ToPlan(p *Problem, outs []NetOut) []PlanNet {
	plans := make([]PlanNet, len(outs))
	for i, o := range outs {
		in := p.Nets[i]
		nid := int16(i + 1)
		pn := PlanNet{Net: o.Name, Width: p.Rules.Width, Failed: o.Failed, Lines: []Line{}, Vias: [][2]float64{}}
		if in.Join {
			pn.Join = true
			for _, pd := range in.Pads {
				if pd.Rect.X1 >= pd.Rect.X0 {
					pn.Pads = append(pn.Pads, pd.Key)
				}
			}
		}
		seenVia := map[int32]bool{}
		for _, v := range o.Vias {
			if seenVia[v] { // two branches of one net may change layer at the same spot
				continue
			}
			seenVia[v] = true
			x, y := p.XY(v)
			pn.Vias = append(pn.Vias, [2]float64{x, y})
		}
		padAt := func(x, y float64, l int) *PadCells {
			for k := range in.Pads {
				pd := &in.Pads[k]
				if pd.Virtual {
					continue
				}
				if pd.Radius > 0 && math.Hypot(x-pd.X, y-pd.Y) > pd.Radius+1e-6 {
					continue
				}
				if x >= pd.Rect.X0-1e-6 && x <= pd.Rect.X1+1e-6 && y >= pd.Rect.Y0-1e-6 && y <= pd.Rect.Y1+1e-6 {
					return pd
				}
			}
			return nil
		}
		for _, path := range o.Paths {
			var pts []pt3
			for _, st := range path {
				x, y := p.XY(st.C)
				pts = append(pts, pt3{x, y, int(st.L)})
			}
			if len(pts) == 0 {
				continue
			}
			if pd := padAt(pts[0].x, pts[0].y, pts[0].l); pd != nil {
				var next *pt3
				if len(pts) > 1 {
					next = &pts[1]
				}
				join := octilinearPadJoin(p, nid, pd, pt3{pd.X, pd.Y, pts[0].l}, pts[0], next, false)
				// join ends with pts[0], so prepend join[:len(join)-1].
				pts = append(join[:len(join)-1], pts...)
			}
			if e := pts[len(pts)-1]; true {
				if pd := padAt(e.x, e.y, e.l); pd != nil {
					var prev *pt3
					if len(pts) > 1 {
						prev = &pts[len(pts)-2]
					}
					join := octilinearPadJoin(p, nid, pd, pt3{pd.X, pd.Y, e.l}, e, prev, false)
					// Reverse join so it runs from e -> [elbow] -> padCenter; skip duplicate e.
					for k := len(join) - 2; k >= 0; k-- {
						pts = append(pts, join[k])
					}
				}
			}
			cur := []pt3{pts[0]}
			for k := 1; k < len(pts); k++ {
				if pts[k].l != pts[k-1].l {
					emit(cur, &pn.Lines)
					cur = []pt3{pts[k]}
				} else {
					cur = append(cur, pts[k])
				}
			}
			emit(cur, &pn.Lines)
		}
		for _, f := range in.Fan {
			pn.Vias = append(pn.Vias, f.Via)
			for k := 0; k+1 < len(f.Pts); k++ {
				pn.Lines = append(pn.Lines, Line{f.Layer, f.Pts[k][0], f.Pts[k][1], f.Pts[k+1][0], f.Pts[k+1][1]})
			}
		}
		plans[i] = pn
	}
	return plans
}

// Trapped reports, for every pad of the problem's nets, how much free area and how many
// via sites it can reach when only fixed copper is in the way. A pad with no via site and
// a small reachable area cannot be routed whatever the solver does.
type Trapped struct {
	Net, Pad       string
	Cells          int
	ViaSites       int
	X0, Y0, X1, Y1 float64
}

func Diagnose(p *Problem, maxCells int) []Trapped {
	N := p.NX * p.NY
	var out []Trapped
	seen := make([]int32, NL*N)
	var stamp int32
	for i, in := range p.Nets {
		nid := int16(i + 1)
		for _, pd := range in.Pads {
			stamp++
			var q []int32
			for k, c := range pd.Cells {
				for l := 0; l < NL; l++ {
					if pd.Masks[k]>>l&1 == 1 && seen[l*N+int(c)] != stamp {
						seen[l*N+int(c)] = stamp
						q = append(q, int32(l*N)+c)
					}
				}
			}
			t := Trapped{Net: in.Name, Pad: pd.Key, X0: math.Inf(1), Y0: math.Inf(1), X1: math.Inf(-1), Y1: math.Inf(-1)}
			for h := 0; h < len(q) && t.Cells <= maxCells; h++ {
				l, c := int(q[h])/N, q[h]%int32(N)
				t.Cells++
				x, y := p.XY(c)
				t.X0, t.X1, t.Y0, t.Y1 = math.Min(t.X0, x), math.Max(t.X1, x), math.Min(t.Y0, y), math.Max(t.Y1, y)
				cx, cy := int(c)%p.NX, int(c)/p.NX
				for _, d := range [4][2]int{{1, 0}, {-1, 0}, {0, 1}, {0, -1}} {
					a, b := cx+d[0], cy+d[1]
					if a < 0 || a >= p.NX || b < 0 || b >= p.NY {
						continue
					}
					c2 := b*p.NX + a
					if o := p.St[l][c2]; (o == 0 || o == nid) && seen[l*N+c2] != stamp {
						seen[l*N+c2] = stamp
						q = append(q, int32(l*N+c2))
					}
				}
				if o := p.Sv[c]; o == 0 || o == nid {
					t.ViaSites++
					for l2 := 0; l2 < NL; l2++ {
						if o2 := p.St[l2][c]; (o2 == 0 || o2 == nid) && seen[l2*N+int(c)] != stamp {
							seen[l2*N+int(c)] = stamp
							q = append(q, int32(l2*N)+c)
						}
					}
				}
			}
			if t.Cells <= maxCells {
				out = append(out, t)
			}
		}
	}
	return out
}
