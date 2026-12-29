package app

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func TestPcbArcDeleteAndTrackDeleteKindCLI(t *testing.T) {
	var calls []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health":
			_, _ = w.Write([]byte(`{"service":"easyeda-agent","windows":[{"windowId":"w1","context":{"projectName":"proj","documentUuid":"pcb-1","documentType":"pcb"}}]}`))
		case "/action":
			var req struct {
				Action  string         `json:"action"`
				Payload map[string]any `json:"payload"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			calls = append(calls, map[string]any{"action": req.Action, "payload": req.Payload})
			_, _ = w.Write([]byte(`{"ok":true,"result":{"count":1}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	host, port, _ := strings.Cut(strings.TrimPrefix(srv.URL, "http://"), ":")
	base := []string{"--host", host, "--ports", port + "-" + port, "--window", "w1"}
	var out, errBuf bytes.Buffer

	// arc-delete sends kind=arc.
	calls = nil
	if code := Run(append(append([]string(nil), base...), "pcb", "arc-delete", "--ids", "a1,a2"), &out, &errBuf); code != 0 {
		t.Fatalf("arc-delete failed: code=%d stderr=%s", code, errBuf.String())
	}
	if len(calls) != 1 || calls[0]["action"] != "pcb.route.delete" {
		t.Fatalf("unexpected calls: %+v", calls)
	}
	p := calls[0]["payload"].(map[string]any)
	if p["kind"] != "arc" || !reflect.DeepEqual(p["primitiveIds"], []any{"a1", "a2"}) {
		t.Fatalf("unexpected arc-delete payload: %+v", p)
	}

	// track-delete default keeps kind=track.
	calls = nil
	out.Reset()
	errBuf.Reset()
	if code := Run(append(append([]string(nil), base...), "pcb", "track-delete", "--ids", "t1"), &out, &errBuf); code != 0 {
		t.Fatalf("track-delete default failed: code=%d stderr=%s", code, errBuf.String())
	}
	p = calls[0]["payload"].(map[string]any)
	if p["kind"] != "track" {
		t.Fatalf("expected default kind=track, got %+v", p)
	}

	// track-delete --kind arc sends kind=arc.
	calls = nil
	out.Reset()
	errBuf.Reset()
	if code := Run(append(append([]string(nil), base...), "pcb", "track-delete", "--ids", "a1", "--kind", "arc"), &out, &errBuf); code != 0 {
		t.Fatalf("track-delete --kind arc failed: code=%d stderr=%s", code, errBuf.String())
	}
	p = calls[0]["payload"].(map[string]any)
	if p["kind"] != "arc" {
		t.Fatalf("expected kind=arc, got %+v", p)
	}

	// track-delete --kind any omits kind.
	calls = nil
	out.Reset()
	errBuf.Reset()
	if code := Run(append(append([]string(nil), base...), "pcb", "track-delete", "--ids", "t1,a1", "--kind", "any"), &out, &errBuf); code != 0 {
		t.Fatalf("track-delete --kind any failed: code=%d stderr=%s", code, errBuf.String())
	}
	p = calls[0]["payload"].(map[string]any)
	if _, hasKind := p["kind"]; hasKind {
		t.Fatalf("expected kind omitted for --kind any, got %+v", p)
	}

	// track-delete --kind bogus rejects before calling daemon.
	calls = nil
	out.Reset()
	errBuf.Reset()
	if code := Run(append(append([]string(nil), base...), "pcb", "track-delete", "--ids", "t1", "--kind", "bogus"), &out, &errBuf); code == 0 || !strings.Contains(errBuf.String(), "invalid --kind") {
		t.Fatalf("expected invalid --kind error, got code=%d stderr=%s", code, errBuf.String())
	}
	if len(calls) != 0 {
		t.Fatalf("expected zero daemon calls on invalid --kind, got %+v", calls)
	}
}
