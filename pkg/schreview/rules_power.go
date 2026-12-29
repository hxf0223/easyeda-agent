package schreview

import (
	"regexp"
	"strings"
)

var (
	fbPinRe        = regexp.MustCompile(`(?i)^(FB|VFB|FEEDBACK|ADJ)\d*$`)
	enPinRe        = regexp.MustCompile(`(?i)^(EN|ENABLE|SHDN|UVLO)\d*$`)
	outPinRe       = regexp.MustCompile(`(?i)^(OUT|VOUT|VO)\d*$`)
	swPinRe        = regexp.MustCompile(`(?i)^(SW|LX|PHASE)\d*$`)
	inPinRe        = regexp.MustCompile(`(?i)^(IN|VIN|VI)\d*$`)
	pwrOutPinRe    = regexp.MustCompile(`(?i)^(VOUT|VO\d*|V3|VCORE_OUT|\d+(\.\d+)?VOUT|3V3OUT|5VOUT)$`)
	coreCapPinRe   = regexp.MustCompile(`(?i)^(VCL|VCAP\d*|VCORE|VDDCORE|VREG)$`)
	vrefPinRe      = regexp.MustCompile(`(?i)^(VREF[+-]?[HLPN]?)(\d+)?$`)
	tpPrefixRe     = regexp.MustCompile(`(?i)^(TP|TEST)`)
	jumperWordRe   = regexp.MustCompile(`(?i)jumper|跳线|short`)
)

