package schreview

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"
)

// ParseOptions configures optional companion files overlaid onto a parsed netlist.
type ParseOptions struct {
	PinsFile     string
	DrcItems     []DrcItem
	DrcProvided  bool
	Geometry     *Geometry
	Source       SourceMeta
	Warnings     []string
}

var exprRe = regexp.MustCompile(`^=\{([^}]+)\}$`)

func resolveExpr(value string, props map[string]string) string {
	m := exprRe.FindStringSubmatch(value)
	if len(m) != 2 {
		return value
	}
	return props[strings.TrimSpace(m[1])]
}

func jsonText(v any) string {
	if v == nil {
		return ""
	}
	switch x := v.(type) {
	case string:
		return x
	case json.Number:
		return x.String()
	case bool:
		if x {
			return "true"
		}
		return "false"
	default:
		return fmt.Sprint(x)
	}
}

func propsToStringMap(raw any) map[string]string {
	out := map[string]string{}
	m, ok := raw.(map[string]any)
	if !ok {
		return out
	}
	for k, v := range m {
		if v == nil {
			continue
		}
		out[k] = jsonText(v)
	}
	return out
}

func parseLivePinsFile(file string) (map[string][]Pin, bool) {
	if strings.TrimSpace(file) == "" {
		return nil, false
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, false
	}
	var raw any
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, false
	}
	var arr []any
	switch x := raw.(type) {
	case []any:
		arr = x
	case map[string]any:
		if c, ok := x["components"].([]any); ok {
			arr = c
		} else if p, ok := x["pins"].([]any); ok {
			arr = p
		}
	}
	byUID := map[string][]Pin{}
	for _, item := range arr {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		uid := firstNonEmpty(jsonText(m["uid"]), jsonText(m["uniqueId"]), jsonText(m["id"]))
		if uid == "" {
			continue
		}
		rawPins, _ := m["pins"].([]any)
		pins := make([]Pin, 0, len(rawPins))
		for _, rp := range rawPins {
			pm, ok := rp.(map[string]any)
			if !ok {
				continue
			}
			nc := pm["noConnect"] == true || pm["noConnected"] == true
			pins = append(pins, Pin{
				Number:    firstNonEmpty(jsonText(pm["number"]), jsonText(pm["pinNumber"]), jsonText(pm["num"])),
				Name:      firstNonEmpty(jsonText(pm["name"]), jsonText(pm["pinName"])),
				PinType:   firstNonEmpty(jsonText(pm["pinType"]), jsonText(pm["type"])),
				NoConnect: nc,
			})
		}
		byUID[uid] = pins
	}
	return byUID, len(byUID) > 0
}

func normalizePinEntries(raw any) []Pin {
	out := []Pin{}
	switch x := raw.(type) {
	case []any:
		for _, item := range x {
			pm, ok := item.(map[string]any)
			if !ok {
				continue
			}
			out = append(out, pinFromMap("", pm))
		}
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			pm, ok := x[k].(map[string]any)
			if !ok {
				continue
			}
			out = append(out, pinFromMap(k, pm))
		}
	}
	return out
}

