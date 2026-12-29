package pcbhs

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// MaskModel describes per-pad solder mask opening expansions (mm, radial, >=0).
type MaskModel struct {
	Basis        string             `json:"basis"`
	SameMM       float64            `json:"sameMm"`
	ForeignMM    float64            `json:"foreignMm"`
	LeadMM       float64            `json:"leadMm"`
	ExpansionsMM map[string]float64 `json:"expansionsMm"`
}

// FanoutProofEnd captures tried closer coordinates and obstacle for one end.
type FanoutProofEnd struct {
	Pad      string     `json:"pad"`
	Obstacle string     `json:"obstacle"`
	TriedMM  [][2]float64 `json:"triedMm"`
}

// FanoutProof documents one unavoidable mid-route / outside-search via.
type FanoutProof struct {
	Net        string         `json:"net"`
	XYMM       [2]float64     `json:"xyMm"`
	State      string         `json:"state"`
	Reason     string         `json:"reason"`
	ReturnPath string         `json:"returnPath"`
	Reviewer   string         `json:"reviewer"`
	Conclusion string         `json:"conclusion"` // must be "NO_CLOSER_LEGAL"
	Source     FanoutProofEnd `json:"source"`
	Load       FanoutProofEnd `json:"load"`
	Evidence   string         `json:"evidence,omitempty"`
	SHA256     string         `json:"sha256,omitempty"`
}

// FanoutProofFile binds proofs to one exact board geometry SHA256.
type FanoutProofFile struct {
	GeometrySHA256 string        `json:"geometrySha256"`
	Vias           []FanoutProof `json:"vias"`
}

// FanoutConfig holds manufacturing clearance and search limits in mm.
type FanoutConfig struct {
	RingGapMM    float64          `json:"ringGapMm"`
	DrillGapMM   float64          `json:"drillGapMm"`
	CopperGapMM  float64          `json:"copperGapMm"`
	HoleCopperMM float64          `json:"holeCopperMm"`
	HoleHoleMM   float64          `json:"holeHoleMm"`
	StepMM       float64          `json:"stepMm"`
	SearchMM     float64          `json:"searchMm"`
	TrackViaMM   float64          `json:"trackViaMm,omitempty"`
	TrackHoleMM  float64          `json:"trackHoleMm,omitempty"`
	EdgeMM       float64          `json:"edgeMm,omitempty"`
	KeepoutsMM    [][]Point        `json:"keepoutsMm,omitempty"`
	PlaneNets     []string         `json:"planeNets,omitempty"`
	Nets          []string         `json:"nets,omitempty"`
	SkipPlaneNets bool             `json:"skipPlaneNets,omitempty"`
	Mask          *MaskModel       `json:"mask,omitempty"`
	Proofs        *FanoutProofFile `json:"proofs,omitempty"`
	ProofBaseDir  string           `json:"-"`
}

// Validate checks that required fanout dimensions are positive and consistent.
func (c FanoutConfig) Validate() error {
	req := []struct {
		name string
		val  float64
	}{
		{"ringGapMm", c.RingGapMM},
		{"drillGapMm", c.DrillGapMM},
		{"copperGapMm", c.CopperGapMM},
		{"holeCopperMm", c.HoleCopperMM},
		{"holeHoleMm", c.HoleHoleMM},
		{"stepMm", c.StepMM},
		{"searchMm", c.SearchMM},
	}
	for _, r := range req {
		if !finite(r.val) || r.val <= 0 {
			return fmt.Errorf("missing or invalid fanout parameter %s=%v", r.name, r.val)
		}
	}
	if c.SearchMM < c.RingGapMM || c.StepMM > c.SearchMM {
		return fmt.Errorf("invalid fanout searchMm=%v (ringGapMm=%v, stepMm=%v)", c.SearchMM, c.RingGapMM, c.StepMM)
	}
	if !finite(c.EdgeMM) || c.EdgeMM < 0 || !finite(c.TrackViaMM) || c.TrackViaMM < 0 || !finite(c.TrackHoleMM) || c.TrackHoleMM < 0 {
		return fmt.Errorf("invalid negative fanout margin")
	}
	if c.Mask != nil {
		if strings.TrimSpace(c.Mask.Basis) == "" {
			return fmt.Errorf("mask model requires non-empty basis")
		}
		if !finite(c.Mask.SameMM) || c.Mask.SameMM < 0 || !finite(c.Mask.ForeignMM) || c.Mask.ForeignMM < 0 || !finite(c.Mask.LeadMM) || c.Mask.LeadMM < 0 {
			return fmt.Errorf("invalid mask clearances")
		}
	}
	return nil
}

