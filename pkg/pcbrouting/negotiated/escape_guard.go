package negotiated

import (
	"math"

	"github.com/zhoushoujianwork/easyeda-agent/pkg/pcbrouting/negotiated/board"
	"github.com/zhoushoujianwork/easyeda-agent/pkg/pcbrouting/negotiated/geom"
)

const (
	escapeGuardMinCompPads  = 4    // minimum same-component same-layer SMD pads for fine-pitch classification
	escapeGuardMaxPitchMil  = 32.0 // ~0.8 mm pitch threshold (covers 0.5 mm QFN/TSSOP/LQFP)
	escapeGuardTouchTolMil  = 0.5  // copper contact tolerance to treat a pad as already routed
)

// ReserveUnroutedFinePitchEscapes generates short, layer-local keepout blocks
// directly outside unrouted fine-pitch SMD pads so earlier routing batches do
// not cut straight across the escape exits of pads routed in later batches.
//
// Each keepout is trimmed against other same-layer pads so it never blocks a
// neighbouring pad's copper clearance zone; trimmed guards shorter than
// trackWidth are skipped.
func ReserveUnroutedFinePitchEscapes(b *board.Board, activeNets map[string]bool, guardMil, trackWidth, clr float64) []board.Block {
	if b == nil || guardMil <= 0 || trackWidth <= 0 {
		return nil
	}
	planeNets := map[string]bool{}
	for _, p := range b.Planes {
		if p.Net != "" {
			planeNets[p.Net] = true
		}
	}
	for _, n := range b.InnerPlaneNets {
		planeNets[n] = true
	}
	padCounts := map[string]int{}
	for _, p := range b.Pads {
		if p.Net != "" {
			padCounts[p.Net]++
		}
	}
	type compLayerKey struct {
		comp   string
		layers uint8
	}
	groups := map[compLayerKey][]int{}
	for i, p := range b.Pads {
		// Only single-layer SMD pads (top=bit 0 or bottom=bit 1).
		if p.Comp == "" || (p.Layers != 1 && p.Layers != 2) {
			continue
		}
		k := compLayerKey{comp: p.Comp, layers: p.Layers}
		groups[k] = append(groups[k], i)
	}

	isPadConnected := func(p board.Pad) bool {
		layer := 0
		if p.Layers == 2 {
			layer = 1
		}
		for _, sg := range b.Segs {
			if sg.Net != p.Net || sg.Layer != layer {
				continue
			}
			if geom.SegRect(geom.Pt{X: sg.X1, Y: sg.Y1}, geom.Pt{X: sg.X2, Y: sg.Y2}, p.Rect) <= sg.W/2+escapeGuardTouchTolMil {
				return true
			}
		}
		for _, v := range b.Vias {
			if v.Net != p.Net {
				continue
			}
			if geom.PtRect(geom.Pt{X: v.X, Y: v.Y}, p.Rect) <= v.D/2+escapeGuardTouchTolMil {
				return true
			}
		}
		return false
	}

	safeGap := trackWidth + math.Max(0, clr)
	var out []board.Block
	for k, idxs := range groups {
		if len(idxs) < escapeGuardMinCompPads {
			continue
		}
		var cx, cy float64
		for _, i := range idxs {
			cx += b.Pads[i].X
			cy += b.Pads[i].Y
		}
		cx /= float64(len(idxs))
		cy /= float64(len(idxs))

		for _, i := range idxs {
			p := b.Pads[i]
			if p.Net == "" || activeNets[p.Net] || planeNets[p.Net] || padCounts[p.Net] < 2 {
				continue
			}
			// Check nearest same-component same-layer neighbour pitch.
			nearest := math.Inf(1)
			for _, j := range idxs {
				if i == j {
					continue
				}
				d := math.Hypot(b.Pads[j].X-p.X, b.Pads[j].Y-p.Y)
				if d < nearest {
					nearest = d
				}
			}
			if nearest > escapeGuardMaxPitchMil {
				continue
			}
			if isPadConnected(p) {
				continue
			}

			w := p.Rect.X1 - p.Rect.X0
			h := p.Rect.Y1 - p.Rect.Y0
			if w <= 0 || h <= 0 {
				continue
			}
			// Determine outward cardinal direction (dx, dy).
			var dx, dy float64
			offX, offY := p.X-cx, p.Y-cy
			if math.Abs(w-h) > 1.0 {
				if w > h {
					if offX >= 0 {
						dx = 1
					} else {
						dx = -1
					}
				} else {
					if offY >= 0 {
						dy = 1
					} else {
						dy = -1
					}
				}
			} else {
				if math.Abs(offX) >= math.Abs(offY) {
					if offX >= 0 {
						dx = 1
					} else {
						dx = -1
					}
				} else {
					if offY >= 0 {
						dy = 1
					} else {
						dy = -1
					}
				}
			}

			minor := math.Min(w, h)
			halfW := math.Min(minor, trackWidth) / 2
			length := guardMil
			makeRect := func(l float64) geom.Rect {
				switch {
				case dx > 0:
					return geom.Rect{X0: p.Rect.X1, Y0: p.Y - halfW, X1: p.Rect.X1 + l, Y1: p.Y + halfW}
				case dx < 0:
					return geom.Rect{X0: p.Rect.X0 - l, Y0: p.Y - halfW, X1: p.Rect.X0, Y1: p.Y + halfW}
				case dy > 0:
					return geom.Rect{X0: p.X - halfW, Y0: p.Rect.Y1, X1: p.X + halfW, Y1: p.Rect.Y1 + l}
				default:
					return geom.Rect{X0: p.X - halfW, Y0: p.Rect.Y0 - l, X1: p.X + halfW, Y1: p.Rect.Y0}
				}
			}

			// Trim length so the guard does not enter another same-layer pad's
			// routing clearance envelope.
			for j, other := range b.Pads {
				if j == i || other.Layers&k.layers == 0 {
					continue
				}
				switch {
				case dx > 0:
					if other.Rect.X0 <= p.Rect.X1 || other.Rect.Y1 < p.Y-halfW-safeGap || other.Rect.Y0 > p.Y+halfW+safeGap {
						continue
					}
					if maxL := other.Rect.X0 - safeGap - p.Rect.X1; maxL < length {
						length = maxL
					}
				case dx < 0:
					if other.Rect.X1 >= p.Rect.X0 || other.Rect.Y1 < p.Y-halfW-safeGap || other.Rect.Y0 > p.Y+halfW+safeGap {
						continue
					}
					if maxL := p.Rect.X0 - (other.Rect.X1 + safeGap); maxL < length {
						length = maxL
					}
				case dy > 0:
					if other.Rect.Y0 <= p.Rect.Y1 || other.Rect.X1 < p.X-halfW-safeGap || other.Rect.X0 > p.X+halfW+safeGap {
						continue
					}
					if maxL := other.Rect.Y0 - safeGap - p.Rect.Y1; maxL < length {
						length = maxL
					}
				default:
					if other.Rect.Y1 >= p.Rect.Y0 || other.Rect.X1 < p.X-halfW-safeGap || other.Rect.X0 > p.X+halfW+safeGap {
						continue
					}
					if maxL := p.Rect.Y0 - (other.Rect.Y1 + safeGap); maxL < length {
						length = maxL
					}
				}
			}
			if length < trackWidth {
				continue
			}
			out = append(out, board.Block{
				Layers: k.layers,
				Kind:   "keepout",
				Net:    p.Net,
				Rect:   makeRect(length),
			})
		}
	}
	return out
}
