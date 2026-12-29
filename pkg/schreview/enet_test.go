package schreview

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/zhoushoujianwork/easyeda-agent/internal/connectivity"
)

func TestParseNe555FixtureAndExpressionExpansion(t *testing.T) {
	fixture := filepath.Join("testdata", "ne555.enet")
	model, err := ParseNetlistFile(fixture, ParseOptions{})
	if err != nil {
		t.Fatalf("parse ne555.enet: %v", err)
	}
	if model.Stats.Components == 0 || model.Stats.Nets == 0 || model.Stats.Pins == 0 {
		t.Fatalf("unexpected empty ne555 model: %+v", model.Stats)
	}
	if !model.Capabilities.HasRawValue || !model.Capabilities.HasBomFlags || !model.Capabilities.HasPartMetadata {
		t.Fatalf("expected full capabilities for .enet: %+v", model.Capabilities)
	}
	res := LintModel(model, LintOptions{Mode: "standard", Lang: "zh"})
	if len(res.Findings) == 0 {
		t.Fatalf("expected deterministic findings on ne555.enet")
	}
	for _, f := range res.Findings {
		if f.Title == "" || f.FindingKey == "" || f.ID == "" {
			t.Fatalf("unmaterialized finding: %+v", f)
		}
	}
}

func TestParseNetlistRejectsProtel2AndMissing(t *testing.T) {
	dir := t.TempDir()
	protel := filepath.Join(dir, "legacy.net")
	if err := os.WriteFile(protel, []byte("[\nR1\n0402\n10k\n]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ParseNetlistFile(protel, ParseOptions{}); !errors.Is(err, ErrUnsupportedFormat) {
		t.Fatalf("expected ErrUnsupportedFormat for .net, got %v", err)
	}
	if _, err := ParseNetlistFile(filepath.Join(dir, "absent.enet"), ParseOptions{}); !errors.Is(err, ErrInputMissing) {
		t.Fatalf("expected ErrInputMissing, got %v", err)
	}
}

func TestFromConnectivityDocumentSkipsMissingMetadataRules(t *testing.T) {
	doc := connectivity.Document{
		SchemaVersion: "1.4",
		ProjectID:     "p1",
		DocumentID:    "d1",
		Components: []connectivity.Component{
			{
				ID:        "c1",
				UniqueID:  "u1",
				Ref:       "R1",
				Device:    connectivity.Device{UUID: "dev1", Name: "10k"},
				Footprint: "R0402",
				Pins: []connectivity.Pin{
					{Number: "1", Name: "1"},
					{Number: "2", Name: "2"},
				},
			},
		},
		Nets:        []connectivity.Net{{ID: "n1", Name: "SIG"}},
		Connections: []connectivity.Connection{{ComponentID: "c1", PinNumber: "1", NetID: "n1"}},
	}
	model, err := FromConnectivityDocument(doc)
	if err != nil {
		t.Fatalf("adapt IR: %v", err)
	}
	if model.Capabilities.HasRawValue || model.Capabilities.HasBomFlags || model.Capabilities.HasPartMetadata || model.Capabilities.HasDiffPairs {
		t.Fatalf("expected degraded capabilities on IR input: %+v", model.Capabilities)
	}
	res := LintModel(model, LintOptions{Mode: "standard"})
	skipped := map[string]bool{}
	for _, s := range res.Coverage.SkippedRules {
		skipped[s.RuleID] = true
	}
	for _, want := range []string{"R005", "R016", "R018", "R019", "R026", "R050"} {
		if !skipped[want] {
			t.Fatalf("expected %s in skippedRules for degraded IR, got %+v", want, res.Coverage.SkippedRules)
		}
	}
	for _, f := range res.Findings {
		if f.RuleID == "R016" || f.RuleID == "R018" || f.RuleID == "R019" {
			t.Fatalf("degraded IR must not emit %s: %+v", f.RuleID, f)
		}
	}
}

func TestClassifyChineseLibraryAndTopologyRefinements(t *testing.T) {
	cases := []struct {
		name string
		comp Component
		want string
	}{
		{"gate-driver-ic-not-mosfet", Component{Designator: "U1", Description: "半桥 MOSFET 栅极驱动 负载类型:MOSFET"}, "ic"},
		{"switching-freq-not-switch", Component{Designator: "U2", Description: "降压型 开关频率:1MHz 输出类型:可调"}, "regulator"},
		{"mosfet-by-gds-pins", Component{Designator: "Q1", Pins: []Pin{{Name: "G"}, {Name: "D"}, {Name: "S"}}}, "mosfet"},
		{"bjt-by-bce-pins", Component{Designator: "Q2", Pins: []Pin{{Name: "B"}, {Name: "C"}, {Name: "E"}}}, "transistor"},
		{"tvs-by-clamp-desc", Component{Designator: "D1", Description: "ESD 钳位电压:12V Vrwm:5V"}, "tvs"},
		{"ferrite-by-impedance", Component{Designator: "FB1", Description: "阻抗@频率:600Ω@100MHz"}, "ferrite"},
		{"buck-by-sw-fb-pins", Component{Designator: "U3", Pins: []Pin{{Name: "VIN"}, {Name: "SW"}, {Name: "FB"}, {Name: "GND"}}}, "regulator"},
		{"en-net-not-power", Component{}, ""},
	}
	for _, tc := range cases {
		if tc.name == "en-net-not-power" {
			for _, n := range []string{
				"VCC_EN", "VDD_PG", "VOUT_FB",
				"PWR_LED_A", "PWR_LED_K", "PWR_LED", "PWR_LED1", "POWER_LED",
				"PWR_KEY", "PWR_KEY_N", "PWR_BTN", "PWR_IND",
				"3V3_LED_A", "5V_LED_K", "VCC_EN_N", "VDD_PG_N",
			} {
				if ClassifyNet(n).IsPower {
					t.Fatalf("net %s must not classify as power: %+v", n, ClassifyNet(n))
				}
			}
			for _, n := range []string{"3V3", "3V3_A", "VDD_A", "VDDA", "VLED", "PWR_5V", "PWR_3V3", "5V_LED"} {
				if !ClassifyNet(n).IsPower {
					t.Fatalf("net %s must stay classified as power: %+v", n, ClassifyNet(n))
				}
			}
			continue
		}
		got := ClassifyComponent(tc.comp)
		if got.Category != tc.want {
			t.Fatalf("%s: got category=%s (basis=%v), want %s", tc.name, got.Category, got.Basis, tc.want)
		}
	}
}