// FanoutCandidate represents one sampled near-pad via placement and launch path.
type FanoutCandidate struct {
	XY         Point   `json:"xy"`
	Points     []Point `json:"points"`
	RingGapMM  float64 `json:"ringGapMm"`
	DrillGapMM float64 `json:"drillGapMm"`
	LeadMM     float64 `json:"leadMm"`
	Kind       string  `json:"kind"` // mid | corner | radial | bend
}

// MaskConflict names a pad whose solder mask opening conflicts with a via.
type MaskConflict struct {
	Pad   string  `json:"pad"`
	GapMM float64 `json:"gapMm"`
	MinMM float64 `json:"minMm"`
}

// FanoutViaResult captures the gate decision for one transition via.
type FanoutViaResult struct {
	Via            string         `json:"via"`
	Net            string         `json:"net"`
	XYMM           [2]float64     `json:"xyMm"`
	Layers         []int          `json:"layers"`
	State          string         `json:"state"`
	Result         string         `json:"result"` // pass | block | review | documented
	Pad            string         `json:"pad,omitempty"`
	Ends           string         `json:"ends,omitempty"`
	RingGapMM      *float64       `json:"ringGapMm,omitempty"`
	DrillGapMM     *float64       `json:"drillGapMm,omitempty"`
	LeadMM         *float64       `json:"leadMm,omitempty"`
	NearerPad      string         `json:"nearerPad,omitempty"`
	CandidateMM    *[2]float64    `json:"candidateMm,omitempty"`
	CandidateGapMM *float64       `json:"candidateGapMm,omitempty"`
	ReductionMM    *float64       `json:"reductionMm,omitempty"`
	MaskConflicts  []MaskConflict `json:"maskConflicts,omitempty"`
}

// FanoutGateReport summarizes whole-board near-pad transition gating.
type FanoutGateReport struct {
	MaskEnvelopes  bool              `json:"maskEnvelopes"`
	GeometrySHA256 string            `json:"geometrySha256"`
	SkippedVias    int               `json:"skippedVias,omitempty"`
	Blocked        int               `json:"blocked"`
	Review         int               `json:"review"`
	ByReason       map[string]int    `json:"byReason"`
	Blocking       []string          `json:"blocking"`
	Vias           []FanoutViaResult `json:"vias"`
}

func maskExpansionFor(m *MaskModel, p Pad) (float64, error) {
	if m == nil {
		return 0, nil
	}
	v, ok := m.ExpansionsMM[p.Label()]
	if !ok {
		return 0, fmt.Errorf("mask expansion missing for pad %s", p.Label())
	}
	if !finite(v) || v < 0 {
		return 0, fmt.Errorf("invalid mask expansion %v for pad %s", v, p.Label())
	}
	return v, nil
}

func padRectDist(p Pad, pt Point) float64 {
	return PadDistanceToPoint(p, pt)
}

