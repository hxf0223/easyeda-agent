package app

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zhoushoujianwork/easyeda-agent/pkg/schreview"
)

func TestCollectSchReviewLive_SixPageMapAndRestore(t *testing.T) {
	artDir := t.TempDir()
	outDir := filepath.Join(t.TempDir(), "run")
	enetPath := filepath.Join(artDir, "design.enet")
	bomPath := filepath.Join(artDir, "bom.csv")
	svgPath := filepath.Join(artDir, "page.svg")
	_ = os.WriteFile(enetPath, []byte(`{"version":"2.0.0","components":{}}`), 0o644)
	_ = os.WriteFile(bomPath, []byte("Designator,Quantity\nU1,1\n"), 0o644)
	_ = os.WriteFile(svgPath, []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="-10 -800 1190 840"></svg>`), 0o644)

	activeUUID := "pg-mcu"
	var opened []string
	var compPayloads []map[string]any
	var imgPayloads []map[string]any
	var netPayloads []map[string]any

	fakeReq := func(action, window string, payload any) (*actionResult, error) {
		switch action {
		case "document.current":
			return &actionResult{OK: true, Result: map[string]any{"uuid": activeUUID}}, nil
		case "schematic.pages.list":
			return &actionResult{OK: true, Result: map[string]any{
				"schematics": []any{
					map[string]any{
						"uuid": "sch-1", "name": "AIO_Sch_1",
						"page": []any{
							map[string]any{"uuid": "pg-mcu", "name": "MCU"},
							map[string]any{"uuid": "pg-pwr", "name": "POWER"},
							map[string]any{"uuid": "pg-s1", "name": "S1"},
							map[string]any{"uuid": "pg-s2", "name": "S2"},
							map[string]any{"uuid": "pg-s3", "name": "S3"},
							map[string]any{"uuid": "pg-s4", "name": "S4"},
						},
					},
					map[string]any{
						"uuid": "sch-2", "name": "Sub_Sch_2",
						// Same page name "MCU" in another schematic must NOT collide!
						"page": []any{map[string]any{"uuid": "pg-sub-mcu", "name": "MCU"}},
					},
				},
			}}, nil
		case "schematic.export.netlist":
			netPayloads = append(netPayloads, payload.(map[string]any))
			return &actionResult{OK: true, Artifacts: []artifactRef{{Path: enetPath}}}, nil
		case "schematic.export.bom":
			return &actionResult{OK: true, Artifacts: []artifactRef{{Path: bomPath}}}, nil
		case "schematic.drc.check":
			return &actionResult{OK: true, Result: map[string]any{
				"raw": []any{map[string]any{
					"type": "warn", "rule": "SHOWDANDLING",
					"primitives": []any{
						map[string]any{"primitiveId": "d1", "sheet": "MCU", "name": "$1N1"},
						// EasyEDA Pro 4.1.x returns PageUUID as sheet.
						map[string]any{"primitiveId": "d2", "sheet": "pg-pwr", "name": "+8V"},
					},
				}},
			}}, nil
		case "schematic.page.open":
			u := payload.(map[string]any)["schematicPageUuid"].(string)
			opened = append(opened, u)
			activeUUID = u
			return &actionResult{OK: true, Result: map[string]any{"ready": true}}, nil
		case "schematic.components.list":
			pm := payload.(map[string]any)
			compPayloads = append(compPayloads, pm)
			return &actionResult{OK: true, Result: map[string]any{
				"components": []any{map[string]any{
					"primitiveId": "p-" + activeUUID,
					"uniqueId":    "u-" + activeUUID,
					"designator":  "U_" + activeUUID,
					"bbox":        map[string]any{"minX": 0.0, "minY": 0.0, "maxX": 100.0, "maxY": 80.0},
					"pins": []any{map[string]any{
						"pinNumber": "1", "pinName": "VDD", "pinType": "POWER", "noConnected": false,
					}},
				}},
			}}, nil
		case "schematic.export.image":
			imgPayloads = append(imgPayloads, payload.(map[string]any))
			return &actionResult{OK: true, Artifacts: []artifactRef{{Path: svgPath}}}, nil
		default:
			return nil, fmt.Errorf("unexpected action: %s", action)
		}
	}

	res, err := collectSchReviewLive(fakeReq, schReviewCollectOptions{
		OutDir: outDir, MapPages: true,
	})
	if err != nil {
		t.Fatalf("collect failed: %v", err)
	}
	if res.PagesCollected != 7 {
		t.Fatalf("expected 7 pages collected, got %d", res.PagesCollected)
	}
	if activeUUID != "pg-mcu" {
		t.Fatalf("original page was not restored: got %s", activeUUID)
	}
	// Opened must skip pg-mcu during loop, then restore pg-mcu once at the end.
	if len(opened) != 7 || opened[len(opened)-1] != "pg-mcu" {
		t.Fatalf("unexpected page open sequence: %v", opened)
	}
	if netPayloads[0]["netlistType"] != "JLCEDA" {
		t.Fatalf("must explicitly request netlistType=JLCEDA, got %v", netPayloads[0])
	}
	for _, p := range compPayloads {
		if p["componentType"] != "part" || p["includePinNets"] != false || p["includePins"] != true || p["includeBBox"] != true {
			t.Fatalf("unexpected components.list payload: %v", p)
		}
	}
	for _, p := range imgPayloads {
		if p["scope"] != "page" || p["format"] != "svg" {
			t.Fatalf("unexpected export.image payload (must use scope=page): %v", p)
		}
	}
	geoBytes, err := os.ReadFile(res.GeometryPath)
	if err != nil {
		t.Fatal(err)
	}
	var geo schreview.Geometry
	if err := json.Unmarshal(geoBytes, &geo); err != nil {
		t.Fatal(err)
	}
	if _, ok := geo.Pages["AIO_Sch_1__MCU"]; !ok {
		t.Fatalf("missing AIO_Sch_1__MCU key in %+v", geo.Pages)
	}
	if _, ok := geo.Pages["Sub_Sch_2__MCU"]; !ok {
		t.Fatalf("missing Sub_Sch_2__MCU key (same-name collision!)")
	}
	if geo.Pages["AIO_Sch_1__MCU"].SVGViewBox != "-10 -800 1190 840" {
		t.Fatalf("unexpected svgViewBox: %q", geo.Pages["AIO_Sch_1__MCU"].SVGViewBox)
	}
	if len(geo.Pages) != 7 {
		t.Fatalf("expected exactly 7 named pages (no duplicate __current__), got %d", len(geo.Pages))
	}
	if _, ok := geo.Pages["__current__"]; ok {
		t.Fatal("multi-page geometry must not emit duplicate __current__ alias")
	}
	if _, ok := geo.Pages["AIO_Sch_1__POWER"].DrcPrimitives["d2"]; !ok {
		t.Fatalf("expected DRC primitive d2 mapped via PageUUID pg-pwr, got %+v", geo.Pages["AIO_Sch_1__POWER"].DrcPrimitives)
	}
}

func TestCollectSchReviewLive_RestoreFailureAndNetlistError(t *testing.T) {
	outDir := filepath.Join(t.TempDir(), "run")
	artDir := t.TempDir()
	enetPath := filepath.Join(artDir, "design.enet")
	_ = os.WriteFile(enetPath, []byte(`{"version":"2.0.0","components":{}}`), 0o644)

	// 1. Netlist export failure aborts immediately.
	failNet := func(action, window string, payload any) (*actionResult, error) {
		switch action {
		case "document.current":
			return &actionResult{OK: true, Result: map[string]any{"uuid": "p1"}}, nil
		case "schematic.pages.list":
			return &actionResult{OK: true, Result: map[string]any{}}, nil
		case "schematic.export.netlist":
			return nil, fmt.Errorf("bridge down")
		default:
			return nil, fmt.Errorf("unexpected %s", action)
		}
	}
	if _, err := collectSchReviewLive(failNet, schReviewCollectOptions{OutDir: outDir}); err == nil || !strings.Contains(err.Error(), "netlist") {
		t.Fatalf("expected netlist error, got %v", err)
	}

	// 2. Restore page mismatch returns explicit error.
	badRestore := func(action, window string, payload any) (*actionResult, error) {
		switch action {
		case "document.current":
			return &actionResult{OK: true, Result: map[string]any{"uuid": "p-orig"}}, nil
		case "schematic.pages.list":
			return &actionResult{OK: true, Result: map[string]any{
				"pages": []any{
					map[string]any{"uuid": "p-orig", "name": "P1"},
					map[string]any{"uuid": "p-2", "name": "P2"},
				},
			}}, nil
		case "schematic.export.netlist":
			return &actionResult{OK: true, Artifacts: []artifactRef{{Path: enetPath}}}, nil
		case "schematic.export.bom":
			return nil, fmt.Errorf("bom unavailable")
		case "schematic.drc.check":
			return nil, fmt.Errorf("drc unavailable")
		case "schematic.components.list":
			return &actionResult{OK: true, Result: map[string]any{"components": []any{}}}, nil
		case "schematic.page.open":
			if payload.(map[string]any)["schematicPageUuid"] == "p-orig" {
				return nil, fmt.Errorf("cannot reopen original")
			}
			return &actionResult{OK: true, Result: map[string]any{"ready": true}}, nil
		default:
			return nil, fmt.Errorf("unexpected %s", action)
		}
	}
	if _, err := collectSchReviewLive(badRestore, schReviewCollectOptions{OutDir: outDir, MapPages: true, NoScreenshots: true}); err == nil || !strings.Contains(err.Error(), "restore") {
		t.Fatalf("expected restore failure error, got %v", err)
	}
}
