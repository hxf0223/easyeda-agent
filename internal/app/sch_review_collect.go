package app

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/zhoushoujianwork/easyeda-agent/pkg/schreview"
)

const schReviewCollectTimeout = 60 * time.Second

// reviewActionRequester abstracts typed daemon calls for offline unit tests.
type reviewActionRequester func(action, window string, payload any) (*actionResult, error)

// schReviewCollectOptions configures read-only live schematic collection.
type schReviewCollectOptions struct {
	OutDir        string
	Window        string
	MapPages      bool
	NoScreenshots bool
}

// schReviewCollectResult summarizes collected artifacts and warnings.
type schReviewCollectResult struct {
	OutDir           string   `json:"outDir"`
	OriginalPageUUID string   `json:"originalPageUuid"`
	PagesCollected   int      `json:"pagesCollected"`
	NetlistPath      string   `json:"netlistPath"`
	BomPath          string   `json:"bomPath,omitempty"`
	DrcPath          string   `json:"drcPath,omitempty"`
	PinsPath         string   `json:"pinsPath"`
	GeometryPath     string   `json:"geometryPath"`
	Warnings         []string `json:"warnings,omitempty"`
}

var svgViewBoxRe = regexp.MustCompile(`(?i)viewBox\s*=\s*["']([^"']+)["']`)

func extractSVGViewBox(svg string) string {
	m := svgViewBoxRe.FindStringSubmatch(svg)
	if len(m) != 2 {
		return ""
	}
	return strings.Join(strings.Fields(m[1]), " ")
}

func readArtifactBytes(res *actionResult) ([]byte, error) {
	if res == nil || len(res.Artifacts) == 0 || strings.TrimSpace(res.Artifacts[0].Path) == "" {
		return nil, fmt.Errorf("action returned no artifact file path")
	}
	return os.ReadFile(res.Artifacts[0].Path)
}

