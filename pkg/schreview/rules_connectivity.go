package schreview

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
)

var (
	controlPinNameRe = regexp.MustCompile(`(?i)^(EN|ENABLE|RST|RESET|NRST|CLK|CS|INT|BOOT|BOOT0)(\d+)?$`)
	sbuPinNameRe     = regexp.MustCompile(`(?i)^SBU\d*$`)
	optPowerOutPinRe = regexp.MustCompile(`(?i)^(VOUT|VO\d*|VBUS|\d+(\.\d+)?V\d*OUT)$`)
	earthGroundRe    = regexp.MustCompile(`(?i)^(EARTH|CHASSIS|FG)([_-]|$)`)
	portStyleNameRe  = regexp.MustCompile(`^[A-Za-z]{1,4}\d+$`)
	pairSuffixRe          = regexp.MustCompile(`(?i)^(.*?)(MISO|MOSI|SDI|SDO|TXD|RXD|DP|DM|DN|SCL|SDA|POS|NEG|TX|RX|P|N|H|L|A|B|\+|-)$`)
	delimitedPairSuffixRe = regexp.MustCompile(`(?i)^(.*?[_-])(IN|OUT|A|K|DI|DO|SI|SO)$`)
	delimitedPairPrefixRe = regexp.MustCompile(`(?i)^(HSE|LSE|HSI|LSI|TX|RX|DP|DM|DN|MISO|MOSI|SDI|SDO|SCL|SDA|POS|NEG)([_-].+)$`)
	enumSuffixRe          = regexp.MustCompile(`(?i)^(.*?[_-])(A|B|C|U|V|W|R|G|X|Y|Z)$`)
	digitSkeletonRe  = regexp.MustCompile(`\d+`)
	trailingDigitsRe = regexp.MustCompile(`\d+$`)
	autoShortNameRe  = regexp.MustCompile(`(?i)^[A-Z]{1,3}\d{3,}$`)
)

