package schreview

import (
	"regexp"
	"sort"
	"strings"
)

// Classification holds an explainable component classification result.
type Classification struct {
	Category   string
	Confidence string
	Basis      []string
}

// NetClassification holds an explainable net classification result.
type NetClassification struct {
	IsPower    bool
	IsGround   bool
	PowerKind  string
	Confidence string
	Basis      []string
}

// PinClassification holds an explainable pin classification result.
type PinClassification struct {
	Kind       string
	IsPower    bool
	IsGround   bool
	Confidence string
	Basis      []string
}

var categoryValues = map[string]bool{
	"ic": true, "regulator": true, "connector": true, "led": true, "crystal": true,
	"capacitor": true, "resistor": true, "resistor_array": true, "inductor": true,
	"ferrite": true, "diode": true, "transistor": true, "mosfet": true, "fuse": true,
	"tvs": true, "switch": true, "relay": true, "optocoupler": true, "buzzer": true,
	"speaker": true, "antenna": true, "power_source": true, "testpoint": true,
	"mechanical": true, "other": true,
}

type explicitEntry struct {
	cat     string
	aliases []string
}

var explicitMap = []explicitEntry{
	{"ic", []string{"ic", "integrated circuit", "mcu", "soc", "fpga", "logic", "集成电路", "芯片", "单片机"}},
	{"regulator", []string{"regulator", "ldo", "dc-dc", "dcdc", "voltage regulator", "稳压器", "电源芯片", "降压型", "升压型"}},
	{"connector", []string{"connector", "header", "terminal block", "连接器", "端子", "排针", "插座"}},
	{"led", []string{"led", "light emitting diode", "发光二极管", "指示灯"}},
	{"crystal", []string{"crystal", "oscillator", "resonator", "晶振", "晶体", "谐振器"}},
	{"capacitor", []string{"capacitor", "cap", "mlcc", "electrolytic", "电容"}},
	{"resistor", []string{"resistor", "res", "ohm", "电阻"}},
	{"resistor_array", []string{"resistor array", "resistor network", "排阻", "电阻排"}},
	{"inductor", []string{"inductor", "inductance", "电感"}},
	{"ferrite", []string{"ferrite bead", "ferrite", "磁珠"}},
	{"diode", []string{"diode", "rectifier", "schottky", "zener", "二极管", "整流"}},
	{"transistor", []string{"transistor", "bjt", "三极管", "晶体管"}},
	{"mosfet", []string{"mosfet", "nmos", "pmos", "场效应管"}},
	{"fuse", []string{"fuse", "ptc", "pptc", "保险丝", "自恢复保险丝"}},
	{"tvs", []string{"tvs", "esd", "瞬态抑制", "静电保护"}},
	{"switch", []string{"switch", "button", "key", "开关", "按键"}},
	{"relay", []string{"relay", "继电器"}},
	{"optocoupler", []string{"optocoupler", "opto-isolator", "光耦", "光隔离"}},
	{"buzzer", []string{"buzzer", "蜂鸣器"}},
	{"speaker", []string{"speaker", "扬声器", "喇叭"}},
	{"antenna", []string{"antenna", "天线"}},
	{"power_source", []string{"battery", "battery holder", "电池", "电池座"}},
	{"testpoint", []string{"test point", "testpoint", "测试点"}},
	{"mechanical", []string{"mechanical", "mounting hole", "fiducial", "结构件", "安装孔", "基准点"}},
}

type prefixRule struct {
	prefix     string
	category   string
	confidence string
}