func sampleNearCandidates(p Pad, near, far, step, vr, hr float64, bends bool) []FanoutCandidate {
	shape := strings.ToUpper(strings.TrimSpace(p.Shape))
	isRect := shape == "RECT" || shape == "ROUNDRECT"
	hx, hy := p.WidthMM/2, p.HeightMM/2
	if shape == "CIRCLE" {
		r := math.Min(hx, hy)
		hx, hy = r, r
	}
	half := math.Abs(hx - hy)
	rad := p.RotationDeg * math.Pi / 180
	cs, sn := math.Cos(rad), math.Sin(rad)
	world := func(u, v float64) Point {
		return Point{p.Center.X + u*cs - v*sn, p.Center.Y + u*sn + v*cs}
	}
	steps := int(math.Ceil((far - near) / step))
	dirs := [][2]float64{
		{1, 0}, {0, 1}, {-1, 0}, {0, -1},
		{1, 1}, {-1, 1}, {-1, -1}, {1, -1},
	}
	var out []FanoutCandidate
	for _, d := range dirs {
		i, j := d[0], d[1]
		length := math.Hypot(i, j)
		var start, anchor Point
		var dx, dy float64
		var kind string
		var lu, lv float64
		if isRect {
			inset := math.Inf(1)
			if i != 0 {
				inset = math.Min(inset, hx)
			}
			if j != 0 {
				inset = math.Min(inset, hy)
			}
			start = world(i*(hx-inset), j*(hy-inset))
			anchor = world(i*hx, j*hy)
			dx = (i*cs - j*sn) / length
			dy = (i*sn + j*cs) / length
			if i*j != 0 {
				kind = "corner"
			} else {
				kind = "mid"
			}
		} else {
			start = p.Center
			anchor = p.Center
			dx, dy = i/length, j/length
			lu = math.Abs(dx*cs + dy*sn)
			lv = math.Abs(dy*cs - dx*sn)
			if hy > hx {
				lu, lv = lv, lu
			}
			kind = "radial"
		}
		var prev *Point
		for k := 0; k <= steps; k++ {
			offset := math.Min(far, near+float64(k)*step)
			travel := offset
			if !isRect {
				r := math.Min(hx, hy) + offset
				if lv > 0 && r*lu <= half*lv {
					travel = r / lv
				} else {
					travel = half*lu + math.Sqrt(math.Max(0, r*r-(half*lv)*(half*lv)))
				}
			}
			xy := Point{round6(anchor.X + dx*travel), round6(anchor.Y + dy*travel)}
			edge := padRectDist(p, xy)
			if edge < near-1e-9 || edge > far+1e-9 || edge <= vr+1e-9 {
				continue
			}
			if prev != nil && *prev == xy {
				continue
			}
			pc := xy
			prev = &pc
			out = append(out, FanoutCandidate{
				XY:         xy,
				Points:     []Point{Point{round6(start.X), round6(start.Y)}, xy},
				RingGapMM:  round6(edge - vr),
				DrillGapMM: round6(edge - hr),
				LeadMM:     round6(Dist(start, xy)),
				Kind:       kind,
			})
		}
	}
	if bends {
		bendSteps := int(math.Ceil((far - near) / step))
		if bendSteps > 512 {
			bendSteps = 512
		}
		for i := 0; i < 32; i++ {
			if i%4 == 0 {
				continue
			}
			ang := float64(i) * math.Pi / 16
			u, v := math.Cos(ang), math.Sin(ang)
			var anchor Point
			var dx, dy float64
			var ax, ay float64
			if isRect {
				ax = math.Copysign(hx, u)
				ay = math.Copysign(hy, v)
				anchor = world(ax, ay)
				dx = u*cs - v*sn
				dy = u*sn + v*cs
			} else {
				anchor = p.Center
				dx, dy = u, v
			}
			for k := 0; k <= bendSteps; k++ {
				offset := math.Min(far, near+float64(k)*step) + 0.000002
				travel := offset
				if !isRect {
					a := math.Abs(u*cs + v*sn)
					b := math.Abs(v*cs - u*sn)
					if hy > hx {
						a, b = b, a
					}
					r := math.Min(hx, hy) + offset
					if b > 0 && r*a <= half*b {
						travel = r / b
					} else {
						travel = half*a + math.Sqrt(math.Max(0, r*r-(half*b)*(half*b)))
					}
				}
				q := Point{round6(anchor.X + travel*dx), round6(anchor.Y + travel*dy)}
				edge := padRectDist(p, q)
				if edge < near-1e-9 || edge > far+1e-9 || edge <= vr+1e-9 {
					continue
				}
				du, dv := q.X-anchor.X, q.Y-anchor.Y
				diagLen := math.Min(math.Abs(du), math.Abs(dv))
				diag := Point{math.Copysign(diagLen, du), math.Copysign(diagLen, dv)}
				for _, first := range []bool{true, false} {
					var mid Point
					if first {
						mid = Point{round6(anchor.X + diag.X), round6(anchor.Y + diag.Y)}
					} else {
						mid = Point{round6(q.X - diag.X), round6(q.Y - diag.Y)}
					}
					if Dist(anchor, mid) < 0.01 || Dist(mid, q) < 0.01 {
						continue
					}
					origin := Point{round6(anchor.X), round6(anchor.Y)}
					if isRect {
						lx := (mid.X-anchor.X)*cs + (mid.Y-anchor.Y)*sn
						ly := -(mid.X-anchor.X)*sn + (mid.Y-anchor.Y)*cs
						if lx*ax <= 0 || ly*ay <= 0 {
							continue
						}
						inset := math.Min(hx, hy)
						ox, oy := math.Copysign(inset, ax), math.Copysign(inset, ay)
						origin = Point{round6(anchor.X - ox*cs + oy*sn), round6(anchor.Y - oy*cs - ox*sn)}
					}
					pts := []Point{origin, mid, q}
					out = append(out, FanoutCandidate{
						XY:         q,
						Points:     pts,
						RingGapMM:  round6(edge - vr),
						DrillGapMM: round6(edge - hr),
						LeadMM:     round6(Dist(pts[0], pts[1]) + Dist(pts[1], pts[2])),
						Kind:       "bend",
					})
				}
			}
		}
	}
	return out
}

