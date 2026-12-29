package app

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPcbRatlinesAndPourRebuildByLayerCLI(t *testing.T) {
	var lastAction string
	var lastPayload map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			_, _ = w.Write([]byte(`{"service":"easyeda-agent","windows":[{"windowId":"w1"}]}`))
			return
		}
		var req struct {
			Action  string         `json:"action"`
			Payload map[string]any `json:"payload"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		lastAction = req.Action
		lastPayload = req.Payload
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": map[string]any{"available": true}})
	}))
	defer srv.Close()
	host, port, _ := strings.Cut(strings.TrimPrefix(srv.URL, "http://"), ":")
	base := []string{"--host", host, "--ports", port + "-" + port, "--window", "w1"}

	var out, errBuf bytes.Buffer
	code := Run(append(append([]string(nil), base...), "pcb", "ratlines", "--limit", "20", "--net", "GND"), &out, &errBuf)
	if code != 0 || lastAction != "pcb.ratlines.list" || lastPayload["limit"] != float64(20) || lastPayload["net"] != "GND" {
		t.Fatalf("ratlines dispatch failed: code=%d action=%s payload=%+v stderr=%s", code, lastAction, lastPayload, errBuf.String())
	}

	out.Reset()
	errBuf.Reset()
	code = Run(append(append([]string(nil), base...), "pcb", "ratlines", "--limit", "0"), &out, &errBuf)
	if code == 0 {
		t.Fatal("expected invalid --limit 0 to fail")
	}

	out.Reset()
	errBuf.Reset()
	lastAction, lastPayload = "", nil
	code = Run(append(append([]string(nil), base...), "pcb", "pour-rebuild", "--layer", "15,17"), &out, &errBuf)
	if code != 0 || lastAction != "pcb.pour.rebuild" {
		t.Fatalf("pour-rebuild --layer failed: code=%d action=%s stderr=%s", code, lastAction, errBuf.String())
	}
	gotLayers, ok := lastPayload["layers"].([]any)
	if !ok || len(gotLayers) != 2 || gotLayers[0] != float64(15) || gotLayers[1] != float64(17) {
		t.Fatalf("unexpected layers payload: %+v", lastPayload)
	}

	out.Reset()
	errBuf.Reset()
	code = Run(append(append([]string(nil), base...), "pcb", "pour-rebuild", "--net", "GND", "--layer", "15"), &out, &errBuf)
	if code == 0 {
		t.Fatal("expected --net + --layer conflict to fail")
	}

	out.Reset()
	errBuf.Reset()
	code = Run(append(append([]string(nil), base...), "pcb", "pour-rebuild", "--layer", "3"), &out, &errBuf)
	if code == 0 {
		t.Fatal("expected non-copper layer 3 to fail")
	}

	out.Reset()
	errBuf.Reset()
	lastAction, lastPayload = "", nil
	code = Run(append(append([]string(nil), base...), "pcb", "pour-rebuild", "--all"), &out, &errBuf)
	if code != 0 || lastAction != "pcb.pour.rebuild" || lastPayload["all"] != true {
		t.Fatalf("pour-rebuild --all failed: code=%d action=%s payload=%+v stderr=%s", code, lastAction, lastPayload, errBuf.String())
	}

	out.Reset()
	errBuf.Reset()
	code = Run(append(append([]string(nil), base...), "pcb", "pour-rebuild", "--all", "--net", "GND"), &out, &errBuf)
	if code == 0 {
		t.Fatal("expected --all + --net conflict to fail")
	}

	out.Reset()
	errBuf.Reset()
	lastAction, lastPayload = "", nil
	code = Run(append(append([]string(nil), base...), "pcb", "ratlines", "--all", "--limit", "50"), &out, &errBuf)
	if code != 0 || lastAction != "pcb.ratlines.list" || lastPayload["all"] != true || lastPayload["limit"] != float64(50) {
		t.Fatalf("ratlines --all failed: code=%d action=%s payload=%+v stderr=%s", code, lastAction, lastPayload, errBuf.String())
	}

	out.Reset()
	errBuf.Reset()
	lastAction, lastPayload = "", nil
	code = Run(append(append([]string(nil), base...), "pcb", "ratlines", "--cursor", "c1"), &out, &errBuf)
	if code != 0 || lastAction != "pcb.ratlines.list" || lastPayload["cursor"] != "c1" {
		t.Fatalf("ratlines --cursor failed: code=%d action=%s payload=%+v stderr=%s", code, lastAction, lastPayload, errBuf.String())
	}

	out.Reset()
	errBuf.Reset()
	code = Run(append(append([]string(nil), base...), "pcb", "ratlines", "--all", "--cursor", "c1"), &out, &errBuf)
	if code == 0 {
		t.Fatal("expected --all + --cursor conflict to fail")
	}

	out.Reset()
	errBuf.Reset()
	lastAction, lastPayload = "", nil
	code = Run(append(append([]string(nil), base...), "pcb", "arc", "--x1", "0", "--y1", "0", "--x2", "100", "--y2", "100", "--angle", "90", "--width", "6", "--net", "SIG", "--locked"), &out, &errBuf)
	if code != 0 || lastAction != "pcb.arc.create" || lastPayload["arcAngle"] != float64(90) || lastPayload["net"] != "SIG" || lastPayload["locked"] != true {
		t.Fatalf("pcb arc failed: code=%d action=%s payload=%+v stderr=%s", code, lastAction, lastPayload, errBuf.String())
	}

	out.Reset()
	errBuf.Reset()
	code = Run(append(append([]string(nil), base...), "pcb", "arc", "--x1", "0", "--y1", "0", "--x2", "100", "--y2", "100", "--angle", "0"), &out, &errBuf)
	if code == 0 {
		t.Fatal("expected zero arc angle to fail")
	}

	out.Reset()
	errBuf.Reset()
	code = Run(append(append([]string(nil), base...), "pcb", "arc", "--x1", "0", "--y1", "0", "--x2", "100", "--y2", "100", "--angle", "45", "--layer", "3"), &out, &errBuf)
	if code == 0 {
		t.Fatal("expected non-copper layer 3 to fail for pcb arc")
	}
}

func TestPcbDrcDetailedCLIAndFlatten(t *testing.T) {
	var lastPayload map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			_, _ = w.Write([]byte(`{"service":"easyeda-agent","windows":[{"windowId":"w1"}]}`))
			return
		}
		var req struct {
			Action  string         `json:"action"`
			Payload map[string]any `json:"payload"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		lastPayload = req.Payload
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok": true,
			"result": map[string]any{
				"passed":      false,
				"detailed":    true,
				"state":       "failed",
				"totalCount":  1,
				"failedItems": 0,
				"violations": []any{
					map[string]any{"rule": "Clearance Error", "net": "GND", "message": "too close"},
				},
			},
		})
	}))
	defer srv.Close()
	host, port, _ := strings.Cut(strings.TrimPrefix(srv.URL, "http://"), ":")
	base := []string{"--host", host, "--ports", port + "-" + port, "--window", "w1"}

	var out, errBuf bytes.Buffer
	code := Run(append(append([]string(nil), base...), "pcb", "drc", "--detailed", "--json"), &out, &errBuf)
	if code == 0 {
		t.Fatalf("expected non-zero exit when detailed DRC failed: stdout=%s", out.String())
	}
	if lastPayload["detailed"] != true {
		t.Fatalf("expected detailed=true payload, got %+v", lastPayload)
	}
	var report struct {
		Passed     bool               `json:"passed"`
		Detailed   bool               `json:"detailed"`
		State      string             `json:"state"`
		Total      int                `json:"total"`
		Violations []drcFlatViolation `json:"violations"`
	}
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatalf("decode flat report: %v\n%s", err, out.String())
	}
	if report.Passed || !report.Detailed || report.State != "failed" || report.Total != 1 || report.Violations[0].Rule != "Clearance Error" {
		t.Fatalf("unexpected detailed flat report: %+v", report)
	}
}