var prefixRulesSorted = func() []prefixRule {
	rules := []prefixRule{
		{"LED", "led", "high"}, {"D_LED", "led", "high"}, {"FUSE", "fuse", "high"},
		{"PTC", "fuse", "high"}, {"TVS", "tvs", "high"}, {"TEST", "testpoint", "high"},
		{"CON", "connector", "medium"}, {"HDR", "connector", "medium"}, {"USB", "connector", "medium"},
		{"RLY", "relay", "low"}, {"SPK", "speaker", "medium"}, {"BZ", "buzzer", "medium"},
		{"LS", "speaker", "medium"}, {"ANT", "antenna", "medium"}, {"OPT", "optocoupler", "medium"},
		{"OC", "optocoupler", "medium"}, {"PC", "optocoupler", "medium"}, {"XTAL", "crystal", "high"},
		{"OSC", "crystal", "high"}, {"CRY", "crystal", "high"}, {"VR", "regulator", "medium"},
		{"REG", "regulator", "medium"}, {"LDO", "regulator", "medium"}, {"DCDC", "regulator", "medium"},
		{"IC", "ic", "medium"}, {"MCU", "ic", "medium"}, {"SOC", "ic", "medium"}, {"FPGA", "ic", "medium"},
		{"RN", "resistor_array", "high"}, {"RP", "resistor_array", "high"},
		{"FB", "ferrite", "medium"}, {"BD", "ferrite", "medium"},
		{"BT", "power_source", "high"}, {"BAT", "power_source", "high"},
		{"TP", "testpoint", "high"}, {"MH", "mechanical", "medium"}, {"MTG", "mechanical", "medium"},
		{"U", "ic", "medium"}, {"R", "resistor", "high"}, {"C", "capacitor", "high"},
		{"L", "inductor", "high"}, {"D", "diode", "medium"}, {"VD", "diode", "medium"},
		{"Q", "transistor", "medium"}, {"VT", "transistor", "medium"},
		{"J", "connector", "medium"}, {"P", "connector", "medium"}, {"CN", "connector", "medium"},
		{"H", "mechanical", "medium"}, {"Y", "crystal", "high"}, {"X", "crystal", "high"},
		{"F", "fuse", "high"}, {"FU", "fuse", "high"}, {"K", "relay", "low"},
		{"SW", "switch", "medium"}, {"KEY", "switch", "medium"}, {"BTN", "switch", "medium"},
		{"Z", "crystal", "high"}, {"E", "antenna", "low"},
	}
	sort.SliceStable(rules, func(i, j int) bool {
		return len(rules[i].prefix) > len(rules[j].prefix)
	})
	return rules
}()

type descRule struct {
	re       *regexp.Regexp
	category string
	// exclude if matched text has only excluded tokens (RE2 lacks lookahead).
	excludeRe *regexp.Regexp
}

