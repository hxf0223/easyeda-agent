package schreview

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
)

var (
	i2cNetRe         = regexp.MustCompile(`(?i)(^|[_-])(SCL|SDA)\d*([_-]|$)`)
	bootPinRe        = regexp.MustCompile(`(?i)^BOOT0?$`)
	diffPairSuffixRe = regexp.MustCompile(`(?i)^(.*?)([_-])(P|N|DP|DM)$`)
	diffPlusMinusRe  = regexp.MustCompile(`^(.+)([+-])$`)
	activeLowBaseRe  = regexp.MustCompile(`(?i)(BEEPER|BUZZER|BZ|RESET|NRST|RST|ENABLE|EN|CS|SS|INT|IRQ|ALERT|FAULT|MCLR|SHDN|PD|LED|KEY|BTN|WP|HOLD|CE|OE|WE|RD|WR|SYNC|TRIG|ACK|REQ|BUSY|READY|DRDY|LOCK|STAT|STATUS|PWR|POWER|MUTE|SLEEP|WAKE|BOOT)$`)
	uartTxRe         = regexp.MustCompile(`(?i)(^|[_-])(TX|TXD|TXO)\d*$`)
	uartRxRe         = regexp.MustCompile(`(?i)(^|[_-])(RX|RXD|RXI)\d*$`)
	swdioRe          = regexp.MustCompile(`(?i)(^|[_-])SWDIO\d*([_-]|$)`)
	swclkRe          = regexp.MustCompile(`(?i)(^|[_-])SWCLK\d*([_-]|$)`)
	dataNetEsdRe     = regexp.MustCompile(`(?i)(^|[_-])(DP|DM|DN|D\+|D-|USB|CANH|CANL|CANP|CANN|485A|485B|ETH|TXP|TXN|RXP|RXN)(\d*|$)`)
	esdDescRe        = regexp.MustCompile(`(?i)\bESD\b|\bTVS\b|静电保护|瞬态抑制`)
	normStripRe      = regexp.MustCompile(`[_-]`)
)