func TestFlattenDrcDetailedV4140ShapeAndPcbSaveWaitConsistent(t *testing.T) {
	raw := map[string]any{
		"passed":      false,
		"detailed":    true,
		"state":       "failed",
		"totalCount":  2,
		"failedItems": 0,
		"violations": []any{
			map[string]any{
				"clearance":   1.18,
				"errorType":   "Other Spacing",
				"explanation": "otherClearance",
				"globalIndex": "err1662",
				"layerIds":    []any{float64(12)},
				"minDistance": 0.95403,
				"obj1":        "e48",
				"obj1Type":    "Hole",
				"obj2":        "e47",
				"obj2Type":    "Hole",
				"position":    map[string]any{"x": -219.4869, "y": -623.96555},
				"ruleName":    "otherClearance",
			},
			map[string]any{
				"errorType":   "Netlist Error",
				"ruleName":    "Import Changes",
				"globalIndex": "err3323",
			},
		},
	}
	flat := flattenDrcResult(raw)
	if flat.Total != 2 || !flat.Detailed || flat.State != "failed" {
		t.Fatalf("unexpected flat header: %+v", flat)
	}
	var h2h *drcFlatViolation
	for i := range flat.Violations {
		if flat.Violations[i].Index == "err1662" {
			h2h = &flat.Violations[i]
		}
	}
	if h2h == nil {
		t.Fatalf("missing err1662 in %+v", flat.Violations)
	}
	if h2h.ObjType != "Hole to Hole" || h2h.Layer != "Multi-Layer" {
		t.Fatalf("expected Hole to Hole / Multi-Layer, got %+v", h2h)
	}
	if h2h.X == nil || h2h.Y == nil || *h2h.X != -219.49 || *h2h.Y != -623.97 {
		t.Fatalf("position must stay in mil (no x10 scaling), got %+v", h2h)
	}
	if len(h2h.Objs) != 2 || h2h.Objs[0] != "e48" || h2h.Objs[1] != "e47" {
		t.Fatalf("unexpected objs: %+v", h2h.Objs)
	}
	if !strings.Contains(h2h.Message, "9.54mil") || !strings.Contains(h2h.Message, "11.80mil") {
		t.Fatalf("unexpected detailed message: %q", h2h.Message)
	}

	// pcb save --wait-consistent CLI dispatch + invalid timeout check
	var lastAction string
	var lastPayload map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			_, _ = w.Write([]byte(`{"service":"easyeda-agent","windows":[{"windowId":"w1"}]}`))
			return
		}
		var req struct {
			Action  string         `json:"action"`
			Payload map[string]any `json:"payload"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		lastAction, lastPayload = req.Action, req.Payload
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": map[string]any{"saved": true, "docsConsistent": true}})
	}))
	defer srv.Close()
	host, port, _ := strings.Cut(strings.TrimPrefix(srv.URL, "http://"), ":")
	base := []string{"--host", host, "--ports", port + "-" + port, "--window", "w1"}

	var out, errBuf bytes.Buffer
	code := Run(append(append([]string(nil), base...), "pcb", "save", "--wait-consistent", "--consistent-timeout-ms", "12000"), &out, &errBuf)
	if code != 0 || lastAction != "pcb.save" || lastPayload["waitConsistent"] != true || lastPayload["consistentTimeoutMs"] != float64(12000) {
		t.Fatalf("pcb save --wait-consistent failed: code=%d action=%s payload=%+v stderr=%s", code, lastAction, lastPayload, errBuf.String())
	}
	out.Reset()
	errBuf.Reset()
	if code = Run(append(append([]string(nil), base...), "pcb", "save", "--wait-consistent", "--consistent-timeout-ms", "500"), &out, &errBuf); code == 0 {
		t.Fatal("expected out-of-range --consistent-timeout-ms to fail")
	}
}
