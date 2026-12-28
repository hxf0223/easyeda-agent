package schreview

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// LintOptions controls deterministic rule evaluation.
type LintOptions struct {
	Mode          string // quick | standard | strict
	Lang          string // zh | en
	Bom           *BomData
	BomFile       string
	MaxQuestions  int
	IgnoreRules   []string
	IgnoreEntries []IgnoreEntry
}

var (
	quickRules = map[string]bool{
		"R001": true, "R002": true, "R003": true, "R004": true, "R005": true, "R006": true,
		"R014": true, "R015": true, "R016": true, "R017": true, "R026": true, "R029": true,
	}
	standardRules = map[string]bool{
		"R001": true, "R002": true, "R003": true, "R004": true, "R005": true, "R006": true,
		"R007": true, "R008": true, "R009": true, "R010": true, "R011": true, "R012": true,
		"R013": true, "R014": true, "R015": true, "R016": true, "R017": true, "R018": true,
		"R019": true, "R020": true, "R023": true, "R026": true, "R029": true, "R030": true,
		"R031": true, "R032": true, "R033": true, "R034": true, "R035": true, "R036": true,
		"R037": true, "R038": true, "R039": true, "R040": true, "R041": true, "R042": true,
		"R043": true, "R046": true, "R047": true, "R048": true, "R049": true, "R050": true,
		"R051": true, "R052": true, "R054": true, "R056": true, "R058": true,
	}
	strictRules = map[string]bool{
		"R001": true, "R002": true, "R003": true, "R004": true, "R005": true, "R006": true,
		"R007": true, "R008": true, "R009": true, "R010": true, "R011": true, "R012": true,
		"R013": true, "R014": true, "R015": true, "R016": true, "R017": true, "R018": true,
		"R019": true, "R020": true, "R023": true, "R025": true, "R026": true, "R027": true,
		"R028": true, "R029": true, "R030": true, "R031": true, "R032": true, "R033": true,
		"R034": true, "R035": true, "R036": true, "R037": true, "R038": true, "R039": true,
		"R040": true, "R041": true, "R042": true, "R043": true, "R044": true, "R045": true,
		"R046": true, "R047": true, "R048": true, "R049": true, "R050": true, "R051": true,
		"R052": true, "R053": true, "R054": true, "R055": true, "R056": true, "R058": true,
		"R060": true,
	}
)

var (
	packageCodeRe   = regexp.MustCompile(`^(0201|0402|0603|0805|1206|1210|1812|2010|2512)$`)
	resistanceRe    = regexp.MustCompile(`^(\d+(?:\.\d+)?)([RKM])(\d*)$`)
	resistanceNumRe = regexp.MustCompile(`^(\d+(?:\.\d+)?)$`)
	milliohmRe      = regexp.MustCompile(`(?i)^(\d+(?:\.\d+)?)(mR|mΩ|mOHM|m)$`)
	zeroOhmRe       = regexp.MustCompile(`^(0+(\.0+)?|0R0+)(R|Ω|OHM)?$`)
	ncPinNameRe     = regexp.MustCompile(`^(NC|DNC|NO_CONNECT|RESERVED)([_-]?\d+)?$`)
	ncPinSuffixRe   = regexp.MustCompile(`[_-](NC|DNC|NO_CONNECT|RESERVED)([_-]?\d+)?$`)
	railVoltVRe     = regexp.MustCompile(`(?i)^(\d+)V(\d+)$`)
	railVoltNumRe   = regexp.MustCompile(`(?i)^[+]?(\d+(?:\.\d+)?)V`)
	resetPinRe      = regexp.MustCompile(`(?i)^(N?RST|N?RESET|RES|XRES|MCLR)(\d+|#|_N|N)?$`)
	powerSourceRe   = regexp.MustCompile(`(?i)^(VBUS|VOUT|VO\d*|V3|VCORE_OUT|\d+(\.\d+)?VOUT|3V3OUT|5VOUT)$`)
)

