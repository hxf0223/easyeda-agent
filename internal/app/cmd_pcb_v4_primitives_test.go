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
}