var descriptionRules = []descRule{
	// Gate-driver IC rule comes before MOSFET so "MOSFET 栅极驱动" stays ic.
	{re: regexp.MustCompile(`(?i)驱动配置|栅极驱动|\bgate[- ]?driver\b|\bmosfet\s+driver\b|负载类型:`), category: "ic"},
	{re: regexp.MustCompile(`(?i)\boptocoupler\b|\bopto[- ]isolator\b|光耦|光隔离`), category: "optocoupler"},
	{re: regexp.MustCompile(`(?i)ferrite\s*bead|\bfb\b|磁珠|阻抗@频率`), category: "ferrite"},
	{re: regexp.MustCompile(`(?i)resistor\s*(array|network)|排阻|电阻排`), category: "resistor_array"},
	{re: regexp.MustCompile(`(?i)\bmosfet\b|\bnmos\b|\bpmos\b|场效应管|漏源电压|Vdss|RDS\(on\)|Vgs\(th\)`), category: "mosfet"},
	{re: regexp.MustCompile(`(?i)\bled\b|light\s*emitting|发光二极管|发光颜色`), category: "led"},
	{re: regexp.MustCompile(`(?i)\btvs\b|\besd\b|瞬态抑制|静电保护|钳位电压|反向截止电压|Vrwm`), category: "tvs"},
	{re: regexp.MustCompile(`(?i)\bzener\b|\bschottky\b|\brectifier\b|二极管配置|整流电流|二极管|整流`), category: "diode"},
	{re: regexp.MustCompile(`(?i)\bregulator\b|\bldo\b|\bdc[- ]?dc\b|稳压器|功能类型:(降压|升压|升降压)|输出类型:(固定|可调)`), category: "regulator"},
	{re: regexp.MustCompile(`(?i)\b(AMS1117|LM1117|LD1117|AZ1117|NCP1117|LM78\d\d|78M\d\d|78L\d\d|79M\d\d|79L\d\d|LP2985|ME6211|RT9013|TLV7\d{3}|XC6206|HT75\d\d|SGM20\d\d|AP2112|AP7361|MIC5205|SPX3819|MP9943|JW5026|TPS54\d+|MP23\d+|SY83\d+)\b`), category: "regulator"},
	{re: regexp.MustCompile(`(?i)\bcrystal\b|\boscillator\b|\bresonator\b|晶振|谐振器|内置负载电容|频率:`), category: "crystal", excludeRe: regexp.MustCompile(`(?i)开关频率:`)},
	{re: regexp.MustCompile(`(?i)\bconnector\b|\bheader\b|terminal\s*block|连接器类型|插针结构|连接器|排针|插座|排母|\bHDR\b|HDR[-_](TH|SMD)|\bHEAD\d*\b|\bSIP\d+\b|TYPE-?C\d*PIN`), category: "connector"},
	{re: regexp.MustCompile(`(?i)\bcapacitor\b|\bmlcc\b|\belectrolytic\b|容值:|电容`), category: "capacitor"},
	{re: regexp.MustCompile(`(?i)\bresistor\b|\bohm\b|电阻类型:|阻值:|电阻`), category: "resistor"},
	{re: regexp.MustCompile(`(?i)\binductor\b|电感量:|电感`), category: "inductor"},
	{re: regexp.MustCompile(`(?i)\bfuse\b|\bptc\b|保险丝`), category: "fuse"},
	{re: regexp.MustCompile(`(?i)\brelay\b|继电器`), category: "relay"},
	{re: regexp.MustCompile(`(?i)\bbuzzer\b|蜂鸣器`), category: "buzzer"},
	{re: regexp.MustCompile(`(?i)\bspeaker\b|扬声器|喇叭`), category: "speaker"},
	{re: regexp.MustCompile(`(?i)\bantenna\b|天线`), category: "antenna"},
	{re: regexp.MustCompile(`(?i)\bbattery\b|电池`), category: "power_source"},
	{re: regexp.MustCompile(`(?i)\btest\s*point\b|测试点`), category: "testpoint"},
	// "开关频率" is a regulator/driver parameter, never a mechanical switch.
	{re: regexp.MustCompile(`(?i)\bswitch\b|\bbutton\b|按键|开关`), category: "switch", excludeRe: regexp.MustCompile(`(?i)开关频率`)},
	{re: regexp.MustCompile(`(?i)\btransistor\b|\bbjt\b|晶体管类型:|集电极电流|三极管`), category: "transistor"},
	{re: regexp.MustCompile(`(?i)\b(mcu|soc|fpga|op[- ]?amp|adc|dac|555|logic)\b|\b(ne555|lm555|na555)\b|CPU内核|放大器数|集成电路|芯片`), category: "ic"},
}

var placeholderValues = map[string]bool{
	"": true, "-": true, "--": true, "?": true, "n/a": true, "na": true,
	"n/c": true, "nc": true, "dnp": true, "dni": true, "tbd": true,
	"待定": true, "未定": true, "无": true,
}