// LintModel evaluates deterministic rules against a Model.
func LintModel(model *Model, opts LintOptions) LintResult {
	mode := strings.ToLower(strings.TrimSpace(opts.Mode))
	if mode == "" {
		mode = "standard"
	}
	lang := strings.ToLower(strings.TrimSpace(opts.Lang))
	if lang == "" {
		lang = "zh"
	}
	var enabled map[string]bool
	switch mode {
	case "quick":
		enabled = quickRules
	case "strict":
		enabled = strictRules
	default:
		mode = "standard"
		enabled = standardRules
	}
	strict := mode == "strict"

	var bom BomData
	if opts.Bom != nil {
		bom = *opts.Bom
	} else if opts.BomFile != "" {
		bom = ReadBomFile(opts.BomFile)
	} else {
		bom = BomData{Available: false, Reason: "not-provided"}
	}

	ctx := &lintCtx{
		model:    model,
		mode:     mode,
		strict:   strict,
		enabled:  enabled,
		bom:      bom,
		netByName: map[string]Net{},
		compByUID: map[string]Component{},
	}
	for _, n := range model.Nets {
		ctx.netByName[n.Name] = n
	}
	for _, c := range model.Components {
		ctx.compByUID[c.UID] = c
	}

	// Honesty check for degraded IR inputs.
	caps := model.Capabilities
	skip := func(ruleID, reason string) {
		if enabled[ruleID] {
			ctx.skippedRules = append(ctx.skippedRules, SkippedRule{RuleID: ruleID, Reason: reason, UIDs: []string{}})
		}
	}

	evalConnectivityRules(ctx)
	evalPowerRules(ctx)
	evalInterfaceRules(ctx)
	evalComponentRules(ctx)
	evalBomRules(ctx, caps, skip)

	// Filter by active mode.
	scoped := make([]Finding, 0, len(ctx.findings))
	for _, f := range ctx.findings {
		if enabled[f.RuleID] {
			scoped = append(scoped, f)
		}
	}
	suppressed := suppressFindings(scoped)
	deduped := make([]Finding, 0, len(scoped))
	seen := map[string]bool{}
	for _, f := range scoped {
		if f.suppressed {
			continue
		}
		pb, _ := json.Marshal(f.Params)
		ub, _ := json.Marshal(f.Location.UIDs)
		key := f.RuleID + "|" + string(pb) + "|" + string(ub)
		if seen[key] {
			continue
		}
		seen[key] = true
		deduped = append(deduped, f)
	}

	// Attach page names from model.geometry.
	attachFindingPages(deduped, model)

	// Apply explicit user ignores and record every ignored count.
	deduped, ignoredRules := applyIgnores(deduped, opts.IgnoreRules, opts.IgnoreEntries)

	// Sort deterministically by severity then ruleId then findingKey.
	sort.SliceStable(deduped, func(i, j int) bool {
		si, sj := SeverityRank(deduped[i].Severity), SeverityRank(deduped[j].Severity)
		if si != sj {
			return si < sj
		}
		if deduped[i].RuleID != deduped[j].RuleID {
			return deduped[i].RuleID < deduped[j].RuleID
		}
		return ComputeFindingKey(deduped[i]) < ComputeFindingKey(deduped[j])
	})

	rulesEvalSet := map[string]bool{}
	for i := range deduped {
		deduped[i].ID = fmt.Sprintf("F-%03d", i+1)
		deduped[i].FindingKey = ComputeFindingKey(deduped[i])
		MaterializeFinding(&deduped[i], lang)
		rulesEvalSet[deduped[i].RuleID] = true
	}

	maxQ := opts.MaxQuestions
	if maxQ <= 0 {
		maxQ = 15
	}
	questions := dedupeQuestions(ctx.openQuestions)
	if len(questions) > maxQ {
		questions = questions[:maxQ]
	}

	// Ensure skippedRules itself is deduped and sorted.
	skipSeen := map[string]bool{}
	cleanSkipped := make([]SkippedRule, 0, len(ctx.skippedRules))
	for _, s := range ctx.skippedRules {
		k := s.RuleID + "|" + s.Reason
		if skipSeen[k] {
			continue
		}
		skipSeen[k] = true
		cleanSkipped = append(cleanSkipped, s)
	}
	sort.SliceStable(cleanSkipped, func(i, j int) bool {
		return cleanSkipped[i].RuleID < cleanSkipped[j].RuleID
	})

	capCopy := caps
	capCopy.HasBom = bom.Available
	warnings := append([]string(nil), model.Warnings...)
	warnings = append(warnings, bom.Warnings...)
	return LintResult{
		SchemaVersion: "1.0",
		Mode:          mode,
		Findings:      deduped,
		OpenQuestions: questions,
		Coverage: Coverage{
			SkippedRules:       cleanSkipped,
			IgnoredRules:       ignoredRules,
			SuppressedFindings: suppressed,
			RulesEvaluated:     sortedKeys(rulesEvalSet),
			Capabilities:       &capCopy,
		},
		Warnings: warnings,
	}
}