func evalPowerRules(ctx *lintCtx) {
	// R007: power nets without a source.
	for _, net := range ctx.model.Nets {
		if !net.IsPower || net.PowerKind == "reference" || net.IsGround || net.PinCount < 2 {
			continue
		}
		if !hasPowerSource(ctx, net.Name) {
			ctx.add(mkFinding("R007", "P2", "medium", "power",
				map[string]any{"net": net.Name},
				[]Evidence{netEv(net)},
				Location{Nets: []string{net.Name}}))
		}
	}

	// R008: IC decoupling missing.
	for _, comp := range ctx.model.Components {
		if comp.Category != "ic" && comp.Category != "regulator" {
			continue
		}
		for _, pin := range comp.Pins {
			if pin.Net == "" {
				continue
			}
			cls := ClassifyPinName(pin.Name, pin.PinType)
			if !cls.IsPower || cls.IsGround || cls.Kind == "reference" {
				continue
			}
			net := ctx.netByName[pin.Net]
			if net.PowerKind == "reference" {
				continue
			}
			if ctx.findCapToGroundOneHop(pin.Net) == nil {
				ctx.add(mkFinding("R008", "P2", "medium", "power",
					map[string]any{"designator": comp.Designator, "net": pin.Net},
					[]Evidence{pinEv(comp, pin), netEv(netOrEmpty(net, pin.Net))},
					Location{Designators: []string{comp.Designator}, UIDs: []string{comp.UID}, Nets: []string{pin.Net}},
					"pin:"+comp.UID+":"+pin.Number))
			}
		}
	}

	// R023: power input protection missing (trace power-path passives and upstream protected regulators).
	for _, net := range ctx.model.Nets {
		if !net.IsPower || net.IsGround {
			continue
		}
		hasConn := false
		for _, c := range ctx.componentsTouching(net.Name) {
			if c.Category == "connector" {
				hasConn = true
				break
			}
		}
		if !hasConn {
			continue
		}
		if hasRailProtection(ctx, net.Name) || isProtectedRegulatedOutput(ctx, net.Name, map[string]bool{}, 0) {
			continue
		}
		ctx.add(mkFinding("R023", "P3", "low", "power",
			map[string]any{"net": net.Name},
			[]Evidence{netEv(net)},
			Location{Nets: []string{net.Name}}))
	}

	// R025: test point on key rails (strict).
	if ctx.strict {
		for _, net := range ctx.model.Nets {
			if !net.IsPower || net.IsGround || net.PowerKind == "reference" {
				continue
			}
			hasTP := false
			for _, c := range ctx.componentsTouching(net.Name) {
				if c.Category == "testpoint" || tpPrefixRe.MatchString(c.Designator) {
					hasTP = true
					break
				}
			}
			if !hasTP {
				ctx.add(mkFinding("R025", "P3", "low", "readability",
					map[string]any{"net": net.Name},
					[]Evidence{netEv(net)},
					Location{Nets: []string{net.Name}}))
			}
		}
	}

	// R029: power/ground conflicts and 0-ohm rail shorts (excluding milliohm current-sense shunts).
	for _, net := range ctx.model.Nets {
		var pwrPins, gndPins []struct {
			comp Component
			pin  Pin
		}
		for _, comp := range ctx.model.Components {
			for _, pin := range comp.Pins {
				if pin.Net != net.Name {
					continue
				}
				cls := ClassifyPinName(pin.Name, pin.PinType)
				if cls.IsPower {
					pwrPins = append(pwrPins, struct {
						comp Component
						pin  Pin
					}{comp, pin})
				} else if cls.IsGround {
					gndPins = append(gndPins, struct {
						comp Component
						pin  Pin
					}{comp, pin})
				}
			}
		}
		if len(pwrPins) > 0 && len(gndPins) > 0 {
			var ev []Evidence
			var des, uids []string
			for _, x := range append(pwrPins, gndPins...) {
				ev = append(ev, pinEv(x.comp, x.pin))
				des = append(des, x.comp.Designator)
				uids = append(uids, x.comp.UID)
			}
			ctx.add(mkFinding("R029", "P0", "high", "power",
				map[string]any{"net": net.Name},
				ev, Location{Designators: des, UIDs: uids, Nets: []string{net.Name}}))
		}
	}
	for _, comp := range ctx.model.Components {
		if len(comp.Pins) != 2 {
			continue
		}
		val := strings.TrimSpace(comp.RawValueString())
		if val == "" {
			val = strings.TrimSpace(comp.DisplayValue)
		}
		// Milliohm current-sense shunts (e.g. 1mΩ, 0.5mR) are intentional measurement links, not 0Ω shorts.
		if isMilliohmShunt(val) {
			continue
		}
		if !isZeroOhmValue(val) && !jumperWordRe.MatchString(val) {
			continue
		}
		nets := componentNets(comp)
		if len(nets) != 2 || nets[0] == nets[1] {
			continue
		}
		if isPowerNetName(nets[0]) && isPowerNetName(nets[1]) {
			// VREF/VPP are reference nets, excluded from simple rail-to-rail short checks.
			if ctx.netByName[nets[0]].PowerKind == "reference" || ctx.netByName[nets[1]].PowerKind == "reference" {
				continue
			}
			ctx.add(mkFinding("R029", "P0", "high", "power",
				map[string]any{"net": nets[0] + " / " + nets[1]},
				[]Evidence{
					{Kind: "component", UID: comp.UID, Designator: comp.Designator, Property: "Value", Value: val},
					{Kind: "net", Net: nets[0], Pins: []string{}},
					{Kind: "net", Net: nets[1], Pins: []string{}},
				},
				Location{Designators: []string{comp.Designator}, UIDs: []string{comp.UID}, Nets: nets}))
		}
	}

	// R033: regulator feedback divider incomplete (allow 1 series damping resistor to divider node).
	for _, comp := range ctx.model.Components {
		if comp.Category != "regulator" {
			continue
		}
		for _, fb := range pinsByName(comp, fbPinRe) {
			if fb.Net == "" {
				continue
			}
			if ctx.countResistorsOn(fb.Net) >= 2 || hasSeriesDampingToDivider(ctx, fb.Net) {
				continue
			}
			ctx.add(mkFinding("R033", "P2", "medium", "power",
				map[string]any{"designator": comp.Designator, "pin": fb.Number},
				[]Evidence{pinEv(comp, fb)},
				Location{Designators: []string{comp.Designator}, UIDs: []string{comp.UID}, Nets: []string{fb.Net}}))
		}
	}

	// R034: regulator enable pin floating.
	for _, comp := range ctx.model.Components {
		if comp.Category != "regulator" {
			continue
		}
		for _, en := range pinsByName(comp, enPinRe) {
			if en.Net != "" {
				continue
			}
			ctx.add(mkFinding("R034", "P1", "medium", "power",
				map[string]any{"designator": comp.Designator, "pin": en.Number},
				[]Evidence{pinEv(comp, en)},
				Location{Designators: []string{comp.Designator}, UIDs: []string{comp.UID}},
				"pin:"+comp.UID+":"+en.Number))
		}
	}

	// R036: regulator output capacitor missing (also accept Buck SW -> L -> (D) -> C).
	for _, comp := range ctx.model.Components {
		if comp.Category != "regulator" {
			continue
		}
		outPins := pinsByName(comp, outPinRe)
		for _, out := range outPins {
			if out.Net == "" || isGroundNetName(out.Net) {
				continue
			}
			if ctx.findCapToGround(out.Net) != nil || hasBuckOutputCapViaInductor(ctx, comp, out.Net) {
				continue
			}
			ctx.add(mkFinding("R036", "P2", "medium", "power",
				map[string]any{"designator": comp.Designator, "pin": out.Number, "net": out.Net},
				[]Evidence{pinEv(comp, out)},
				Location{Designators: []string{comp.Designator}, UIDs: []string{comp.UID}, Nets: []string{out.Net}},
				"pin:"+comp.UID+":"+out.Number))
		}
		// If a Buck regulator has SW pin(s) and no explicit OUT pin, verify SW -> L -> C.
		if len(outPins) == 0 {
			for _, sw := range pinsByName(comp, swPinRe) {
				if sw.Net == "" || isGroundNetName(sw.Net) {
					continue
				}
				if hasBuckOutputCapViaInductor(ctx, comp, sw.Net) {
					continue
				}
				ctx.add(mkFinding("R036", "P2", "medium", "power",
					map[string]any{"designator": comp.Designator, "pin": sw.Number, "net": sw.Net},
					[]Evidence{pinEv(comp, sw)},
					Location{Designators: []string{comp.Designator}, UIDs: []string{comp.UID}, Nets: []string{sw.Net}},
					"pin:"+comp.UID+":"+sw.Number))
			}
		}
	}

	// R042: regulator input capacitor missing.
	for _, comp := range ctx.model.Components {
		if comp.Category != "regulator" {
			continue
		}
		for _, inp := range pinsByName(comp, inPinRe) {
			if inp.Net == "" || isGroundNetName(inp.Net) {
				continue
			}
			if ctx.findCapToGroundOneHop(inp.Net) != nil {
				continue
			}
			ctx.add(mkFinding("R042", "P2", "medium", "power",
				map[string]any{"designator": comp.Designator, "pin": inp.Number, "net": inp.Net},
				[]Evidence{pinEv(comp, inp)},
				Location{Designators: []string{comp.Designator}, UIDs: []string{comp.UID}, Nets: []string{inp.Net}},
				"pin:"+comp.UID+":"+inp.Number))
		}
	}

	// R047: multiple power outputs directly paralleled on one rail.
	for _, net := range ctx.model.Nets {
		if !net.IsPower || net.IsGround || net.PowerKind == "reference" {
			continue
		}
		var sources []Component
		for _, comp := range ctx.componentsTouching(net.Name) {
			if (comp.Dnp != nil && *comp.Dnp) || comp.Category == "connector" || comp.Category == "testpoint" {
				continue
			}
			isSrc := false
			for _, p := range comp.Pins {
				if p.Net != net.Name {
					continue
				}
				for _, seg := range PinNameSegments(p.Name) {
					if pwrOutPinRe.MatchString(seg) {
						isSrc = true
						break
					}
				}
				if isSrc {
					break
				}
			}
			if isSrc {
				sources = append(sources, comp)
			}
		}
		if len(sources) < 2 {
			continue
		}
		var des, uids []string
		ev := make([]Evidence, 0, len(sources)+1)
		for _, s := range sources {
			des = append(des, s.Designator)
			uids = append(uids, s.UID)
			ev = append(ev, compEv(s))
		}
		ev = append(ev, netEv(net))
		ctx.add(mkFinding("R047", "P1", "medium", "power",
			map[string]any{"net": net.Name, "designators": strings.Join(des, ", ")},
			ev, Location{Designators: des, UIDs: uids, Nets: []string{net.Name}}))
	}

	// R049: MCU core regulator pin needs local storage cap, not connector.
	for _, comp := range ctx.model.Components {
		if (comp.Dnp != nil && *comp.Dnp) || (comp.Category != "ic" && comp.Category != "regulator") {
			continue
		}
		for _, pin := range pinsByName(comp, coreCapPinRe) {
			if pin.Net == "" || isGroundNetName(pin.Net) {
				continue
			}
			hasCap := ctx.findCapToGround(pin.Net) != nil
			toConn := false
			for _, c := range ctx.componentsTouching(pin.Net) {
				if c.UID != comp.UID && c.Category == "connector" {
					toConn = true
					break
				}
			}
			if hasCap && !toConn {
				continue
			}
			pn := pin.Name
			if pn == "" {
				pn = "—"
			}
			net := ctx.netByName[pin.Net]
			ctx.add(mkFinding("R049", "P1", "medium", "power",
				map[string]any{"designator": comp.Designator, "pin": pin.Number, "pinName": pn, "net": pin.Net},
				[]Evidence{pinEv(comp, pin), netEv(netOrEmpty(net, pin.Net))},
				Location{Designators: []string{comp.Designator}, UIDs: []string{comp.UID}, Nets: []string{pin.Net}}))
		}
	}

	// R051: power-select header/jumper without defined default state.
	for _, comp := range ctx.model.Components {
		if comp.Dnp != nil && *comp.Dnp {
			continue
		}
		if comp.Category != "connector" && comp.Category != "ic" && comp.Category != "other" {
			continue
		}
		if len(comp.Pins) < 2 || len(comp.Pins) > 3 {
			continue
		}
		allPower := true
		seen := map[string]bool{}
		var distinct []string
		for _, p := range comp.Pins {
			if p.Net == "" || !isPowerNetName(p.Net) || isGroundNetName(p.Net) {
				allPower = false
				break
			}
			if !seen[p.Net] {
				seen[p.Net] = true
				distinct = append(distinct, p.Net)
			}
		}
		if !allPower || len(distinct) < 2 {
			continue
		}
		ev := []Evidence{compEv(comp)}
		for _, p := range comp.Pins {
			ev = append(ev, pinEv(comp, p))
		}
		ctx.add(mkFinding("R051", "P2", "medium", "power",
			map[string]any{"designator": comp.Designator, "nets": strings.Join(distinct, " / ")},
			ev, Location{Designators: []string{comp.Designator}, UIDs: []string{comp.UID}, Nets: distinct}))
	}

	// R052: VREFH/VREFL/VREF± without decoupling cap.
	for _, comp := range ctx.model.Components {
		if (comp.Dnp != nil && *comp.Dnp) || (comp.Category != "ic" && comp.Category != "regulator") {
			continue
		}
		for _, pin := range pinsByName(comp, vrefPinRe) {
			if pin.Net == "" || isGroundNetName(pin.Net) {
				continue
			}
			if ctx.findCapToGround(pin.Net) != nil {
				continue
			}
			pn := pin.Name
			if pn == "" {
				pn = "—"
			}
			ctx.add(mkFinding("R052", "P2", "medium", "power",
				map[string]any{"designator": comp.Designator, "pin": pin.Number, "pinName": pn, "net": pin.Net},
				[]Evidence{pinEv(comp, pin)},
				Location{Designators: []string{comp.Designator}, UIDs: []string{comp.UID}, Nets: []string{pin.Net}}))
		}
	}

	// R053: decoupling cap count below power-pin count (strict).
	if ctx.strict {
		for _, comp := range ctx.model.Components {
			if comp.Category != "ic" && comp.Category != "regulator" {
				continue
			}
			var powerPins []Pin
			railSet := map[string]bool{}
			for _, p := range comp.Pins {
				if p.Net == "" {
					continue
				}
				cls := ClassifyPinName(p.Name, p.PinType)
				if cls.IsPower && !cls.IsGround && cls.Kind != "reference" {
					powerPins = append(powerPins, p)
					railSet[p.Net] = true
				}
			}
			if len(powerPins) < 2 {
				continue
			}
			capUIDs := map[string]bool{}
			for rail := range railSet {
				for _, c := range ctx.model.Components {
					if c.Category != "capacitor" || !hasPinOnNet(c, rail) {
						continue
					}
					if other := otherPinNet(c, rail); other != "" && isGroundNetName(other) {
						capUIDs[c.UID] = true
					}
				}
			}
			if len(capUIDs) >= len(powerPins) {
				continue
			}
			ev := []Evidence{compEv(comp)}
			for _, p := range powerPins {
				ev = append(ev, pinEv(comp, p))
			}
			ctx.add(mkFinding("R053", "P3", "low", "power",
				map[string]any{"designator": comp.Designator, "pins": len(powerPins), "caps": len(capUIDs)},
				ev, Location{Designators: []string{comp.Designator}, UIDs: []string{comp.UID}, Nets: sortedKeys(railSet)}))
		}
	}
}