var (
	prefixAlphaRe = regexp.MustCompile(`^[A-Za-z]+`)
	digitsOnlyRe  = regexp.MustCompile(`^\d+$`)
	groundNetRe   = regexp.MustCompile(`(?i)^(GND|AGND|DGND|PGND|SGND|GNDA|GNDD|VSS|VSSA|0V|EARTH|CHASSIS|FG)([_\-]?\w+)?$`)
	powerNetRe    = regexp.MustCompile(`(?i)^(VCC|VDD|VBAT|VIN|VBUS|VREF|VPP|AVDD|DVDD|VIO|VDDIO|VDDA|VEE|VSYS|VCORE|VCHG|VOUT|VMOTOR|VLED|VBACK|VBACKUP|PWR|POWER|RAIL)([_\-]?\w+)?$`)
	voltageNetRe  = regexp.MustCompile(`(?i)^[+\-]?\d+(\.\d+)?(V|V\d+)([_\-][A-Za-z0-9]+)?$`)
	prefixedPwrRe = regexp.MustCompile(`(?i)^\w+_(VCC|VDD|VBAT|VIN|VBUS)$`)
	vUnderscoreRe = regexp.MustCompile(`(?i)^V_\w+$`)
	refNetRe      = regexp.MustCompile(`(?i)^(VREF|VPP)$`)
	pinGroundRe   = regexp.MustCompile(`(?i)^(GND|VSS|VSSA|AVSS|AGND|DGND|PGND|SGND|0V)(\d+)?$`)
	pinPowerRe    = regexp.MustCompile(`(?i)^(VCC|VDD|VBAT|VIN|VBUS|VPP|AVDD|AVCC|DVDD|VIO|VDDIO|VDDA|VEE|PWR|VOUT|VREF[+-]?[HLPN]?)(\d+)?$`)
	pinControlRe  = regexp.MustCompile(`(?i)^(EN|ENABLE|PG|PGOOD|SENSE|DET|FB|ADC|CS|INT|RST|RESET|NRST|TRIG|GATE|DRV|SW|CTRL|STATUS|SHDN|PD|DIS)(\d+)?$`)
	truthyRe      = regexp.MustCompile(`(?i)^(yes|true|1|是|y)$`)
	tokenSplitRe  = regexp.MustCompile(`[_-]+`)
	ledTokenRe    = regexp.MustCompile(`(?i)^LED\d*$`)
)

var excludeSuffixTokens = map[string]string{
	"EN": "control", "ENABLE": "control", "PG": "control", "PGOOD": "control",
	"GOOD": "control", "FAULT": "control", "ALERT": "control", "MON": "control",
	"TEST": "control", "RTN": "control", "CS": "control", "INT": "control",
	"RST": "control", "TRIG": "control", "GATE": "control", "DRV": "control",
	"SW": "control", "CTRL": "control", "STATUS": "control", "SHDN": "control",
	"PD": "control", "DIS": "control",
	"KEY": "control", "BTN": "control", "BUTTON": "control", "IND": "control",
	"LAMP": "control", "ANODE": "signal", "CATHODE": "signal",
	"SENSE": "sense", "DET": "sense", "FB": "feedback", "ADC": "sense",
	"OC": "sense", "OVP": "sense", "UVLO": "sense",
}

var pinQualifierSuffix = map[string]bool{
	"A": true, "K": true, "N": true, "L": true, "P": true,
	"H": true, "R": true, "G": true, "B": true,
}

// NormalizeValue trims and lowercases a property value.
func NormalizeValue(v string) string {
	return strings.ToLower(strings.TrimSpace(v))
}

// IsPlaceholderValue reports whether v is empty or a placeholder marker.
func IsPlaceholderValue(v string) bool {
	return placeholderValues[NormalizeValue(v)]
}

// ExtractDesignatorPrefix returns the leading ASCII letters uppercased.
func ExtractDesignatorPrefix(designator string) string {
	return strings.ToUpper(prefixAlphaRe.FindString(strings.TrimSpace(designator)))
}

// BoolProp parses EasyEDA yes/no/true/false/1/0/是/y strings.
func BoolProp(val string, fallback bool) bool {
	v := strings.TrimSpace(val)
	if v == "" {
		return fallback
	}
	return truthyRe.MatchString(v)
}

func explicitCategory(props map[string]string) (string, string, bool) {
	keys := []string{"Category", "器件类型", "Component Type", "Part Type", "Type"}
	for _, key := range keys {
		rawVal, ok := props[key]
		if !ok {
			continue
		}
		raw := NormalizeValue(rawVal)
		if raw == "" {
			continue
		}
		for _, entry := range explicitMap {
			for _, a := range entry.aliases {
				al := strings.ToLower(a)
				if raw == al || strings.Contains(raw, al) {
					return entry.cat, "property:" + key + "=" + rawVal, true
				}
			}
		}
		if categoryValues[raw] {
			return raw, "property:" + key + "=" + rawVal, true
		}
	}
	return "", "", false
}