type lintCtx struct {
	model         *Model
	mode          string
	strict        bool
	enabled       map[string]bool
	bom           BomData
	netByName     map[string]Net
	compByUID     map[string]Component
	findings      []Finding
	openQuestions []OpenQuestion
	skippedRules  []SkippedRule
}

func (c *lintCtx) add(f Finding) {
	c.findings = append(c.findings, f)
}

func mkFinding(ruleID, severity, confidence, category string, params map[string]any, evidence []Evidence, loc Location, subjects ...string) Finding {
	loc.Designators = uniqueStrings(loc.Designators)
	loc.UIDs = uniqueStrings(loc.UIDs)
	loc.Nets = uniqueStrings(loc.Nets)
	if loc.Pages == nil {
		loc.Pages = []string{}
	}
	if loc.Designators == nil {
		loc.Designators = []string{}
	}
	if loc.UIDs == nil {
		loc.UIDs = []string{}
	}
	if loc.Nets == nil {
		loc.Nets = []string{}
	}
	return Finding{
		Source:     "rule",
		RuleID:     ruleID,
		MessageKey: ruleID + ".title",
		Params:     params,
		Severity:   severity,
		Confidence: confidence,
		Category:   category,
		Evidence:   evidence,
		Location:   loc,
		Heuristic:  true,
		subjects:   subjects,
	}
}

