package app

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadLastLines_LargeLineAndRingWrap(t *testing.T) {
	dir := t.TempDir()
	big := strings.Repeat("x", 1600*1024) // > 1.5 MiB (exceeds old 1 MiB Scanner cap)
	lines := []string{
		"line-0", "line-1", "line-2", "line-3", "line-4",
		"line-5", "line-6", "line-7", big, "line-9",
	}
	if err := os.WriteFile(filepath.Join(dir, "2026-12-29.jsonl"), []byte(strings.Join(lines, "\n")), 0o644); err != nil {
		t.Fatal(err)
	}

	got, err := readLastLines(dir, 3)
	if err != nil {
		t.Fatalf("readLastLines(3): %v", err)
	}
	if len(got) != 3 || got[0] != "line-7" || got[1] != big || got[2] != "line-9" {
		t.Fatalf("unexpected last 3 lines: len=%d first=%q secondLen=%d third=%q",
			len(got), got[0], len(got[1]), got[2])
	}

	// n <= 0 returns nil without error.
	if empty, err := readLastLines(dir, 0); err != nil || len(empty) != 0 {
		t.Fatalf("readLastLines(0) = (%v, %v), want empty nil", empty, err)
	}

	// n > total lines returns every line in original order.
	all, err := readLastLines(dir, 50)
	if err != nil {
		t.Fatalf("readLastLines(50): %v", err)
	}
	if len(all) != len(lines) || all[0] != "line-0" || all[8] != big || all[9] != "line-9" {
		t.Fatalf("readLastLines(50) mismatch: len=%d", len(all))
	}
}

func TestReadLastLines_CrossDayOrderAndCRLF(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "2026-12-27.jsonl"), []byte("d27-1\r\nd27-2\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "2026-12-28.jsonl"), []byte("d28-1\r\nd28-2\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "2026-12-29.jsonl"), []byte("d29-1"), 0o644); err != nil {
		t.Fatal(err)
	}

	got, err := readLastLines(dir, 4)
	if err != nil {
		t.Fatalf("readLastLines(4): %v", err)
	}
	want := []string{"d27-2", "d28-1", "d28-2", "d29-1"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestReadAuditRows_Exceeds4MiBLineAndNoTrailingNewline(t *testing.T) {
	path := filepath.Join(t.TempDir(), "big.jsonl")
	pad := strings.Repeat("a", 4600*1024) // > 4.5 MiB (exceeds old 4 MiB Scanner cap)
	row1 := fmt.Sprintf(`{"ts":"2026-12-29T10:00:00Z","action":"pcb.drc.check","ok":true,"durationMs":10,"result":{"pad":"%s"}}`, pad)
	row2 := `{"ts":"2026-12-29T10:00:01Z","action":"pcb.save","ok":true,"durationMs":20,"warnings":["w1"]}`
	content := row1 + "\n{torn-json\n" + row2 // no trailing newline
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	rows, err := readAuditRows(path)
	if err != nil {
		t.Fatalf("readAuditRows: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("len(rows) = %d, want 2", len(rows))
	}
	if rows[0].Action != "pcb.drc.check" || len(rows[0].Result["pad"].(string)) != len(pad) {
		t.Fatalf("first row corrupted: action=%s", rows[0].Action)
	}
	if rows[1].Action != "pcb.save" || len(rows[1].Warnings) != 1 || rows[1].Warnings[0] != "w1" {
		t.Fatalf("second row mismatch: %+v", rows[1])
	}
}
