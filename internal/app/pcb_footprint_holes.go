package app

import (
	"fmt"
	"math"
	"sort"
	"strings"
)

// boardFootprintHole is a drill drawn inside a footprint as a fill on the Multi
// (12) or Hole (47) layer, placed on the board. The component API returns pads
// only; `pcb.footprint.holes` reads these fills from the official footprint
// source (#406: TYPE-C-31-M-12's two Ø0.6 mm NPTH pegs are
// `FILL layerId 12 [["CIRCLE", x, y, r]]`, matching its Excellon NPTH file).
// HoleGeometry is absolute board mil and only present when status is
// available; such a fill has no net and is non-plated.
type boardFootprintHole struct {
	ComponentPrimitiveID string           `json:"componentPrimitiveId"`
	Designator           string           `json:"designator"`
	SourceID             string           `json:"sourceId,omitempty"`
	SourceLayer          int              `json:"sourceLayer"`
	Status               string           `json:"status"` // available | unknown
	Reason               string           `json:"reason,omitempty"`
	HoleGeometry         *pcbHoleGeometry `json:"holeGeometry,omitempty"`
}

// pcbFootprintPadTolMil is how far a footprint-source pad, placed by the
// instance transform, may sit from the captured pad of the same number. Live
// residuals are ≤0.05 mil (rotation 0 and -90, 2026-12-03); a wrong rotation
// sense or side mirror moves pads by whole footprint dimensions.
const pcbFootprintPadTolMil = 0.25

type pcbFootprintSourcePad struct {
	Number string
	X, Y   float64
}

type pcbFootprintSource struct {
	Status, Reason, ReasonCode string
	Pads                       []pcbFootprintSourcePad
	Fills                      []map[string]any
}

// parseFootprintHoles places every Multi/Hole-layer footprint fill of the
// `pcb.footprint.holes` result on the board. The transform (bottom side
// mirrored in x, then rotated counter-clockwise, then translated) is accepted
// for a component only when it reproduces every captured pad; otherwise its
// holes stay unknown. problems lists components whose holes cannot be known
// at all (unreadable source or missing record).
func parseFootprintHoles(result map[string]any, comps []boardComp) (holes []boardFootprintHole, problems []string) {
	sources := map[string]pcbFootprintSource{}
	rawFootprints, _ := result["footprints"].([]any)
	for _, raw := range rawFootprints {
		m, _ := raw.(map[string]any)
		key, _ := m["key"].(string)
		if key == "" {
			continue
		}
		src := pcbFootprintSource{}
		src.Status, _ = m["status"].(string)
		src.Reason, _ = m["reason"].(string)
		src.ReasonCode, _ = m["reasonCode"].(string)
		if src.Status == "available" {
			if err := parseFootprintSourceRecord(m, &src); err != nil {
				src.Status, src.Reason, src.ReasonCode = "unknown", err.Error(), "malformed-source"
			}
		}
		sources[key] = src
	}
	byID := make(map[string]boardComp, len(comps))
	for _, c := range comps {
		byID[c.ID] = c
	}
	rawComponents, ok := result["components"].([]any)
	if !ok {
		return nil, []string{"footprint hole inventory has no components array"}
	}
	seen := map[string]bool{}
	for _, raw := range rawComponents {
		m, _ := raw.(map[string]any)
		id, _ := m["primitiveId"].(string)
		designator, _ := m["designator"].(string)
		key, _ := m["footprintKey"].(string)
		seen[id] = true
		src, found := sources[key]
		switch {
		case key == "":
			problems = append(problems, designator+": placed footprint has no uuid/library reference")
			continue
		case !found:
			problems = append(problems, designator+": footprint source missing from the response")
			continue
		case src.Status != "available":
			detail := src.Reason
			if src.ReasonCode != "" {
				detail = src.ReasonCode + ": " + detail
			}
			problems = append(problems, fmt.Sprintf("%s: footprint source unreadable (%s)", designator, detail))
			continue
		case len(src.Fills) == 0:
			continue
		}
		comp, inSnapshot := byID[id]
		reason := ""
		if !inSnapshot {
			reason = "component is not in the captured component inventory"
		} else if designator == "" {
			designator = comp.Designator
		}
		if reason == "" {
			reason = verifyFootprintTransform(comp, src.Pads)
		}
		for _, fill := range src.Fills {
			sourceID, _ := fill["id"].(string)
			sourceLayer := 0
			if layer, ok := asFloatOK(fill["layer"]); ok {
				sourceLayer = int(layer)
			}
			if reason != "" {
				holes = append(holes, boardFootprintHole{
					ComponentPrimitiveID: id, Designator: designator,
					SourceID: sourceID, SourceLayer: sourceLayer,
					Status: "unknown", Reason: reason,
				})
				continue
			}
			geoms, why := footprintFillHoles(fill["path"], comp)
			if len(geoms) == 0 {
				holes = append(holes, boardFootprintHole{
					ComponentPrimitiveID: id, Designator: designator,
					SourceID: sourceID, SourceLayer: sourceLayer,
					Status: "unknown", Reason: why,
				})
				continue
			}
			for i, g := range geoms {
				holeID := sourceID
				if len(geoms) > 1 {
					if holeID == "" {
						holeID = fmt.Sprintf("#%d", i)
					} else {
						holeID = fmt.Sprintf("%s#%d", holeID, i)
					}
				}
				holes = append(holes, boardFootprintHole{
					ComponentPrimitiveID: id, Designator: designator,
					SourceID: holeID, SourceLayer: sourceLayer,
					Status: "available", HoleGeometry: g,
				})
			}
		}
	}
	for _, c := range comps {
		if !seen[c.ID] {
			problems = append(problems, c.Designator+": component absent from the footprint hole inventory")
		}
	}
	sort.SliceStable(holes, func(i, j int) bool {
		if holes[i].Designator != holes[j].Designator {
			return holes[i].Designator < holes[j].Designator
		}
		return holes[i].SourceID < holes[j].SourceID
	})
	return holes, problems
}

