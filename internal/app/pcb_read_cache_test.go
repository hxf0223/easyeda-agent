package app

import (
	"bytes"
	"io"
	"sync"
	"testing"
)

func TestPcbReadCacheSupersetHitsAndLayerFilterIsolation(t *testing.T) {
	cache := newPcbReadCache()
	win := "w1"
	comps := &actionResult{OK: true, Result: map[string]any{"components": []any{map[string]any{"designator": "U1"}}}}
	lines := &actionResult{OK: true, Result: map[string]any{"lines": []any{map[string]any{"primitiveId": "l1"}}, "arcs": []any{}, "arcsAvailable": true}}
	vias := &actionResult{OK: true, Result: map[string]any{"vias": []any{map[string]any{"primitiveId": "v1"}}}}
	fills := &actionResult{
		OK: true,
		Result: map[string]any{
			"fills": []any{
				map[string]any{"primitiveId": "f1", "layer": float64(1)},
				map[string]any{"primitiveId": "f12", "layer": float64(12)},
				map[string]any{"primitiveId": "f12b", "layer": float64(12)},
			},
			"count": float64(3),
		},
	}

	cache.set(win, "pcb.components.list", map[string]any{"includeBBox": true, "includePads": true}, comps)
	cache.set(win, "pcb.line.list", map[string]any{"precise": true}, lines)
	cache.set(win, "pcb.via.list", map[string]any{"precise": true}, vias)
	cache.set(win, "pcb.fill.list", map[string]any{"includeBBox": true}, fills)

	if got, hit := cache.get(win, "pcb.components.list", map[string]any{"includePads": true}); !hit || got != comps {
		t.Fatalf("components subset should hit superset cache: hit=%v", hit)
	}
	if got, hit := cache.get(win, "pcb.line.list", nil); !hit || got != lines {
		t.Fatalf("line nil payload should hit precise superset cache: hit=%v", hit)
	}
	if got, hit := cache.get(win, "pcb.via.list", nil); !hit || got != vias {
		t.Fatalf("via nil payload should hit precise superset cache: hit=%v", hit)
	}
	if got, hit := cache.get(win, "pcb.fill.list", nil); !hit || got != fills {
		t.Fatalf("fill nil payload should hit includeBBox superset cache: hit=%v", hit)
	}
	gotL12, hit := cache.get(win, "pcb.fill.list", map[string]any{"layer": 12, "includeBBox": true})
	if !hit || gotL12 == nil {
		t.Fatalf("fill layer=12 should hit includeBBox superset cache with filtering")
	}
	if gotL12.Result["count"] != 2 || len(gotL12.Result["fills"].([]any)) != 2 {
		t.Fatalf("expected 2 layer-12 fills, got count=%v fills=%v", gotL12.Result["count"], gotL12.Result["fills"])
	}
	// Original cached fill list must stay untouched.
	if len(fills.Result["fills"].([]any)) != 3 || fills.Result["count"] != float64(3) {
		t.Fatalf("layer filtering mutated cached superset entry: %+v", fills.Result)
	}
	// A net filter is NOT covered by the superset entry.
	if _, hit := cache.get(win, "pcb.fill.list", map[string]any{"net": "GND", "includeBBox": true}); hit {
		t.Fatal("fill query with net filter must not hit unfiltered superset cache")
	}
}

func TestPcbCheckDeduplicatesSupersetReadsBeforePostSnap(t *testing.T) {
	var mu sync.Mutex
	counts := map[string]int{}
	cfg := newClearanceCheckFixtureWithHook(t, 20, func(action string, _ int, _ map[string]any) {
		mu.Lock()
		counts[action]++
		mu.Unlock()
	}, func(results map[string]map[string]any) {
		results["pcb.layers.list"] = map[string]any{
			"copperLayerCount": 2,
			"layers": []any{
				map[string]any{"id": 1, "name": "TopLayer", "type": "TOP", "layerStatus": 1},
				map[string]any{"id": 2, "name": "BottomLayer", "type": "BOTTOM", "layerStatus": 1},
			},
		}
	})
	var stdout bytes.Buffer
	err := runPcbCheckWithOptions(cfg, "w1", 0, nil, false, true, pcbCheckOptions{DisablePreSim: true}, &stdout, io.Discard)
	if err != nil {
		t.Fatalf("runPcbCheckWithOptions failed: %v", err)
	}
	// preSnap + gather share one cache (1 call each) + fresh postSnap (1 call each) = 2 calls total.
	for _, action := range []string{"pcb.components.list", "pcb.line.list", "pcb.via.list", "pcb.fill.list", "pcb.drc.rules"} {
		if got := counts[action]; got != 2 {
			t.Fatalf("%s called %d times, want 2 (1 cached preSnap+gather, 1 fresh postSnap); all=%v", action, got, counts)
		}
	}
}

