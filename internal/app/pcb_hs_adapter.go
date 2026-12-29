package app

import (
	"fmt"
	"math"
	"os"
	"strings"

	"github.com/zhoushoujianwork/easyeda-agent/pkg/pcbhs"
)

// snapshotToHSBoard converts a `pcb dump --include-copper` boardSnapshot (mil, y-UP)
// into a pkg/pcbhs Board (mm, y-UP). Missing copper inventories are reported as
// explicit limitations instead of silently appearing empty.
func snapshotToHSBoard(snap *boardSnapshot) (*pcbhs.Board, []string, error) {
	if snap == nil {
		return nil, nil, fmt.Errorf("board snapshot is nil")
	}
	if snap.Copper == nil {
		return nil, nil, fmt.Errorf("board snapshot lacks copper inventory; run `easyeda pcb dump --include-copper`")
	}
	var notes []string
	boardUUID := ""
	if snap.Capture != nil && strings.TrimSpace(snap.Capture.DocumentUUID) != "" {
		boardUUID = strings.TrimSpace(snap.Capture.DocumentUUID)
	} else if strings.TrimSpace(snap.Project) != "" {
		boardUUID = strings.TrimSpace(snap.Project)
	}
	board := &pcbhs.Board{
		UUID: boardUUID,
	}

	// Active copper layers ordered top -> bottom.
	if snap.Stackup != nil && len(snap.Stackup.Layers) > 0 {
		for _, l := range snap.Stackup.Layers {
			board.Layers = append(board.Layers, pcbhs.Layer{
				ID:   l.ID,
				Name: l.Name,
				Role: l.Type,
			})
		}
	} else {
		n := snap.CopperLayers
		if n < 2 {
			n = 2
			notes = append(notes, "copperLayers missing in snapshot; assumed 2 layers (TOP=1, BOTTOM=2)")
		}
		board.Layers = append(board.Layers, pcbhs.Layer{ID: 1, Name: "TOP", Role: "TOP"})
		for i := 0; i < n-2; i++ {
			board.Layers = append(board.Layers, pcbhs.Layer{ID: 15 + i, Name: fmt.Sprintf("In%d", i+1), Role: "SIGNAL"})
		}
		board.Layers = append(board.Layers, pcbhs.Layer{ID: 2, Name: "BOTTOM", Role: "BOTTOM"})
	}

	// Outline (mil -> mm).
	if snap.Outline != nil {
		o := &pcbhs.Outline{
			MinX: snap.Outline.BBox.MinX * pcbhs.MilToMM,
			MinY: snap.Outline.BBox.MinY * pcbhs.MilToMM,
			MaxX: snap.Outline.BBox.MaxX * pcbhs.MilToMM,
			MaxY: snap.Outline.BBox.MaxY * pcbhs.MilToMM,
		}
		for _, pt := range snap.Outline.Points {
			o.Points = append(o.Points, pcbhs.Point{X: pt[0] * pcbhs.MilToMM, Y: pt[1] * pcbhs.MilToMM})
		}
		if o.Valid() {
			board.Outline = o
		}
	}

	// Pads (reuse pcbMeasuredPad so shape/rotation/specialPad semantics match).
	for _, comp := range snap.Components {
		for _, bp := range comp.Pads {
			parsed, status, reason := pcbMeasuredPad(bp, comp.Designator)
			if status == "unknown" {
				notes = append(notes, fmt.Sprintf("pad %s.%s unknown geometry: %s", comp.Designator, bp.Number, reason))
				continue
			}
			shape := strings.ToUpper(strings.TrimSpace(parsed.Shape))
			w, h := parsed.ShapeW, parsed.ShapeH
			if shape == "" {
				w, h = bp.W, bp.H
				shape = "RECT"
			}
			pad := pcbhs.Pad{
				ID:          bp.ID,
				Ref:         comp.Designator,
				Num:         bp.Number,
				Net:         bp.Net,
				Layer:       bp.Layer,
				Center:      pcbhs.Point{X: bp.X * pcbhs.MilToMM, Y: bp.Y * pcbhs.MilToMM},
				WidthMM:     w * pcbhs.MilToMM,
				HeightMM:    h * pcbhs.MilToMM,
				RotationDeg: bp.Rotation,
				Shape:       shape,
				HasHole:     bp.Layer == pcbLayerMulti || bp.Hole != nil,
			}
			if parsed.exactPolygon() {
				pad.Shape = "POLYGON"
				for _, pt := range parsed.Contours[0] {
					pad.Polygon = append(pad.Polygon, pcbhs.Point{X: pt[0] * pcbhs.MilToMM, Y: pt[1] * pcbhs.MilToMM})
				}
			}
			board.Pads = append(board.Pads, pad)
		}
	}

	// Check copper inventory availability.
	for _, key := range []string{"routing", "vias", "pours", "poured", "fills"} {
		if st := snap.Copper.Availability[key]; st != "" && st != "available" {
			notes = append(notes, fmt.Sprintf("copper.%s availability is %s", key, st))
		}
	}

	// Lines (tracks).
	for _, raw := range snap.Copper.Lines {
		m, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		x1, ok1 := asFloatOK(m["startX"])
		y1, ok2 := asFloatOK(m["startY"])
		x2, ok3 := asFloatOK(m["endX"])
		y2, ok4 := asFloatOK(m["endY"])
		w, ok5 := asFloatOK(m["lineWidth"])
		layer := int(asFloatDefault(m["layer"], 0))
		if !ok1 || !ok2 || !ok3 || !ok4 || !ok5 {
			notes = append(notes, fmt.Sprintf("skipped malformed line %q", asString(m["primitiveId"])))
			continue
		}
		board.Tracks = append(board.Tracks, pcbhs.Track{
			ID:      asString(m["primitiveId"]),
			Net:     asString(m["net"]),
			Layer:   layer,
			Start:   pcbhs.Point{X: x1 * pcbhs.MilToMM, Y: y1 * pcbhs.MilToMM},
			End:     pcbhs.Point{X: x2 * pcbhs.MilToMM, Y: y2 * pcbhs.MilToMM},
			WidthMM: w * pcbhs.MilToMM,
			Locked:  m["locked"] == true,
		})
	}

	// Arcs.
	for _, raw := range snap.Copper.Arcs {
		m, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		x1, ok1 := asFloatOK(m["startX"])
		y1, ok2 := asFloatOK(m["startY"])
		x2, ok3 := asFloatOK(m["endX"])
		y2, ok4 := asFloatOK(m["endY"])
		w, ok5 := asFloatOK(m["lineWidth"])
		ang, ok6 := asFloatOK(m["arcAngle"])
		layer := int(asFloatDefault(m["layer"], 0))
		if !ok1 || !ok2 || !ok3 || !ok4 || !ok5 || !ok6 {
			notes = append(notes, fmt.Sprintf("skipped malformed arc %q", asString(m["primitiveId"])))
			continue
		}
		board.Arcs = append(board.Arcs, pcbhs.Arc{
			ID:       asString(m["primitiveId"]),
			Net:      asString(m["net"]),
			Layer:    layer,
			Start:    pcbhs.Point{X: x1 * pcbhs.MilToMM, Y: y1 * pcbhs.MilToMM},
			End:      pcbhs.Point{X: x2 * pcbhs.MilToMM, Y: y2 * pcbhs.MilToMM},
			AngleDeg: ang,
			WidthMM:  w * pcbhs.MilToMM,
			Locked:   m["locked"] == true,
		})
	}

	// Vias.
	for _, raw := range snap.Copper.Vias {
		m, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		x, ok1 := asFloatOK(m["x"])
		y, ok2 := asFloatOK(m["y"])
		drill, ok3 := asFloatOK(m["holeDiameter"])
		diam, ok4 := asFloatOK(m["diameter"])
		if !ok1 || !ok2 || !ok3 || !ok4 {
			notes = append(notes, fmt.Sprintf("skipped malformed via %q", asString(m["primitiveId"])))
			continue
		}
		board.Vias = append(board.Vias, pcbhs.Via{
			ID:      asString(m["primitiveId"]),
			Net:     asString(m["net"]),
			Center:  pcbhs.Point{X: x * pcbhs.MilToMM, Y: y * pcbhs.MilToMM},
			DrillMM: drill * pcbhs.MilToMM,
			DiamMM:  diam * pcbhs.MilToMM,
			Mode:    asString(m["viaType"]),
			Locked:  m["locked"] == true,
		})
	}

	// Copper areas: pours, poured fills, and static fills (copper layers only).
	appendSourceArea := func(stage, id, net string, layer int, src any) {
		pts, hasArc, ok := decodeHSCopperRing(src)
		if !ok {
			return
		}
		board.CopperAreas = append(board.CopperAreas, pcbhs.CopperArea{
			ID:         id,
			Stage:      stage,
			Net:        net,
			Layer:      layer,
			Exterior:   pts,
			HasArcEdge: hasArc,
		})
	}
	var skippedPours, skippedPoured, skippedFills int
	skippedFillLayers := map[int]bool{}
	for _, raw := range snap.Copper.Pours {
		m, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		layer := int(asFloatDefault(m["layer"], 0))
		if !isHSCopperLayerID(layer) {
			skippedPours++
			continue
		}
		appendSourceArea("pour-outline", asString(m["primitiveId"]), asString(m["net"]), layer, m["source"])
	}
	for _, raw := range snap.Copper.Fills {
		m, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		layer := int(asFloatDefault(m["layer"], 0))
		if !isHSCopperLayerID(layer) {
			skippedFills++
			skippedFillLayers[layer] = true
			continue
		}
		appendSourceArea("fill", asString(m["primitiveId"]), asString(m["net"]), layer, m["source"])
	}
	for _, raw := range snap.Copper.Poured {
		m, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		pid := asString(m["primitiveId"])
		net := asString(m["net"])
		layer := int(asFloatDefault(m["layer"], 0))
		if !isHSCopperLayerID(layer) {
			skippedPoured++
			continue
		}
		fills, _ := m["fills"].([]any)
		for idx, fRaw := range fills {
			fm, ok := fRaw.(map[string]any)
			if !ok {
				continue
			}
			if fm["fill"] == false {
				continue // thermal spoke path, not a solid polygon
			}
			src, _ := fm["source"].([]any)
			if len(src) == 0 {
				continue
			}
			ext, holes, hasArc, ok := decodeHSPouredContours(src)
			if !ok {
				continue
			}
			board.CopperAreas = append(board.CopperAreas, pcbhs.CopperArea{
				ID:         fmt.Sprintf("%s#%d", pid, idx),
				Stage:      "poured",
				Net:        net,
				Layer:      layer,
				Exterior:   ext,
				Holes:      holes,
				HasArcEdge: hasArc,
			})
		}
	}
	if skippedPours > 0 {
		notes = append(notes, fmt.Sprintf("skipped %d non-copper pour(s)", skippedPours))
	}
	if skippedPoured > 0 {
		notes = append(notes, fmt.Sprintf("skipped %d non-copper poured region(s)", skippedPoured))
	}
	if skippedFills > 0 {
		layers := make([]int, 0, len(skippedFillLayers))
		for lid := range skippedFillLayers {
			layers = append(layers, lid)
		}
		// Simple insertion sort to keep adapter notes deterministic without extra import.
		for i := 1; i < len(layers); i++ {
			for j := i; j > 0 && layers[j-1] > layers[j]; j-- {
				layers[j-1], layers[j] = layers[j], layers[j-1]
			}
		}
		notes = append(notes, fmt.Sprintf("skipped %d non-copper fill(s) on layer(s) %v", skippedFills, layers))
	}

	return board, notes, nil
}