func pinFromMap(fallbackKey string, pm map[string]any) Pin {
	return Pin{
		Number:                firstNonEmpty(jsonText(pm["number"]), jsonText(pm["pinNumber"]), jsonText(pm["num"]), fallbackKey),
		Name:                  firstNonEmpty(jsonText(pm["name"]), jsonText(pm["pinName"])),
		Net:                   firstNonEmpty(jsonText(pm["net"]), jsonText(pm["netName"])),
		PinClass:              jsonText(pm["pinClass"]),
		DifferentialPairClass: jsonText(pm["pinDifferentialPairClass"]),
		PinType:               firstNonEmpty(jsonText(pm["pinType"]), jsonText(pm["type"])),
		NoConnect:             pm["noConnect"] == true || pm["noConnected"] == true,
		Props:                 propsToStringMap(pm["props"]),
	}
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

// ParseNetlistFile reads and parses a JLCEDA `.enet` v2.0.0 JSON netlist.
// Protel2 `.net` files are explicitly rejected with ErrUnsupportedFormat.
func ParseNetlistFile(file string, opts ParseOptions) (*Model, error) {
	if strings.TrimSpace(file) == "" {
		return nil, fmt.Errorf("%w: netlist path is empty", ErrInputMissing)
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("%w: %s", ErrInputMissing, file)
		}
		return nil, fmt.Errorf("%w: read %s: %v", ErrParseFailed, file, err)
	}
	trimmed := strings.TrimSpace(string(DecodeText(raw)))
	var netlist map[string]any
	if err := json.Unmarshal([]byte(trimmed), &netlist); err != nil {
		if strings.EqualFold(filepath.Ext(file), ".net") || strings.HasPrefix(trimmed, "[") {
			return nil, fmt.Errorf("%w: Protel2 .net is not supported; export JLCEDA .enet netlist instead", ErrUnsupportedFormat)
		}
		return nil, fmt.Errorf("%w: netlist is not valid JSON: %v", ErrParseFailed, err)
	}
	if opts.Source.Mode == "" {
		opts.Source.Mode = "file"
	}
	if opts.Source.NetlistType == "" {
		opts.Source.NetlistType = "JLCEDA"
	}
	return BuildModel(netlist, opts)
}