func netOrEmpty(n Net, name string) Net {
	if n.Name != "" {
		return n
	}
	return Net{Name: name, Pins: []NetPinRef{}}
}

func isPowerJumper(comp Component) bool {
	if len(comp.Pins) < 2 || len(comp.Pins) > 3 {
		return false
	}
	switch comp.Category {
	case "resistor", "resistor_array", "capacitor", "inductor", "ferrite", "fuse", "diode", "led", "crystal", "switch":
		return false
	}
	for _, p := range comp.Pins {
		if p.Net == "" || !isPowerNetName(p.Net) || isGroundNetName(p.Net) {
			return false
		}
	}
	return true
}

// isPowerPathTwoPin reports whether comp is a 2-pin series power-path element
// (inductor, ferrite, fuse, diode, switch, or 0Ω/milliohm current-sense shunt)
// that may legitimately bridge unnamed ($) switching or sense nodes between a
// regulator/connector and a named power rail.
func isPowerPathTwoPin(comp Component) bool {
	if len(comp.Pins) != 2 {
		return false
	}
	switch comp.Category {
	case "inductor", "ferrite", "fuse", "diode", "switch":
		return true
	case "resistor":
		val := strings.TrimSpace(comp.RawValueString())
		if val == "" {
			val = strings.TrimSpace(comp.DisplayValue)
		}
		return isZeroOhmValue(val) || isMilliohmShunt(val)
	default:
		return false
	}
}