func collectSchReviewLive(req reviewActionRequester, opts schReviewCollectOptions) (ret schReviewCollectResult, retErr error) {
	if strings.TrimSpace(opts.OutDir) == "" {
		return ret, fmt.Errorf("outDir is required")
	}
	if err := os.MkdirAll(opts.OutDir, 0o755); err != nil {
		return ret, err
	}
	ret.OutDir = opts.OutDir

	// 1. Identify current document and schematic page catalog.
	curRes, err := req("document.current", opts.Window, nil)
	if err != nil {
		return ret, fmt.Errorf("document.current failed: %w", err)
	}
	originalUUID := stringVal(curRes.Result["uuid"])
	if originalUUID == "" {
		return ret, fmt.Errorf("document.current returned empty uuid")
	}
	ret.OriginalPageUUID = originalUUID

	type pageEntry struct {
		uuid          string
		name          string
		schematicUUID string
		schematicName string
	}
	var pages []pageEntry
	schematicNames := map[string]string{}
	pagesRes, err := req("schematic.pages.list", opts.Window, nil)
	if err != nil {
		ret.Warnings = append(ret.Warnings, fmt.Sprintf("schematic.pages.list failed: %v", err))
	} else {
		if schList, ok := pagesRes.Result["schematics"].([]any); ok {
			for _, rawSch := range schList {
				sm, ok := rawSch.(map[string]any)
				if !ok {
					continue
				}
				su := stringVal(sm["uuid"])
				sn := stringVal(sm["name"])
				if su != "" && sn != "" {
					schematicNames[su] = sn
				}
				if plist, ok := sm["page"].([]any); ok {
					for _, rawP := range plist {
						pm, ok := rawP.(map[string]any)
						if !ok {
							continue
						}
						pu := stringVal(pm["uuid"])
						if pu == "" {
							continue
						}
						pages = append(pages, pageEntry{
							uuid:          pu,
							name:          firstStr(stringVal(pm["name"]), pu),
							schematicUUID: su,
							schematicName: sn,
						})
					}
				}
			}
		}
		if len(pages) == 0 {
			if plist, ok := pagesRes.Result["pages"].([]any); ok {
				for _, rawP := range plist {
					pm, ok := rawP.(map[string]any)
					if !ok {
						continue
					}
					pu := stringVal(pm["uuid"])
					if pu == "" {
						continue
					}
					su := stringVal(pm["parentSchematicUuid"])
					pages = append(pages, pageEntry{
						uuid:          pu,
						name:          firstStr(stringVal(pm["name"]), pu),
						schematicUUID: su,
						schematicName: schematicNames[su],
					})
				}
			}
		}
	}
	var currentPage pageEntry
	foundCur := false
	for _, p := range pages {
		if p.uuid == originalUUID {
			currentPage = p
			foundCur = true
			break
		}
	}
	if !foundCur {
		currentPage = pageEntry{uuid: originalUUID, name: "Page"}
	}

	// 2. Export JLCEDA .enet netlist (required).
	netRes, err := req("schematic.export.netlist", opts.Window, map[string]any{
		"fileName":    "design",
		"netlistType": "JLCEDA",
	})
	if err != nil {
		return ret, fmt.Errorf("schematic.export.netlist failed: %w", err)
	}
	netBytes, err := readArtifactBytes(netRes)
	if err != nil || len(netBytes) == 0 {
		return ret, fmt.Errorf("schematic.export.netlist returned empty artifact: %v", err)
	}
	netPath := filepath.Join(opts.OutDir, "design.enet")
	if err := os.WriteFile(netPath, netBytes, 0o644); err != nil {
		return ret, err
	}
	ret.NetlistPath = netPath

	// 3. Export BOM (best-effort).
	bomRes, err := req("schematic.export.bom", opts.Window, map[string]any{
		"fileName": "bom",
		"fileType": "csv",
	})
	if err != nil {
		ret.Warnings = append(ret.Warnings, fmt.Sprintf("schematic.export.bom skipped: %v", err))
	} else if bomBytes, rErr := readArtifactBytes(bomRes); rErr == nil && len(bomBytes) > 0 {
		bomPath := filepath.Join(opts.OutDir, "bom.csv")
		if wErr := os.WriteFile(bomPath, bomBytes, 0o644); wErr == nil {
			ret.BomPath = bomPath
		}
	} else {
		ret.Warnings = append(ret.Warnings, "schematic.export.bom returned no file")
	}

	// 4. Run schematic DRC (best-effort, preserve raw payload for V4 primitives[]).
	drcPrimsBySheet := map[string]map[string]any{}
	drcRes, err := req("schematic.drc.check", opts.Window, map[string]any{
		"includeVerboseError": true,
	})
	if err != nil {
		ret.Warnings = append(ret.Warnings, fmt.Sprintf("schematic.drc.check skipped: %v", err))
	} else if drcRes != nil && drcRes.Result != nil {
		drcPath := filepath.Join(opts.OutDir, "drc.json")
		rawToWrite := drcRes.Result["raw"]
		if rawToWrite == nil {
			rawToWrite = drcRes.Result
		}
		if wErr := writeReviewJSON(drcPath, rawToWrite); wErr == nil {
			ret.DrcPath = drcPath
		}
		if arr, ok := rawToWrite.([]any); ok {
			for _, el := range arr {
				em, ok := el.(map[string]any)
				if !ok {
					continue
				}
				prims, _ := em["primitives"].([]any)
				for _, pr := range prims {
					pm, ok := pr.(map[string]any)
					if !ok {
						continue
					}
					pid := stringVal(pm["primitiveId"])
					sheet := firstStr(stringVal(pm["sheet"]), stringVal(pm["page"]), stringVal(pm["pageName"]))
					if pid != "" && sheet != "" {
						if drcPrimsBySheet[sheet] == nil {
							drcPrimsBySheet[sheet] = map[string]any{}
						}
						drcPrimsBySheet[sheet][pid] = map[string]any{"name": stringVal(pm["name"])}
					}
				}
			}
		}
	}

	// Track page switching so defer ALWAYS restores originalPageUUID and verifies it.
	switchedPage := false
	defer func() {
		if !switchedPage {
			return
		}
		if _, err := req("schematic.page.open", opts.Window, map[string]any{
			"schematicPageUuid": originalUUID,
		}); err != nil {
			restoreErr := fmt.Errorf("failed to restore original schematic page %s: %w", originalUUID, err)
			if retErr == nil {
				retErr = restoreErr
			} else {
				ret.Warnings = append(ret.Warnings, restoreErr.Error())
			}
			return
		}
		checkRes, err := req("document.current", opts.Window, nil)
		if err != nil {
			restoreErr := fmt.Errorf("failed to verify restored schematic page %s: %w", originalUUID, err)
			if retErr == nil {
				retErr = restoreErr
			} else {
				ret.Warnings = append(ret.Warnings, restoreErr.Error())
			}
			return
		}
		if gotUUID := stringVal(checkRes.Result["uuid"]); gotUUID != originalUUID {
			restoreErr := fmt.Errorf("original schematic page restore mismatch: want %s, got %s", originalUUID, gotUUID)
			if retErr == nil {
				retErr = restoreErr
			} else {
				ret.Warnings = append(ret.Warnings, restoreErr.Error())
			}
		}
	}()

	// 5 & 6. Collect active page parts/pins/bbox/SVG, then optionally cycle other pages.
	type pinDumpComp struct {
		UID        string           `json:"uid"`
		Designator string           `json:"designator"`
		Pins       []schreview.Pin  `json:"pins"`
	}
	var allPins []pinDumpComp
	seenPinUID := map[string]bool{}
	usedPageKeys := map[string]bool{}
	geo := &schreview.Geometry{
		CurrentPage:      currentPage.name,
		CurrentSchematic: currentPage.schematicName,
		Pages:            map[string]schreview.PageGeometry{},
	}

	collectOnePage := func(pe pageEntry, isCurrent bool) {
		key := schreview.PageFileKey(pe.schematicName, pe.name, pe.uuid, usedPageKeys)
		drcPrims := drcPrimsBySheet[pe.uuid]
		if len(drcPrims) == 0 {
			drcPrims = drcPrimsBySheet[pe.name]
		}
		if len(drcPrims) == 0 {
			label := schreview.PageLabel(pe.schematicName, pe.name)
			if label != "" && len(drcPrimsBySheet[label]) > 0 {
				drcPrims = drcPrimsBySheet[label]
			}
		}
		pg := schreview.PageGeometry{
			PageUUID:        pe.uuid,
			PageName:        pe.name,
			PageFileKey:     key,
			SchematicUUID:   pe.schematicUUID,
			SchematicName:   pe.schematicName,
			Components:      map[string]schreview.ComponentGeometry{},
			DesignatorIndex: map[string][]string{},
			DrcPrimitives:   drcPrims,
		}

		compRes, err := req("schematic.components.list", opts.Window, map[string]any{
			"allPages":       false,
			"componentType":  "part",
			"includePins":    true,
			"includePinNets": false,
			"includeBBox":    true,
		})
		if err != nil {
			ret.Warnings = append(ret.Warnings, fmt.Sprintf("components.list failed on page %s: %v", pe.name, err))
		} else if comps, ok := compRes.Result["components"].([]any); ok {
			for _, rawC := range comps {
				cm, ok := rawC.(map[string]any)
				if !ok {
					continue
				}
				uid := stringVal(cm["uniqueId"])
				des := stringVal(cm["designator"])
				pid := stringVal(cm["primitiveId"])
				if uid == "" {
					continue
				}
				var bb *schreview.BBox
				if bm, ok := cm["bbox"].(map[string]any); ok {
					minX, ok1 := schReviewAsFloat(bm["minX"])
					minY, ok2 := schReviewAsFloat(bm["minY"])
					maxX, ok3 := schReviewAsFloat(bm["maxX"])
					maxY, ok4 := schReviewAsFloat(bm["maxY"])
					if ok1 && ok2 && ok3 && ok4 && maxX > minX && maxY > minY {
						bb = &schreview.BBox{MinX: minX, MinY: minY, MaxX: maxX, MaxY: maxY}
					}
				}
				pg.Components[uid] = schreview.ComponentGeometry{
					UID:         uid,
					Designator:  des,
					PrimitiveID: pid,
					BBox:        bb,
				}
				if des != "" {
					pg.DesignatorIndex[des] = append(pg.DesignatorIndex[des], uid)
				}
				if !seenPinUID[uid] {
					seenPinUID[uid] = true
					var pList []schreview.Pin
					if rawPins, ok := cm["pins"].([]any); ok {
						for _, rp := range rawPins {
							pm, ok := rp.(map[string]any)
							if !ok {
								continue
							}
							pList = append(pList, schreview.Pin{
								Number:    firstStr(stringVal(pm["pinNumber"]), stringVal(pm["number"])),
								Name:      firstStr(stringVal(pm["pinName"]), stringVal(pm["name"])),
								PinType:   stringVal(pm["pinType"]),
								NoConnect: pm["noConnected"] == true || pm["noConnect"] == true,
							})
						}
					}
					allPins = append(allPins, pinDumpComp{UID: uid, Designator: des, Pins: pList})
				}
			}
		}

		if !opts.NoScreenshots {
			// Web EDA requires scope:"page" ('Current Page'), NEVER 'Current Schematic Page'.
			imgRes, err := req("schematic.export.image", opts.Window, map[string]any{
				"format": "svg",
				"scope":  "page",
			})
			if err != nil {
				ret.Warnings = append(ret.Warnings, fmt.Sprintf("export.image failed on page %s: %v", pe.name, err))
			} else if svgBytes, rErr := readArtifactBytes(imgRes); rErr == nil && len(svgBytes) > 0 {
				svgFile := "page-" + key + ".svg"
				svgPath := filepath.Join(opts.OutDir, svgFile)
				if wErr := os.WriteFile(svgPath, svgBytes, 0o644); wErr == nil {
					pg.SVGPath = svgFile
					pg.SVGViewBox = extractSVGViewBox(string(svgBytes))
				}
			} else {
				ret.Warnings = append(ret.Warnings, fmt.Sprintf("export.image returned empty file on page %s", pe.name))
			}
		}

		geo.Pages[key] = pg
		if isCurrent && (!opts.MapPages || len(pages) <= 1) && key != "__current__" {
			geo.Pages["__current__"] = pg
		}
		ret.PagesCollected++
	}

	collectOnePage(currentPage, true)

	if opts.MapPages && len(pages) > 1 {
		for _, pe := range pages {
			if pe.uuid == originalUUID {
				continue // already collected as current page
			}
			switchedPage = true
			if _, err := req("schematic.page.open", opts.Window, map[string]any{
				"schematicPageUuid": pe.uuid,
			}); err != nil {
				ret.Warnings = append(ret.Warnings, fmt.Sprintf("schematic.page.open failed for %s: %v", pe.name, err))
				continue
			}
			collectOnePage(pe, false)
		}
	}

	pinsPath := filepath.Join(opts.OutDir, "pins.json")
	if err := writeReviewJSON(pinsPath, allPins); err != nil {
		return ret, err
	}
	ret.PinsPath = pinsPath

	geoPath := filepath.Join(opts.OutDir, "geometry.json")
	if err := writeReviewJSON(geoPath, geo); err != nil {
		return ret, err
	}
	ret.GeometryPath = geoPath
	return ret, nil
}

func firstStr(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func schReviewAsFloat(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case int:
		return float64(x), true
	case json.Number:
		f, err := x.Float64()
		return f, err == nil
	default:
		return 0, false
	}
}
