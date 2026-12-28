package schreview

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// CaptureOptions configures safe local SVG cropping.
type CaptureOptions struct {
	OutDir         string
	MaxScreenshots int
}

// CaptureItem describes one failed screenshot placeholder entry.
type CaptureItem struct {
	ID     string `json:"id"`
	Reason string `json:"reason"`
}

// CaptureSummary summarizes screenshot generation results.
type CaptureSummary struct {
	Generated int           `json:"generated"`
	Failed    int           `json:"failed"`
	Skipped   int           `json:"skipped"`
	Items     []CaptureItem `json:"items,omitempty"`
}

var (
	svgTagViewBoxRe = regexp.MustCompile(`(?is)<svg\b[^>]*?\bviewBox\s*=\s*["']([^"']*)["']`)
	svgWidthAttrRe  = regexp.MustCompile(`(?i)\swidth\s*=\s*["'][^"']*["']`)
	svgHeightAttrRe = regexp.MustCompile(`(?i)\sheight\s*=\s*["'][^"']*["']`)
	svgCloseRe      = regexp.MustCompile(`(?i)</svg>\s*$`)
	svgOpenRe       = regexp.MustCompile(`(?i)<svg\b`)
)

func isFiniteBox(b *BBox) bool {
	if b == nil {
		return false
	}
	for _, v := range []float64{b.MinX, b.MinY, b.MaxX, b.MaxY} {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return false
		}
	}
	return b.MaxX > b.MinX && b.MaxY > b.MinY
}

func unionBoxes(boxes []BBox) *BBox {
	var minX, minY, maxX, maxY float64
	valid := false
	for _, b := range boxes {
		if !isFiniteBox(&b) {
			continue
		}
		if !valid {
			minX, minY, maxX, maxY = b.MinX, b.MinY, b.MaxX, b.MaxY
			valid = true
			continue
		}
		if b.MinX < minX {
			minX = b.MinX
		}
		if b.MinY < minY {
			minY = b.MinY
		}
		if b.MaxX > maxX {
			maxX = b.MaxX
		}
		if b.MaxY > maxY {
			maxY = b.MaxY
		}
	}
	if !valid {
		return nil
	}
	return &BBox{MinX: minX, MinY: minY, MaxX: maxX, MaxY: maxY}
}

func normalizeViewBox(s string) string {
	return strings.Join(strings.Fields(strings.TrimSpace(s)), " ")
}

func xmlEscapeAttr(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&#39;")
	return r.Replace(s)
}

func findingCandidateUIDs(f Finding, model *Model) []string {
	seen := map[string]bool{}
	var out []string
	add := func(u string) {
		if u != "" && !seen[u] {
			seen[u] = true
			out = append(out, u)
		}
	}
	for _, u := range f.Location.UIDs {
		add(u)
	}
	netByName := map[string]Net{}
	for _, n := range model.Nets {
		netByName[n.Name] = n
	}
	for _, netName := range f.Location.Nets {
		n, ok := netByName[netName]
		if !ok {
			continue
		}
		if (n.IsPower || n.IsGround) && len(n.Pins) > 12 {
			continue
		}
		limit := len(n.Pins)
		if limit > 12 {
			limit = 12
		}
		for _, p := range n.Pins[:limit] {
			add(p.UID)
		}
	}
	return out
}