func evalConnectivityRules(ctx *lintCtx) {
	// R001: single-pin nets.
	for _, net := range ctx.model.Nets {
		if net.PinCount != 1 || len(net.Pins) == 0 {
			continue
		}
		p := net.Pins[0]
		comp, hasComp := ctx.compByUID[p.UID]
		prefix := ExtractDesignatorPrefix(comp.Designator)
		if comp.Category == "testpoint" || comp.Category == "antenna" ||
			prefix == "TP" || prefix == "TEST" || prefix == "ANT" || prefix == "JMP" {
			continue
		}
		if comp.Category == "connector" && len(comp.Pins) == 1 {
			continue
		}
		ev := []Evidence{netEv(net)}
		if hasComp {
			found := false
			for _, cp := range comp.Pins {
				if cp.Number == p.Pin {
					ev = append(ev, pinEv(comp, cp))
					found = true
					break
				}
			}
			if !found {
				ev = append(ev, Evidence{Kind: "net", Net: net.Name})
			}
		} else {
			ev = append(ev, Evidence{Kind: "net", Net: net.Name})
		}
		ctx.add(mkFinding("R001", "P2", "high", "connectivity",
			map[string]any{"net": net.Name, "designator": p.Designator, "pin": p.Pin},
			ev,
			Location{Designators: []string{p.Designator}, UIDs: []string{p.UID}, Nets: []string{net.Name}},
			"net:"+net.Name))
	}

	// R002: floating pins.
	for _, comp := range ctx.model.Components {
		for _, pin := range comp.Pins {
			if pin.Net != "" || pin.NoConnect {
				continue
			}
			if isNcPinName(pin.Name) {
				ctx.openQuestions = append(ctx.openQuestions, OpenQuestion{
					Question: fmt.Sprintf("%s.%s 引脚名为 %s，是否为故意不接？", comp.Designator, pin.Number, pin.Name),
					Related:  []string{comp.Designator + "." + pin.Number},
					Why:      "引脚名暗示 NC，但缺少 noConnect 标记。",
					Source:   "R002",
				})
				continue
			}
			if sbuPinNameRe.MatchString(strings.TrimSpace(pin.Name)) {
				ctx.openQuestions = append(ctx.openQuestions, OpenQuestion{
					Question: fmt.Sprintf("%s.%s（%s）悬空，若仅使用 USB2.0 可忽略，请确认。", comp.Designator, pin.Number, pin.Name),
					Related:  []string{comp.Designator + "." + pin.Number},
					Why:      "Type-C SBU 引脚在 USB2.0 应用中通常不连接。",
					Source:   "R002",
				})
				continue
			}
			isCtrl := false
			for _, seg := range PinNameSegments(pin.Name) {
				if controlPinNameRe.MatchString(seg) {
					isCtrl = true
					break
				}
			}
			sev := "P2"
			if isCtrl {
				sev = "P1"
			}
			conf := "medium"
			if ctx.model.PinsAvailable {
				conf = "high"
			}
			pn := pin.Name
			if pn == "" {
				pn = "—"
			}
			ctx.add(mkFinding("R002", sev, conf, "connectivity",
				map[string]any{"designator": comp.Designator, "pin": pin.Number, "pinName": pn},
				[]Evidence{pinEv(comp, pin)},
				Location{Designators: []string{comp.Designator}, UIDs: []string{comp.UID}},
				"pin:"+comp.UID+":"+pin.Number))
		}
	}

	// R003: duplicate designators.
	byDes := map[string][]Component{}
	for _, comp := range ctx.model.Components {
		if comp.Designator != "" {
			byDes[comp.Designator] = append(byDes[comp.Designator], comp)
		}
	}
	desKeys := make([]string, 0, len(byDes))
	for k := range byDes {
		desKeys = append(desKeys, k)
	}
	sort.Strings(desKeys)
	for _, des := range desKeys {
		comps := byDes[des]
		if len(comps) < 2 {
			continue
		}
		allGroup := true
		groupSet := map[string]bool{}
		for _, c := range comps {
			if c.GroupID == "" {
				allGroup = false
				break
			}
			groupSet[c.GroupID] = true
		}
		if allGroup && len(groupSet) == 1 {
			continue
		}
		sameDev := true
		if comps[0].Device != "" {
			for _, c := range comps[1:] {
				if c.Device != comps[0].Device {
					sameDev = false
					break
				}
			}
		} else {
			sameDev = false
		}
		if !sameDev && comps[0].ManufacturerPart != "" {
			sameDev = true
			for _, c := range comps[1:] {
				if c.ManufacturerPart != comps[0].ManufacturerPart {
					sameDev = false
					break
				}
			}
		}
		disjoint := false
		if sameDev {
			disjoint = true
			sets := make([]map[string]bool, len(comps))
			for i, c := range comps {
				s := map[string]bool{}
				for _, p := range c.Pins {
					if !isPowerOrGroundPin(p) {
						s[p.Number] = true
					}
				}
				sets[i] = s
			}
			for i := 0; i < len(sets) && disjoint; i++ {
				for j := i + 1; j < len(sets) && disjoint; j++ {
					for num := range sets[i] {
						if sets[j][num] {
							disjoint = false
							break
						}
					}
				}
			}
		}
		sev := "P0"
		if disjoint {
			sev = "P3"
		}
		uids := make([]string, 0, len(comps))
		ev := make([]Evidence, 0, len(comps))
		for _, c := range comps {
			uids = append(uids, c.UID)
			ev = append(ev, compEv(c))
		}
		ctx.add(mkFinding("R003", sev, "high", "connectivity",
			map[string]any{"designator": des, "uids": strings.Join(uids, ", ")},
			ev, Location{Designators: []string{des}, UIDs: uids}))
	}

	// R004: nets with no pins.
	for _, net := range ctx.model.Nets {
		if net.PinCount != 0 {
			continue
		}
		ctx.add(mkFinding("R004", "P2", "high", "connectivity",
			map[string]any{"net": net.Name},
			[]Evidence{netEv(net)},
			Location{Nets: []string{net.Name}},
			"net:"+net.Name))
	}

	// R005: DRC dangling nets.
	if ctx.model.DrcAvailable || len(ctx.model.Drc) > 0 {
		seen := map[string]bool{}
		for _, item := range ctx.model.Drc {
			if item.Rule != "SHOWDANDLING" {
				continue
			}
			for _, prim := range item.Primitives {
				key := prim.Name + "|" + prim.PrimitiveID
				if seen[key] {
					continue
				}
				seen[key] = true
				ev := []Evidence{{Kind: "drc", Rule: "SHOWDANDLING", Name: prim.Name, PrimitiveID: prim.PrimitiveID}}
				if net, ok := ctx.netByName[prim.Name]; ok && prim.Name != "" {
					ev = append(ev, netEv(net))
				}
				label := prim.Name
				if label == "" {
					label = prim.PrimitiveID
				}
				if label == "" {
					label = "UNKNOWN"
				}
				var locNets []string
				var subjects []string
				if prim.Name != "" {
					locNets = []string{prim.Name}
					subjects = []string{"net:" + prim.Name}
				}
				var pages []string
				if prim.Sheet != "" {
					pages = []string{prim.Sheet}
				}
				ctx.add(mkFinding("R005", "P2", "high", "connectivity",
					map[string]any{"net": label},
					ev,
					Location{Pages: pages, Nets: locNets},
					subjects...))
			}
		}
	} else if ctx.enabled["R005"] {
		ctx.skippedRules = append(ctx.skippedRules, SkippedRule{RuleID: "R005", Reason: "drc unavailable", UIDs: []string{}})
	}

	// R006: power/ground pins floating.
	for _, comp := range ctx.model.Components {
		for _, pin := range comp.Pins {
			if pin.Net != "" {
				continue
			}
			cls := ClassifyPinName(pin.Name, pin.PinType)
			if !cls.IsPower && !cls.IsGround {
				continue
			}
			isOpt := optPowerOutPinRe.MatchString(strings.TrimSpace(pin.Name))
			downgraded := pin.NoConnect || isOpt
			sev, conf := "P0", "high"
			if downgraded {
				sev, conf = "P1", "medium"
			}
			pn := pin.Name
			if pn == "" {
				pn = "—"
			}
			ctx.add(mkFinding("R006", sev, conf, "power",
				map[string]any{"designator": comp.Designator, "pin": pin.Number, "pinName": pn},
				[]Evidence{pinEv(comp, pin)},
				Location{Designators: []string{comp.Designator}, UIDs: []string{comp.UID}},
				"pin:"+comp.UID+":"+pin.Number))
		}
	}

	// R015: connector power/ground pins floating.
	for _, comp := range ctx.model.Components {
		if comp.Category != "connector" {
			continue
		}
		for _, pin := range comp.Pins {
			if pin.Net != "" {
				continue
			}
			cls := ClassifyPinName(pin.Name, pin.PinType)
			if !cls.IsPower && !cls.IsGround {
				continue
			}
			pn := pin.Name
			if pn == "" {
				pn = "—"
			}
			ctx.add(mkFinding("R015", "P1", "high", "connectivity",
				map[string]any{"designator": comp.Designator, "pin": pin.Number, "pinName": pn},
				[]Evidence{pinEv(comp, pin)},
				Location{Designators: []string{comp.Designator}, UIDs: []string{comp.UID}},
				"pin:"+comp.UID+":"+pin.Number))
		}
	}

	// R020: similar net names.
	var candidates []Net
	for _, n := range ctx.model.Nets {
		if n.IsAuto || n.IsPower || n.IsGround || len([]rune(n.Name)) <= 3 || portStyleNameRe.MatchString(n.Name) {
			continue
		}
		candidates = append(candidates, n)
	}
	threshold := 1
	if ctx.strict {
		threshold = 2
	}
	seenPairs := map[string]bool{}
	normName := func(s string) string {
		s = strings.ToLower(s)
		s = strings.ReplaceAll(s, "_", "")
		return strings.ReplaceAll(s, "-", "")
	}
	skeletonCounts := map[string]int{}
	for _, n := range candidates {
		skeletonCounts[digitSkeleton(n.Name)]++
	}
	for i := 0; i < len(candidates); i++ {
		for j := i + 1; j < len(candidates); j++ {
			a, b := candidates[i].Name, candidates[j].Name
			if a == b || isIntentionalNetPair(a, b) {
				continue
			}
			ska, skb := digitSkeleton(a), digitSkeleton(b)
			if ska == skb && strings.Contains(ska, "#") {
				if (candidates[i].PinCount >= 2 && candidates[j].PinCount >= 2) || skeletonCounts[ska] >= 3 {
					continue
				}
			}
			na, nb := normName(a), normName(b)
			if absInt(len([]rune(na))-len([]rune(nb))) > threshold {
				continue
			}
			if levenshtein(na, nb) > threshold {
				continue
			}
			pairKey := a + "|" + b
			if b < a {
				pairKey = b + "|" + a
			}
			if seenPairs[pairKey] {
				continue
			}
			seenPairs[pairKey] = true
			ctx.add(mkFinding("R020", "P3", "low", "readability",
				map[string]any{"netA": a, "netB": b},
				[]Evidence{{Kind: "net", Net: a, Pins: []string{}}, {Kind: "net", Net: b, Pins: []string{}}},
				Location{Nets: []string{a, b}}))
		}
	}

	// R040: isolated ground nets.
	var groundNets []Net
	for _, n := range ctx.model.Nets {
		if n.IsGround && n.PinCount > 0 && !earthGroundRe.MatchString(n.Name) {
			groundNets = append(groundNets, n)
		}
	}
	if len(groundNets) >= 2 {
		for _, g := range groundNets {
			others := map[string]bool{}
			for _, og := range groundNets {
				if og.Name != g.Name {
					others[og.Name] = true
				}
			}
			if !hasGroundTie(ctx, g.Name, others) {
				ctx.add(mkFinding("R040", "P2", "medium", "power",
					map[string]any{"net": g.Name},
					[]Evidence{netEv(g)},
					Location{Nets: []string{g.Name}}))
			}
		}
	}

	// R060: connector pins on non-semantic auto net names (strict).
	if ctx.strict {
		for _, comp := range ctx.model.Components {
			if comp.Category != "connector" {
				continue
			}
			var autoPins []Pin
			var autoNets []string
			for _, p := range comp.Pins {
				if p.Net == "" || isPowerNetName(p.Net) || isGroundNetName(p.Net) {
					continue
				}
				if strings.HasPrefix(p.Net, "$") || autoShortNameRe.MatchString(p.Net) {
					autoPins = append(autoPins, p)
					autoNets = append(autoNets, p.Net)
				}
			}
			if len(autoPins) < 2 {
				continue
			}
			uniqNets := uniqueStrings(autoNets)
			sample := uniqNets
			if len(sample) > 3 {
				sample = sample[:3]
			}
			ev := []Evidence{compEv(comp)}
			limit := len(autoPins)
			if limit > 5 {
				limit = 5
			}
			for _, p := range autoPins[:limit] {
				ev = append(ev, pinEv(comp, p))
			}
			ctx.add(mkFinding("R060", "P3", "low", "readability",
				map[string]any{"designator": comp.Designator, "count": len(autoPins), "sample": strings.Join(sample, ", ")},
				ev, Location{Designators: []string{comp.Designator}, UIDs: []string{comp.UID}, Nets: uniqNets}))
		}
	}
}

