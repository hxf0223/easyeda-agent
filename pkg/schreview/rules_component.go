package schreview

import (
	"fmt"
	"math"
	"regexp"
	"strings"
)

var (
	opAmpDescRe      = regexp.MustCompile(`(?i)\bop[- ]?amp\b|运放`)
	opAmpInPinRe     = regexp.MustCompile(`(?i)^IN\d*[+-]?$|^IN[+-]\d*$`)
	logicInPinRe     = regexp.MustCompile(`(?i)^(IN|EN|CLK|RST)(\d+)?$`)
	gatePinRe        = regexp.MustCompile(`(?i)^(G|GATE)\d*$`)
	sourcePinRe      = regexp.MustCompile(`(?i)^(S|SOURCE)\d*$`)
	basePinRe        = regexp.MustCompile(`(?i)^(B|BASE)\d*$`)
	anodePinRe       = regexp.MustCompile(`^A\d*$`)
	cathodePinRe     = regexp.MustCompile(`^K\d*$`)
	optoAnodeRe      = regexp.MustCompile(`^(A|AN|ANODE|\+)$`)
	optoCathodeRe    = regexp.MustCompile(`^(K|CATH|CATHODE|-)$`)
	highSideDrvPinRe      = regexp.MustCompile(`(?i)^(HO|HG|GH)\d*$`)
	builtInCapResonatorRe = regexp.MustCompile(`(?i)内置(?:负载)?电容|built[- ]?in\s*(?:load\s*)?cap|internal\s*(?:load\s*)?cap|ceramic\s+resonator|陶瓷谐振器`)
)