func evalInterfaceRules(ctx *lintCtx) {
	// R009: I2C pull-ups missing.
	for _, net := range ctx.model.Nets {
		if !i2cNetRe.MatchString(net.Name) {
			continue
		}
		if ctx.findResistorToPower(net.Name) != nil {
			continue
		}
		var array *Component
		for i := range ctx.model.Components {
			if ctx.model.Components[i].Category == "resistor_array" && hasPinOnNet(ctx.model.Components[i], net.Name) {
				array = &ctx.model.Components[i]
				break
			}
		}
		if array != nil {
			if ctx.enabled["R009"] {
				ctx.openQuestions = append(ctx.openQuestions, OpenQuestion{
					Question: fmt.Sprintf("%s 连接到排阻 %s，请确认排阻是否已提供上拉。", net.Name, array.Designator),
					Related:  []string{net.Name, array.Designator},
					Why:      "排阻内部拓扑无法从网表确定。",
					Source:   "R009",
				})
			}
			continue
		}
		ctx.add(mkFinding("R009", "P1", "medium", "interface",
			map[string]any{"net": net.Name},
			[]Evidence{netEv(net)},
			Location{Nets: []string{net.Name}}))
	}

	// R010: reset pull-up/down missing.
	for _, comp := range ctx.model.Components {
		if comp.Category == "connector" || comp.Category == "testpoint" || comp.Category == "mechanical" {
			continue
		}
		for _, pin := range comp.Pins {
			if pin.Net == "" || !matchesAnySegment(pin.Name, resetPinRe) {
				continue
			}
			if isPowerNetName(pin.Net) || isGroundNetName(pin.Net) {
				continue
			}
			has := false
			for _, c := range ctx.model.Components {
				if (c.Category != "resistor" && c.Category != "resistor_array") || !hasPinOnNet(c, pin.Net) {
					continue
				}
				if other := otherPinNet(c, pin.Net); other != "" && (isPowerNetName(other) || isGroundNetName(other)) {
					has = true
					break
				}
			}
			if !has {
				ctx.add(mkFinding("R010", "P2", "medium", "interface",
					map[string]any{"designator": comp.Designator, "pin": pin.Number},
					[]Evidence{pinEv(comp, pin)},
					Location{Designators: []string{comp.Designator}, UIDs: []string{comp.UID}, Nets: []string{pin.Net}},
					"pin:"+comp.UID+":"+pin.Number))
			}
		}
	}

	// R011: BOOT pin floating.
	for _, comp := range ctx.model.Components {
		for _, pin := range comp.Pins {
			if pin.Net != "" || !bootPinRe.MatchString(strings.TrimSpace(pin.Name)) {
				continue
			}
			ctx.add(mkFinding("R011", "P1", "high", "interface",
				map[string]any{"designator": comp.Designator, "pin": pin.Number},
				[]Evidence{pinEv(comp, pin)},
				Location{Designators: []string{comp.Designator}, UIDs: []string{comp.UID}},
				"pin:"+comp.UID+":"+pin.Number))
		}
	}

	// R014: incomplete differential pairs.
	evalR014(ctx)

	// R041: UART TX-TX / RX-RX same-direction connection.
	for _, net := range ctx.model.Nets {
		type ref struct {
			comp Component
			pin  Pin
		}
		var tx, rx []ref
		for _, comp := range ctx.model.Components {
			if comp.Category == "connector" || comp.Category == "testpoint" {
				continue
			}
			for _, pin := range comp.Pins {
				if pin.Net != net.Name {
					continue
				}
				pn := strings.TrimSpace(pin.Name)
				if uartTxRe.MatchString(pn) {
					tx = append(tx, ref{comp, pin})
				} else if uartRxRe.MatchString(pn) {
					rx = append(rx, ref{comp, pin})
				}
			}
		}
		var same []ref
		dir := ""
		if len(tx) >= 2 && len(rx) == 0 {
			same, dir = tx, "TX"
		} else if len(rx) >= 2 && len(tx) == 0 {
			same, dir = rx, "RX"
		}
		if dir == "" {
			continue
		}
		var ev []Evidence
		var des, uids []string
		for _, x := range same {
			ev = append(ev, pinEv(x.comp, x.pin))
			des = append(des, x.comp.Designator)
			uids = append(uids, x.comp.UID)
		}
		ctx.add(mkFinding("R041", "P1", "medium", "interface",
			map[string]any{"net": net.Name, "dir": dir},
			ev, Location{Designators: des, UIDs: uids, Nets: []string{net.Name}}))
	}

	// R044: CAN/RS-485 bus termination missing (strict).
	if ctx.strict {
		byNorm := map[string]string{}
		for _, n := range ctx.model.Nets {
			byNorm[normStripRe.ReplaceAllString(strings.ToUpper(n.Name), "")] = n.Name
		}
		normKeys := make([]string, 0, len(byNorm))
		for k := range byNorm {
			normKeys = append(normKeys, k)
		}
		sort.Strings(normKeys)
		seenPairs := map[string]bool{}
		for _, norm := range normKeys {
			name := byNorm[norm]
			for _, pair := range [][2]string{{"CANH", "CANL"}, {"CANP", "CANN"}, {"485A", "485B"}} {
				if !strings.HasSuffix(norm, pair[0]) {
					continue
				}
				other, ok := byNorm[strings.TrimSuffix(norm, pair[0])+pair[1]]
				if !ok {
					continue
				}
				key := name + "|" + other
				if other < name {
					key = other + "|" + name
				}
				if seenPairs[key] {
					continue
				}
				seenPairs[key] = true
				if ctx.findResistorBetween(name, other) != nil {
					continue
				}
				ctx.add(mkFinding("R044", "P3", "low", "interface",
					map[string]any{"netA": name, "netB": other},
					[]Evidence{{Kind: "net", Net: name, Pins: []string{}}, {Kind: "net", Net: other, Pins: []string{}}},
					Location{Nets: []string{name, other}}))
			}
		}
	}

	// R045: SWD debug pair incomplete (strict).
	if ctx.strict {
		var swdio, swclk []Net
		for _, n := range ctx.model.Nets {
			if swdioRe.MatchString(n.Name) {
				swdio = append(swdio, n)
			}
			if swclkRe.MatchString(n.Name) {
				swclk = append(swclk, n)
			}
		}
		var missing []Net
		if len(swdio) > 0 && len(swclk) == 0 {
			missing = swdio
		} else if len(swclk) > 0 && len(swdio) == 0 {
			missing = swclk
		}
		for _, n := range missing {
			ctx.add(mkFinding("R045", "P3", "low", "interface",
				map[string]any{"net": n.Name},
				[]Evidence{netEv(n)}, Location{Nets: []string{n.Name}}))
		}
	}

	// R046: reset pin tied directly to fixed rail.
	for _, comp := range ctx.model.Components {
		if (comp.Dnp != nil && *comp.Dnp) || comp.Category == "connector" || comp.Category == "testpoint" || comp.Category == "mechanical" {
			continue
		}
		for _, pin := range comp.Pins {
			if pin.Net == "" || !matchesAnySegment(pin.Name, resetPinRe) {
				continue
			}
			toGND := isGroundNetName(pin.Net)
			toPWR := !toGND && isPowerNetName(pin.Net)
			if !toGND && !toPWR {
				continue
			}
			sev, rail := "P1", "POWER"
			if toGND {
				sev, rail = "P0", "GND"
			}
			pn := pin.Name
			if pn == "" {
				pn = "—"
			}
			net := ctx.netByName[pin.Net]
			ctx.add(mkFinding("R046", sev, "medium", "interface",
				map[string]any{"designator": comp.Designator, "pin": pin.Number, "pinName": pn, "net": pin.Net, "rail": rail},
				[]Evidence{pinEv(comp, pin), netEv(netOrEmpty(net, pin.Net))},
				Location{Designators: []string{comp.Designator}, UIDs: []string{comp.UID}, Nets: []string{pin.Net}},
				"pin:"+comp.UID+":"+pin.Number))
		}
	}

	// R048: USB-C CC1/CC2 missing Rp/Rd or floating.
	cc1Re := regexp.MustCompile(`^CC1$`)
	cc2Re := regexp.MustCompile(`^CC2$`)
	for _, comp := range ctx.model.Components {
		if comp.Dnp != nil && *comp.Dnp {
			continue
		}
		cc1 := pinByName(comp, cc1Re)
		cc2 := pinByName(comp, cc2Re)
		if cc1 == nil || cc2 == nil {
			continue
		}
		for _, pin := range []*Pin{cc1, cc2} {
			floating := pin.Net == ""
			if !floating && (ctx.findResistorToPower(pin.Net) != nil || ctx.findResistorToGround(pin.Net) != nil) {
				continue
			}
			state := "no-resistor"
			if floating {
				state = "floating"
			}
			pn := pin.Name
			if pn == "" {
				pn = "—"
			}
			var locNets []string
			if pin.Net != "" {
				locNets = []string{pin.Net}
			}
			ctx.add(mkFinding("R048", "P1", "medium", "interface",
				map[string]any{"designator": comp.Designator, "pin": pin.Number, "pinName": pn, "state": state},
				[]Evidence{pinEv(comp, *pin)},
				Location{Designators: []string{comp.Designator}, UIDs: []string{comp.UID}, Nets: locNets},
				"pin:"+comp.UID+":"+pin.Number))
		}
	}

	// R054: connector data lines without ESD/TVS protection.
	seenNets := map[string]bool{}
	for _, comp := range ctx.model.Components {
		if comp.Category != "connector" {
			continue
		}
		for _, pin := range comp.Pins {
			if pin.Net == "" || seenNets[pin.Net] || isPowerNetName(pin.Net) || isGroundNetName(pin.Net) {
				continue
			}
			if !dataNetEsdRe.MatchString(pin.Net) {
				continue
			}
			seenNets[pin.Net] = true
			hasESD := false
			for _, t := range ctx.componentsTouching(pin.Net) {
				if t.Category == "tvs" || esdDescRe.MatchString(t.Description+" "+t.Name) {
					hasESD = true
					break
				}
			}
			if hasESD {
				continue
			}
			net := ctx.netByName[pin.Net]
			ctx.add(mkFinding("R054", "P2", "medium", "interface",
				map[string]any{"net": pin.Net, "designator": comp.Designator},
				[]Evidence{pinEv(comp, pin), netEv(netOrEmpty(net, pin.Net))},
				Location{Designators: []string{comp.Designator}, UIDs: []string{comp.UID}, Nets: []string{pin.Net}}))
		}
	}

	// R055: cross-power-domain direct connection without level shifting (strict).
	if ctx.strict {
		domainOf := func(comp Component) (float64, bool) {
			counts := map[float64]int{}
			for _, p := range comp.Pins {
				if p.Net == "" {
					continue
				}
				cls := ClassifyPinName(p.Name, p.PinType)
				if !cls.IsPower || cls.IsGround || cls.Kind == "reference" {
					continue
				}
				if v, ok := parseRailVoltage(p.Net); ok {
					counts[v]++
				}
			}
			if len(counts) == 0 {
				return 0, false
			}
			type kv struct {
				v float64
				c int
			}
			var arr []kv
			for v, c := range counts {
				arr = append(arr, kv{v, c})
			}
			sort.Slice(arr, func(i, j int) bool {
				if arr[i].c != arr[j].c {
					return arr[i].c > arr[j].c
				}
				return arr[i].v < arr[j].v
			})
			if len(arr) > 1 && arr[0].c == arr[1].c {
				return 0, false
			}
			return arr[0].v, true
		}
		for _, net := range ctx.model.Nets {
			if net.IsPower || net.IsGround || net.IsAuto || net.PinCount < 2 {
				continue
			}
			if ctx.countResistorsOn(net.Name) > 0 {
				continue
			}
			domains := map[float64]string{}
			for _, c := range ctx.componentsTouching(net.Name) {
				if c.Category != "ic" && c.Category != "regulator" {
					continue
				}
				if v, ok := domainOf(c); ok {
					domains[v] = c.Designator
				}
			}
			if len(domains) < 2 {
				continue
			}
			volts := make([]float64, 0, len(domains))
			for v := range domains {
				volts = append(volts, v)
			}
			sort.Float64s(volts)
			labels := make([]string, len(volts))
			for i, v := range volts {
				labels[i] = fmt.Sprintf("%gV", v)
			}
			ctx.add(mkFinding("R055", "P2", "low", "interface",
				map[string]any{"net": net.Name, "voltages": strings.Join(labels, " / ")},
				[]Evidence{netEv(net)}, Location{Nets: []string{net.Name}}))
		}
	}
}

