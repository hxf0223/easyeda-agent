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