func hasRailProtection(ctx *lintCtx, startNet string) bool {
	if startNet == "" || isGroundNetName(startNet) {
		return false
	}
	visited := map[string]bool{startNet: true}
	frontier := []string{startNet}
	for depth := 0; depth <= 4 && len(frontier) > 0; depth++ {
		var next []string
		for _, net := range frontier {
			touching := ctx.componentsTouching(net)
			for _, c := range touching {
				if c.Category == "fuse" || c.Category == "tvs" {
					return true
				}
			}
			if depth == 4 {
				continue
			}
			for _, c := range touching {
				if !isPowerPathTwoPin(c) {
					continue
				}
				other := otherPinNet(c, net)
				if other == "" || isGroundNetName(other) || visited[other] {
					continue
				}
				visited[other] = true
				next = append(next, other)
			}
		}
		frontier = next
	}
	return false
}

func pinMatchesAny(pin Pin, res ...*regexp.Regexp) bool {
	for _, seg := range PinNameSegments(pin.Name) {
		for _, re := range res {
			if re.MatchString(seg) {
				return true
			}
		}
	}
	return false
}

func isProtectedRegulatedOutput(ctx *lintCtx, railNet string, visited map[string]bool, depth int) bool {
	if depth > 4 || railNet == "" || isGroundNetName(railNet) || visited[railNet] {
		return false
	}
	visited[railNet] = true

	// Find candidate nets feeding railNet: railNet itself (direct LDO/reg OUT) or up to
	// 2 hops backwards across power-path elements (e.g. Buck SW -> L -> [D] -> railNet).
	seenBack := map[string]bool{railNet: true}
	frontier := []string{railNet}
	for hop := 0; hop <= 2 && len(frontier) > 0; hop++ {
		var next []string
		for _, curNet := range frontier {
			for _, c := range ctx.componentsTouching(curNet) {
				if c.Category == "regulator" {
					isDriver := false
					for _, p := range c.Pins {
						if p.Net != curNet {
							continue
						}
						if hop == 0 && pinMatchesAny(p, outPinRe, pwrOutPinRe) {
							isDriver = true
							break
						}
						if hop > 0 && pinMatchesAny(p, swPinRe, outPinRe, pwrOutPinRe) {
							isDriver = true
							break
						}
					}
					if isDriver {
						for _, p := range c.Pins {
							if p.Net == "" || p.Net == railNet || isGroundNetName(p.Net) {
								continue
							}
							isIn := pinMatchesAny(p, inPinRe)
							if !isIn {
								cls := ClassifyPinName(p.Name, p.PinType)
								isIn = cls.IsPower && !cls.IsGround && !pinMatchesAny(p, outPinRe, pwrOutPinRe, swPinRe)
							}
							if !isIn {
								continue
							}
							if hasRailProtection(ctx, p.Net) || isProtectedRegulatedOutput(ctx, p.Net, visited, depth+1) {
								return true
							}
						}
					}
				}
				if hop < 2 && isPowerPathTwoPin(c) {
					other := otherPinNet(c, curNet)
					if other != "" && !isGroundNetName(other) && !seenBack[other] {
						seenBack[other] = true
						next = append(next, other)
					}
				}
			}
		}
		frontier = next
	}
	return false
}