func evalR014(ctx *lintCtx) {
	// Explicit differentialPairGroups from .enet.
	if ctx.model.Capabilities.HasDiffPairs && len(ctx.model.DifferentialPairs) > 0 {
		keys := make([]string, 0, len(ctx.model.DifferentialPairs))
		for k := range ctx.model.DifferentialPairs {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, name := range keys {
			group := ctx.model.DifferentialPairs[name]
			var members []any
			switch x := group.(type) {
			case []any:
				members = x
			case map[string]any:
				if arr, ok := x["nets"].([]any); ok {
					members = arr
				} else if arr, ok := x["members"].([]any); ok {
					members = arr
				} else {
					continue
				}
			default:
				continue
			}
			if len(members) <= 1 {
				ctx.add(mkFinding("R014", "P2", "high", "interface",
					map[string]any{"net": name},
					[]Evidence{{Kind: "net", Net: name, Pins: []string{}}},
					Location{Nets: []string{name}}))
			}
		}
	}

	nameSet := map[string]bool{}
	for _, n := range ctx.model.Nets {
		nameSet[n.Name] = true
	}
	for _, net := range ctx.model.Nets {
		m := diffPairSuffixRe.FindStringSubmatch(net.Name)
		if len(m) != 4 {
			continue
		}
		sfx := strings.ToUpper(m[3])
		alt := "N"
		switch sfx {
		case "N":
			alt = "P"
		case "DP":
			alt = "DM"
		case "DM":
			alt = "DP"
		}
		base := m[1] + m[2]
		if !nameSet[base+alt] && !nameSet[base+strings.ToLower(alt)] {
			ctx.add(mkFinding("R014", "P2", "medium", "interface",
				map[string]any{"net": net.Name},
				[]Evidence{netEv(net)},
				Location{Nets: []string{net.Name}}))
		}
	}
	for _, net := range ctx.model.Nets {
		if net.IsPower || net.IsGround || net.IsAuto {
			continue
		}
		m := diffPlusMinusRe.FindStringSubmatch(net.Name)
		if len(m) != 3 {
			continue
		}
		base, sign := m[1], m[2]
		// Active-low single-ended names (e.g. BEEPER-, RESET-, CS-) are not half differential pairs.
		if sign == "-" && (activeLowBaseRe.MatchString(base) || nameSet[base]) {
			continue
		}
		alt := base + "+"
		if sign == "+" {
			alt = base + "-"
		}
		if !nameSet[alt] {
			ctx.add(mkFinding("R014", "P2", "medium", "interface",
				map[string]any{"net": net.Name},
				[]Evidence{netEv(net)},
				Location{Nets: []string{net.Name}}))
		}
	}
}

func matchesAnySegment(pinName string, re *regexp.Regexp) bool {
	for _, seg := range PinNameSegments(pinName) {
		if re.MatchString(seg) {
			return true
		}
	}
	return false
}