func uniqueStrings(in []string) []string {
	if len(in) == 0 {
		return []string{}
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, s := range in {
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}

func pinEv(comp Component, pin Pin) Evidence {
	return Evidence{Kind: "pin", UID: comp.UID, Designator: comp.Designator, Pin: pin.Number, Name: pin.Name, Net: pin.Net}
}

func netEv(net Net) Evidence {
	pins := make([]string, 0, len(net.Pins))
	for _, p := range net.Pins {
		pins = append(pins, p.Designator+"."+p.Pin)
	}
	return Evidence{Kind: "net", Net: net.Name, Pins: pins}
}

func compEv(comp Component) Evidence {
	return Evidence{Kind: "component", UID: comp.UID, Designator: comp.Designator}
}

func isPowerOrGroundPin(pin Pin) bool {
	cls := ClassifyPinName(pin.Name, pin.PinType)
	return cls.IsPower || cls.IsGround
}

func componentNets(comp Component) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, p := range comp.Pins {
		if p.Net != "" && !seen[p.Net] {
			seen[p.Net] = true
			out = append(out, p.Net)
		}
	}
	return out
}

func hasPinOnNet(comp Component, netName string) bool {
	for _, p := range comp.Pins {
		if p.Net == netName {
			return true
		}
	}
	return false
}

func otherPinNet(comp Component, netName string) string {
	var matched int
	var other string
	for _, p := range comp.Pins {
		if p.Net == netName {
			matched++
		} else if other == "" {
			other = p.Net
		}
	}
	if matched != 1 {
		return ""
	}
	return other
}

func (c *lintCtx) componentsTouching(netName string) []Component {
	var out []Component
	for _, comp := range c.model.Components {
		if hasPinOnNet(comp, netName) {
			out = append(out, comp)
		}
	}
	return out
}

func isPassiveTwoPin(comp Component) bool {
	if len(comp.Pins) != 2 {
		return false
	}
	switch comp.Category {
	case "resistor", "resistor_array", "capacitor", "inductor", "ferrite", "fuse", "switch", "diode", "led", "crystal":
		return true
	}
	return false
}

func isSourceComponent(comp Component) bool {
	return comp.Category == "connector" || comp.Category == "regulator" || comp.Category == "power_source"
}

func isGroundNetName(name string) bool { return ClassifyNet(name).IsGround }
func isPowerNetName(name string) bool  { return ClassifyNet(name).IsPower }

func (c *lintCtx) findResistorToPower(netName string) *Component {
	for i := range c.model.Components {
		comp := c.model.Components[i]
		if comp.Category != "resistor" && comp.Category != "resistor_array" {
			continue
		}
		if !hasPinOnNet(comp, netName) {
			continue
		}
		if other := otherPinNet(comp, netName); other != "" && isPowerNetName(other) {
			return &c.model.Components[i]
		}
	}
	return nil
}

func (c *lintCtx) findResistorToGround(netName string) *Component {
	for i := range c.model.Components {
		comp := c.model.Components[i]
		if comp.Category != "resistor" && comp.Category != "resistor_array" {
			continue
		}
		if !hasPinOnNet(comp, netName) {
			continue
		}
		if other := otherPinNet(comp, netName); other != "" && isGroundNetName(other) {
			return &c.model.Components[i]
		}
	}
	return nil
}

func (c *lintCtx) findCapToGround(netName string) *Component {
	for i := range c.model.Components {
		comp := c.model.Components[i]
		if comp.Category != "capacitor" || !hasPinOnNet(comp, netName) {
			continue
		}
		if other := otherPinNet(comp, netName); other != "" && isGroundNetName(other) {
			return &c.model.Components[i]
		}
	}
	return nil
}

func (c *lintCtx) findCapToGroundOneHop(netName string) *Component {
	if direct := c.findCapToGround(netName); direct != nil {
		return direct
	}
	for _, comp := range c.model.Components {
		if len(comp.Pins) != 2 {
			continue
		}
		if comp.Category != "ferrite" && comp.Category != "resistor" && comp.Category != "inductor" {
			continue
		}
		if !hasPinOnNet(comp, netName) {
			continue
		}
		if comp.Category == "resistor" {
			val := comp.RawValueString()
			if val == "" {
				val = comp.DisplayValue
			}
			if !isZeroOhmValue(val) {
				continue
			}
		}
		other := otherPinNet(comp, netName)
		if other == "" || isGroundNetName(other) {
			continue
		}
		if capComp := c.findCapToGround(other); capComp != nil {
			return capComp
		}
	}
	return nil
}

func (c *lintCtx) findSeriesResistor(netName string) *Component {
	for i := range c.model.Components {
		comp := c.model.Components[i]
		if (comp.Category == "resistor" || comp.Category == "resistor_array") &&
			hasPinOnNet(comp, netName) && otherPinNet(comp, netName) != "" {
			return &c.model.Components[i]
		}
	}
	return nil
}

func (c *lintCtx) findResistorBetween(netA, netB string) *Component {
	for i := range c.model.Components {
		comp := c.model.Components[i]
		if (comp.Category != "resistor" && comp.Category != "resistor_array") || len(comp.Pins) != 2 {
			continue
		}
		a, b := comp.Pins[0].Net, comp.Pins[1].Net
		if (a == netA && b == netB) || (a == netB && b == netA) {
			return &c.model.Components[i]
		}
	}
	return nil
}

func (c *lintCtx) findDiodeAcross(netA, netB string) *Component {
	for i := range c.model.Components {
		comp := c.model.Components[i]
		if comp.Category != "diode" || len(comp.Pins) != 2 {
			continue
		}
		a, b := comp.Pins[0].Net, comp.Pins[1].Net
		if (a == netA && b == netB) || (a == netB && b == netA) {
			return &c.model.Components[i]
		}
	}
	return nil
}

func (c *lintCtx) countResistorsOn(netName string) int {
	count := 0
	for _, comp := range c.model.Components {
		if (comp.Category == "resistor" || comp.Category == "resistor_array") && hasPinOnNet(comp, netName) {
			count++
		}
	}
	return count
}

func pinByName(comp Component, re *regexp.Regexp) *Pin {
	for i := range comp.Pins {
		for _, seg := range PinNameSegments(comp.Pins[i].Name) {
			if re.MatchString(seg) {
				return &comp.Pins[i]
			}
		}
	}
	return nil
}

func pinsByName(comp Component, re *regexp.Regexp) []Pin {
	var out []Pin
	for _, p := range comp.Pins {
		for _, seg := range PinNameSegments(p.Name) {
			if re.MatchString(seg) {
				out = append(out, p)
				break
			}
		}
	}
	return out
}

func parseRailVoltage(name string) (float64, bool) {
	s := strings.TrimSpace(name)
	if m := railVoltVRe.FindStringSubmatch(s); len(m) == 3 {
		v, err := strconv.ParseFloat(m[1]+"."+m[2], 64)
		return v, err == nil
	}
	if m := railVoltNumRe.FindStringSubmatch(s); len(m) == 2 {
		v, err := strconv.ParseFloat(m[1], 64)
		return v, err == nil
	}
	return 0, false
}

// ParseResistance parses values like 4700, 4.7K, 4K7, 10R, 0R0, 1mΩ, 4.7kΩ into Ohms.
func ParseResistance(value string) (float64, bool) {
	raw := strings.TrimSpace(value)
	if raw == "" {
		return 0, false
	}
	if m := milliohmRe.FindStringSubmatch(raw); len(m) == 3 {
		v, err := strconv.ParseFloat(m[1], 64)
		if err == nil {
			return v * 1e-3, true
		}
	}
	v := strings.ToUpper(raw)
	v = strings.ReplaceAll(v, "Ω", "")
	v = strings.ReplaceAll(v, " ", "")
	v = strings.TrimSuffix(v, "OHMS")
	v = strings.TrimSuffix(v, "OHM")
	if v == "" || packageCodeRe.MatchString(v) {
		return 0, false
	}
	if m := resistanceRe.FindStringSubmatch(v); len(m) == 4 {
		mult := 1.0
		switch m[2] {
		case "K":
			mult = 1e3
		case "M":
			mult = 1e6
		}
		numStr := m[1]
		if m[3] != "" && !strings.Contains(numStr, ".") {
			numStr = m[1] + "." + m[3]
		}
		base, err := strconv.ParseFloat(numStr, 64)
		if err != nil {
			return 0, false
		}
		return base * mult, true
	}
	if m := resistanceNumRe.FindStringSubmatch(v); len(m) == 2 {
		base, err := strconv.ParseFloat(m[1], 64)
		return base, err == nil
	}
	return 0, false
}

func isZeroOhmValue(value string) bool {
	v := strings.ToUpper(strings.Join(strings.Fields(value), ""))
	return zeroOhmRe.MatchString(v)
}

func isMilliohmShunt(value string) bool {
	ohms, ok := ParseResistance(value)
	if !ok {
		return false
	}
	return ohms > 0 && ohms < 0.1
}

func isNcPinName(name string) bool {
	n := strings.ToUpper(strings.TrimSpace(name))
	n = strings.ReplaceAll(n, "(", "_")
	n = strings.ReplaceAll(n, ")", "_")
	n = strings.TrimRight(n, "_")
	return ncPinNameRe.MatchString(n) || ncPinSuffixRe.MatchString(n)
}

func levenshtein(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	if len(ra) == 0 {
		return len(rb)
	}
	if len(rb) == 0 {
		return len(ra)
	}
	prev := make([]int, len(rb)+1)
	cur := make([]int, len(rb)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ra); i++ {
		cur[0] = i
		for j := 1; j <= len(rb); j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			m := prev[j] + 1
			if cur[j-1]+1 < m {
				m = cur[j-1] + 1
			}
			if prev[j-1]+cost < m {
				m = prev[j-1] + cost
			}
			cur[j] = m
		}
		copy(prev, cur)
	}
	return prev[len(rb)]
}