func TestPcbCheckPlainModeDeduplicatesComponentsAndFills(t *testing.T) {
	var mu sync.Mutex
	counts := map[string]int{}
	cfg := newClearanceCheckFixtureWithHook(t, 20, func(action string, _ int, _ map[string]any) {
		mu.Lock()
		counts[action]++
		mu.Unlock()
	}, func(results map[string]map[string]any) {
		results["pcb.layers.list"] = map[string]any{
			"copperLayerCount": 2,
			"layers": []any{
				map[string]any{"id": 1, "name": "TopLayer", "type": "TOP", "layerStatus": 1},
				map[string]any{"id": 2, "name": "BottomLayer", "type": "BOTTOM", "layerStatus": 1},
			},
		}
		// Mix a layer-12 milled slot (with bbox) and a layer-1 copper fill.
		results["pcb.fill.list"] = map[string]any{
			"fills": []any{
				map[string]any{
					"primitiveId": "slot-12", "layer": float64(12),
					"bbox": map[string]any{"minX": 100.0, "minY": 100.0, "maxX": 200.0, "maxY": 200.0},
				},
				map[string]any{
					"primitiveId": "cu-1", "net": "+5V", "layer": float64(1), "geometryAvailable": true,
					"bbox":   map[string]any{"minX": 0.0, "minY": 0.0, "maxX": 50.0, "maxY": 50.0},
					"source": []any{0.0, 0.0, "L", 50.0, 0.0, 50.0, 50.0, 0.0, 50.0},
				},
			},
		}
	})
	var stdout bytes.Buffer
	err := runPcbCheckWithOptions(cfg, "w1", 0, nil, false, false, pcbCheckOptions{DisablePreSim: true}, &stdout, io.Discard)
	if err != nil {
		t.Fatalf("runPcbCheckWithOptions plain failed: %v", err)
	}
	for _, action := range []string{"pcb.components.list", "pcb.fill.list", "pcb.line.list", "pcb.via.list", "pcb.drc.rules"} {
		if got := counts[action]; got != 1 {
			t.Fatalf("plain pcb check called %s %d times, want 1; all=%v", action, got, counts)
		}
	}

	// Verify the exact superset payloads and layer-12 slot filtering when readCache is active.
	var calls []autolayoutTestCall
	wireCfg, _, closeServer := newAutolayoutTestDaemon(t, func(_ int, c autolayoutTestCall) string {
		calls = append(calls, c)
		switch c.Action {
		case "pcb.components.list":
			return `{"ok":true,"windowId":"w1","result":{"components":[]}}`
		case "pcb.fill.list":
			return `{"ok":true,"windowId":"w1","result":{"fills":[{"primitiveId":"slot-12","layer":12,"bbox":{"minX":100,"minY":100,"maxX":200,"maxY":200}},{"primitiveId":"cu-1","layer":1,"bbox":{"minX":0,"minY":0,"maxX":50,"maxY":50}}]}}`
		default:
			return `{"ok":true,"windowId":"w1","result":{}}`
		}
	})
	defer closeServer()
	wireCfg.readCache = newPcbReadCache()
	if _, _, _, err := fetchPcbPadsAndCompsWithCoverage(wireCfg, "w1"); err != nil {
		t.Fatalf("fetchPcbPadsAndCompsWithCoverage failed: %v", err)
	}
	slots, err := fetchPcbSlots(wireCfg, "w1")
	if err != nil {
		t.Fatalf("fetchPcbSlots failed: %v", err)
	}
	if len(slots) != 1 || slots[0].ID != "slot-12" {
		t.Fatalf("expected only layer-12 slot-12, got %+v", slots)
	}
	if len(calls) != 2 {
		t.Fatalf("expected 2 wire calls, got %d: %+v", len(calls), calls)
	}
	if calls[0].Payload["includeBBox"] != true || calls[0].Payload["includePads"] != true {
		t.Fatalf("expected superset pcb.components.list payload, got %+v", calls[0].Payload)
	}
	if calls[1].Payload["includeBBox"] != true {
		t.Fatalf("expected superset pcb.fill.list payload, got %+v", calls[1].Payload)
	}
	if _, hasLayer := calls[1].Payload["layer"]; hasLayer {
		t.Fatalf("expected unfiltered superset pcb.fill.list payload, got %+v", calls[1].Payload)
	}
}