// BuildModel builds a classified Model from a parsed `.enet` JSON object.
func BuildModel(netlist map[string]any, opts ParseOptions) (*Model, error) {
	if netlist == nil {
		return nil, fmt.Errorf("%w: netlist JSON is empty", ErrParseFailed)
	}
	rawComps := netlist["components"]
	if rawComps == nil {
		return nil, fmt.Errorf("%w: netlist missing components field", ErrParseFailed)
	}
	type compEntry struct {
		key string
		val map[string]any
	}
	var entries []compEntry
	switch x := rawComps.(type) {
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if cm, ok := x[k].(map[string]any); ok {
				entries = append(entries, compEntry{key: k, val: cm})
			}
		}
	case []any:
		for _, item := range x {
			cm, ok := item.(map[string]any)
			if !ok {
				continue
			}
			entries = append(entries, compEntry{
				key: firstNonEmpty(jsonText(cm["uid"]), jsonText(cm["Unique ID"])),
				val: cm,
			})
		}
	default:
		return nil, fmt.Errorf("%w: unsupported components shape", ErrParseFailed)
	}

	pinsByUID, pinsAvailable := parseLivePinsFile(opts.PinsFile)
	warnings := append([]string(nil), opts.Warnings...)
	components := make([]Component, 0, len(entries))
	missingFlags := 0
	hasPinType := false

	for _, e := range entries {
		raw := e.val
		props := propsToStringMap(raw["props"])
		if len(props) == 0 {
			props = propsToStringMap(raw["properties"])
		}
		uid := firstNonEmpty(props["Unique ID"], jsonText(raw["uid"]), e.key)
		if uid == "" {
			continue
		}
		designator := firstNonEmpty(props["Designator"], jsonText(raw["designator"]))
		var rawValue *string
		if v, exists := props["Value"]; exists {
			s := v
			rawValue = &s
		} else if rv, exists := raw["value"]; exists && rv != nil {
			s := jsonText(rv)
			rawValue = &s
		}
		rawValStr := ""
		if rawValue != nil {
			rawValStr = *rawValue
		}
		displayValue := strings.TrimSpace(rawValStr)
		if displayValue == "" {
			displayValue = firstNonEmpty(
				props["LCSC Part Name"],
				props["Manufacturer Part"],
				resolveExpr(props["Name"], props),
				props["DeviceName"],
				props["Device"],
			)
		} else {
			displayValue = rawValStr
		}
		var pinSrc any
		if v, ok := raw["pinInfoMap"]; ok {
			pinSrc = v
		} else if v, ok := raw["pins"]; ok {
			pinSrc = v
		} else {
			pinSrc = raw["pinInfo"]
		}
		pinList := normalizePinEntries(pinSrc)
		livePins := pinsByUID[uid]
		liveByNum := map[string]Pin{}
		for _, lp := range livePins {
			liveByNum[lp.Number] = lp
		}
		pins := make([]Pin, 0, len(pinList)+len(livePins))
		seenPin := map[string]bool{}
		for _, p := range pinList {
			if live, ok := liveByNum[p.Number]; ok {
				if live.PinType != "" {
					p.PinType = live.PinType
				}
				if live.NoConnect {
					p.NoConnect = true
				}
			}
			if p.PinType != "" {
				hasPinType = true
			}
			seenPin[p.Number] = true
			pins = append(pins, p)
		}
		for _, lp := range livePins {
			if lp.Number == "" || seenPin[lp.Number] {
				continue
			}
			if lp.PinType != "" {
				hasPinType = true
			}
			pins = append(pins, lp)
		}

		_, hasBomProp := props["Add into BOM"]
		_, hasPcbProp := props["Convert to PCB"]
		if !hasBomProp && !hasPcbProp {
			missingFlags++
		}
		dnp, dnpConf, dnpSrc, dnpCand := DetectDNP(props)
		comp := Component{
			UID:              uid,
			Designator:       designator,
			Name:             firstNonEmpty(resolveExpr(props["Name"], props), props["DeviceName"], props["LCSC Part Name"], displayValue),
			DisplayValue:     displayValue,
			RawValue:         rawValue,
			ValuePlaceholder: IsPlaceholderValue(rawValStr),
			Footprint:        firstNonEmpty(props["Footprint"], props["FootprintName"]),
			SupplierPart:     props["Supplier Part"],
			Manufacturer:     props["Manufacturer"],
			ManufacturerPart: props["Manufacturer Part"],
			LcscPartName:     props["LCSC Part Name"],
			PartClass:        props["JLCPCB Part Class"],
			Datasheet:        props["Datasheet"],
			Description:      props["Description"],
			AddIntoBom:       BoolProp(props["Add into BOM"], true),
			ConvertToPcb:     BoolProp(props["Convert to PCB"], true),
			Pins:             pins,
			Props:            props,
			GroupID:          props["Group ID"],
			Device:           props["Device"],
			DeviceName:       props["DeviceName"],
			ChannelID:        props["Channel ID"],
			Dnp:              dnp,
			DnpConfidence:    dnpConf,
			DnpSource:        dnpSrc,
			DnpCandidate:     dnpCand,
			PinsAvailable:    pinsAvailable,
		}
		cls := ClassifyComponent(comp)
		comp.Category = cls.Category
		comp.CategoryConfidence = cls.Confidence
		comp.CategoryBasis = cls.Basis
		components = append(components, comp)
	}

	if missingFlags > 0 {
		warnings = append(warnings, fmt.Sprintf("%d 个器件缺少 Add into BOM/Convert to PCB 属性，已按 yes 处理", missingFlags))
	}

	if opts.Geometry != nil {
		applyGeometryPages(components, opts.Geometry)
	}

	designRule, _ := netlist["designRule"].(map[string]any)
	diffPairs := map[string]any{}
	if dp, ok := netlist["differentialPairGroups"].(map[string]any); ok && len(dp) > 0 {
		diffPairs = dp
	} else if dp, ok := netlist["differentialPair"].(map[string]any); ok {
		diffPairs = dp
	}
	nets := buildNets(components, designRule)

	dupMap := map[string][]string{}
	for _, c := range components {
		if c.Designator == "" {
			continue
		}
		dupMap[c.Designator] = append(dupMap[c.Designator], c.UID)
	}
	dupKeys := make([]string, 0, len(dupMap))
	for k := range dupMap {
		dupKeys = append(dupKeys, k)
	}
	sort.Strings(dupKeys)
	for _, d := range dupKeys {
		if len(dupMap[d]) > 1 {
			warnings = append(warnings, fmt.Sprintf("重复位号 %s: %s", d, strings.Join(dupMap[d], ", ")))
		}
	}

	totalPins := 0
	for _, c := range components {
		totalPins += len(c.Pins)
	}
	exportedAt := opts.Source.ExportedAt
	if exportedAt == "" {
		exportedAt = time.Now().UTC().Format(time.RFC3339)
	}
	drcAvailable := opts.DrcProvided || len(opts.DrcItems) > 0
	return &Model{
		SchemaVersion: "1.0",
		Source: SourceMeta{
			Mode:           firstNonEmpty(opts.Source.Mode, "file"),
			Project:        opts.Source.Project,
			Board:          opts.Source.Board,
			Schematic:      opts.Source.Schematic,
			NetlistType:    firstNonEmpty(opts.Source.NetlistType, "JLCEDA"),
			NetlistVersion: firstNonEmpty(jsonText(netlist["version"]), opts.Source.NetlistVersion),
			ExportedAt:     exportedAt,
		},
		Stats: ModelStats{
			Components: len(components),
			Nets:       len(nets),
			Pins:       totalPins,
		},
		Capabilities: InputCapabilities{
			HasRawValue:     true,
			HasBomFlags:     true,
			HasPartMetadata: true,
			HasDiffPairs:    true,
			HasPinType:      hasPinType,
			HasNoConnect:    pinsAvailable,
			HasDrc:          drcAvailable,
		},
		Components:        components,
		Nets:              nets,
		DesignRule:        designRule,
		DifferentialPairs: diffPairs,
		PinsAvailable:     pinsAvailable,
		DrcAvailable:      drcAvailable,
		Geometry:          opts.Geometry,
		Drc:               opts.DrcItems,
		Warnings:          warnings,
	}, nil
}

