package schreview

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestMergeFindings_EvidenceValidationEnhancementAndNonTruncation(t *testing.T) {
	model := buildTestModel([]Component{
		{UID: "u1", Designator: "U1", Pins: []Pin{{Number: "1", Name: "VDD", Net: "3V3"}, {Number: "2", Name: "GND", Net: "GND"}}},
		{UID: "u2", Designator: "R1", Pins: []Pin{{Number: "1", Name: "1", Net: "SIG_A"}, {Number: "2", Name: "2", Net: "SIG_B"}}},
	}, nil, []DrcItem{{Type: "warn", Rule: "SHOWDANDLING", Primitives: []DrcPrimitive{{PrimitiveID: "drc-1", Name: "SIG_A"}}}}, true)

	lint := LintResult{
		SchemaVersion: "1.0",
		Mode:          "standard",
		Findings: []Finding{
			{
				ID: "F-001", FindingKey: "R008:abc123", Source: "rule", RuleID: "R008",
				Severity: "P2", Confidence: "medium", Category: "power",
				Title: "missing cap", Evidence: []Evidence{{Kind: "pin", UID: "u1", Designator: "U1", Pin: "1", Net: "3V3"}},
				Location: Location{Designators: []string{"U1"}, UIDs: []string{"u1"}, Nets: []string{"3V3"}},
			},
			{
				ID: "F-002", FindingKey: "R020:def456", Source: "rule", RuleID: "R020",
				Severity: "P3", Confidence: "low", Category: "readability",
				Title: "similar nets", Evidence: []Evidence{{Kind: "net", Net: "SIG_A"}},
				Location: Location{Nets: []string{"SIG_A", "SIG_B"}},
			},
		},
	}

	aiDir := t.TempDir()
	aiJSON := `{
  "findings": [
    {
      "id": "AI-BAD-1", "severity": "P0", "confidence": "high", "category": "power",
      "title": "hallucinated pin",
      "evidence": [{"kind": "pin", "uid": "u1", "pin": "99", "net": "3V3"}]
    },
    {
      "id": "AI-BAD-2", "severity": "P1", "confidence": "high", "category": "power",
      "title": "no evidence"
    },
    {
      "id": "AI-BAD-3", "severity": "P1", "confidence": "high", "category": "connectivity",
      "title": "fake drc",
      "evidence": [{"kind": "drc", "rule": "SHOWDANDLING", "primitiveId": "does-not-exist"}]
    },
    {
      "id": "AI-ENH-1", "severity": "P1", "confidence": "high", "category": "power",
      "title": "deeper decoupling risk", "enhancesRuleFindingId": "R008:abc123",
      "evidence": [{"kind": "pin", "uid": "u1", "designator": "U1", "pin": "1", "net": "3V3"}]
    },
    {
      "id": "AI-ENH-2", "severity": "P2", "confidence": "medium", "category": "power",
      "title": "second enhancement", "enhancesRuleFindingId": "R008:abc123",
      "evidence": [{"kind": "net", "net": "3V3"}]
    },
    {
      "id": "AI-P0-INDEP", "severity": "P0", "confidence": "high", "category": "power",
      "title": "independent critical power issue",
      "evidence": [{"kind": "component", "uid": "u1", "designator": "U1"}]
    }
  ],
  "open_questions": ["Confirm rail sequencing"]
}`
	if err := os.WriteFile(filepath.Join(aiDir, "power.json"), []byte(aiJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	manifest := &PacketManifest{
		Count:   1,
		Packets: []PacketManifestEntry{{PacketID: "power", FileKey: "power", Status: "done"}},
	}
	res, err := MergeFindings(model, lint, manifest, MergeOptions{AIDir: aiDir, MaxFindings: 1})
	if err != nil {
		t.Fatalf("merge: %v", err)
	}
	if len(res.Coverage.AIRejected) != 3 {
		t.Fatalf("expected 3 rejected AI findings, got %+v", res.Coverage.AIRejected)
	}
	// Protected findings (enhanced R008 escalated to P1 + independent AI P0) must survive MaxFindings=1; R020 dropped.
	var hasIndepP0, hasEnhancedR008 bool
	for _, f := range res.Findings {
		if f.RuleID == "R020" {
			t.Fatal("expected droppable R020 to be omitted under MaxFindings=1")
		}
		if f.Title == "independent critical power issue" && f.Severity == "P0" {
			hasIndepP0 = true
		}
		if f.RuleID == "R008" && f.Severity == "P1" && len(f.AIEnhancements) == 2 {
			hasEnhancedR008 = true
		}
	}
	if !hasIndepP0 || !hasEnhancedR008 {
		t.Fatalf("missing expected findings: indepP0=%v enhancedR008=%v findings=%+v", hasIndepP0, hasEnhancedR008, res.Findings)
	}
	if res.Coverage.OmittedFindings != 1 {
		t.Fatalf("expected omittedFindings=1, got %d", res.Coverage.OmittedFindings)
	}

	// --full with pending packet returns ErrPartialCoverage (exit 6).
	pendingManifest := &PacketManifest{
		Count:   2,
		Packets: []PacketManifestEntry{{PacketID: "power", FileKey: "power", Status: "done"}, {PacketID: "passives", FileKey: "passives", Status: "pending"}},
	}
	if _, err := MergeFindings(model, lint, pendingManifest, MergeOptions{AIDir: aiDir, Full: true}); !errors.Is(err, ErrPartialCoverage) {
		t.Fatalf("expected ErrPartialCoverage, got %v", err)
	}

	// All-invalid AI input returns ErrMergeFailed (exit 5).
	badDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(badDir, "bad.json"), []byte(`{"findings":[{"id":"X","title":"bad"}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := MergeFindings(model, lint, nil, MergeOptions{AIDir: badDir}); !errors.Is(err, ErrMergeFailed) {
		t.Fatalf("expected ErrMergeFailed, got %v", err)
	}
}
