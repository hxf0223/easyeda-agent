package app

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSchListSheetAnnotationAndFiltering(t *testing.T) {
	var lastPayload map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health":
			_, _ = w.Write([]byte(`{"service":"easyeda-agent","windows":[{"windowId":"w1","context":{"projectName":"proj","documentUuid":"doc-1","documentType":"schematic"}}]}`))
		case "/action":
			var req struct {
				Action  string         `json:"action"`
				Payload map[string]any `json:"payload"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			lastPayload = req.Payload
			if req.Action != "schematic.components.list" {
				http.Error(w, "unexpected action", http.StatusBadRequest)
				return
			}
			resp := map[string]any{
				"ok": true,
				"result": map[string]any{
					"count": 3,
					"components": []any{
						map[string]any{"primitiveId": "s1", "componentType": "sheet", "designator": "", "x": 0, "y": 0},
						map[string]any{"primitiveId": "p1", "componentType": "part", "designator": "U1", "x": 100, "y": 100},
						map[string]any{"primitiveId": "p2", "componentType": "part", "designator": "R1", "x": 200, "y": 100},
					},
				},
			}
			_ = json.NewEncoder(w).Encode(resp)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	host, port, _ := strings.Cut(strings.TrimPrefix(srv.URL, "http://"), ":")
	base := []string{"--host", host, "--ports", port + "-" + port, "--window", "w1"}
	var out, errBuf bytes.Buffer

	// Default: keeps sheet record tagged with isSheetFrame:true and summarizes counts.
	lastPayload = nil
	code := Run(append(append([]string(nil), base...), "sch", "list"), &out, &errBuf)
	if code != 0 {
		t.Fatalf("default sch list failed: code=%d stderr=%s", code, errBuf.String())
	}
	var res struct {
		Result struct {
			Count              int              `json:"count"`
			PartCount          int              `json:"partCount"`
			SheetCount         int              `json:"sheetCount"`
			NonPartCount       int              `json:"nonPartCount"`
			ExcludedSheetCount int              `json:"excludedSheetCount"`
			Components         []map[string]any `json:"components"`
		} `json:"result"`
	}
	if err := json.Unmarshal(out.Bytes(), &res); err != nil {
		t.Fatalf("decode default sch list: %v\n%s", err, out.String())
	}
	if res.Result.Count != 3 || res.Result.PartCount != 2 || res.Result.SheetCount != 1 || res.Result.NonPartCount != 1 {
		t.Fatalf("unexpected default counts: %+v", res.Result)
	}
	if res.Result.Components[0]["isSheetFrame"] != true {
		t.Fatalf("expected sheet record tagged with isSheetFrame:true, got %+v", res.Result.Components[0])
	}

	// --parts-only: forwards componentType=part and filters defensively.
	out.Reset()
	errBuf.Reset()
	lastPayload = nil
	code = Run(append(append([]string(nil), base...), "sch", "list", "--parts-only"), &out, &errBuf)
	if code != 0 {
		t.Fatalf("--parts-only failed: code=%d stderr=%s", code, errBuf.String())
	}
	if lastPayload["componentType"] != "part" {
		t.Fatalf("expected componentType=part forwarded, got %+v", lastPayload)
	}
	res.Result = struct {
		Count              int              `json:"count"`
		PartCount          int              `json:"partCount"`
		SheetCount         int              `json:"sheetCount"`
		NonPartCount       int              `json:"nonPartCount"`
		ExcludedSheetCount int              `json:"excludedSheetCount"`
		Components         []map[string]any `json:"components"`
	}{}
	if err := json.Unmarshal(out.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if res.Result.Count != 2 || res.Result.PartCount != 2 || res.Result.SheetCount != 0 {
		t.Fatalf("unexpected --parts-only counts: %+v", res.Result)
	}

	// --exclude-sheet: drops sheet placeholder and reports excludedSheetCount.
	out.Reset()
	errBuf.Reset()
	lastPayload = nil
	code = Run(append(append([]string(nil), base...), "sch", "list", "--exclude-sheet"), &out, &errBuf)
	if code != 0 {
		t.Fatalf("--exclude-sheet failed: code=%d stderr=%s", code, errBuf.String())
	}
	res.Result = struct {
		Count              int              `json:"count"`
		PartCount          int              `json:"partCount"`
		SheetCount         int              `json:"sheetCount"`
		NonPartCount       int              `json:"nonPartCount"`
		ExcludedSheetCount int              `json:"excludedSheetCount"`
		Components         []map[string]any `json:"components"`
	}{}
	if err := json.Unmarshal(out.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if res.Result.Count != 2 || res.Result.ExcludedSheetCount != 1 || res.Result.PartCount != 2 || res.Result.SheetCount != 0 {
		t.Fatalf("unexpected --exclude-sheet counts: %+v", res.Result)
	}

	// --component-type sheet: forwarded verbatim.
	out.Reset()
	errBuf.Reset()
	lastPayload = nil
	code = Run(append(append([]string(nil), base...), "sch", "list", "--component-type", "sheet"), &out, &errBuf)
	if code != 0 || lastPayload["componentType"] != "sheet" {
		t.Fatalf("expected componentType=sheet forwarded, code=%d payload=%+v stderr=%s", code, lastPayload, errBuf.String())
	}

	// Mutual exclusion.
	for _, combo := range [][]string{
		{"sch", "list", "--parts-only", "--component-type", "part"},
		{"sch", "list", "--parts-only", "--exclude-sheet"},
	} {
		out.Reset()
		errBuf.Reset()
		if code := Run(append(append([]string(nil), base...), combo...), &out, &errBuf); code == 0 || !strings.Contains(errBuf.String(), "mutually exclusive") {
			t.Fatalf("expected mutual-exclusion error for %v, got code=%d stderr=%s", combo, code, errBuf.String())
		}
	}
}