func descriptionCategory(text string) string {
	for _, r := range descriptionRules {
		if r.excludeRe != nil {
			cleaned := r.excludeRe.ReplaceAllString(text, "")
			if r.re.MatchString(cleaned) {
				return r.category
			}
			continue
		}
		if r.re.MatchString(text) {
			return r.category
		}
	}
	return ""
}

func prefixCategory(designator string) (prefixRule, bool) {
	prefix := ExtractDesignatorPrefix(designator)
	if prefix == "" {
		return prefixRule{}, false
	}
	for _, r := range prefixRulesSorted {
		if prefix == r.prefix || (strings.HasPrefix(prefix, r.prefix) && len(prefix) > len(r.prefix)) {
			return r, true
		}
	}
	return prefixRule{}, false
}

func pinTopologyCategory(comp Component) (string, string) {
	if len(comp.Pins) == 0 {
		return "", ""
	}
	nameSet := map[string]bool{}
	allDigits := true
	hasPower := false
	for _, p := range comp.Pins {
		n := strings.ToUpper(strings.TrimSpace(p.Name))
		if n != "" {
			nameSet[n] = true
		}
		if !digitsOnlyRe.MatchString(n) {
			allDigits = false
		}
		if n == "VCC" || n == "VDD" || n == "GND" || n == "VSS" {
			hasPower = true
		}
	}
	// Distinguish MOSFET (G/D/S) vs BJT (B/C/E) and Buck regulators (SW + FB/EN).
	if len(comp.Pins) >= 3 && len(comp.Pins) <= 8 && nameSet["G"] && nameSet["D"] && nameSet["S"] {
		return "mosfet", "pins:GDS"
	}
	if len(comp.Pins) >= 3 && len(comp.Pins) <= 4 && nameSet["B"] && nameSet["C"] && nameSet["E"] {
		return "transistor", "pins:BCE"
	}
	if len(comp.Pins) >= 3 && len(comp.Pins) <= 12 && nameSet["SW"] && (nameSet["FB"] || nameSet["VFB"] || nameSet["ADJ"]) {
		return "regulator", "pins:SW+FB"
	}
	if len(comp.Pins) == 2 {
		if nameSet["A"] && nameSet["K"] {
			return "", ""
		}
		if allDigits {
			return "passive2", "pins:2-generic"
		}
	}
	if len(comp.Pins) >= 6 && hasPower {
		return "ic", "pins:power-names"
	}
	return "", ""
}