func isHSCopperLayerID(layer int) bool {
	return layer == 1 || layer == 2 || (layer >= 15 && layer <= 44)
}

func asFloatDefault(v any, def float64) float64 {
	if f, ok := asFloatOK(v); ok {
		return f
	}
	return def
}

// decodeHSCopperRing parses a flat native polygon source ([x,y,'L',x,y,...]) or
// [[x,y],...] points array in mil into mm points, flagging any ARC/CARC opcode.
func decodeHSCopperRing(src any) ([]pcbhs.Point, bool, bool) {
	arr, ok := src.([]any)
	if !ok || len(arr) < 3 {
		return nil, false, false
	}
	// [[x,y],...] form.
	if _, isSubArr := arr[0].([]any); isSubArr {
		pts := make([]pcbhs.Point, 0, len(arr))
		for _, item := range arr {
			pair, ok := item.([]any)
			if !ok || len(pair) < 2 {
				continue
			}
			x, ok1 := asFloatOK(pair[0])
			y, ok2 := asFloatOK(pair[1])
			if ok1 && ok2 {
				pts = append(pts, pcbhs.Point{X: x * pcbhs.MilToMM, Y: y * pcbhs.MilToMM})
			}
		}
		return pts, false, len(pts) >= 3
	}
	// Flat [x, y, 'L', x, y, ...] form.
	var pts []pcbhs.Point
	hasArc := false
	i := 0
	for i < len(arr) {
		if cmd, isStr := arr[i].(string); isStr {
			upper := strings.ToUpper(strings.TrimSpace(cmd))
			if upper == "ARC" || upper == "CARC" || upper == "C" || upper == "CIRCLE" || upper == "BEZIER" {
				hasArc = true
				return pts, hasArc, len(pts) >= 3
			}
			if upper == "L" {
				i++
				continue
			}
			if upper == "R" && i+4 < len(arr) {
				x, ok1 := asFloatOK(arr[i+1])
				y, ok2 := asFloatOK(arr[i+2])
				w, ok3 := asFloatOK(arr[i+3])
				h, ok4 := asFloatOK(arr[i+4])
				if ok1 && ok2 && ok3 && ok4 && w > 0 && h > 0 {
					return []pcbhs.Point{
						{X: x * pcbhs.MilToMM, Y: (y - h) * pcbhs.MilToMM},
						{X: (x + w) * pcbhs.MilToMM, Y: (y - h) * pcbhs.MilToMM},
						{X: (x + w) * pcbhs.MilToMM, Y: y * pcbhs.MilToMM},
						{X: x * pcbhs.MilToMM, Y: y * pcbhs.MilToMM},
					}, false, true
				}
				return nil, false, false
			}
			return nil, hasArc, false
		}
		if i+1 >= len(arr) {
			break
		}
		x, ok1 := asFloatOK(arr[i])
		y, ok2 := asFloatOK(arr[i+1])
		if !ok1 || !ok2 {
			return nil, hasArc, false
		}
		pts = append(pts, pcbhs.Point{X: x * pcbhs.MilToMM, Y: y * pcbhs.MilToMM})
		i += 2
	}
	return pts, hasArc, len(pts) >= 3
}

