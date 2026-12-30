package app

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestBomCheckCLI_RefHeaderDigestAndExitCodes(t *testing.T) {
	dir := t.TempDir()
	enet := `{
  "version": "2.0.0",
  "components": {
    "u1": { "props": { "Unique ID": "u1", "Designator": "R1", "Value": "10k", "Add into BOM": "yes", "Convert to PCB": "yes", "Supplier Part": "C25744" }, "pinInfoMap": { "1": { "number": "1", "name": "1", "net": "N1" } } },
    "u2": { "props": { "Unique ID": "u2", "Designator": "C1", "Value": "100nF", "Add into BOM": "yes", "Convert to PCB": "yes", "Supplier Part": "C77020" }, "pinInfoMap": { "1": { "number": "1", "name": "1", "net": "N1" } } }
  }
}`
	enetPath := filepath.Join(dir, "design.enet")
	if err := os.WriteFile(enetPath, []byte(enet), 0o644); err != nil {
		t.Fatal(err)
	}
	bomOK := "ref,value,mpn,package,lcsc,sheets,pins\nR1,10k,RC0402,0402,C25744,MCU,2\nC1,100nF,GRM155,0402,C77020,MCU,2\n"
	bomOKPath := filepath.Join(dir, "ok.csv")
	if err := os.WriteFile(bomOKPath, []byte(bomOK), 0o644); err != nil {
		t.Fatal(err)
	}

	var out, errBuf bytes.Buffer
	cmd := newBomCheckCmd(&appConfig{}, new(string), &out, &errBuf)
	cmd.SetArgs([]string{"--bom", bomOKPath, "--netlist", enetPath, "--digest"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("expected exit 0 for matching ref BOM, got %v (stderr=%s)", err, errBuf.String())
	}
	if out.Len() > pcbDigestMaxBytes || !json.Valid(out.Bytes()) {
		t.Fatalf("invalid or oversized digest (%d bytes): %s", out.Len(), out.String())
	}

	// Mismatch returns exit 10.
	bomBad := "ref,value,lcsc\nR1,10k,C99999\nEXTRA,1k,C11111\n"
	bomBadPath := filepath.Join(dir, "bad.csv")
	if err := os.WriteFile(bomBadPath, []byte(bomBad), 0o644); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	errBuf.Reset()
	cmd2 := newBomCheckCmd(&appConfig{}, new(string), &out, &errBuf)
	cmd2.SetArgs([]string{"--bom", bomBadPath, "--netlist", enetPath, "--digest"})
	err := cmd2.Execute()
	ec, ok := err.(exitCodeError)
	if !ok || ec.code != schExitThreshold {
		t.Fatalf("expected exitCodeError(10), got %v", err)
	}
	if !json.Valid(out.Bytes()) || out.Len() > pcbDigestMaxBytes {
		t.Fatalf("bad digest JSON: %s", out.String())
	}

	// Protel2 .net returns exit 3.
	netPath := filepath.Join(dir, "legacy.net")
	if err := os.WriteFile(netPath, []byte("[\nR1\n]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd3 := newBomCheckCmd(&appConfig{}, new(string), &out, &errBuf)
	cmd3.SetArgs([]string{"--bom", bomOKPath, "--netlist", netPath})
	err = cmd3.Execute()
	ec, ok = err.(exitCodeError)
	if !ok || ec.code != schExitInput {
		t.Fatalf("expected exitCodeError(3) for Protel2 .net, got %v", err)
	}
}

func TestBomCheckCLI_PreconditionRefusedReturnsInputExitCode(t *testing.T) {
	dir := t.TempDir()
	bomPath := filepath.Join(dir, "ok.csv")
	if err := os.WriteFile(bomPath, []byte("ref,value,lcsc\nR1,10k,C25744\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, _, closeServer := newAutolayoutTestDaemon(t, func(_ int, c autolayoutTestCall) string {
		if c.Action == "schematic.export.netlist" {
			return `{"ok":false,"error":{"code":"PRECONDITION_REFUSED","message":"Netlist export needs an active schematic page, but the active document is pcb (pcb1). Switch with easyeda doc switch <page>."}}`
		}
		return `{"ok":true,"result":{}}`
	})
	defer closeServer()
	var out, errBuf bytes.Buffer
	win := "w1"
	cmd := newBomCheckCmd(cfg, &win, &out, &errBuf)
	cmd.SetArgs([]string{"--bom", bomPath})
	err := cmd.Execute()
	ec, ok := err.(exitCodeError)
	if !ok || ec.code != schExitInput {
		t.Fatalf("expected exitCodeError(%d) for PRECONDITION_REFUSED, got %v (stderr=%s)", schExitInput, err, errBuf.String())
	}
	if !bytes.Contains(errBuf.Bytes(), []byte("easyeda doc switch")) {
		t.Fatalf("stderr should advise switching schematic page, got: %s", errBuf.String())
	}
}