func parseFootprintSourceRecord(m map[string]any, src *pcbFootprintSource) error {
	pads, ok := m["pads"].([]any)
	if !ok {
		return fmt.Errorf("footprint source has no pads array")
	}
	for _, raw := range pads {
		p, _ := raw.(map[string]any)
		number, _ := p["number"].(string)
		x, okX := asFloatOK(p["x"])
		y, okY := asFloatOK(p["y"])
		if number == "" || !okX || !okY {
			return fmt.Errorf("footprint source pad lacks number/x/y")
		}
		src.Pads = append(src.Pads, pcbFootprintSourcePad{Number: number, X: x, Y: y})
	}
	fills, ok := m["fills"].([]any)
	if !ok {
		return fmt.Errorf("footprint source has no fills array")
	}
	for _, raw := range fills {
		f, ok := raw.(map[string]any)
		if !ok {
			return fmt.Errorf("footprint source fill is not an object")
		}
		src.Fills = append(src.Fills, f)
	}
	return nil
}

// footprintPlace maps a footprint-local point onto the board for comp.
func footprintPlace(comp boardComp, x, y float64) (float64, float64) {
	if comp.Layer == 2 {
		x = -x
	}
	rx, ry := rotateVec(x, y, comp.Rotation)
	return comp.X + rx, comp.Y + ry
}

// verifyFootprintTransform returns "" when every footprint-source pad lands on
// a captured pad of the same number, else why the placement is unproven.
func verifyFootprintTransform(comp boardComp, sourcePads []pcbFootprintSourcePad) string {
	if comp.Layer != 1 && comp.Layer != 2 {
		return "component side is unknown"
	}
	if !allFinite(comp.X, comp.Y, comp.Rotation) {
		return "component pose is non-finite"
	}
	if len(sourcePads) < 2 {
		return "footprint has fewer than 2 pads to verify its placement"
	}
	if len(sourcePads) != len(comp.Pads) {
		return fmt.Sprintf("footprint source has %d pads, the board instance %d", len(sourcePads), len(comp.Pads))
	}
	used := make([]bool, len(comp.Pads))
	for _, sp := range sourcePads {
		x, y := footprintPlace(comp, sp.X, sp.Y)
		best, bestD := -1, math.Inf(1)
		for i, p := range comp.Pads {
			if used[i] || p.Number != sp.Number {
				continue
			}
			if d := math.Hypot(p.X-x, p.Y-y); d < bestD {
				best, bestD = i, d
			}
		}
		if best < 0 {
			return "the board instance has no pad numbered " + sp.Number
		}
		if bestD > pcbFootprintPadTolMil {
			return fmt.Sprintf("instance transform does not reproduce captured pad %s (off by %s mil)", sp.Number, fmtMil(bestD))
		}
		used[best] = true
	}
	return ""
}

// footprintFillHole reads a single-circle fill path as a round non-plated drill.
func footprintFillHole(path any, comp boardComp) (*pcbHoleGeometry, string) {
	geoms, why := footprintFillHoles(path, comp)
	if len(geoms) == 0 {
		return nil, why
	}
	if len(geoms) != 1 {
		return nil, fmt.Sprintf("fill path has %d contours (expected 1)", len(geoms))
	}
	return geoms[0], ""
}