// pageMatchesFinding verifies page-local EasyEDA UIDs against the netlist so a colliding
// UID on another schematic/page can never draw a red box in the wrong place.
func pageMatchesFinding(page PageGeometry, f Finding, compByUID map[string]Component, uids []string) bool {
	desSet := map[string]bool{}
	for _, d := range f.Location.Designators {
		if d != "" {
			desSet[d] = true
		}
	}
	var present []string
	for _, u := range uids {
		if _, ok := page.Components[u]; ok {
			present = append(present, u)
		}
	}
	if len(uids) > 0 {
		if len(present) == 0 {
			return false
		}
		for _, u := range present {
			gd := page.Components[u].Designator
			if comp, ok := compByUID[u]; ok && comp.Designator != "" && gd != "" && comp.Designator != gd {
				return false
			}
		}
		var explicitPresent []string
		for _, u := range f.Location.UIDs {
			if _, ok := page.Components[u]; ok {
				explicitPresent = append(explicitPresent, u)
			}
		}
		if len(explicitPresent) > 0 {
			for _, u := range explicitPresent {
				gd := page.Components[u].Designator
				if len(desSet) > 0 && gd != "" && !desSet[gd] {
					return false
				}
			}
			return true
		}
		if len(desSet) > 0 {
			for _, u := range present {
				if desSet[page.Components[u].Designator] {
					return true
				}
			}
			return false
		}
		return true
	}
	for d := range desSet {
		for _, u := range page.DesignatorIndex[d] {
			if comp, ok := compByUID[u]; ok && comp.Designator == d {
				return true
			}
		}
	}
	return len(desSet) == 0
}

func chooseCropPage(f Finding, model *Model, compByUID map[string]Component) (key string, page *PageGeometry, mismatch bool) {
	if model.Geometry == nil || len(model.Geometry.Pages) == 0 {
		return "", nil, false
	}
	pages := model.Geometry.Pages
	allKeys := make([]string, 0, len(pages))
	for k := range pages {
		allKeys = append(allKeys, k)
	}
	sort.Strings(allKeys)

	uids := findingCandidateUIDs(f, model)
	seen := map[string]bool{}
	var candidates []string
	push := func(k string) {
		if _, ok := pages[k]; ok && !seen[k] {
			seen[k] = true
			candidates = append(candidates, k)
		}
	}

	// 1. Declared location.pages (exact key, pageName, pageFileKey, or "Schematic / Page").
	for _, p := range f.Location.Pages {
		push(p)
		for _, k := range allKeys {
			pg := pages[k]
			if pg.PageName == p || pg.PageFileKey == p || PageLabel(pg.SchematicName, pg.PageName) == p {
				push(k)
			}
		}
	}
	// 2. Pages containing any finding UID.
	for _, k := range allKeys {
		pg := pages[k]
		for _, u := range uids {
			if _, ok := pg.Components[u]; ok {
				push(k)
				break
			}
		}
	}
	// 3. __current__ alias.
	push("__current__")
	// 4. All remaining pages.
	for _, k := range allKeys {
		push(k)
	}

	for _, k := range candidates {
		pg := pages[k]
		if pageMatchesFinding(pg, f, compByUID, uids) {
			cp := pg
			return k, &cp, false
		}
	}
	return "", nil, true
}

func collectCropBoxes(f Finding, page PageGeometry, model *Model, compByUID map[string]Component) ([]string, []BBox) {
	uidSet := map[string]bool{}
	var uids []string
	add := func(u string) {
		if _, ok := page.Components[u]; ok && !uidSet[u] {
			uidSet[u] = true
			uids = append(uids, u)
		}
	}
	for _, u := range findingCandidateUIDs(f, model) {
		add(u)
	}
	for _, d := range f.Location.Designators {
		for _, u := range page.DesignatorIndex[d] {
			if comp, ok := compByUID[u]; ok && comp.Designator == d {
				add(u)
			}
		}
	}
	var boxes []BBox
	for _, u := range uids {
		gc := page.Components[u]
		if isFiniteBox(gc.BBox) {
			boxes = append(boxes, *gc.BBox)
		}
	}
	return uids, boxes
}

func netCropCategoryPriority(cat string) int {
	switch cat {
	case "regulator":
		return 0
	case "connector":
		return 1
	case "inductor":
		return 2
	case "fuse":
		return 3
	case "ic":
		return 4
	default:
		return 5
	}
}