var intentionalPairSuffixes = [][2]string{
	{"MISO", "MOSI"}, {"SDI", "SDO"}, {"TXD", "RXD"},
	{"DP", "DM"}, {"DP", "DN"}, {"P", "N"}, {"+", "-"},
	{"H", "L"}, {"A", "B"}, {"TX", "RX"}, {"SCL", "SDA"}, {"POS", "NEG"},
}

var intentionalDelimitedPairSuffixes = [][2]string{
	{"IN", "OUT"}, {"A", "K"}, {"DI", "DO"}, {"SI", "SO"},
}

var intentionalDelimitedPairPrefixes = [][2]string{
	{"HSE", "LSE"}, {"HSI", "LSI"}, {"TX", "RX"},
	{"DP", "DM"}, {"DP", "DN"}, {"MISO", "MOSI"}, {"SDI", "SDO"},
	{"SCL", "SDA"}, {"POS", "NEG"},
}

func matchesPairToken(a, b string, pairs [][2]string) bool {
	xa, xb := strings.ToUpper(a), strings.ToUpper(b)
	for _, p := range pairs {
		if (xa == p[0] && xb == p[1]) || (xa == p[1] && xb == p[0]) {
			return true
		}
	}
	return false
}

var intentionalEnumGroups = [][]string{
	{"A", "B", "C"},
	{"U", "V", "W"},
	{"R", "G", "B"},
	{"X", "Y", "Z"},
}