func evalComponentRules(ctx *lintCtx) {
	// R012: crystal load capacitors missing.
	for _, comp := range ctx.model.Components {
		if comp.Category != "crystal" {
			continue
		}
		if hasActiveOscillatorPowerPin(comp) || hasBuiltInLoadCapResonator(comp) {
			continue
		}
		var missing []string
		for _, n := range componentNets(comp) {
			if isGroundNetName(n) || isPowerNetName(n) {
				continue
			}
			if ctx.findCapToGround(n) == nil {
				missing = append(missing, n)
			}
		}
		if len(missing) > 0 {
			ev := []Evidence{compEv(comp)}
			for _, n := range missing {
				ev = append(ev, Evidence{Kind: "net", Net: n, Pins: []string{}})
			}
			ctx.add(mkFinding("R012", "P2", "medium", "component",
				map[string]any{"designator": comp.Designator},
				ev, Location{Designators: []string{comp.Designator}, UIDs: []string{comp.UID}, Nets: missing}))
		}
	}

	// R013: LED series current-limiting resistor missing.
	for _, comp := range ctx.model.Components {
		if comp.Category != "led" {
			continue
		}
		nets := componentNets(comp)
		hasRes := false
		for _, n := range nets {
			if isGroundNetName(n) || isPowerNetName(n) {
				continue
			}
			if ctx.findSeriesResistor(n) != nil {
				hasRes = true
				break
			}
		}
		if !hasRes {
			ev := []Evidence{compEv(comp)}
			for _, n := range nets {
				ev = append(ev, Evidence{Kind: "net", Net: n, Pins: []string{}})
			}
			ctx.add(mkFinding("R013", "P1", "medium", "component",
				map[string]any{"designator": comp.Designator},
				ev, Location{Designators: []string{comp.Designator}, UIDs: []string{comp.UID}, Nets: nets}))
		}
	}

	// R027: unused op-amp channels (strict).
	if ctx.strict {
		for _, comp := range ctx.model.Components {
			if comp.Category != "ic" {
				continue
			}
			if !opAmpDescRe.MatchString(comp.Description + " " + comp.Name + " " + comp.LcscPartName) {
				continue
			}
			var floating []Pin
			var subjects []string
			for _, p := range comp.Pins {
				if p.Net == "" && opAmpInPinRe.MatchString(strings.TrimSpace(p.Name)) {
					floating = append(floating, p)
					subjects = append(subjects, "pin:"+comp.UID+":"+p.Number)
				}
			}
			if len(floating) > 0 {
				ev := make([]Evidence, 0, len(floating))
				for _, p := range floating {
					ev = append(ev, pinEv(comp, p))
				}
				ctx.add(mkFinding("R027", "P3", "medium", "component",
					map[string]any{"designator": comp.Designator},
					ev, Location{Designators: []string{comp.Designator}, UIDs: []string{comp.UID}}, subjects...))
			}
		}
	}

	// R028: unused logic gate inputs (strict).
	if ctx.strict {
		for _, comp := range ctx.model.Components {
			if comp.Category != "ic" {
				continue
			}
			for _, p := range comp.Pins {
				if p.Net != "" || !logicInPinRe.MatchString(strings.TrimSpace(p.Name)) {
					continue
				}
				ctx.add(mkFinding("R028", "P2", "medium", "component",
					map[string]any{"designator": comp.Designator, "pin": p.Number},
					[]Evidence{pinEv(comp, p)},
					Location{Designators: []string{comp.Designator}, UIDs: []string{comp.UID}},
					"pin:"+comp.UID+":"+p.Number))
			}
		}
	}

	// R030: MOSFET gate pull-down missing (skip push-pull bootstrap high-side gate drivers).
	for _, comp := range ctx.model.Components {
		if comp.Category != "mosfet" {
			continue
		}
		gate := pinByName(comp, gatePinRe)
		if gate == nil || gate.Net == "" {
			continue
		}
		source := pinByName(comp, sourcePinRe)
		sourceNet := ""
		if source != nil {
			sourceNet = source.Net
		}
		if isBootstrapHighSideDrive(ctx, gate.Net, sourceNet) {
			continue
		}
		refNets := map[string]bool{}
		if sourceNet != "" {
			refNets[sourceNet] = true
			if isGroundNetName(sourceNet) {
				for _, n := range ctx.model.Nets {
					if n.IsGround {
						refNets[n.Name] = true
					}
				}
			} else if isPowerNetName(sourceNet) {
				for _, n := range ctx.model.Nets {
					if n.IsPower {
						refNets[n.Name] = true
					}
				}
			}
		} else {
			for _, n := range ctx.model.Nets {
				if n.IsGround {
					refNets[n.Name] = true
				}
			}
		}
		hasPD := false
		for ref := range refNets {
			if ref != "" && ref != gate.Net && ctx.findResistorBetween(gate.Net, ref) != nil {
				hasPD = true
				break
			}
		}
		if !hasPD {
			ctx.add(mkFinding("R030", "P2", "medium", "component",
				map[string]any{"designator": comp.Designator, "pin": gate.Number},
				[]Evidence{pinEv(comp, *gate)},
				Location{Designators: []string{comp.Designator}, UIDs: []string{comp.UID}, Nets: []string{gate.Net}},
				"pin:"+comp.UID+":"+gate.Number))
		}
	}

	// R031: BJT base resistor missing.
	for _, comp := range ctx.model.Components {
		if comp.Category != "transistor" {
			continue
		}
		base := pinByName(comp, basePinRe)
		if base == nil || base.Net == "" {
			continue
		}
		if ctx.findSeriesResistor(base.Net) == nil {
			ctx.add(mkFinding("R031", "P2", "medium", "component",
				map[string]any{"designator": comp.Designator, "pin": base.Number},
				[]Evidence{pinEv(comp, *base)},
				Location{Designators: []string{comp.Designator}, UIDs: []string{comp.UID}, Nets: []string{base.Net}},
				"pin:"+comp.UID+":"+base.Number))
		}
	}

	// R032 & R039: relay coil flyback diode missing / reversed.
	for _, comp := range ctx.model.Components {
		if comp.Category != "relay" {
			continue
		}
		var coilPins []Pin
		for _, p := range comp.Pins {
			if strings.Contains(strings.ToUpper(p.Name), "COIL") {
				coilPins = append(coilPins, p)
			}
		}
		if len(coilPins) == 0 && len(comp.Pins) == 2 {
			coilPins = comp.Pins
		}
		seen := map[string]bool{}
		var coilNets []string
		for _, p := range coilPins {
			if p.Net != "" && !seen[p.Net] {
				seen[p.Net] = true
				coilNets = append(coilNets, p.Net)
			}
		}
		if len(coilNets) != 2 {
			continue
		}
		diode := ctx.findDiodeAcross(coilNets[0], coilNets[1])
		if diode == nil {
			var ev []Evidence
			for _, p := range coilPins {
				ev = append(ev, pinEv(comp, p))
			}
			for _, n := range coilNets {
				ev = append(ev, Evidence{Kind: "net", Net: n, Pins: []string{}})
			}
			ctx.add(mkFinding("R032", "P1", "medium", "component",
				map[string]any{"designator": comp.Designator},
				ev, Location{Designators: []string{comp.Designator}, UIDs: []string{comp.UID}, Nets: coilNets}))
			continue
		}
		anode := pinByName(*diode, anodePinRe)
		cathode := pinByName(*diode, cathodePinRe)
		if anode == nil || cathode == nil || anode.Net == "" || cathode.Net == "" {
			continue
		}
		powerNet := ""
		for _, n := range coilNets {
			if isPowerNetName(n) {
				powerNet = n
				break
			}
		}
		if powerNet != "" && anode.Net == powerNet {
			ctx.add(mkFinding("R039", "P1", "high", "component",
				map[string]any{"designator": comp.Designator},
				[]Evidence{pinEv(comp, coilPins[0]), pinEv(*diode, *anode), pinEv(*diode, *cathode)},
				Location{Designators: []string{comp.Designator, diode.Designator}, UIDs: []string{comp.UID, diode.UID}, Nets: coilNets}))
		}
	}

	// R035: two-pin passive with both pins on the same net.
	for _, comp := range ctx.model.Components {
		if len(comp.Pins) != 2 {
			continue
		}
		switch comp.Category {
		case "resistor", "capacitor", "inductor", "ferrite", "diode", "led", "crystal", "fuse", "tvs":
		default:
			continue
		}
		a, b := comp.Pins[0], comp.Pins[1]
		if a.Net == "" || a.Net != b.Net {
			continue
		}
		val := comp.RawValueString()
		if val == "" {
			val = comp.DisplayValue
		}
		if isZeroOhmValue(val) {
			continue
		}
		ctx.add(mkFinding("R035", "P2", "high", "connectivity",
			map[string]any{"designator": comp.Designator, "net": a.Net},
			[]Evidence{pinEv(comp, a), pinEv(comp, b)},
			Location{Designators: []string{comp.Designator}, UIDs: []string{comp.UID}, Nets: []string{a.Net}}))
	}

	// R037: LED polarity reversed (anode tied to ground).
	for _, comp := range ctx.model.Components {
		if comp.Category != "led" {
			continue
		}
		anode := pinByName(comp, anodePinRe)
		cathode := pinByName(comp, cathodePinRe)
		if anode == nil || cathode == nil || anode.Net == "" || cathode.Net == "" || anode.Net == cathode.Net {
			continue
		}
		if isGroundNetName(anode.Net) {
			ctx.add(mkFinding("R037", "P1", "high", "component",
				map[string]any{"designator": comp.Designator},
				[]Evidence{pinEv(comp, *anode), pinEv(comp, *cathode)},
				Location{Designators: []string{comp.Designator}, UIDs: []string{comp.UID}, Nets: []string{anode.Net, cathode.Net}}))
		}
	}

	// R038: polarized capacitor reversed.
	for _, comp := range ctx.model.Components {
		if comp.Category != "capacitor" {
			continue
		}
		var plus, minus *Pin
		for i := range comp.Pins {
			n := strings.TrimSpace(comp.Pins[i].Name)
			if n == "+" {
				plus = &comp.Pins[i]
			} else if n == "-" {
				minus = &comp.Pins[i]
			}
		}
		if plus == nil || minus == nil || plus.Net == "" || minus.Net == "" || plus.Net == minus.Net {
			continue
		}
		if isGroundNetName(plus.Net) || isPowerNetName(minus.Net) {
			ctx.add(mkFinding("R038", "P1", "high", "component",
				map[string]any{"designator": comp.Designator},
				[]Evidence{pinEv(comp, *plus), pinEv(comp, *minus)},
				Location{Designators: []string{comp.Designator}, UIDs: []string{comp.UID}, Nets: []string{plus.Net, minus.Net}}))
		}
	}

	// R043: optocoupler input series resistor missing.
	for _, comp := range ctx.model.Components {
		if comp.Category != "optocoupler" {
			continue
		}
		anode := pinByName(comp, optoAnodeRe)
		cathode := pinByName(comp, optoCathodeRe)
		if anode != nil && cathode != nil {
			var nets []string
			seen := map[string]bool{}
			for _, n := range []string{anode.Net, cathode.Net} {
				if n != "" && !isGroundNetName(n) && !seen[n] {
					seen[n] = true
					nets = append(nets, n)
				}
			}
			if len(nets) == 0 {
				continue
			}
			hasRes := false
			for _, n := range nets {
				if ctx.findSeriesResistor(n) != nil {
					hasRes = true
					break
				}
			}
			if !hasRes {
				ctx.add(mkFinding("R043", "P2", "medium", "component",
					map[string]any{"designator": comp.Designator},
					[]Evidence{pinEv(comp, *anode), pinEv(comp, *cathode)},
					Location{Designators: []string{comp.Designator}, UIDs: []string{comp.UID}, Nets: nets}))
			}
		} else if len(comp.Pins) == 4 {
			var p1, p2 *Pin
			for i := range comp.Pins {
				if comp.Pins[i].Number == "1" {
					p1 = &comp.Pins[i]
				} else if comp.Pins[i].Number == "2" {
					p2 = &comp.Pins[i]
				}
			}
			if p1 == nil || p2 == nil || p1.Net == "" || p2.Net == "" || p1.Net == p2.Net {
				continue
			}
			var nets []string
			for _, n := range []string{p1.Net, p2.Net} {
				if !isGroundNetName(n) {
					nets = append(nets, n)
				}
			}
			if len(nets) == 0 {
				continue
			}
			hasRes := false
			for _, n := range nets {
				if ctx.findSeriesResistor(n) != nil {
					hasRes = true
					break
				}
			}
			if !hasRes && ctx.enabled["R043"] {
				ctx.openQuestions = append(ctx.openQuestions, OpenQuestion{
					Question: fmt.Sprintf("光耦 %s 的 1/2 脚推定为输入侧，未发现限流电阻，请确认。", comp.Designator),
					Related:  []string{comp.Designator},
					Why:      "引脚名为数字，输入侧按常见 4 脚光耦引脚排列推测，需数据手册确认。",
					Source:   "R043",
				})
			}
		}
	}

	// R056: LED series current estimate outside 0.5–20 mA bounds.
	for _, comp := range ctx.model.Components {
		if comp.Category != "led" || (comp.Dnp != nil && *comp.Dnp) {
			continue
		}
		nets := componentNets(comp)
		var volt float64
		hasVolt := false
		railNet := ""
		for _, n := range nets {
			if isPowerNetName(n) {
				if v, ok := parseRailVoltage(n); ok {
					volt, hasVolt, railNet = v, true, n
					break
				}
			}
		}
		if !hasVolt {
			for _, n := range nets {
				if isGroundNetName(n) {
					continue
				}
				for _, c := range ctx.componentsTouching(n) {
					if c.UID == comp.UID || (c.Category != "ic" && c.Category != "regulator") {
						continue
					}
					for _, p := range c.Pins {
						if p.Net == "" {
							continue
						}
						if v, ok := parseRailVoltage(p.Net); ok {
							volt, hasVolt, railNet = v, true, n
							break
						}
					}
					if hasVolt {
						break
					}
				}
				if hasVolt {
					break
				}
			}
		}
		if !hasVolt {
			continue
		}
		var res *Component
		for _, n := range nets {
			if r := ctx.findSeriesResistor(n); r != nil {
				res = r
				break
			}
		}
		if res == nil {
			continue
		}
		var ohms float64
		hasOhms := false
		resVal := ""
		for _, cand := range []string{res.RawValueString(), res.Name, res.DisplayValue} {
			if o, ok := ParseResistance(cand); ok && o > 0 {
				ohms, hasOhms, resVal = o, true, cand
				break
			}
		}
		if !hasOhms {
			continue
		}
		iMax := (volt - 1.8) / ohms
		iMin := math.Max(0, (volt-3.3)/ohms)
		if iMax >= 0.0005 && iMin <= 0.02 {
			continue
		}
		desc := fmt.Sprintf(">20mA（估算 %.1fmA）", iMin*1000)
		if iMax < 0.0005 {
			desc = fmt.Sprintf("<0.5mA（估算 %.2fmA）", iMax*1000)
		}
		ctx.add(mkFinding("R056", "P3", "medium", "component",
			map[string]any{"designator": comp.Designator, "resistor": res.Designator, "net": railNet, "current": desc},
			[]Evidence{compEv(comp), {Kind: "component", UID: res.UID, Designator: res.Designator, Property: "Value", Value: resVal}},
			Location{Designators: []string{comp.Designator, res.Designator}, UIDs: []string{comp.UID, res.UID}, Nets: []string{railNet}}))
	}

	// R058: crystal nodes routed to connector/header.
	for _, comp := range ctx.model.Components {
		if comp.Category != "crystal" || hasActiveOscillatorPowerPin(comp) {
			continue
		}
		var bad []string
		for _, n := range componentNets(comp) {
			if isGroundNetName(n) || isPowerNetName(n) {
				continue
			}
			for _, t := range ctx.componentsTouching(n) {
				if t.UID != comp.UID && t.Category == "connector" {
					bad = append(bad, n)
					break
				}
			}
		}
		if len(bad) > 0 {
			ev := []Evidence{compEv(comp)}
			for _, n := range bad {
				ev = append(ev, Evidence{Kind: "net", Net: n, Pins: []string{}})
			}
			ctx.add(mkFinding("R058", "P3", "medium", "component",
				map[string]any{"designator": comp.Designator, "nets": strings.Join(bad, ", ")},
				ev, Location{Designators: []string{comp.Designator}, UIDs: []string{comp.UID}, Nets: bad}))
		}
	}

	// R059 (open question only): SWD header pinout has no universal standard.
	for _, comp := range ctx.model.Components {
		if comp.Category != "connector" {
			continue
		}
		hasIO, hasCLK := false, false
		for _, p := range comp.Pins {
			if swdioRe.MatchString(p.Net) {
				hasIO = true
			}
			if swclkRe.MatchString(p.Net) {
				hasCLK = true
			}
		}
		if hasIO && hasCLK {
			ctx.openQuestions = append(ctx.openQuestions, OpenQuestion{
				Question: fmt.Sprintf("调试排针 %s 含 SWDIO/SWCLK，请核对线序与调试器一致（SWD 排针无统一标准线序）。", comp.Designator),
				Related:  []string{comp.Designator},
				Why:      "线序接反可能损坏调试器或目标板，但网表无法证明线序对错。",
				Source:   "R059",
			})
		}
	}
}