// ClassifyComponent determines a component's category with confidence and basis.
func ClassifyComponent(comp Component) Classification {
	if cat, basis, ok := explicitCategory(comp.Props); ok {
		return Classification{Category: cat, Confidence: "high", Basis: []string{basis}}
	}
	descParts := []string{
		comp.Description, comp.Name, comp.DeviceName, comp.DisplayValue,
		comp.Props["Description"], comp.Props["Name"], comp.Props["DeviceName"],
	}
	descText := strings.Join(descParts, " ")
	descCat := descriptionCategory(descText)
	pRule, hasPrefix := prefixCategory(comp.Designator)
	pinCat, pinBasis := pinTopologyCategory(comp)

	if hasPrefix && descCat != "" && pRule.category == descCat {
		return Classification{
			Category:   descCat,
			Confidence: "high",
			Basis:      []string{"designator:" + pRule.prefix, "description:" + descCat},
		}
	}
	if hasPrefix {
		// U is a generic prefix: concrete non-IC descriptions/pin topologies refine it.
		if pRule.prefix == "U" && pRule.category == "ic" && descCat != "" && descCat != "ic" {
			return Classification{
				Category:   descCat,
				Confidence: "medium",
				Basis:      []string{"designator:" + pRule.prefix, "description:" + descCat},
			}
		}
		// D/VD is shared across diode, LED, and TVS; refine from description.
		if (pRule.prefix == "D" || pRule.prefix == "VD") && (descCat == "led" || descCat == "tvs") {
			return Classification{
				Category:   descCat,
				Confidence: "medium",
				Basis:      []string{"designator:" + pRule.prefix, "description:" + descCat},
			}
		}
		// L can also denote a ferrite bead when described as such.
		if pRule.prefix == "L" && descCat == "ferrite" {
			return Classification{
				Category:   "ferrite",
				Confidence: "medium",
				Basis:      []string{"designator:L", "description:ferrite"},
			}
		}
		// Q/VT is shared between BJT and MOSFET; description or G/D/S pin topology disambiguates.
		if (pRule.prefix == "Q" || pRule.prefix == "VT") && descCat == "mosfet" {
			return Classification{
				Category:   "mosfet",
				Confidence: "medium",
				Basis:      []string{"designator:" + pRule.prefix, "description:mosfet"},
			}
		}
		if (pRule.prefix == "Q" || pRule.prefix == "VT") && descCat == "" && pinCat == "mosfet" {
			return Classification{
				Category:   "mosfet",
				Confidence: "medium",
				Basis:      []string{"designator:" + pRule.prefix, pinBasis},
			}
		}
		if pRule.prefix == "U" && descCat == "" && pinCat == "regulator" {
			return Classification{
				Category:   "regulator",
				Confidence: "medium",
				Basis:      []string{"designator:U", pinBasis},
			}
		}
		basis := []string{"designator:" + pRule.prefix}
		conf := pRule.confidence
		if descCat != "" {
			basis = append(basis, "description:"+descCat)
			conf = "medium"
		}
		return Classification{Category: pRule.category, Confidence: conf, Basis: basis}
	}
	if descCat != "" {
		return Classification{Category: descCat, Confidence: "medium", Basis: []string{"description:" + descCat}}
	}
	if pinCat == "ic" || pinCat == "mosfet" || pinCat == "transistor" || pinCat == "regulator" {
		return Classification{Category: pinCat, Confidence: "low", Basis: []string{pinBasis}}
	}
	if pinCat == "passive2" {
		return Classification{Category: "other", Confidence: "low", Basis: []string{pinBasis}}
	}
	return Classification{Category: "other", Confidence: "low", Basis: []string{"no-strong-evidence"}}
}

// ClassifyNet classifies a net name as power, ground, control, feedback, sense, or unknown.
func ClassifyNet(name string) NetClassification {
	raw := strings.TrimSpace(name)
	if raw == "" || strings.HasPrefix(raw, "$") {
		return NetClassification{PowerKind: "unknown", Confidence: "low", Basis: []string{"auto-or-empty"}}
	}
	if groundNetRe.MatchString(raw) {
		return NetClassification{IsGround: true, PowerKind: "ground", Confidence: "high", Basis: []string{"ground:" + raw}}
	}
	if strings.EqualFold(raw, "V-") {
		return NetClassification{IsPower: true, PowerKind: "negative-rail", Confidence: "high", Basis: []string{"power:V-"}}
	}
	basicPower := voltageNetRe.MatchString(raw) || powerNetRe.MatchString(raw) ||
		prefixedPwrRe.MatchString(raw) || vUnderscoreRe.MatchString(raw)
	if !basicPower {
		return NetClassification{PowerKind: "unknown", Confidence: "low", Basis: []string{"not-matched"}}
	}
	tokens := tokenSplitRe.Split(strings.ToUpper(raw), -1)
	parts := make([]string, 0, len(tokens))
	for _, tok := range tokens {
		if tok != "" {
			parts = append(parts, tok)
		}
	}
	last := ""
	if len(parts) > 0 {
		last = parts[len(parts)-1]
	}
	if kind, excluded := excludeSuffixTokens[last]; excluded {
		return NetClassification{PowerKind: kind, Confidence: "medium", Basis: []string{"exclude-suffix:" + last}}
	}
	if len(parts) >= 2 && (parts[0] == "PWR" || parts[0] == "POWER") {
		if ledTokenRe.MatchString(parts[1]) {
			return NetClassification{PowerKind: "signal", Confidence: "medium", Basis: []string{"exclude-indicator:" + parts[1]}}
		}
		if parts[1] == "ON" || parts[1] == "OFF" || parts[1] == "STAT" {
			return NetClassification{PowerKind: "control", Confidence: "medium", Basis: []string{"exclude-control:" + parts[1]}}
		}
	}
	if len(parts) >= 3 && (pinQualifierSuffix[last] || digitsOnlyRe.MatchString(last)) {
		prev := parts[len(parts)-2]
		if ledTokenRe.MatchString(prev) {
			return NetClassification{PowerKind: "signal", Confidence: "medium", Basis: []string{"exclude-token:" + prev}}
		}
		if kind, excluded := excludeSuffixTokens[prev]; excluded {
			return NetClassification{PowerKind: kind, Confidence: "medium", Basis: []string{"exclude-token:" + prev}}
		}
	}
	if refNetRe.MatchString(raw) {
		return NetClassification{IsPower: true, PowerKind: "reference", Confidence: "medium", Basis: []string{"power:reference"}}
	}
	if strings.Contains(strings.ToUpper(raw), "VEE") || strings.HasPrefix(raw, "-") {
		return NetClassification{IsPower: true, PowerKind: "negative-rail", Confidence: "medium", Basis: []string{"power:" + raw}}
	}
	return NetClassification{IsPower: true, PowerKind: "rail", Confidence: "high", Basis: []string{"power:" + raw}}
}

