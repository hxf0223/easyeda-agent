package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestWarnStaleRiskCollapsesPerMutationAcrossReads(t *testing.T) {
	staleRiskMu.Lock()
	prev := staleRiskSeen
	staleRiskSeen = map[string]bool{}
	staleRiskMu.Unlock()
	defer func() {
		staleRiskMu.Lock()
		staleRiskSeen = prev
		staleRiskMu.Unlock()
	}()

	var buf bytes.Buffer
	reads := []string{
		"pcb.components.list", "pcb.layers.list", "pcb.outline.get", "pcb.drc.rules",
		"pcb.line.list", "pcb.arc.list", "pcb.via.list", "pcb.pour.list",
		"pcb.region.list", "pcb.fill.list", "pcb.silk.list", "pcb.drc.check",
	}
	for _, rd := range reads {
		msg := fmt.Sprintf(
			"PCB was mutated by pcb.line.create since the last reload — %s (and DRC) may read stale engine state; authoritative workflows should save, run `easyeda doc reload`, then read back; if refresh fails, treat the data as unavailable",
			rd,
		)
		body, _ := json.Marshal(map[string]any{"ok": true, "staleRisk": msg})
		warnStaleRisk(body, &buf)
	}

	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 1 {
		t.Fatalf("expected 1 deduplicated staleRisk line across %d reads, got %d:\n%s", len(reads), len(lines), buf.String())
	}

	// A different mutation must emit a new warning line.
	body2, _ := json.Marshal(map[string]any{
		"ok":        true,
		"staleRisk": "PCB was mutated by pcb.via.create since the last reload — pcb.line.list (and DRC) may read stale engine state",
	})
	warnStaleRisk(body2, &buf)
	lines = strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected 2 lines after a second distinct mutation, got %d:\n%s", len(lines), buf.String())
	}
}