func hasPowerSource(ctx *lintCtx, start string) bool {
	visited := map[string]bool{start: true}
	frontier := []string{start}
	for depth := 0; depth <= 5 && len(frontier) > 0; depth++ {
		var next []string
		for _, net := range frontier {
			for _, comp := range ctx.componentsTouching(net) {
				if isSourceComponent(comp) {
					return true
				}
				for _, p := range comp.Pins {
					if p.Net != net {
						continue
					}
					for _, seg := range PinNameSegments(p.Name) {
						if powerSourceRe.MatchString(seg) {
							return true
						}
					}
				}
				if isPowerJumper(comp) {
					for _, p := range comp.Pins {
						if p.Net == "" || p.Net == net || visited[p.Net] || strings.HasPrefix(p.Net, "$") {
							continue
						}
						visited[p.Net] = true
						next = append(next, p.Net)
					}
					continue
				}
				powerPath := isPowerPathTwoPin(comp)
				if !powerPath && !isPassiveTwoPin(comp) {
					continue
				}
				other := otherPinNet(comp, net)
				if other == "" || visited[other] || isGroundNetName(other) {
					continue
				}
				if strings.HasPrefix(other, "$") && !powerPath {
					continue
				}
				visited[other] = true
				next = append(next, other)
			}
		}
		frontier = next
	}
	return false
}

