package schreview

import (
	"fmt"
	"strings"
	"testing"
)

func TestBuildPackets_BudgetNoticeAndScale262(t *testing.T) {
	// Simulate a 6-page 262-component flight controller AIO scale.
	pages := []string{"MCU", "POWER", "S1", "S2", "S3", "S4"}
	comps := make([]Component, 0, 262)
	for i := 0; i < 262; i++ {
		des := fmt.Sprintf("R%d", i+1)
		cat := "resistor"
		pins := []Pin{{Number: "1", Name: "1", Net: fmt.Sprintf("NET_%d", i)}, {Number: "2", Name: "2", Net: "GND"}}
		if i < 6 {
			des = fmt.Sprintf("U%d", i+1)
			cat = "ic"
			pins = []Pin{
				{Number: "1", Name: "VDD", Net: "3V3"},
				{Number: "2", Name: "GND", Net: "GND"},
				{Number: "3", Name: "SCL", Net: "I2C_SCL"},
				{Number: "4", Name: "SDA", Net: "I2C_SDA"},
				{Number: "5", Name: "TX", Net: "UART1_TX"},
			}
		} else if i < 12 {
			des = fmt.Sprintf("J%d", i-5)
			cat = "connector"
		}
		comps = append(comps, Component{
			UID:        fmt.Sprintf("uid-%d", i+1),
			Designator: des,
			Category:   cat,
			Page:       "AIO_Sch_1 / " + pages[i%len(pages)],
			PageKey:    "AIO_Sch_1__" + pages[i%len(pages)],
			Pins:       pins,
			AddIntoBom: true,
			ConvertToPcb: true,
		})
	}
	model := buildTestModel(comps, nil, nil, false)
	lint := LintModel(model, LintOptions{Mode: "quick"})
	packets := BuildPackets(model, lint, PacketOptions{MaxPackets: 25, PacketTokenLimit: 4000, Focus: "U1"})
	if len(packets) == 0 || len(packets) > 25 {
		t.Fatalf("unexpected packet count: %d", len(packets))
	}
	hasConsistency := false
	hasNotice := true
	for _, p := range packets {
		if strings.TrimSpace(p.UntrustedDataNotice) == "" {
			hasNotice = false
		}
		if strings.HasPrefix(p.PacketID, "consistency") {
			hasConsistency = true
			for _, sc := range p.Facts.Components {
				if len(sc.Pins) > 0 {
					t.Fatalf("consistency packet must omit pins, got %+v", sc)
				}
			}
		}
	}
	if !hasNotice {
		t.Fatal("missing untrustedDataNotice on packets")
	}
	if !hasConsistency {
		t.Fatal("expected consistency packet in 262-part build")
	}
	// Scope by bare page name works with "Schematic / Page" labels.
	scoped := BuildPackets(model, lint, PacketOptions{Scope: "page:MCU"})
	if len(scoped) == 0 {
		t.Fatal("expected non-empty scoped packets for page:MCU")
	}
	for _, p := range scoped {
		for _, c := range p.Facts.Components {
			if !strings.HasSuffix(c.Page, " / MCU") {
				t.Fatalf("scope page:MCU leaked component from %s", c.Page)
			}
		}
	}
}
