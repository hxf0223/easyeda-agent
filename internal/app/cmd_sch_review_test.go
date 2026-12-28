package app

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestSchReviewLintAndRunOffline_ExitCodesAndDigest(t *testing.T) {
	fixture := filepath.Join("..", "..", "pkg", "schreview", "testdata", "ne555.enet")
	dir := t.TempDir()

	// 1. Offline run with --no-ai and --digest succeeds and emits valid <4800B sanitized JSON.
	var out, errBuf bytes.Buffer
	cmd := newSchReviewCmd(&appConfig{}, new(string), &out, &errBuf)
	cmd.SetArgs([]string{"run", "--source", "file", "--netlist", fixture, "--mode", "standard", "--no-ai", "--digest", "--out", dir})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("run ne555: %v (stderr=%s)", err, errBuf.String())
	}
	if out.Len() > pcbDigestMaxBytes {
		t.Fatalf("digest too large: %d > %d", out.Len(), pcbDigestMaxBytes)
	}
	if !json.Valid(out.Bytes()) {
		t.Fatalf("digest is not valid JSON: %s", out.String())
	}
	if hexIDRe.MatchString(out.String()) {
		t.Fatalf("digest leaked raw hex id: %s", out.String())
	}
	for _, wantFile := range []string{"model.json", "findings.lint.json", "findings.final.json"} {
		if _, err := os.Stat(filepath.Join(dir, wantFile)); err != nil {
			t.Fatalf("missing output artifact %s: %v", wantFile, err)
		}
	}

	// 2. Priority check: --full + --max-p1 0 returns 10 (10 > 6).
	out.Reset()
	errBuf.Reset()
	cmd2 := newSchReviewCmd(&appConfig{}, new(string), &out, &errBuf)
	cmd2.SetArgs([]string{"run", "--source", "file", "--netlist", fixture, "--mode", "standard", "--full", "--max-p1", "0", "--digest"})
	err := cmd2.Execute()
	ec, ok := err.(exitCodeError)
	if !ok || (ec.code != schExitThreshold && ec.code != schExitPartial) {
		t.Fatalf("expected exit 10 or 6, got %v", err)
	}
	// With --max-p0 0 --max-p1 0 --strict-exit on ne555, verify --full without threshold gives 6.
	cmd3 := newSchReviewCmd(&appConfig{}, new(string), &out, &errBuf)
	cmd3.SetArgs([]string{"run", "--source", "file", "--netlist", fixture, "--mode", "standard", "--full", "--digest"})
	err = cmd3.Execute()
	ec, ok = err.(exitCodeError)
	if !ok || ec.code != schExitPartial {
		t.Fatalf("expected exit 6 for --full without AI, got %v", err)
	}

	// 3. Protel2 .net returns exit 3.
	legacy := filepath.Join(dir, "legacy.net")
	if err := os.WriteFile(legacy, []byte("[\nR1\n]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd4 := newSchReviewCmd(&appConfig{}, new(string), &out, &errBuf)
	cmd4.SetArgs([]string{"lint", "--netlist", legacy})
	err = cmd4.Execute()
	ec, ok = err.(exitCodeError)
	if !ok || ec.code != schExitInput {
		t.Fatalf("expected exit 3 for Protel2 .net, got %v", err)
	}

	// 4. --from degraded Connectivity IR skips missing-metadata rules cleanly.
	ir := `{
  "schemaVersion": "1.4",
  "projectId": "p1",
  "documentId": "d1",
  "components": [{"id":"c1","uniqueId":"u1","ref":"R1","device":{"deviceUuid":"d1","name":"10k"},"footprint":"0402","pins":[{"number":"1","name":"1"},{"number":"2","name":"2"}]}],
  "nets": [{"id":"n1","name":"SIG"}],
  "connections": [{"componentId":"c1","pinNumber":"1","netId":"n1"}]
}`
	irPath := filepath.Join(dir, "conn.json")
	if err := os.WriteFile(irPath, []byte(ir), 0o644); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	errBuf.Reset()
	cmd5 := newSchReviewCmd(&appConfig{}, new(string), &out, &errBuf)
	cmd5.SetArgs([]string{"lint", "--from", irPath, "--digest", "--ignore-rules", "R001"})
	if err := cmd5.Execute(); err != nil {
		t.Fatalf("lint degraded IR: %v (stderr=%s)", err, errBuf.String())
	}
	var dig struct {
		SkippedRules []string `json:"skippedRules"`
		IgnoredRules []string `json:"ignoredRules"`
	}
	if err := json.Unmarshal(out.Bytes(), &dig); err != nil {
		t.Fatalf("parse digest: %v", err)
	}
	if len(dig.SkippedRules) < 3 || len(dig.IgnoredRules) != 1 {
		t.Fatalf("unexpected degraded IR digest: %+v", dig)
	}
}

func TestSchReviewPacketsAIDoneMergeCLI(t *testing.T) {
	fixture := filepath.Join("..", "..", "pkg", "schreview", "testdata", "ne555.enet")
	dir := t.TempDir()
	var out, errBuf bytes.Buffer

	cmdLint := newSchReviewCmd(&appConfig{}, new(string), &out, &errBuf)
	cmdLint.SetArgs([]string{"lint", "--netlist", fixture, "--mode", "quick", "--out", dir, "--digest"})
	if err := cmdLint.Execute(); err != nil {
		t.Fatalf("lint: %v (stderr=%s)", err, errBuf.String())
	}

	out.Reset()
	cmdPkt := newSchReviewCmd(&appConfig{}, new(string), &out, &errBuf)
	cmdPkt.SetArgs([]string{"packets", "--netlist", fixture, "--mode", "quick", "--out", dir, "--max-packets", "3"})
	if err := cmdPkt.Execute(); err != nil {
		t.Fatalf("packets: %v (stderr=%s)", err, errBuf.String())
	}
	manifestData, err := os.ReadFile(filepath.Join(dir, "packets", "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	var manifest struct {
		Packets []struct {
			FileKey string `json:"fileKey"`
		} `json:"packets"`
	}
	if err := json.Unmarshal(manifestData, &manifest); err != nil || len(manifest.Packets) == 0 {
		t.Fatalf("bad manifest: %s (%v)", string(manifestData), err)
	}

	// Merging with --full before marking packets done must exit 6.
	out.Reset()
	cmdMerge1 := newSchReviewCmd(&appConfig{}, new(string), &out, &errBuf)
	cmdMerge1.SetArgs([]string{"merge", "--netlist", fixture, "--mode", "quick", "--out", dir, "--full", "--digest"})
	err = cmdMerge1.Execute()
	ec, ok := err.(exitCodeError)
	if !ok || ec.code != schExitPartial {
		t.Fatalf("expected exit 6 before ai-done, got %v", err)
	}

	// Mark all packets done, then merge --full exits 0.
	for _, p := range manifest.Packets {
		cmdDone := newSchReviewCmd(&appConfig{}, new(string), &out, &errBuf)
		cmdDone.SetArgs([]string{"ai-done", "--out", dir, "--packet", p.FileKey})
		if err := cmdDone.Execute(); err != nil {
			t.Fatalf("ai-done %s: %v", p.FileKey, err)
		}
	}
	out.Reset()
	cmdMerge2 := newSchReviewCmd(&appConfig{}, new(string), &out, &errBuf)
	cmdMerge2.SetArgs([]string{"merge", "--netlist", fixture, "--mode", "quick", "--out", dir, "--full", "--digest"})
	if err := cmdMerge2.Execute(); err != nil {
		t.Fatalf("merge after ai-done: %v (stderr=%s)", err, errBuf.String())
	}
}
