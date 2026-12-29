package app

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStripUTF8BOMAndReadJSONFile(t *testing.T) {
	dir := t.TempDir()
	bom := []byte{0xef, 0xbb, 0xbf}
	plain := []byte(`{"name":"stm32","count":3}`)

	plainPath := filepath.Join(dir, "plain.json")
	bomPath := filepath.Join(dir, "bom.json")
	if err := os.WriteFile(plainPath, plain, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bomPath, append(append([]byte{}, bom...), plain...), 0o600); err != nil {
		t.Fatal(err)
	}

	type sample struct {
		Name  string `json:"name"`
		Count int    `json:"count"`
	}
	for _, p := range []string{plainPath, bomPath} {
		got, err := readJSONFile[sample](p)
		if err != nil {
			t.Fatalf("readJSONFile(%s): %v", p, err)
		}
		if got.Name != "stm32" || got.Count != 3 {
			t.Fatalf("unexpected decoded struct from %s: %+v", p, got)
		}
	}
	if !bytes.Equal(stripUTF8BOM(plain), plain) {
		t.Fatalf("stripUTF8BOM altered non-BOM input")
	}
	if !bytes.Equal(stripUTF8BOM(append(append([]byte{}, bom...), plain...)), plain) {
		t.Fatalf("stripUTF8BOM failed to strip leading BOM")
	}
}

func TestLoadPlaybookWithUTF8BOM(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "pb.json")
	body := append([]byte{0xef, 0xbb, 0xbf}, []byte(`{"version":1,"meta":{"name":"bom"},"steps":[{"id":"s1","action":"pcb.save"}]}`)...)
	if err := os.WriteFile(path, body, 0o600); err != nil {
		t.Fatal(err)
	}
	pb, _, err := loadPlaybook(path)
	if err != nil {
		t.Fatalf("loadPlaybook rejected UTF-8 BOM: %v", err)
	}
	if pb.Meta.Name != "bom" || len(pb.Steps) != 1 || pb.Steps[0].Action != "pcb.save" {
		t.Fatalf("unexpected playbook: %+v", pb)
	}
}

func TestLoadBoardSnapshotFileWithUTF8BOM(t *testing.T) {
	raw := append([]byte{0xef, 0xbb, 0xbf}, []byte(`{"project":"bom-test","copperLayers":2}`)...)
	snap, err := loadBoardSnapshotFile(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("loadBoardSnapshotFile rejected UTF-8 BOM: %v", err)
	}
	if snap.Project != "bom-test" || snap.CopperLayers != 2 {
		t.Fatalf("unexpected snapshot: %+v", snap)
	}
}

func TestSchLayoutPlanAndPcbHsCheckAcceptUTF8BOM(t *testing.T) {
	dir := t.TempDir()
	// Verify sch layout-plan decodes past BOM (schema error, not '\ufeff' JSON syntax error).
	lpPath := filepath.Join(dir, "layout-plan-bom.json")
	if err := os.WriteFile(lpPath, append([]byte{0xef, 0xbb, 0xbf}, []byte(`{"schemaVersion":99}`)...), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errBuf bytes.Buffer
	code := Run([]string{"sch", "layout-plan", "--from", lpPath}, &out, &errBuf)
	if code == 0 {
		t.Fatalf("expected schema error for schemaVersion=99")
	}
	if strings.Contains(errBuf.String(), `\ufeff`) || strings.Contains(errBuf.String(), "beginning of value") {
		t.Fatalf("sch layout-plan failed on UTF-8 BOM instead of schema: %s", errBuf.String())
	}

	// Verify pcb hs check --board accepts BOM-prefixed snapshot JSON.
	boardBytes, err := json.Marshal(map[string]any{
		"project":      "bom-hs",
		"copperLayers": 2,
		"copper": map[string]any{
			"availability": map[string]string{
				"routing": "available", "vias": "available", "pours": "available",
				"poured": "available", "fills": "available",
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	boardPath := filepath.Join(dir, "board-bom.json")
	if err := os.WriteFile(boardPath, append([]byte{0xef, 0xbb, 0xbf}, boardBytes...), 0o600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	errBuf.Reset()
	code = Run([]string{"pcb", "hs", "check", "--board", boardPath, "--json"}, &out, &errBuf)
	if code != 0 {
		t.Fatalf("pcb hs check failed on BOM board: code=%d stdout=%s stderr=%s", code, out.String(), errBuf.String())
	}
}