func applyGeometryPages(components []Component, geo *Geometry) {
	if geo == nil || len(geo.Pages) == 0 {
		return
	}
	idx := map[string]int{}
	for i := range components {
		idx[components[i].UID] = i
	}
	keys := make([]string, 0, len(geo.Pages))
	for k := range geo.Pages {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, pageKey := range keys {
		page := geo.Pages[pageKey]
		label := firstNonEmpty(PageLabel(page.SchematicName, page.PageName), pageKey)
		fileKey := firstNonEmpty(page.PageFileKey, pageKey)
		for uid, gc := range page.Components {
			i, ok := idx[uid]
			if !ok {
				continue
			}
			// EasyEDA uids are page-local; only claim a component when designators agree.
			if gc.Designator != "" && components[i].Designator != "" && gc.Designator != components[i].Designator {
				continue
			}
			components[i].Page = label
			components[i].PageKey = fileKey
		}
	}
}

func buildNets(components []Component, designRule map[string]any) []Net {
	netMap := map[string]*Net{}
	ensure := func(name string) *Net {
		n, ok := netMap[name]
		if !ok {
			n = &Net{Name: name, Pins: []NetPinRef{}}
			netMap[name] = n
		}
		return n
	}
	for _, c := range components {
		for _, p := range c.Pins {
			if p.Net == "" {
				continue
			}
			n := ensure(p.Net)
			n.Pins = append(n.Pins, NetPinRef{
				UID:        c.UID,
				Designator: c.Designator,
				Pin:        p.Number,
				PinName:    p.Name,
			})
			n.PinCount++
		}
	}
	if designRule != nil {
		if nr, ok := designRule["netRule"].(map[string]any); ok {
			for name := range nr {
				ensure(name)
			}
		}
	}
	names := make([]string, 0, len(netMap))
	for name := range netMap {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]Net, 0, len(names))
	for _, name := range names {
		n := netMap[name]
		cls := ClassifyNet(name)
		n.IsAuto = strings.HasPrefix(name, "$")
		n.IsPower = cls.IsPower
		n.IsGround = cls.IsGround
		n.PowerKind = cls.PowerKind
		n.NetClassConfidence = cls.Confidence
		n.NetClassBasis = cls.Basis
		out = append(out, *n)
	}
	return out
}

