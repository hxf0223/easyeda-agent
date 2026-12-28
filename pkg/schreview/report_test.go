package schreview

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRenderReport_AutoEscapesXSSAndZeroExternalCDN(t *testing.T) {
	dir := t.TempDir()
	svgPath := filepath.Join(dir, "screenshots", "F-001.svg")
	_ = os.MkdirAll(filepath.Dir(svgPath), 0o755)
	_ = os.WriteFile(svgPath, []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10"><rect x="0" y="0" width="5" height="5"/></svg>`), 0o644)

	model := &Model{
		Source: SourceMeta{Project: `<script>alert("proj")</script>`, Schematic: "MCU"},
		Stats:  ModelStats{Components: 1, Nets: 1, Pins: 1},
	}
	merged := MergeResult{
		Mode: "standard",
		Lang: "zh",
		Findings: []Finding{
			{
				ID: "F-001", FindingKey: "AI:xss1", Source: "ai", Severity: "P0", Confidence: "high", Category: "power",
				Title:       `<script>alert('xss')</script> 供电异常`,
				Observation: `<img src=x onerror=alert(1)>`,
				Evidence:    []Evidence{{Kind: "net", Net: `<b>bad</b>`}},
				Location:    Location{Pages: []string{"A / P1"}, Designators: []string{"U1"}, Nets: []string{`<b>bad</b>`}},
				Screenshot:  &ScreenshotRef{Status: "ok", Path: "screenshots/F-001.svg", Caption: "红框 U1"},
			},
		},
		OpenQuestions: []OpenQuestion{{Question: `<script>q()</script>`}},
		Coverage:      Coverage{Partial: true, PartialReasons: []string{"partial"}},
	}

	htmlPath, rep, err := RenderReport(model, merged, CaptureSummary{Generated: 1}, ReportOptions{
		OutDir:        dir,
		Lang:          "zh",
		SelfContained: true,
		ModelName:     "test-model",
		TokensIn:      100,
		TokensOut:     50,
	})
	if err != nil {
		t.Fatalf("render report: %v", err)
	}
	if rep.Review.Tokens == nil || rep.Review.Tokens.Total != 150 || rep.Review.TokensEstimated {
		t.Fatalf("unexpected token metadata: %+v", rep.Review)
	}
	raw, err := os.ReadFile(htmlPath)
	if err != nil {
		t.Fatal(err)
	}
	html := string(raw)
	if strings.Contains(html, `<script>alert('xss')</script>`) || strings.Contains(html, `<img src=x onerror=alert(1)>`) || strings.Contains(html, `<script>q()</script>`) {
		t.Fatalf("XSS payload was not escaped in HTML report!")
	}
	// Go html/template validly encodes '+' as '&#43;' inside HTML attributes; browsers decode it identically.
	if !strings.Contains(html, `data:image/svg+xml;base64,`) && !strings.Contains(html, `data:image/svg&#43;xml;base64,`) {
		t.Fatalf("expected self-contained base64 SVG inline data URI")
	}
	if strings.Contains(html, "https://cdn.") || strings.Contains(html, "fonts.googleapis.com") || strings.Contains(html, "unpkg.com") {
		t.Fatalf("report must have zero external CDN references")
	}
	if _, err := os.Stat(filepath.Join(dir, "report.json")); err != nil {
		t.Fatalf("missing report.json: %v", err)
	}
}