// footprintFillHoles reads one or more disjoint circular contours from a
// Multi/Hole-layer footprint FILL path. Supports:
//   - flat single contour: ["CIRCLE", x, y, r] or 2-semicircle ARC closed circle
//   - nested single/multi contour: [["CIRCLE", x, y, r], ...]
// Concentric or overlapping circles are conservatively refused as unknown so a
// ring or cutout is never mistaken for independent drills.
func footprintFillHoles(path any, comp boardComp) ([]*pcbHoleGeometry, string) {
	outer, ok := path.([]any)
	if !ok || len(outer) == 0 {
		return nil, "fill path is empty or not an array"
	}
	var contours []any
	if _, nested := outer[0].([]any); nested {
		contours = outer
	} else {
		contours = []any{outer}
	}
	geoms := make([]*pcbHoleGeometry, 0, len(contours))
	for _, raw := range contours {
		c, ok := raw.([]any)
		if !ok {
			return nil, formatUndecodedFillReason("contour is not an array", path)
		}
		g, why := decodeCircularFillContour(c, comp)
		if g == nil {
			return nil, formatUndecodedFillReason(why, path)
		}
		geoms = append(geoms, g)
	}
	// Reject concentric or intersecting circles within the same FILL.
	for i := 0; i < len(geoms); i++ {
		for j := i + 1; j < len(geoms); j++ {
			a, b := geoms[i], geoms[j]
			rSum := (a.DiameterMil + b.DiameterMil) / 2
			dist := math.Hypot(a.CenterX-b.CenterX, a.CenterY-b.CenterY)
			if dist < rSum-1e-6 {
				return nil, fmt.Sprintf("fill path has %d overlapping/concentric circular contours (dist=%s mil < sumR=%s mil); not decoded as independent drills",
					len(geoms), fmtMil(dist), fmtMil(rSum))
			}
		}
	}
	return geoms, ""
}

func decodeCircularFillContour(c []any, comp boardComp) (*pcbHoleGeometry, string) {
	if len(c) == 4 && c[0] == "CIRCLE" {
		x, okX := asFloatOK(c[1])
		y, okY := asFloatOK(c[2])
		r, okR := asFloatOK(c[3])
		if !okX || !okY || !okR || !allFinite(x, y, r) || r <= 0 {
			return nil, "CIRCLE fill has a non-finite or non-positive center/radius"
		}
		cx, cy := footprintPlace(comp, x, y)
		plated := false
		return &pcbHoleGeometry{Status: "available", Kind: "ROUND", Units: "mil", Plated: &plated,
			DiameterMil: round4(2 * r), CenterX: round4(cx), CenterY: round4(cy),
			Model: "circle (footprint Multi/Hole-layer fill, non-plated)"}, ""
	}
	// Exact two-semicircle closed circle: [x0, y0, "ARC", a1, x1, y1, "ARC", a2, x2, y2].
	if len(c) == 10 && c[2] == "ARC" && c[6] == "ARC" {
		x0, ok0 := asFloatOK(c[0])
		y0, ok1 := asFloatOK(c[1])
		a1, ok2 := asFloatOK(c[3])
		x1, ok3 := asFloatOK(c[4])
		y1, ok4 := asFloatOK(c[5])
		a2, ok5 := asFloatOK(c[7])
		x2, ok6 := asFloatOK(c[8])
		y2, ok7 := asFloatOK(c[9])
		if !ok0 || !ok1 || !ok2 || !ok3 || !ok4 || !ok5 || !ok6 || !ok7 ||
			!allFinite(x0, y0, a1, x1, y1, a2, x2, y2) {
			return nil, "ARC circle fill has non-finite fields"
		}
		const tol = 1e-3
		if math.Abs(math.Abs(a1)-180) <= tol && math.Abs(math.Abs(a2)-180) <= tol &&
			a1*a2 > 0 && math.Hypot(x2-x0, y2-y0) <= tol {
			d := math.Hypot(x1-x0, y1-y0)
			if d <= 0 {
				return nil, "ARC circle fill has zero diameter"
			}
			cx, cy := footprintPlace(comp, (x0+x1)/2, (y0+y1)/2)
			plated := false
			return &pcbHoleGeometry{Status: "available", Kind: "ROUND", Units: "mil", Plated: &plated,
				DiameterMil: round4(d), CenterX: round4(cx), CenterY: round4(cy),
				Model: "circle (footprint Multi/Hole-layer two-arc fill, non-plated)"}, ""
		}
	}
	return nil, "only a CIRCLE fill is read as a drill; other fill shapes are not decoded"
}

func summarizeFillPath(path any) (contours int, tokens []string) {
	outer, ok := path.([]any)
	if !ok || len(outer) == 0 {
		return 0, nil
	}
	var list []any
	if _, nested := outer[0].([]any); nested {
		list = outer
	} else {
		list = []any{outer}
	}
	contours = len(list)
	seen := map[string]bool{}
	for _, raw := range list {
		c, ok := raw.([]any)
		if !ok {
			if !seen["<non-array>"] {
				seen["<non-array>"] = true
				tokens = append(tokens, "<non-array>")
			}
			continue
		}
		for _, item := range c {
			if s, ok := item.(string); ok && !seen[s] {
				seen[s] = true
				tokens = append(tokens, s)
			}
		}
	}
	return contours, tokens
}

func formatUndecodedFillReason(base string, path any) string {
	n, tokens := summarizeFillPath(path)
	if n == 0 {
		return base
	}
	tok := "none"
	if len(tokens) > 0 {
		tok = strings.Join(tokens, ",")
	}
	return fmt.Sprintf("%s (contours=%d, tokens=[%s])", base, n, tok)
}
