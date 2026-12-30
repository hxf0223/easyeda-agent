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