// ParseDrcFile loads EasyEDA DRC output from either raw array shape or normalized envelope `raw`.
func ParseDrcFile(file string) ([]DrcItem, bool, error) {
	if strings.TrimSpace(file) == "" {
		return nil, false, nil
	}
	data, err := os.ReadFile(file)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("%w: read drc %s: %v", ErrParseFailed, file, err)
	}
	var raw any
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, false, fmt.Errorf("%w: parse drc %s: %v", ErrParseFailed, file, err)
	}
	if m, ok := raw.(map[string]any); ok {
		if r, exists := m["raw"]; exists {
			raw = r
		} else if res, exists := m["result"].(map[string]any); exists {
			if r, exists2 := res["raw"]; exists2 {
				raw = r
			}
		}
	}
	arr, ok := raw.([]any)
	if !ok {
		return nil, false, nil
	}
	items := make([]DrcItem, 0, len(arr))
	for _, el := range arr {
		m, ok := el.(map[string]any)
		if !ok {
			continue
		}
		item := DrcItem{
			Type: jsonText(m["type"]),
			Rule: jsonText(m["rule"]),
		}
		if prims, ok := m["primitives"].([]any); ok {
			for _, pr := range prims {
				pm, ok := pr.(map[string]any)
				if !ok {
					continue
				}
				item.Primitives = append(item.Primitives, DrcPrimitive{
					PrimitiveID: jsonText(pm["primitiveId"]),
					Sheet:       firstNonEmpty(jsonText(pm["sheet"]), jsonText(pm["page"]), jsonText(pm["pageName"])),
					Name:        firstNonEmpty(jsonText(pm["name"]), jsonText(pm["net"]), jsonText(pm["netName"])),
				})
			}
		}
		items = append(items, item)
	}
	return items, true, nil
}

// LoadGeometryFile loads geometry.json (if present).
func LoadGeometryFile(file string) (*Geometry, error) {
	if strings.TrimSpace(file) == "" {
		return nil, nil
	}
	data, err := os.ReadFile(file)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("%w: read geometry %s: %v", ErrParseFailed, file, err)
	}
	var geo Geometry
	if err := json.Unmarshal(data, &geo); err != nil {
		return nil, fmt.Errorf("%w: parse geometry %s: %v", ErrParseFailed, file, err)
	}
	if geo.Pages == nil {
		geo.Pages = map[string]PageGeometry{}
	}
	return &geo, nil
}

// PageFileKey builds a filesystem-safe page key carrying the schematic dimension.
func PageFileKey(schematicName, pageName, pageUUID string, used map[string]bool) string {
	raw := pageName
	if strings.TrimSpace(schematicName) != "" {
		raw = schematicName + "__" + pageName
	}
	var b strings.Builder
	lastDash := false
	for _, r := range raw {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '.':
			b.WriteRune(r)
			lastDash = false
		case r == '-' || r == '\\' || r == '/' || r == ':' || r == '*' || r == '?' || r == '"' || r == '<' || r == '>' || r == '|' || unicode.IsSpace(r):
			if !lastDash {
				b.WriteByte('-')
				lastDash = true
			}
		default:
			if !lastDash {
				b.WriteByte('-')
				lastDash = true
			}
		}
	}
	base := strings.Trim(b.String(), ".-")
	if len([]rune(base)) > 80 {
		base = string([]rune(base)[:80])
	}
	if base == "" {
		base = "item"
	}
	if isWindowsReservedName(base) {
		base = "_" + base
	}
	key := base
	if used != nil && used[key] {
		var sb strings.Builder
		for _, r := range pageUUID {
			if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '.' || r == '-' {
				sb.WriteRune(r)
			}
		}
		suffix := sb.String()
		if len(suffix) > 8 {
			suffix = suffix[:8]
		}
		if suffix == "" {
			suffix = fmt.Sprintf("%d", len(used)+1)
		}
		key = base + "__" + suffix
		n := 2
		for used[key] {
			key = fmt.Sprintf("%s-%d", base, n)
			n++
		}
	}
	if used != nil {
		used[key] = true
	}
	return key
}

var winReservedRe = regexp.MustCompile(`(?i)^(con|prn|aux|nul|com[1-9]|lpt[1-9])$`)

func isWindowsReservedName(s string) bool {
	return winReservedRe.MatchString(s)
}