// chooseHighFanoutNetCrop picks a representative page and up to 6 key source/IC
// components for net-only findings (such as R007/R040) whose high-fanout power
// or ground net exceeded the normal 12-pin candidate limit.
func chooseHighFanoutNetCrop(f Finding, model *Model, compByUID map[string]Component) (key string, page *PageGeometry, uids []string) {
	if model.Geometry == nil || len(model.Geometry.Pages) == 0 || len(f.Location.Nets) == 0 {
		return "", nil, nil
	}
	netByName := map[string]Net{}
	for _, n := range model.Nets {
		netByName[n.Name] = n
	}
	targetUIDs := map[string]bool{}
	for _, netName := range f.Location.Nets {
		n, ok := netByName[netName]
		if !ok {
			continue
		}
		for _, p := range n.Pins {
			if p.UID != "" {
				targetUIDs[p.UID] = true
			}
		}
	}
	if len(targetUIDs) == 0 {
		return "", nil, nil
	}

	keys := make([]string, 0, len(model.Geometry.Pages))
	for k := range model.Geometry.Pages {
		if k == "__current__" && len(model.Geometry.Pages) > 1 {
			continue
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)

	bestScore := -1
	bestCount := -1
	var bestKey string
	var bestPage PageGeometry
	var bestUIDs []string
	for _, k := range keys {
		pg := model.Geometry.Pages[k]
		if pg.SVGPath == "" {
			continue
		}
		var valid []string
		score := 0
		for u := range targetUIDs {
			gc, ok := pg.Components[u]
			if !ok || !isFiniteBox(gc.BBox) {
				continue
			}
			comp, hasComp := compByUID[u]
			if hasComp && comp.Designator != "" && gc.Designator != "" && comp.Designator != gc.Designator {
				continue
			}
			valid = append(valid, u)
			if netCropCategoryPriority(comp.Category) < 5 {
				score += 100
			}
			score++
		}
		if len(valid) == 0 {
			continue
		}
		if score > bestScore || (score == bestScore && len(valid) > bestCount) {
			bestScore = score
			bestCount = len(valid)
			bestKey = k
			bestPage = pg
			bestUIDs = valid
		}
	}
	if bestScore < 0 || len(bestUIDs) == 0 {
		return "", nil, nil
	}
	sort.Slice(bestUIDs, func(i, j int) bool {
		ci, cj := compByUID[bestUIDs[i]], compByUID[bestUIDs[j]]
		pi, pj := netCropCategoryPriority(ci.Category), netCropCategoryPriority(cj.Category)
		if pi != pj {
			return pi < pj
		}
		if ci.Designator != cj.Designator {
			return ci.Designator < cj.Designator
		}
		return bestUIDs[i] < bestUIDs[j]
	})
	if len(bestUIDs) > 6 {
		bestUIDs = bestUIDs[:6]
	}
	return bestKey, &bestPage, bestUIDs
}

func cropSVGContent(svgText string, region BBox, boxes []BBox, uids []string) (string, string) {
	width := region.MaxX - region.MinX
	if width < 1 {
		width = 1
	}
	height := region.MaxY - region.MinY
	if height < 1 {
		height = 1
	}
	vb := fmt.Sprintf("%g %g %g %g", region.MinX, -region.MaxY, width, height)
	out := svgText
	if svgTagViewBoxRe.MatchString(out) {
		out = regexp.MustCompile(`(?i)viewBox\s*=\s*["'][^"']*["']`).ReplaceAllString(out, fmt.Sprintf(`viewBox="%s"`, vb))
	} else {
		out = svgOpenRe.ReplaceAllString(out, fmt.Sprintf(`<svg viewBox="%s"`, vb))
	}
	outW := int(math.Round(width * 2))
	if outW > 2000 {
		outW = 2000
	}
	outH := int(math.Round(height * 2))
	if outH > 2000 {
		outH = 2000
	}
	out = svgWidthAttrRe.ReplaceAllString(out, fmt.Sprintf(` width="%d"`, outW))
	out = svgHeightAttrRe.ReplaceAllString(out, fmt.Sprintf(` height="%d"`, outH))

	var rects strings.Builder
	for i, b := range boxes {
		x := b.MinX
		y := -b.MaxY
		w := b.MaxX - b.MinX
		if w < 0.5 {
			w = 0.5
		}
		h := b.MaxY - b.MinY
		if h < 0.5 {
			h = 0.5
		}
		uid := ""
		if i < len(uids) {
			uid = uids[i]
		}
		fmt.Fprintf(&rects, `<rect x="%g" y="%g" width="%g" height="%g" fill="rgba(220,38,38,0.12)" stroke="#DC2626" stroke-width="2" vector-effect="non-scaling-stroke" data-uid="%s"/>`+"\n",
			x, y, w, h, xmlEscapeAttr(uid))
	}
	out = svgCloseRe.ReplaceAllString(out, rects.String()+"</svg>")
	return out, vb
}

// CaptureScreenshots crops per-finding SVGs with strict UID/designator and SVG viewBox verification.
// Any mismatch or degenerate bbox produces an explicit placeholder failure instead of a wrong box.
func CaptureScreenshots(model *Model, findings []Finding, opts CaptureOptions) ([]Finding, CaptureSummary) {
	maxShots := opts.MaxScreenshots
	if maxShots <= 0 {
		maxShots = 30
	}
	shotsDir := filepath.Join(opts.OutDir, "screenshots")
	_ = os.MkdirAll(shotsDir, 0o755)

	compByUID := map[string]Component{}
	for _, c := range model.Components {
		compByUID[c.UID] = c
	}

	var summary CaptureSummary
	nonCrit := 0
	for i := range findings {
		f := &findings[i]
		isCritical := f.Severity == "P0" || f.Severity == "P1"
		if !isCritical && nonCrit >= maxShots {
			f.Screenshot = &ScreenshotRef{Status: "skipped", Reason: "截图数量已达上限"}
			summary.Skipped++
			continue
		}
		key, page, mismatch := chooseCropPage(*f, model, compByUID)
		var fallbackUIDs []string
		netOnly := len(f.Location.UIDs) == 0 && len(f.Location.Designators) == 0 && len(f.Location.Nets) > 0
		if page == nil && netOnly {
			if fk, fp, fu := chooseHighFanoutNetCrop(*f, model, compByUID); fp != nil {
				key, page, fallbackUIDs, mismatch = fk, fp, fu, false
			}
		}
		if page == nil {
			reason := "截图不可用（无几何数据）"
			failReason := "no geometry"
			if mismatch {
				reason = "截图不可用（页/器件不匹配）"
				failReason = "page/component mismatch"
			}
			f.Screenshot = &ScreenshotRef{Status: "failed", Reason: reason}
			summary.Failed++
			summary.Items = append(summary.Items, CaptureItem{ID: f.ID, Reason: failReason})
			continue
		}
		var uids []string
		var boxes []BBox
		if len(fallbackUIDs) > 0 {
			for _, u := range fallbackUIDs {
				if gc, ok := page.Components[u]; ok && isFiniteBox(gc.BBox) {
					uids = append(uids, u)
					boxes = append(boxes, *gc.BBox)
				}
			}
		} else {
			uids, boxes = collectCropBoxes(*f, *page, model, compByUID)
			if len(boxes) == 0 && netOnly {
				if fk, fp, fu := chooseHighFanoutNetCrop(*f, model, compByUID); fp != nil {
					key, page = fk, fp
					for _, u := range fu {
						if gc, ok := page.Components[u]; ok && isFiniteBox(gc.BBox) {
							uids = append(uids, u)
							boxes = append(boxes, *gc.BBox)
						}
					}
				}
			}
		}
		if page.SVGPath == "" {
			f.Screenshot = &ScreenshotRef{Status: "failed", Reason: "截图不可用（页面 SVG 缺失）"}
			summary.Failed++
			summary.Items = append(summary.Items, CaptureItem{ID: f.ID, Reason: "no page svg"})
			continue
		}
		svgAbs := filepath.Join(opts.OutDir, page.SVGPath)
		svgBytes, err := os.ReadFile(svgAbs)
		if err != nil {
			f.Screenshot = &ScreenshotRef{Status: "failed", Reason: "截图不可用（页面 SVG 缺失）"}
			summary.Failed++
			summary.Items = append(summary.Items, CaptureItem{ID: f.ID, Reason: "no page svg"})
			continue
		}
		svgText := string(svgBytes)
		if m := svgTagViewBoxRe.FindStringSubmatch(svgText); len(m) == 2 && page.SVGViewBox != "" {
			if normalizeViewBox(m[1]) != normalizeViewBox(page.SVGViewBox) {
				f.Screenshot = &ScreenshotRef{Status: "failed", Reason: "截图不可用（页面 SVG 与几何不匹配）"}
				summary.Failed++
				summary.Items = append(summary.Items, CaptureItem{ID: f.ID, Reason: "page svg viewBox mismatch"})
				continue
			}
		}
		if len(boxes) == 0 {
			f.Screenshot = &ScreenshotRef{Status: "failed", Reason: "截图不可用（BBox 缺失或非法）"}
			summary.Failed++
			summary.Items = append(summary.Items, CaptureItem{ID: f.ID, Reason: "no valid bbox"})
			continue
		}
		region := unionBoxes(boxes)
		if region == nil {
			f.Screenshot = &ScreenshotRef{Status: "failed", Reason: "截图不可用（BBox 非法）"}
			summary.Failed++
			summary.Items = append(summary.Items, CaptureItem{ID: f.ID, Reason: "invalid bbox"})
			continue
		}
		// If union exceeds 70% of the page area, fall back to the first component box.
		if page.PageWidth != nil && page.PageHeight != nil && *page.PageWidth > 0 && *page.PageHeight > 0 {
			if (region.MaxX-region.MinX)*(region.MaxY-region.MinY) > (*page.PageWidth)*(*page.PageHeight)*0.7 {
				first := boxes[0]
				region = &BBox{MinX: first.MinX, MinY: first.MinY, MaxX: first.MaxX, MaxY: first.MaxY}
			}
		}
		const pad = 40.0
		padded := BBox{MinX: region.MinX - pad, MinY: region.MinY - pad, MaxX: region.MaxX + pad, MaxY: region.MaxY + pad}
		croppedSVG, _ := cropSVGContent(svgText, padded, boxes, uids)
		relPath := filepath.ToSlash(filepath.Join("screenshots", f.ID+".svg"))
		if err := os.WriteFile(filepath.Join(opts.OutDir, relPath), []byte(croppedSVG), 0o644); err != nil {
			f.Screenshot = &ScreenshotRef{Status: "failed", Reason: "截图写入失败"}
			summary.Failed++
			summary.Items = append(summary.Items, CaptureItem{ID: f.ID, Reason: err.Error()})
			continue
		}
		var labels []string
		for _, u := range uids {
			if d := page.Components[u].Designator; d != "" {
				labels = append(labels, d)
			}
		}
		captionLabel := strings.Join(labels, "、")
		if captionLabel == "" && len(f.Location.Nets) > 0 {
			captionLabel = f.Location.Nets[0]
		}
		pageLabel := PageLabel(page.SchematicName, page.PageName)
		if pageLabel == "" {
			pageLabel = key
		}
		caption := fmt.Sprintf("%s · 红框为相关器件：%s", pageLabel, captionLabel)
		f.Screenshot = &ScreenshotRef{
			Status:  "ok",
			Path:    relPath,
			Page:    pageLabel,
			Caption: caption,
		}
		summary.Generated++
		if !isCritical {
			nonCrit++
		}
	}

	b, _ := json.MarshalIndent(summary, "", "  ")
	_ = os.WriteFile(filepath.Join(shotsDir, "index.json"), append(b, '\n'), 0o644)
	return findings, summary
}