func digitSkeleton(name string) string {
	s := strings.ToUpper(name)
	s = strings.ReplaceAll(s, "_", "")
	s = strings.ReplaceAll(s, "-", "")
	return digitSkeletonRe.ReplaceAllString(s, "#")
}

func isIntentionalNetPair(a, b string) bool {
	sa := trailingDigitsRe.ReplaceAllString(a, "")
	sb := trailingDigitsRe.ReplaceAllString(b, "")
	if ma := pairSuffixRe.FindStringSubmatch(sa); len(ma) == 3 {
		if mb := pairSuffixRe.FindStringSubmatch(sb); len(mb) == 3 && strings.EqualFold(ma[1], mb[1]) {
			if matchesPairToken(ma[2], mb[2], intentionalPairSuffixes) {
				return true
			}
		}
	}
	if ma := delimitedPairSuffixRe.FindStringSubmatch(sa); len(ma) == 3 {
		if mb := delimitedPairSuffixRe.FindStringSubmatch(sb); len(mb) == 3 && strings.EqualFold(ma[1], mb[1]) {
			if matchesPairToken(ma[2], mb[2], intentionalDelimitedPairSuffixes) {
				return true
			}
		}
	}
	for _, pair := range [][2]string{{a, b}, {sa, sb}} {
		if ma := delimitedPairPrefixRe.FindStringSubmatch(pair[0]); len(ma) == 3 {
			if mb := delimitedPairPrefixRe.FindStringSubmatch(pair[1]); len(mb) == 3 && strings.EqualFold(ma[2], mb[2]) {
				if matchesPairToken(ma[1], mb[1], intentionalDelimitedPairPrefixes) {
					return true
				}
			}
		}
	}
	if ma := enumSuffixRe.FindStringSubmatch(sa); len(ma) == 3 {
		if mb := enumSuffixRe.FindStringSubmatch(sb); len(mb) == 3 && strings.EqualFold(ma[1], mb[1]) {
			xa, xb := strings.ToUpper(ma[2]), strings.ToUpper(mb[2])
			if xa != xb {
				for _, grp := range intentionalEnumGroups {
					hasA, hasB := false, false
					for _, tok := range grp {
						if xa == tok {
							hasA = true
						}
						if xb == tok {
							hasB = true
						}
					}
					if hasA && hasB {
						return true
					}
				}
			}
		}
	}
	return false
}

func hasGroundTie(ctx *lintCtx, start string, otherGrounds map[string]bool) bool {
	visited := map[string]bool{start: true}
	frontier := []string{start}
	for depth := 0; depth < 3 && len(frontier) > 0; depth++ {
		var next []string
		for _, net := range frontier {
			for _, comp := range ctx.componentsTouching(net) {
				if len(comp.Pins) != 2 {
					continue
				}
				switch comp.Category {
				case "resistor", "inductor", "ferrite", "fuse", "switch", "diode", "other":
				default:
					continue
				}
				other := otherPinNet(comp, net)
				if other == "" || visited[other] {
					continue
				}
				if otherGrounds[other] {
					return true
				}
				visited[other] = true
				next = append(next, other)
			}
		}
		frontier = next
	}
	return false
}
