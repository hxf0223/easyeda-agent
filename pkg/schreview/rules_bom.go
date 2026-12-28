package schreview

import (
	"fmt"
	"sort"
	"strings"
)

func isParametricPassiveCategory(cat string) bool {
	switch cat {
	case "resistor", "capacitor", "inductor", "crystal":
		return true
	default:
		return false
	}
}

func hasPartIdentity(comp Component) bool {
	if mp := strings.TrimSpace(comp.ManufacturerPart); mp != "" && !IsPlaceholderValue(mp) {
		return true
	}
	if sp := strings.TrimSpace(comp.SupplierPart); sp != "" && !IsPlaceholderValue(sp) {
		return true
	}
	return false
}

func evalBomRules(ctx *lintCtx, caps InputCapabilities, skip func(ruleID, reason string)) {
	// R016: missing/placeholder raw Value.
	if !caps.HasRawValue {
		skip("R016", "input lacks raw Value field (degraded IR)")
	} else {
		for _, comp := range ctx.model.Components {
			if comp.Category == "connector" || comp.Category == "testpoint" || comp.Category == "mechanical" {
				continue
			}
			if comp.Dnp != nil && *comp.Dnp {
				continue
			}
			rawTrim := strings.TrimSpace(comp.RawValueString())
			if rawTrim != "" && !comp.ValuePlaceholder {
				continue
			}
			// Part-number components (IC/MOSFET/diode/TVS/regulator/LED/etc.) in standard
			// libraries commonly leave Value empty and identify themselves via MPN or LCSC
			// supplier part. Keep explicit placeholders (e.g. "TBD"/"?") and parametric
			// passives strictly checked.
			if rawTrim == "" && !isParametricPassiveCategory(comp.Category) && hasPartIdentity(comp) {
				continue
			}
			val := "—"
			if comp.RawValue != nil {
				val = *comp.RawValue
			}
			if comp.DnpCandidate {
				disp := val
				if disp == "" {
					disp = "空"
				}
				ctx.openQuestions = append(ctx.openQuestions, OpenQuestion{
					Question: fmt.Sprintf("%s 的 Value 为 %s，且未加入 BOM，是否为 DNP？", comp.Designator, disp),
					Related:  []string{comp.Designator},
					Why:      "只有 Add into BOM=false，缺少显式 DNP 属性。",
					Source:   "R016",
				})
				continue
			}
			if !comp.AddIntoBom {
				continue
			}
			inBom := "no"
			sev, conf := "P2", "high"
			if ctx.bom.Available {
				for _, r := range ctx.bom.ByDesignator[comp.Designator] {
					rv := strings.TrimSpace(r.Value)
					if rv != "" && !IsPlaceholderValue(rv) && !packageCodeRe.MatchString(strings.ToUpper(rv)) {
						inBom, sev, conf = "yes", "P3", "medium"
						break
					}
				}
			}
			ctx.add(mkFinding("R016", sev, conf, "component",
				map[string]any{"designator": comp.Designator, "value": val, "inBom": inBom},
				[]Evidence{{Kind: "component", UID: comp.UID, Designator: comp.Designator, Property: "Value", Value: comp.RawValue}},
				Location{Designators: []string{comp.Designator}, UIDs: []string{comp.UID}}))
		}
	}

	// R017: missing footprint.
	for _, comp := range ctx.model.Components {
		if !comp.ConvertToPcb || strings.TrimSpace(comp.Footprint) != "" {
			continue
		}
		ctx.add(mkFinding("R017", "P1", "high", "component",
			map[string]any{"designator": comp.Designator},
			[]Evidence{compEv(comp)},
			Location{Designators: []string{comp.Designator}, UIDs: []string{comp.UID}}))
	}

	// R018: BOM/PCB flag combinations.
	if !caps.HasBomFlags {
		skip("R018", "input lacks Add into BOM / Convert to PCB flags (degraded IR)")
	} else {
		for _, comp := range ctx.model.Components {
			if comp.Category == "mechanical" || comp.Category == "testpoint" {
				continue
			}
			if comp.AddIntoBom && !comp.ConvertToPcb {
				ctx.add(mkFinding("R018", "P3", "medium", "component",
					map[string]any{"designator": comp.Designator},
					[]Evidence{compEv(comp)},
					Location{Designators: []string{comp.Designator}, UIDs: []string{comp.UID}}))
			} else if !comp.AddIntoBom && comp.ConvertToPcb {
				ctx.add(mkFinding("R018", "P3", "medium", "component",
					map[string]any{"designator": comp.Designator},
					[]Evidence{compEv(comp)},
					Location{Designators: []string{comp.Designator}, UIDs: []string{comp.UID}}))
			} else if !comp.AddIntoBom && !comp.ConvertToPcb && (comp.Dnp == nil || !*comp.Dnp) {
				connected := false
				for _, p := range comp.Pins {
					if p.Net != "" {
						connected = true
						break
					}
				}
				if connected {
					ctx.add(mkFinding("R018", "P2", "medium", "component",
						map[string]any{"designator": comp.Designator},
						[]Evidence{compEv(comp)},
						Location{Designators: []string{comp.Designator}, UIDs: []string{comp.UID}}))
				}
			}
		}
	}

	// R019: missing supplier part.
	if !caps.HasPartMetadata {
		skip("R019", "input lacks supplier/manufacturer part metadata (degraded IR)")
	} else {
		for _, comp := range ctx.model.Components {
			if !comp.AddIntoBom || strings.TrimSpace(comp.SupplierPart) != "" {
				continue
			}
			ctx.add(mkFinding("R019", "P3", "medium", "component",
				map[string]any{"designator": comp.Designator},
				[]Evidence{compEv(comp)},
				Location{Designators: []string{comp.Designator}, UIDs: []string{comp.UID}}))
		}
	}

	// R026: BOM/netlist consistency.
	bomRes := CompareBOM(ctx.model, ctx.bom)
	if !bomRes.Available {
		reason := bomRes.Reason
		if reason == "" {
			reason = "unavailable"
		}
		skip("R026", "bom "+reason)
	} else {
		compByDes := map[string]Component{}
		for _, c := range ctx.model.Components {
			if c.Designator != "" {
				if _, ok := compByDes[c.Designator]; !ok {
					compByDes[c.Designator] = c
				}
			}
		}
		for _, issue := range bomRes.Issues {
			sev := "P2"
			if issue.Kind == "supplier-mismatch" {
				sev = "P3"
			}
			ev := []Evidence{{Kind: "bom", Designators: issue.Designators, Detail: issue.Detail}}
			var uids []string
			for _, d := range issue.Designators {
				if c, ok := compByDes[d]; ok {
					uids = append(uids, c.UID)
					ev = append(ev, compEv(c))
				}
			}
			ctx.add(mkFinding("R026", sev, "high", "bom",
				map[string]any{"detail": issue.Detail},
				ev, Location{Designators: issue.Designators, UIDs: uids}))
		}
	}

	// R050: same supplier/manufacturer part with multiple distinct values.
	if !caps.HasPartMetadata && !ctx.bom.Available {
		skip("R050", "input lacks part metadata and BOM (degraded IR)")
	} else {
		type valGroup struct {
			vals map[string]string
			des  map[string]bool
		}
		groups := map[string]*valGroup{}
		normVal := func(v string) string {
			v = strings.ToLower(strings.TrimSpace(v))
			v = strings.ReplaceAll(v, "µ", "u")
			v = strings.ReplaceAll(v, "μ", "u")
			return strings.Join(strings.Fields(v), "")
		}
		add := func(part, val, des string) {
			p := strings.TrimSpace(part)
			nv := normVal(val)
			if p == "" || nv == "" || IsPlaceholderValue(nv) || packageCodeRe.MatchString(strings.ToUpper(nv)) || des == "" {
				return
			}
			g, ok := groups[p]
			if !ok {
				g = &valGroup{vals: map[string]string{}, des: map[string]bool{}}
				groups[p] = g
			}
			if _, exists := g.vals[nv]; !exists {
				g.vals[nv] = strings.TrimSpace(val)
			}
			g.des[des] = true
		}
		for _, c := range ctx.model.Components {
			if !c.AddIntoBom || (c.Dnp != nil && *c.Dnp) {
				continue
			}
			raw := c.RawValueString()
			add(c.SupplierPart, raw, c.Designator)
			add(c.ManufacturerPart, raw, c.Designator)
		}
		if ctx.bom.Available {
			for _, r := range ctx.bom.Rows {
				for _, d := range r.Designators {
					add(r.SupplierPart, r.ExplicitValue, d)
					add(r.MPN, r.ExplicitValue, d)
				}
			}
		}
		compByDes := map[string]Component{}
		for _, c := range ctx.model.Components {
			if c.Designator != "" {
				if _, ok := compByDes[c.Designator]; !ok {
					compByDes[c.Designator] = c
				}
			}
		}
		parts := make([]string, 0, len(groups))
		for p := range groups {
			parts = append(parts, p)
		}
		sort.Strings(parts)
		seenSets := map[string]bool{}
		for _, p := range parts {
			g := groups[p]
			if len(g.vals) < 2 {
				continue
			}
			des := sortedKeys(g.des)
			setKey := strings.Join(des, "|")
			if seenSets[setKey] {
				continue
			}
			seenSets[setKey] = true
			vk := make([]string, 0, len(g.vals))
			for k := range g.vals {
				vk = append(vk, k)
			}
			sort.Strings(vk)
			vals := make([]string, len(vk))
			for i, k := range vk {
				vals[i] = g.vals[k]
			}
			valStr := strings.Join(vals, " / ")
			ev := []Evidence{{Kind: "bom", Designators: des, Detail: p + ": " + valStr}}
			var uids []string
			for _, d := range des {
				if c, ok := compByDes[d]; ok {
					uids = append(uids, c.UID)
					ev = append(ev, compEv(c))
				}
			}
			ctx.add(mkFinding("R050", "P1", "medium", "bom",
				map[string]any{"part": p, "values": valStr, "designators": strings.Join(des, ", ")},
				ev, Location{Designators: des, UIDs: uids}))
		}
	}
}