func candidateBBox(pts []Point) (float64, float64, float64, float64) {
	minX, maxX := pts[0].X, pts[0].X
	minY, maxY := pts[0].Y, pts[0].Y
	for _, p := range pts[1:] {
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
	return minX, minY, maxX, maxY
}

func fanoutCandidateLegal(b *Board, pad Pad, cand FanoutCandidate, widthMM, drillMM, diamMM float64, cfg FanoutConfig, ignoreIDs map[string]bool) bool {
	vr, hr, hw := diamMM/2, drillMM/2, widthMM/2
	cMinX, cMinY, cMaxX, cMaxY := candidateBBox(cand.Points)
	// Board outline check.
	if b.Outline.Valid() {
		ring := b.Outline.Polygon()
		if !PointInPolygon(cand.XY, ring) || PolygonBoundaryDist(cand.XY, ring) < vr+cfg.EdgeMM-1e-9 {
			return false
		}
		for i := 0; i < len(cand.Points)-1; i++ {
			if !PointInPolygon(cand.Points[i], ring) || PointToPolygonDist(cand.Points[i], ring) > 1e-9 {
				return false
			}
			for j := range ring {
				if SegmentToSegmentDist(cand.Points[i], cand.Points[i+1], ring[j], ring[(j+1)%len(ring)]) < hw+cfg.EdgeMM-1e-9 {
					return false
				}
			}
		}
	}
	// Explicit keepout zones.
	for _, zone := range cfg.KeepoutsMM {
		if len(zone) < 3 {
			continue
		}
		if PointToPolygonDist(cand.XY, zone) <= vr {
			return false
		}
		for i := 0; i < len(cand.Points)-1; i++ {
			if PointInPolygon(cand.Points[i], zone) || PointInPolygon(cand.Points[i+1], zone) {
				return false
			}
			for j := range zone {
				if SegmentToSegmentDist(cand.Points[i], cand.Points[i+1], zone[j], zone[(j+1)%len(zone)]) <= hw {
					return false
				}
			}
		}
	}
	near := math.Max(vr+cfg.RingGapMM, hr+cfg.DrillGapMM)
	trackVia := math.Max(cfg.CopperGapMM, cfg.TrackViaMM)
	trackHole := math.Max(cfg.HoleCopperMM, cfg.TrackHoleMM)

	// Pads (same-net & foreign-net, both sides for through vias).
	for _, other := range b.Pads {
		if other.Ref == pad.Ref && other.Num == pad.Num {
			continue
		}
		same := other.Net != "" && other.Net == pad.Net
		viaNeed := near
		traceNeed := 0.0
		if !same {
			viaNeed = math.Max(viaNeed, math.Max(vr+cfg.CopperGapMM, hr+cfg.HoleCopperMM))
			if other.IsMultiLayer() || other.Layer == pad.Layer {
				traceNeed = hw + cfg.CopperGapMM
			}
		}
		if cfg.Mask != nil {
			exp, err := maskExpansionFor(cfg.Mask, other)
			if err != nil {
				return false
			}
			if same {
				viaNeed = math.Max(viaNeed, vr+cfg.Mask.SameMM+exp)
			} else {
				viaNeed = math.Max(viaNeed, vr+cfg.Mask.ForeignMM+exp)
				if other.IsMultiLayer() || other.Layer == pad.Layer {
					traceNeed = math.Max(traceNeed, hw+cfg.Mask.LeadMM+exp)
				}
			}
		}
		padR := math.Hypot(other.WidthMM, other.HeightMM) / 2
		maxReach := viaNeed + padR
		if other.Center.X < cand.XY.X-maxReach || other.Center.X > cand.XY.X+maxReach ||
			other.Center.Y < cand.XY.Y-maxReach || other.Center.Y > cand.XY.Y+maxReach {
			if traceNeed <= 0 {
				continue
			}
			tReach := traceNeed + padR
			if other.Center.X < cMinX-tReach || other.Center.X > cMaxX+tReach ||
				other.Center.Y < cMinY-tReach || other.Center.Y > cMaxY+tReach {
				continue
			}
		}
		if PadDistanceToPoint(other, cand.XY) < viaNeed-1e-9 {
			return false
		}
		if traceNeed > 0 && PadDistanceToPolyline(other, cand.Points) < traceNeed-1e-9 {
			return false
		}
	}
	// Existing vias.
	for _, v := range b.Vias {
		same := v.Net != "" && v.Net == pad.Net
		if same && ignoreIDs[v.ID] {
			continue
		}
		need := hr + v.DrillMM/2 + cfg.HoleHoleMM
		tNeed := 0.0
		if !same {
			need = math.Max(need, vr+v.DiamMM/2+cfg.CopperGapMM)
			need = math.Max(need, hr+v.DiamMM/2+cfg.HoleCopperMM)
			need = math.Max(need, vr+v.DrillMM/2+cfg.HoleCopperMM)
			tNeed = math.Max(hw+v.DiamMM/2+trackVia, hw+v.DrillMM/2+trackHole)
		}
		if math.Abs(v.Center.X-cand.XY.X) > need && (tNeed <= 0 || v.Center.X < cMinX-tNeed || v.Center.X > cMaxX+tNeed) {
			continue
		}
		if math.Abs(v.Center.Y-cand.XY.Y) > need && (tNeed <= 0 || v.Center.Y < cMinY-tNeed || v.Center.Y > cMaxY+tNeed) {
			continue
		}
		if tNeed > 0 && PolylineDistance([]Point{v.Center}, cand.Points) < tNeed-1e-9 {
			return false
		}
		if Dist(v.Center, cand.XY) < need-1e-9 {
			return false
		}
	}
	// Foreign tracks & arcs.
	checkSeg := func(id, net string, layer int, width float64, pts []Point) bool {
		if net != "" && net == pad.Net {
			if ignoreIDs[id] {
				return true
			}
			return true
		}
		r := width / 2
		vNeed := math.Max(vr+r+trackVia, hr+r+trackHole)
		tNeed := 0.0
		if layer == pad.Layer {
			tNeed = hw + r + cfg.CopperGapMM
		}
		sMinX, sMinY, sMaxX, sMaxY := candidateBBox(pts)
		nearVia := !(sMaxX < cand.XY.X-vNeed || sMinX > cand.XY.X+vNeed || sMaxY < cand.XY.Y-vNeed || sMinY > cand.XY.Y+vNeed)
		nearTrace := tNeed > 0 && !(sMaxX < cMinX-tNeed || sMinX > cMaxX+tNeed || sMaxY < cMinY-tNeed || sMinY > cMaxY+tNeed)
		if !nearVia && !nearTrace {
			return true
		}
		if nearVia && PolylineDistance([]Point{cand.XY}, pts) < vNeed-1e-9 {
			return false
		}
		if nearTrace && PolylineDistance(cand.Points, pts) < tNeed-1e-9 {
			return false
		}
		return true
	}
	for _, t := range b.Tracks {
		if !b.HasCopperLayer(t.Layer) {
			continue
		}
		if !checkSeg(t.ID, t.Net, t.Layer, t.WidthMM, []Point{t.Start, t.End}) {
			return false
		}
	}
	for _, a := range b.Arcs {
		if !b.HasCopperLayer(a.Layer) {
			continue
		}
		if !checkSeg(a.ID, a.Net, a.Layer, a.WidthMM, ArcSamplePoints(a.Start, a.End, a.AngleDeg, 3)) {
			return false
		}
	}
	return true
}

// ProposeNearFanout searches for legal off-land via positions closest to padRef,
// ordered by (ringGapMm, pointCount, cornerLast, leadMm).
func ProposeNearFanout(b *Board, padRef string, widthMM, drillMM, diamMM float64, cfg FanoutConfig, bends bool, ignoreIDs map[string]bool) ([]FanoutCandidate, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if !finite(widthMM) || widthMM <= 0 || !finite(drillMM) || !finite(diamMM) || drillMM <= 0 || drillMM >= diamMM {
		return nil, fmt.Errorf("require positive width and 0 < drill < diameter")
	}
	pad, err := b.FindPad(padRef)
	if err != nil {
		return nil, err
	}
	if pad.Net == "" || pad.IsMultiLayer() || pad.HasHole {
		return nil, fmt.Errorf("pad %s must be a named surface-mount pad without a hole", padRef)
	}
	if ok, reason := PadSupported(pad); !ok {
		return nil, fmt.Errorf("unsupported pad %s: %s", padRef, reason)
	}
	if !b.HasCopperLayer(pad.Layer) {
		return nil, fmt.Errorf("pad %s layer %d is not an active copper layer", padRef, pad.Layer)
	}
	vr, hr := diamMM/2, drillMM/2
	near := math.Max(vr+cfg.RingGapMM, hr+cfg.DrillGapMM)
	if cfg.Mask != nil {
		exp, err := maskExpansionFor(cfg.Mask, pad)
		if err != nil {
			return nil, err
		}
		near = math.Max(near, vr+cfg.Mask.SameMM+exp)
	}
	far := vr + cfg.SearchMM
	if near > far+1e-9 {
		return nil, nil
	}
	raw := sampleNearCandidates(pad, near, far, cfg.StepMM, vr, hr, bends)
	var out []FanoutCandidate
	for _, c := range raw {
		if fanoutCandidateLegal(b, pad, c, widthMM, drillMM, diamMM, cfg, ignoreIDs) {
			out = append(out, c)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		a, c := out[i], out[j]
		if a.RingGapMM != c.RingGapMM {
			return a.RingGapMM < c.RingGapMM
		}
		if len(a.Points) != len(c.Points) {
			return len(a.Points) < len(c.Points)
		}
		if (a.Kind == "corner") != (c.Kind == "corner") {
			return a.Kind != "corner"
		}
		if a.LeadMM != c.LeadMM {
			return a.LeadMM < c.LeadMM
		}
		if a.XY.X != c.XY.X {
			return a.XY.X < c.XY.X
		}
		return a.XY.Y < c.XY.Y
	})
	return out, nil
}

// FanoutGeometrySHA256 computes a deterministic hash over board geometry and
// fanout configuration so exception proofs invalidate on any board change.
func FanoutGeometrySHA256(b *Board, cfg FanoutConfig) string {
	type normCfg struct {
		RingGapMM    float64     `json:"ringGapMm"`
		DrillGapMM   float64     `json:"drillGapMm"`
		CopperGapMM  float64     `json:"copperGapMm"`
		HoleCopperMM float64     `json:"holeCopperMm"`
		HoleHoleMM   float64     `json:"holeHoleMm"`
		StepMM       float64     `json:"stepMm"`
		SearchMM     float64     `json:"searchMm"`
		TrackViaMM   float64     `json:"trackViaMm"`
		TrackHoleMM  float64     `json:"trackHoleMm"`
		EdgeMM       float64     `json:"edgeMm"`
		KeepoutsMM   [][]Point   `json:"keepoutsMm,omitempty"`
		PlaneNets    []string    `json:"planeNets,omitempty"`
		Mask         *MaskModel  `json:"mask,omitempty"`
	}
	plane := append([]string(nil), cfg.PlaneNets...)
	sort.Strings(plane)
	payload := struct {
		UUID    string       `json:"uuid"`
		Layers  []Layer      `json:"layers"`
		Outline *Outline     `json:"outline,omitempty"`
		Pads    []Pad        `json:"pads,omitempty"`
		Tracks  []Track      `json:"tracks,omitempty"`
		Arcs    []Arc        `json:"arcs,omitempty"`
		Vias    []Via        `json:"vias,omitempty"`
		Areas   []CopperArea `json:"copperAreas,omitempty"`
		Cfg     normCfg      `json:"cfg"`
	}{
		UUID: b.UUID, Layers: b.Layers, Outline: b.Outline,
		Pads: b.Pads, Tracks: b.Tracks, Arcs: b.Arcs, Vias: b.Vias, Areas: b.CopperAreas,
		Cfg: normCfg{
			RingGapMM: cfg.RingGapMM, DrillGapMM: cfg.DrillGapMM, CopperGapMM: cfg.CopperGapMM,
			HoleCopperMM: cfg.HoleCopperMM, HoleHoleMM: cfg.HoleHoleMM, StepMM: cfg.StepMM,
			SearchMM: cfg.SearchMM, TrackViaMM: cfg.TrackViaMM, TrackHoleMM: cfg.TrackHoleMM,
			EdgeMM: cfg.EdgeMM, KeepoutsMM: cfg.KeepoutsMM, PlaneNets: plane, Mask: cfg.Mask,
		},
	}
	raw, _ := json.Marshal(payload)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func verifyFanoutProof(b *Board, cfg FanoutConfig, token string, row FanoutViaResult) bool {
	if cfg.Proofs == nil || cfg.Proofs.GeometrySHA256 != token {
		return false
	}
	var match *FanoutProof
	for i := range cfg.Proofs.Vias {
		item := &cfg.Proofs.Vias[i]
		if item.Net == row.Net && item.State == row.State &&
			Dist(Point{item.XYMM[0], item.XYMM[1]}, Point{row.XYMM[0], row.XYMM[1]}) <= 1e-4 {
			if match != nil {
				return false // ambiguous
			}
			match = item
		}
	}
	if match == nil || match.Conclusion != "NO_CLOSER_LEGAL" ||
		strings.TrimSpace(match.Reason) == "" ||
		strings.TrimSpace(match.ReturnPath) == "" ||
		strings.TrimSpace(match.Reviewer) == "" {
		return false
	}
	tested := map[string]bool{}
	for _, end := range []FanoutProofEnd{match.Source, match.Load} {
		if end.Pad == "" || strings.TrimSpace(end.Obstacle) == "" || len(end.TriedMM) == 0 {
			return false
		}
		if tested[end.Pad] {
			return false
		}
		pad, err := b.FindPad(end.Pad)
		if err != nil || pad.Net != row.Net {
			return false
		}
		tested[end.Pad] = true
		currDist := Dist(Point{row.XYMM[0], row.XYMM[1]}, pad.Center)
		closer := false
		for _, xy := range end.TriedMM {
			if !finite(xy[0]) || !finite(xy[1]) {
				return false
			}
			if Dist(Point{xy[0], xy[1]}, pad.Center) < currDist-1e-4 {
				closer = true
			}
		}
		if !closer {
			return false
		}
	}
	if row.Pad != "" && !tested[row.Pad] {
		return false
	}
	if match.Evidence != "" {
		evPath := match.Evidence
		if cfg.ProofBaseDir != "" && !filepath.IsAbs(evPath) {
			evPath = filepath.Join(cfg.ProofBaseDir, evPath)
		}
		data, err := os.ReadFile(evPath)
		if err != nil || len(data) == 0 {
			return false
		}
		sum := sha256.Sum256(data)
		if hex.EncodeToString(sum[:]) != match.SHA256 {
			return false
		}
	}
	return true
}

// AssessFanoutGate audits every via on the board for nearest-land compliance.
func AssessFanoutGate(b *Board, cfg FanoutConfig) (FanoutGateReport, error) {
	if err := cfg.Validate(); err != nil {
		return FanoutGateReport{}, err
	}
	token := FanoutGeometrySHA256(b, cfg)
	planeNets := map[string]bool{"GND": true, "AGND": true, "DGND": true, "VSS": true}
	for _, n := range cfg.PlaneNets {
		if n != "" {
			planeNets[n] = true
		}
	}
	for _, area := range b.CopperAreas {
		if area.Net != "" {
			planeNets[area.Net] = true
		}
	}

	netFilter := map[string]bool{}
	for _, n := range cfg.Nets {
		if n = strings.TrimSpace(n); n != "" {
			netFilter[n] = true
		}
	}

	rep := FanoutGateReport{
		MaskEnvelopes:  cfg.Mask != nil,
		GeometrySHA256: token,
		ByReason:       map[string]int{},
		Blocking:       []string{},
		Vias:           []FanoutViaResult{},
	}

	for _, v := range b.Vias {
		if len(netFilter) > 0 && !netFilter[v.Net] {
			rep.SkippedVias++
			continue
		}
		if cfg.SkipPlaneNets && planeNets[v.Net] {
			rep.SkippedVias++
			continue
		}
		vr, hr := v.DiamMM/2, v.DrillMM/2
		// Determine which copper layers touch this via (endpoints or mid-trace).
		layerSet := map[int]bool{}
		var touchingIDs = map[string]bool{v.ID: true}
		var widths []float64
		for _, t := range b.Tracks {
			if t.Net != v.Net || !b.HasCopperLayer(t.Layer) {
				continue
			}
			if PointToSegmentDist(v.Center, t.Start, t.End) <= vr+t.WidthMM/2+1e-5 {
				layerSet[t.Layer] = true
				widths = append(widths, t.WidthMM)
				if Dist(v.Center, t.Start) <= vr+1e-4 || Dist(v.Center, t.End) <= vr+1e-4 {
					touchingIDs[t.ID] = true
				}
			}
		}
		for _, a := range b.Arcs {
			if a.Net != v.Net || !b.HasCopperLayer(a.Layer) {
				continue
			}
			pts := ArcSamplePoints(a.Start, a.End, a.AngleDeg, 3)
			if PolylineDistance([]Point{v.Center}, pts) <= vr+a.WidthMM/2+1e-5 {
				layerSet[a.Layer] = true
				widths = append(widths, a.WidthMM)
				if Dist(v.Center, a.Start) <= vr+1e-4 || Dist(v.Center, a.End) <= vr+1e-4 {
					touchingIDs[a.ID] = true
				}
			}
		}
		var layers []int
		for lid := range layerSet {
			layers = append(layers, b.LayerRank(lid))
		}
		sort.Ints(layers)

		row := FanoutViaResult{
			Via:    v.ID,
			Net:    v.Net,
			XYMM:   [2]float64{round6(v.Center.X), round6(v.Center.Y)},
			Layers: layers,
			Result: "block",
		}

		// Mask conflicts on all pads.
		if cfg.Mask != nil {
			for _, p := range b.Pads {
				exp, err := maskExpansionFor(cfg.Mask, p)
				if err != nil {
					continue
				}
				same := p.Net != "" && p.Net == v.Net
				minGap := cfg.Mask.ForeignMM
				if same {
					minGap = cfg.Mask.SameMM
				}
				gap := PadDistanceToPoint(p, v.Center) - vr - exp
				if gap < minGap-1e-6 {
					row.MaskConflicts = append(row.MaskConflicts, MaskConflict{
						Pad: p.Label(), GapMM: round6(gap), MinMM: minGap,
					})
				}
			}
		}

		// Edge / keepout check.
		outsideEdge := false
		if b.Outline.Valid() {
			ring := b.Outline.Polygon()
			if !PointInPolygon(v.Center, ring) || PolygonBoundaryDist(v.Center, ring) < vr+cfg.EdgeMM-1e-9 {
				outsideEdge = true
			}
		}
		inKeepout := false
		for _, z := range cfg.KeepoutsMM {
			if len(z) >= 3 && PointToPolygonDist(v.Center, z) <= vr {
				inKeepout = true
				break
			}
		}

		// Nearest same-net SMD pad & contact check.
		var padContact bool
		var nearPad *Pad
		bestRingGap := math.Inf(1)
		var endLabels []string
		for i := range b.Pads {
			p := &b.Pads[i]
			if p.Net == "" || p.Net != v.Net {
				continue
			}
			endLabels = append(endLabels, p.Label())
			d := PadDistanceToPoint(*p, v.Center)
			if d <= vr+1e-6 {
				padContact = true
			}
			if !p.IsMultiLayer() && !p.HasHole && d-vr < bestRingGap {
				bestRingGap = d - vr
				nearPad = p
			}
		}
		sort.Strings(endLabels)
		uniqEnds := make([]string, 0, len(endLabels))
		for _, lbl := range endLabels {
			if len(uniqEnds) == 0 || uniqEnds[len(uniqEnds)-1] != lbl {
				uniqEnds = append(uniqEnds, lbl)
			}
		}
		if len(uniqEnds) > 16 {
			row.Ends = strings.Join(uniqEnds[:12], " ") + fmt.Sprintf(" ... (+%d more)", len(uniqEnds)-12)
		} else {
			row.Ends = strings.Join(uniqEnds, " ")
		}

		floor := math.Max(cfg.RingGapMM, cfg.DrillGapMM-(v.DiamMM-v.DrillMM)/2)
		if nearPad != nil {
			row.Pad = nearPad.Label()
			rg := round6(bestRingGap)
			dg := round6(PadDistanceToPoint(*nearPad, v.Center) - hr)
			lm := round6(Dist(nearPad.Center, v.Center))
			row.RingGapMM = &rg
			row.DrillGapMM = &dg
			row.LeadMM = &lm
		}

		width := 0.15
		if len(widths) > 0 {
			width = widths[0]
		}

		// Check if any nearer legal candidate exists near the nearest same-net SMD pad.
		var nearer *FanoutCandidate
		if nearPad != nil && bestRingGap > floor+1e-5 && bestRingGap <= cfg.SearchMM+1e-5 {
			cands, err := ProposeNearFanout(b, nearPad.Label(), width, v.DrillMM, v.DiamMM, cfg, true, touchingIDs)
			if err == nil && len(cands) > 0 && cands[0].RingGapMM+1e-5 < bestRingGap {
				c := cands[0]
				nearer = &c
			}
		}

		switch {
		case len(row.MaskConflicts) > 0:
			row.State = "mask_gap"
		case outsideEdge || inKeepout:
			row.State = "edge_or_keepout"
		case padContact:
			row.State = "pad_contact"
		case nearer != nil:
			row.State = "closer_sample"
			row.NearerPad = nearPad.Label()
			cm := [2]float64{nearer.XY.X, nearer.XY.Y}
			cg := nearer.RingGapMM
			red := round6(bestRingGap - nearer.RingGapMM)
			row.CandidateMM = &cm
			row.CandidateGapMM = &cg
			row.ReductionMM = &red
		case nearPad != nil && bestRingGap < floor-1e-5:
			row.State = "insufficient_gap"
		case nearPad != nil && bestRingGap <= floor+1e-5 && (v.Mode == "" || v.Mode == "NORMAL"):
			row.State = "nearest_limit"
			row.Result = "pass"
		case nearPad == nil:
			if len(layers) > 1 && !planeNets[v.Net] {
				row.State = "mid_route"
			} else if planeNets[v.Net] {
				row.State = "plane_or_unresolved"
				row.Result = "review"
			} else {
				row.State = "unresolved_transition"
			}
		case bestRingGap > cfg.SearchMM+1e-5:
			row.State = "outside_search"
		default:
			row.State = "nearest_sample"
			row.Result = "pass"
		}

		if (row.State == "mid_route" || row.State == "outside_search" || row.State == "no_local_option" || row.State == "unresolved_transition") &&
			verifyFanoutProof(b, cfg, token, row) {
			row.Result = "documented"
		}
		if row.Result == "block" {
			rep.ByReason[row.State]++
		}
		if row.Result == "review" || row.Result == "documented" {
			rep.Review++
		}
		rep.Vias = append(rep.Vias, row)
	}

	reasons := make([]string, 0, len(rep.ByReason))
	for r := range rep.ByReason {
		reasons = append(reasons, r)
	}
	sort.Strings(reasons)
	for _, r := range reasons {
		rep.Blocked += rep.ByReason[r]
		rep.Blocking = append(rep.Blocking, fmt.Sprintf("transition via %s: %d", r, rep.ByReason[r]))
	}
	return rep, nil
}
