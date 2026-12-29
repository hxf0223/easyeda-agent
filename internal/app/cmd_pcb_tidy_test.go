package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/zhoushoujianwork/easyeda-agent/internal/workflow"
)

type tidyFakeDaemon struct {
	srv                     *httptest.Server
	comps                   []*refineFakeComp
	modified                bool
	unknownFootprintHole    bool
	failLineListAfterModify bool
	injectSilkAfterModify   bool
}

func newTidyFakeDaemon(t *testing.T, comps []*refineFakeComp) (*appConfig, *tidyFakeDaemon, func()) {
	t.Helper()
	t.Setenv(workflow.EnvDir, t.TempDir())
	d := &tidyFakeDaemon{comps: comps}
	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"service":"easyeda-agent","status":"ok","windows":[{"windowId":"w1","context":{"projectName":"tidytest"}}]}`)
	})
	mux.HandleFunc("/action", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Action  string         `json:"action"`
			Payload map[string]any `json:"payload"`
		}
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &req)
		reply := func(result map[string]any) {
			out, _ := json.Marshal(map[string]any{"ok": true, "result": result})
			_, _ = w.Write(out)
		}
		switch req.Action {
		case "pcb.components.list":
			rows := make([]any, 0, len(d.comps))
			for _, c := range d.comps {
				rows = append(rows, c.toMap())
			}
			reply(map[string]any{"components": rows, "count": len(rows)})
		case "pcb.outline.get":
			reply(map[string]any{"bbox": map[string]any{"minX": 0, "minY": 0, "maxX": 2000, "maxY": 2000}})
		case "pcb.drc.rules":
			reply(ceshiRuleResult())
		case "pcb.line.list":
			if d.failLineListAfterModify && d.modified {
				fmt.Fprint(w, `{"ok":false,"error":{"code":"HOST_BUSY","message":"line list timed out"}}`)
				return
			}
			reply(map[string]any{"lines": []any{}, "arcs": []any{}, "arcsAvailable": true, "count": 0})
		case "pcb.via.list":
			reply(map[string]any{"vias": []any{}, "count": 0})
		case "pcb.pour.list":
			reply(map[string]any{"pours": []any{}, "count": 0})
		case "pcb.fill.list":
			reply(map[string]any{"fills": []any{}, "count": 0})
		case "pcb.region.list":
			reply(map[string]any{"regions": []any{}, "count": 0})
		case "pcb.layers.list":
			reply(map[string]any{"layers": []any{
				map[string]any{"id": 1, "name": "Top Layer", "type": "TOP"},
				map[string]any{"id": 2, "name": "Bottom Layer", "type": "BOTTOM"},
			}})
		case "pcb.constraint.list":
			reply(map[string]any{"diffPairs": []any{}, "equalGroups": []any{}})
		case "pcb.footprint.holes":
			if d.unknownFootprintHole {
				reply(map[string]any{
					"components": []any{map[string]any{"primitiveId": d.comps[0].id, "designator": d.comps[0].designator, "footprintKey": "fp1"}},
					"footprints": []any{map[string]any{"key": "fp1", "status": "unknown", "reason": "unreadable test footprint"}},
				})
				return
			}
			reply(map[string]any{"components": []any{}, "footprints": []any{}})
		case "pcb.silk.list":
			if d.injectSilkAfterModify && d.modified {
				// Place a silk label right over U1.1 pad.
				u := d.comps[0]
				reply(map[string]any{"texts": []any{map[string]any{
					"primitiveId": "silk-1", "designator": u.designator, "layer": 3, "text": "U1",
					"x": u.x + u.pads[0].dx, "y": u.y + u.pads[0].dy, "rotation": 0, "mirror": false,
					"bbox": map[string]any{
						"minX": u.x + u.pads[0].dx - 10, "minY": u.y + u.pads[0].dy - 10,
						"maxX": u.x + u.pads[0].dx + 10, "maxY": u.y + u.pads[0].dy + 10,
					},
				}}, "count": 1})
				return
			}
			reply(map[string]any{"texts": []any{}, "count": 0})
		case "pcb.component.modify":
			id, _ := req.Payload["primitiveId"].(string)
			patch, _ := req.Payload["patch"].(map[string]any)
			x, _ := patch["x"].(float64)
			y, _ := patch["y"].(float64)
			d.modified = true
			for _, c := range d.comps {
				if c.id == id {
					c.x, c.y = x, y
					reply(map[string]any{"primitiveId": id, "x": c.x, "y": c.y})
					return
				}
			}
			fmt.Fprint(w, `{"ok":false,"error":{"code":"NOT_FOUND","message":"component missing"}}`)
		default:
			reply(map[string]any{})
		}
	})
	d.srv = httptest.NewServer(mux)
	host, port, _ := strings.Cut(strings.TrimPrefix(d.srv.URL, "http://"), ":")
	cfg := &appConfig{host: host, ports: port + "-" + port}
	return cfg, d, d.srv.Close
}

func tidyTestOverlappingComps() []*refineFakeComp {
	return []*refineFakeComp{
		{
			id: "u1", designator: "U1", x: 1000, y: 1000, layer: 1,
			bbox: [4]float64{-150, -150, 150, 150},
			pads: []refineFakePad{
				{number: "1", net: "A", layer: 1, dx: -100, dy: 0, w: 20, h: 20},
				{number: "2", net: "B", layer: 1, dx: 100, dy: 0, w: 20, h: 20},
			},
		},
		{
			id: "c1", designator: "C1", x: 1170, y: 1000, layer: 1,
			bbox: [4]float64{-40, -20, 40, 20},
			pads: []refineFakePad{
				{number: "1", net: "A", layer: 1, dx: -20, dy: 0, w: 10, h: 10},
				{number: "2", net: "GND", layer: 1, dx: 20, dy: 0, w: 10, h: 10},
			},
		},
	}
}

func TestPcbTidyLiveUnroutedUnknownHoleDoesNotRollback(t *testing.T) {
	cfg, d, done := newTidyFakeDaemon(t, tidyTestOverlappingComps())
	defer done()
	d.unknownFootprintHole = true

	var stderr bytes.Buffer
	opts := defaultPcbTidyOpts()
	opts.Compact = false
	opts.Fixed = map[string]string{}
	rep, err := runPcbTidyLive(cfg, "w1", opts, true, false, false, &stderr)
	if err != nil {
		t.Fatalf("runPcbTidyLive error: %v", err)
	}
	if !rep.OK || rep.RolledBack || rep.Applied == 0 {
		t.Fatalf("expected unrouted tidy with unknown footprint hole to succeed, got %+v", rep)
	}
	if len(rep.CheckLimitations) == 0 {
		t.Fatalf("expected skipped hole limitations recorded transparently, got %+v", rep)
	}
}

func TestPcbTidyLiveCheckErrorSurfacesReason(t *testing.T) {
	cfg, d, done := newTidyFakeDaemon(t, tidyTestOverlappingComps())
	defer done()
	d.failLineListAfterModify = true

	var stderr bytes.Buffer
	opts := defaultPcbTidyOpts()
	opts.Compact = false
	opts.Fixed = map[string]string{}
	rep, err := runPcbTidyLive(cfg, "w1", opts, true, false, false, &stderr)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !rep.RolledBack {
		t.Fatalf("expected rollback when post-apply pcb check failed: %+v", rep)
	}
	if !strings.Contains(strings.Join(rep.RollbackCauses, "\n"), "line list timed out") ||
		!strings.Contains(rep.Summary, "line list timed out") {
		t.Fatalf("expected root cause error text in rollback diagnostics, got summary=%q causes=%v", rep.Summary, rep.RollbackCauses)
	}
}

func TestPcbTidyLiveFindingRegressionReportsExactCategoryAndObject(t *testing.T) {
	cfg, d, done := newTidyFakeDaemon(t, tidyTestOverlappingComps())
	defer done()
	d.injectSilkAfterModify = true

	var stderr bytes.Buffer
	opts := defaultPcbTidyOpts()
	opts.Compact = false
	opts.Fixed = map[string]string{}
	rep, err := runPcbTidyLive(cfg, "w1", opts, true, false, false, &stderr)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !rep.RolledBack {
		t.Fatalf("expected rollback on silk-over-pad regression: %+v", rep)
	}
	if !strings.Contains(rep.Summary, "silkOverPad 0→1") ||
		!strings.Contains(strings.Join(rep.RollbackCauses, "\n"), "silk-over-pad") {
		t.Fatalf("expected exact regression breakdown and cause, got summary=%q causes=%v", rep.Summary, rep.RollbackCauses)
	}
	var out bytes.Buffer
	renderPcbTidy(rep, &out)
	if !strings.Contains(out.String(), "回滚原因") {
		t.Fatalf("rendered output missing rollback causes:\n%s", out.String())
	}
}