func hasActiveOscillatorPowerPin(comp Component) bool {
	for _, p := range comp.Pins {
		if ClassifyPinName(p.Name, p.PinType).IsPower {
			return true
		}
	}
	return false
}

// hasBuiltInLoadCapResonator detects 3-pin ceramic resonators with a ground pin
// and explicit built-in load capacitance / ceramic-resonator metadata.
func hasBuiltInLoadCapResonator(comp Component) bool {
	if len(comp.Pins) != 3 {
		return false
	}
	hasGnd := false
	for _, p := range comp.Pins {
		if isGroundNetName(p.Net) || ClassifyPinName(p.Name, p.PinType).IsGround {
			hasGnd = true
			break
		}
	}
	if !hasGnd {
		return false
	}
	text := strings.Join([]string{comp.Description, comp.LcscPartName, comp.Name, comp.DeviceName}, " ")
	return builtInCapResonatorRe.MatchString(text)
}

// isBootstrapHighSideDrive detects push-pull high-side gate drive (HO*/HG*/GH* + non-ground source).
func isBootstrapHighSideDrive(ctx *lintCtx, gateNet, sourceNet string) bool {
	if sourceNet == "" || isGroundNetName(sourceNet) {
		return false
	}
	checkNet := func(net string) bool {
		for _, c := range ctx.componentsTouching(net) {
			if c.Category != "ic" && c.Category != "regulator" {
				continue
			}
			for _, p := range c.Pins {
				if p.Net != net {
					continue
				}
				for _, seg := range PinNameSegments(p.Name) {
					if highSideDrvPinRe.MatchString(seg) {
						return true
					}
				}
			}
		}
		return false
	}
	if checkNet(gateNet) {
		return true
	}
	// Trace across one series gate resistor.
	for _, c := range ctx.componentsTouching(gateNet) {
		if (c.Category != "resistor" && c.Category != "resistor_array") || len(c.Pins) != 2 {
			continue
		}
		if other := otherPinNet(c, gateNet); other != "" && other != sourceNet && checkNet(other) {
			return true
		}
	}
	return false
}