func decodeHSPouredContours(src []any) ([]pcbhs.Point, [][]pcbhs.Point, bool, bool) {
	// Poured sources can be nested arrays (exterior + holes) or a single flat array.
	if len(src) == 0 {
		return nil, nil, false, false
	}
	if _, nested := src[0].([]any); !nested {
		ext, hasArc, ok := decodeHSCopperRing(src)
		return ext, nil, hasArc, ok
	}
	ext, hasArc, ok := decodeHSCopperRing(src[0])
	if !ok {
		return nil, nil, hasArc, false
	}
	var holes [][]pcbhs.Point
	for _, hRaw := range src[1:] {
		h, hArc, hOK := decodeHSCopperRing(hRaw)
		if hArc {
			hasArc = true
		}
		if hOK {
			holes = append(holes, h)
		}
	}
	return ext, holes, hasArc, true
}

func loadHSBoardFromFile(path string) (*pcbhs.Board, []string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, fmt.Errorf("open board dump: %w", err)
	}
	defer f.Close()
	snap, err := loadBoardSnapshotFile(f)
	if err != nil {
		return nil, nil, fmt.Errorf("decode board dump: %w", err)
	}
	return snapshotToHSBoard(snap)
}

func round4Mil(mm float64) float64 {
	return math.Round(mm*pcbhs.MMToMil*10000) / 10000
}