func attachFindingPages(findings []Finding, model *Model) {
	compByUID := map[string]Component{}
	compsByDes := map[string][]Component{}
	for _, c := range model.Components {
		compByUID[c.UID] = c
		if c.Designator != "" {
			compsByDes[c.Designator] = append(compsByDes[c.Designator], c)
		}
	}
	drcPageByPrim := map[string]string{}
	if model.Geometry != nil {
		for _, page := range model.Geometry.Pages {
			label := PageLabel(page.SchematicName, page.PageName)
			if label == "" {
				continue
			}
			for primID := range page.DrcPrimitives {
				if _, exists := drcPageByPrim[primID]; !exists {
					drcPageByPrim[primID] = label
				}
			}
		}
	}
	for i := range findings {
		f := &findings[i]
		if len(f.Location.Pages) > 0 {
			continue
		}
		var pages []string
		for _, uid := range f.Location.UIDs {
			if c, ok := compByUID[uid]; ok && c.Page != "" {
				pages = append(pages, c.Page)
			}
		}
		if len(pages) == 0 {
			for _, des := range f.Location.Designators {
				for _, c := range compsByDes[des] {
					if c.Page != "" {
						pages = append(pages, c.Page)
					}
				}
			}
		}
		if len(pages) == 0 {
			for _, e := range f.Evidence {
				if e.Kind == "drc" && e.PrimitiveID != "" {
					if p := drcPageByPrim[e.PrimitiveID]; p != "" {
						pages = append(pages, p)
					}
				}
			}
		}
		f.Location.Pages = uniqueStrings(pages)
	}
}

func dedupeQuestions(in []OpenQuestion) []OpenQuestion {
	seen := map[string]bool{}
	out := make([]OpenQuestion, 0, len(in))
	for _, q := range in {
		if seen[q.Question] {
			continue
		}
		seen[q.Question] = true
		out = append(out, q)
	}
	return out
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func approxZero(v float64) bool { return math.Abs(v) < 1e-9 }
