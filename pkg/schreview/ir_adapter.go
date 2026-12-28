package schreview

import (
	"fmt"
	"sort"
	"time"

	"github.com/zhoushoujianwork/easyeda-agent/internal/connectivity"
)

// FromConnectivityDocument adapts Connectivity IR v1.4 into a degraded review Model.
// Missing IR fields (raw Value, BOM/PCB flags, supplier/MPN metadata, differential pairs)
// are recorded explicitly in Capabilities so dependent rules are skipped instead of guessing.
func FromConnectivityDocument(doc connectivity.Document) (*Model, error) {
	if err := doc.Validate(); err != nil {
		return nil, fmt.Errorf("%w: invalid Connectivity IR v1.4: %v", ErrParseFailed, err)
	}
	netByID := map[string]connectivity.Net{}
	for _, n := range doc.Nets {
		netByID[n.ID] = n
	}
	connByPin := map[[2]string]string{}
	for _, conn := range doc.Connections {
		if n, ok := netByID[conn.NetID]; ok {
			if n.Name != "" {
				connByPin[[2]string{conn.ComponentID, conn.PinNumber}] = n.Name
			} else {
				connByPin[[2]string{conn.ComponentID, conn.PinNumber}] = conn.NetID
			}
		}
	}

	pages := map[string]PageGeometry{}
	usedKeys := map[string]bool{}
	pageKeyByID := map[string]string{}
	ensurePage := func(pageID, pageName string) string {
		if k, ok := pageKeyByID[pageID+"|"+pageName]; ok {
			return k
		}
		if pageName == "" && pageID == "" {
			return ""
		}
		name := pageName
		if name == "" {
			name = pageID
		}
		k := PageFileKey("", name, pageID, usedKeys)
		pageKeyByID[pageID+"|"+pageName] = k
		pages[k] = PageGeometry{
			PageUUID:        pageID,
			PageName:        name,
			PageFileKey:     k,
			Components:      map[string]ComponentGeometry{},
			DesignatorIndex: map[string][]string{},
		}
		return k
	}

	hasPinType := false
	components := make([]Component, 0, len(doc.Components))
	totalPins := 0
	for _, c := range doc.Components {
		uid := c.UniqueID
		if uid == "" {
			uid = c.ID
		}
		pageName := c.PageName
		pageID := c.PageID
		if pageName == "" && len(c.SubParts) > 0 {
			pageName = c.SubParts[0].PageName
			pageID = c.SubParts[0].PageID
		}
		pageKey := ensurePage(pageID, pageName)
		if pageKey != "" && c.Placement != nil && c.Placement.BBox != nil {
			pg := pages[pageKey]
			bb := *c.Placement.BBox
			pg.Components[uid] = ComponentGeometry{
				UID:         uid,
				Designator:  c.Ref,
				PrimitiveID: c.ID,
				BBox:        &BBox{MinX: bb.MinX, MinY: bb.MinY, MaxX: bb.MaxX, MaxY: bb.MaxY},
			}
			pg.DesignatorIndex[c.Ref] = append(pg.DesignatorIndex[c.Ref], uid)
			pages[pageKey] = pg
		}

		pins := make([]Pin, 0, len(c.Pins))
		for _, p := range c.Pins {
			if p.Type != "" {
				hasPinType = true
			}
			pins = append(pins, Pin{
				Number:    p.Number,
				Name:      p.Name,
				Net:       connByPin[[2]string{c.ID, p.Number}],
				PinType:   p.Type,
				NoConnect: p.NoConnected,
			})
		}
		totalPins += len(pins)

		comp := Component{
			UID:           uid,
			Designator:    c.Ref,
			Name:          c.Device.Name,
			DisplayValue:  c.Device.Name,
			RawValue:      nil, // Connectivity IR does not carry raw schematic Value.
			Footprint:     c.Footprint,
			Device:        c.Device.UUID,
			DeviceName:    c.Device.Name,
			AddIntoBom:    true,
			ConvertToPcb:  true,
			Page:          pageName,
			PageKey:       pageKey,
			Pins:          pins,
			PinsAvailable: true,
		}
		cls := ClassifyComponent(comp)
		comp.Category = cls.Category
		comp.CategoryConfidence = cls.Confidence
		comp.CategoryBasis = cls.Basis
		components = append(components, comp)
	}

	designRule := map[string]any{}
	netRule := map[string]any{}
	for _, n := range doc.Nets {
		name := n.Name
		if name == "" {
			name = n.ID
		}
		netRule[name] = map[string]any{"net": name}
	}
	if len(netRule) > 0 {
		designRule["netRule"] = netRule
	}
	nets := buildNets(components, designRule)
	// Preserve stable order when components came unsorted.
	sort.SliceStable(components, func(i, j int) bool {
		if components[i].Designator != components[j].Designator {
			return components[i].Designator < components[j].Designator
		}
		return components[i].UID < components[j].UID
	})

	var geo *Geometry
	if len(pages) > 0 {
		geo = &Geometry{Pages: pages}
	}
	return &Model{
		SchemaVersion: "1.0",
		Source: SourceMeta{
			Mode:           "connectivity-ir",
			Project:        doc.ProjectID,
			Schematic:      doc.DocumentID,
			NetlistType:    "ConnectivityIR",
			NetlistVersion: doc.SchemaVersion,
			ExportedAt:     time.Now().UTC().Format(time.RFC3339),
		},
		Stats: ModelStats{
			Components: len(components),
			Nets:       len(nets),
			Pins:       totalPins,
		},
		Capabilities: InputCapabilities{
			HasRawValue:     false,
			HasBomFlags:     false,
			HasPartMetadata: false,
			HasDiffPairs:    false,
			HasPinType:      hasPinType,
			HasNoConnect:    true,
			HasDrc:          false,
		},
		Components:    components,
		Nets:          nets,
		DesignRule:    designRule,
		PinsAvailable: true,
		DrcAvailable:  false,
		Geometry:      geo,
		Warnings: []string{
			"输入来自 Connectivity IR v1.4（降级模式）：缺失 raw Value / BOM/PCB 标志 / 料号 / 差分对字段，相关规则将自动跳过并记入 coverage.skippedRules。",
		},
	}, nil
}