// roundedLegsToPlaybook converts mm RouteLegs back into mil pcb.line.create /
// pcb.arc.create steps in the strict `easyeda apply` playbook format.
func roundedLegsToPlaybook(routes []pcbhs.RoundedRoute, layer int, widthMM float64) playbook {
	var steps []playbookStep
	idx := 0
	for _, r := range routes {
		routeLayer := r.Layer
		if routeLayer == 0 {
			routeLayer = layer
		}
		routeWidthMM := r.WidthMM
		if routeWidthMM <= 0 {
			routeWidthMM = widthMM
		}
		routeWidthMil := round4Mil(routeWidthMM)
		for _, leg := range r.Legs {
			idx++
			id := fmt.Sprintf("hs-%03d", idx)
			if leg.AngleDeg == 0 {
				steps = append(steps, playbookStep{
					ID:     id,
					Action: "pcb.line.create",
					Payload: map[string]any{
						"net":       r.Net,
						"layer":     routeLayer,
						"lineWidth": routeWidthMil,
						"startX":    round4Mil(leg.Start.X),
						"startY":    round4Mil(leg.Start.Y),
						"endX":      round4Mil(leg.End.X),
						"endY":      round4Mil(leg.End.Y),
					},
				})
			} else {
				steps = append(steps, playbookStep{
					ID:     id,
					Action: "pcb.arc.create",
					Payload: map[string]any{
						"net":       r.Net,
						"layer":     routeLayer,
						"lineWidth": routeWidthMil,
						"startX":    round4Mil(leg.Start.X),
						"startY":    round4Mil(leg.Start.Y),
						"endX":      round4Mil(leg.End.X),
						"endY":      round4Mil(leg.End.Y),
						"arcAngle":  leg.AngleDeg,
					},
				})
			}
		}
	}
	return playbook{
		Version: 1,
		Meta: playbookMeta{
			Name:        "pcb-hs-round",
			Description: "Generated by easyeda pcb hs round (mil, y-UP)",
		},
		Steps: steps,
	}
}