// PinNameSegments splits composite pin names such as "P010/VREFH0" on '/'.
func PinNameSegments(name string) []string {
	parts := strings.Split(strings.ToUpper(strings.TrimSpace(name)), "/")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

// ClassifyPinName classifies a pin by its name segments (and optionally pinType).
func ClassifyPinName(name, pinType string) PinClassification {
	raw := strings.ToUpper(strings.TrimSpace(name))
	if raw == "" && strings.TrimSpace(pinType) == "" {
		return PinClassification{Kind: "unknown", Confidence: "low", Basis: []string{"empty-pin-name"}}
	}
	segs := PinNameSegments(raw)
	for _, seg := range segs {
		if pinGroundRe.MatchString(seg) {
			return PinClassification{Kind: "ground", IsGround: true, Confidence: "high", Basis: []string{"pin:" + seg}}
		}
	}
	for _, seg := range segs {
		if pinPowerRe.MatchString(seg) {
			kind := "power"
			if strings.Contains(seg, "VREF") || strings.Contains(seg, "VPP") {
				kind = "reference"
			} else if strings.Contains(seg, "VEE") {
				kind = "negative-rail"
			}
			return PinClassification{Kind: kind, IsPower: true, Confidence: "high", Basis: []string{"pin:" + seg}}
		}
	}
	for _, seg := range segs {
		if pinControlRe.MatchString(seg) {
			return PinClassification{Kind: "control", Confidence: "medium", Basis: []string{"pin:" + seg}}
		}
	}
	asNet := ClassifyNet(raw)
	if asNet.IsPower || asNet.IsGround {
		kind := "power"
		if asNet.IsGround {
			kind = "ground"
		}
		return PinClassification{Kind: kind, IsPower: asNet.IsPower, IsGround: asNet.IsGround, Confidence: "medium", Basis: asNet.Basis}
	}
	pt := strings.ToLower(pinType)
	if strings.Contains(pt, "power") && (strings.Contains(pt, "input") || strings.Contains(pt, "output")) {
		return PinClassification{Kind: "power", IsPower: true, Confidence: "low", Basis: []string{"pinType:" + pinType}}
	}
	return PinClassification{Kind: "unknown", Confidence: "low", Basis: []string{"pin-name-unknown"}}
}

// DetectDNP inspects explicit DNP properties and Add into BOM=false candidates.
func DetectDNP(props map[string]string) (dnp *bool, confidence, source string, candidate bool) {
	keys := []string{"DNP", "DNP (Do Not Populate)", "Do Not Populate", "DNI", "Do Not Install", "不贴", "不焊接", "不安装"}
	for _, k := range keys {
		if v, ok := props[k]; ok && truthyRe.MatchString(strings.TrimSpace(v)) {
			t := true
			return &t, "high", "property", false
		}
	}
	addIntoBom, ok := props["Add into BOM"]
	if !ok {
		addIntoBom, ok = props["AddIntoBom"]
	}
	if ok && !truthyRe.MatchString(strings.TrimSpace(addIntoBom)) {
		return nil, "low", "addIntoBom", true
	}
	return nil, "", "", false
}