// hasSeriesDampingToDivider allows FB -> 1 series resistor -> divider node (>= 2 resistors).
func hasSeriesDampingToDivider(ctx *lintCtx, fbNet string) bool {
	for _, comp := range ctx.model.Components {
		if (comp.Category != "resistor" && comp.Category != "resistor_array") || !hasPinOnNet(comp, fbNet) {
			continue
		}
		other := otherPinNet(comp, fbNet)
		if other == "" || isGroundNetName(other) || isPowerNetName(other) {
			continue
		}
		// Require at least 2 additional resistors besides the series damping resistor itself (total >= 3).
		if ctx.countResistorsOn(other) >= 3 {
			return true
		}
	}
	return false
}

// hasBuckOutputCapViaInductor traces SW/OUT -> inductor/ferrite -> optional catch diode -> cap to GND.
func hasBuckOutputCapViaInductor(ctx *lintCtx, _ Component, startNet string) bool {
	for _, comp := range ctx.model.Components {
		if (comp.Category != "inductor" && comp.Category != "ferrite") || len(comp.Pins) != 2 {
			continue
		}
		if !hasPinOnNet(comp, startNet) {
			continue
		}
		other := otherPinNet(comp, startNet)
		if other == "" || isGroundNetName(other) {
			continue
		}
		if ctx.findCapToGround(other) != nil {
			return true
		}
		// One optional diode/ferrite hop after inductor to output filter bank.
		for _, hop := range ctx.model.Components {
			if (hop.Category != "diode" && hop.Category != "ferrite" && hop.Category != "inductor") || len(hop.Pins) != 2 {
				continue
			}
			if !hasPinOnNet(hop, other) {
				continue
			}
			after := otherPinNet(hop, other)
			if after != "" && !isGroundNetName(after) && ctx.findCapToGround(after) != nil {
				return true
			}
		}
	}
	return false
}
