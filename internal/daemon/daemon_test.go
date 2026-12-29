package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestHealthHandler(t *testing.T) {
	srv := New(Options{Host: "127.0.0.1", Version: "0.1.0-test", Commit: "abc12345"})

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/health", nil)
	srv.routes(60832).ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}

	var body health
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode health body: %v", err)
	}
	if body.Service != Service {
		t.Fatalf("expected service %q, got %q", Service, body.Service)
	}
	if body.PID != os.Getpid() {
		t.Fatalf("health must expose live process identity, got %d", body.PID)
	}
	if body.Port != 60832 {
		t.Fatalf("expected reported port 60832, got %d", body.Port)
	}
	if body.Version != "0.1.0-test" {
		t.Fatalf("unexpected version: %q", body.Version)
	}
	if body.Commit != "abc12345" {
		t.Fatalf("unexpected commit: %q", body.Commit)
	}
	if body.Windows == nil {
		t.Fatal("windows should be an empty array, not null")
	}
	if body.Lifecycle != nil {
		t.Fatal("ordinary service must not declare application ownership")
	}

	emptyCommitSrv := New(Options{Host: "127.0.0.1", Version: "0.1.0-test"})
	emptyRec := httptest.NewRecorder()
	emptyCommitSrv.routes(60832).ServeHTTP(emptyRec, httptest.NewRequest(http.MethodGet, "/health", nil))
	if strings.Contains(emptyRec.Body.String(), `"commit"`) {
		t.Fatalf("empty commit must be omitted from /health JSON, got %s", emptyRec.Body.String())
	}
}

func TestHealthOwnedLifecycleIsFixedForServer(t *testing.T) {
	identity := &Lifecycle{Mode: "stdin", OwnerID: "owner-one", InstanceID: "instance-one"}
	srv := New(Options{Lifecycle: identity})
	identity.OwnerID = "mutated-owner"
	rec := httptest.NewRecorder()
	srv.routes(60833).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/health", nil))
	var body health
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Lifecycle == nil || body.Lifecycle.OwnerID != "owner-one" || body.Lifecycle.InstanceID != "instance-one" || body.Lifecycle.Mode != "stdin" {
		t.Fatalf("wrong lifecycle: %+v", body.Lifecycle)
	}
}

func TestHealthHandlerRejectsNonGet(t *testing.T) {
	srv := New(Options{Version: "0.1.0-test"})

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/health", nil)
	srv.routes(60832).ServeHTTP(rec, req)

	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405, got %d", rec.Code)
	}
}

func TestListenInvalidRange(t *testing.T) {
	srv := New(Options{Host: "127.0.0.1", PortStart: 100, PortEnd: 10})
	if _, _, err := srv.listen(); err == nil {
		t.Fatal("expected error for inverted port range")
	}
}

func TestRunServesAndShutsDown(t *testing.T) {
	cases := []struct {
		name       string
		version    string
		commit     string
		wantVer    string
		wantCommit string
	}{
		{name: "explicit", version: "0.1.0-test", commit: "deadbeef", wantVer: "0.1.0-test", wantCommit: "deadbeef"},
		{name: "defaults", version: "", commit: "", wantVer: "dev", wantCommit: "unknown"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			port := freePort(t)
			srv := New(Options{
				Host:      "127.0.0.1",
				PortStart: port,
				PortEnd:   port,
				Version:   tc.version,
				Commit:    tc.commit,
			})

			var logBuf bytes.Buffer
			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan error, 1)
			go func() {
				done <- srv.Run(ctx, &logBuf)
			}()

			url := fmt.Sprintf("http://127.0.0.1:%d/health", port)
			body := waitForHealth(t, url)
			if body.Service != Service {
				t.Fatalf("expected service %q, got %q", Service, body.Service)
			}
			if body.Port != port {
				t.Fatalf("expected reported port %d, got %d", port, body.Port)
			}
			if body.Commit != tc.commit {
				t.Fatalf("expected health commit %q, got %q", tc.commit, body.Commit)
			}

			cancel()
			select {
			case err := <-done:
				if err != nil {
					t.Fatalf("Run returned error on shutdown: %v", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("daemon did not shut down within timeout")
			}

			wantLine := fmt.Sprintf("%s daemon %s (commit %s) listening on http://127.0.0.1:%d", Service, tc.wantVer, tc.wantCommit, port)
			if !strings.Contains(logBuf.String(), wantLine) {
				t.Fatalf("startup log %q does not contain %q", logBuf.String(), wantLine)
			}
			assertLogLinesTimestamped(t, logBuf.String())
		})
	}
}

func assertLogLinesTimestamped(t *testing.T, output string) {
	t.Helper()
	lines := 0
	for _, raw := range strings.Split(output, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		lines++
		fields := strings.Fields(line)
		if _, err := time.Parse(LogTimeLayout, fields[0]); err != nil {
			t.Fatalf("log line missing valid %s timestamp: %q (%v)", LogTimeLayout, line, err)
		}
	}
	if lines == 0 {
		t.Fatal("expected at least one daemon log line")
	}
}

func TestServerLogLinesIncludeTimestamp(t *testing.T) {
	port := freePort(t)
	srv := New(Options{
		Host:             "127.0.0.1",
		PortStart:        port,
		PortEnd:          port,
		Version:          "1.29.0-dev.5",
		Commit:           "1234abcd",
		AutosaveDebounce: time.Second,
	})

	var logBuf bytes.Buffer
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- srv.Run(ctx, &logBuf)
	}()

	waitForHealth(t, fmt.Sprintf("http://127.0.0.1:%d/health", port))
	srv.logf("runtime sample %d", 42)
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Run returned error on shutdown: %v", err)
	}

	got := logBuf.String()
	for _, want := range []string{"listening on", "autosave on", "runtime sample 42", "shutting down"} {
		if !strings.Contains(got, want) {
			t.Fatalf("log output %q missing %q", got, want)
		}
	}
	assertLogLinesTimestamped(t, got)
}

// freePort reserves an OS-assigned port, then releases it so the daemon can
// claim it. There is a small race window, but it keeps the test self-contained.
func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve free port: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	if err := ln.Close(); err != nil {
		t.Fatalf("release free port: %v", err)
	}
	return port
}

func waitForHealth(t *testing.T, url string) health {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	client := http.Client{Timeout: 500 * time.Millisecond}
	for {
		resp, err := client.Get(url)
		if err == nil {
			defer resp.Body.Close()
			var body health
			if decodeErr := json.NewDecoder(resp.Body).Decode(&body); decodeErr != nil {
				t.Fatalf("decode health: %v", decodeErr)
			}
			return body
		}
		if time.Now().After(deadline) {
			t.Fatalf("daemon never became reachable at %s: %v", url, err)
		}
		time.Sleep(25 * time.Millisecond)
	}
}
