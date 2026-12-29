package schreview

import (
	"strings"
	"testing"
)

func strPtr(s string) *string { return &s }

func buildTestModel(comps []Component, extraNets []string, drc []DrcItem, drcAvail bool) *Model {
	for i := range comps {
		cls := ClassifyComponent(comps[i])
		comps[i].Category = cls.Category
		comps[i].CategoryConfidence = cls.Confidence
		comps[i].CategoryBasis = cls.Basis
		comps[i].PinsAvailable = true
		if comps[i].Footprint == "" {
			comps[i].Footprint = "F0402"
		}
		if comps[i].RawValue == nil {
			comps[i].RawValue = strPtr("10k")
		}
		if comps[i].DisplayValue == "" {
			comps[i].DisplayValue = comps[i].RawValueString()
		}
		comps[i].ValuePlaceholder = IsPlaceholderValue(comps[i].RawValueString())
		if !comps[i].AddIntoBom && !comps[i].ConvertToPcb && comps[i].Dnp == nil {
			comps[i].AddIntoBom = true
			comps[i].ConvertToPcb = true
		}
	}
	dr := map[string]any{}
	if len(extraNets) > 0 {
		nr := map[string]any{}
		for _, n := range extraNets {
			nr[n] = map[string]any{"net": n}
		}
		dr["netRule"] = nr
	}
	nets := buildNets(comps, dr)
	return &Model{
		SchemaVersion: "1.0",
		Capabilities: InputCapabilities{
			HasRawValue:     true,
			HasBomFlags:     true,
			HasPartMetadata: true,
			HasDiffPairs:    true,
			HasNoConnect:    true,
			HasDrc:          drcAvail,
		},
		Components:    comps,
		Nets:          nets,
		PinsAvailable: true,
		DrcAvailable:  drcAvail,
		Drc:           drc,
	}
}

func ruleIDSet(res LintResult) map[string]bool {
	out := map[string]bool{}
	for _, f := range res.Findings {
		out[f.RuleID] = true
	}
	return out
}

func TestRulesCoverCoreAndStrictModes(t *testing.T) {
	if len(quickRules) != 12 || len(standardRules) != 47 || len(strictRules) != 55 {
		t.Fatalf("unexpected rule tier sizes: quick=%d standard=%d strict=%d", len(quickRules), len(standardRules), len(strictRules))
	}
	for _, removed := range []string{"R021", "R022", "R024", "R057", "R059"} {
		if strictRules[removed] {
			t.Fatalf("reserved rule %s must not be enabled", removed)
		}
	}
}

func TestRulesConnectivityAndSuppression(t *testing.T) {
	drc := []DrcItem{{Type: "warn", Rule: "SHOWDANDLING", Primitives: []DrcPrimitive{{PrimitiveID: "d1", Sheet: "P1", Name: "ORPHAN"}}}}
	comps := []Component{
		{UID: "u1", Designator: "U1", Pins: []Pin{{Number: "1", Name: "VCC", Net: ""}, {Number: "2", Name: "IO1", Net: "ORPHAN"}, {Number: "3", Name: "NC_PIN", Net: ""}}},
		{UID: "u2", Designator: "U2", Pins: []Pin{{Number: "1", Name: "A", Net: "SENSOR_DATA"}, {Number: "2", Name: "B", Net: "SENSOR_DAT"}}},
		{UID: "u3", Designator: "R1", Pins: []Pin{{Number: "1", Name: "1", Net: "GND"}, {Number: "2", Name: "2", Net: "AGND"}}},
		{UID: "u4", Designator: "R2", Pins: []Pin{{Number: "1", Name: "1", Net: "SIG_X"}, {Number: "2", Name: "2", Net: "PGND"}}},
		{UID: "u5", Designator: "J1", Pins: []Pin{{Number: "1", Name: "1", Net: "$1N1"}, {Number: "2", Name: "2", Net: "$1N2"}, {Number: "3", Name: "VCC", Net: ""}}},
		{UID: "u6", Designator: "R5", Pins: []Pin{{Number: "1", Name: "1", Net: "GND"}}},
		{UID: "u7", Designator: "R5", Pins: []Pin{{Number: "1", Name: "1", Net: "GND"}}},
	}
	m := buildTestModel(comps, []string{"EMPTY_NET"}, drc, true)
	res := LintModel(m, LintOptions{Mode: "strict"})
	got := ruleIDSet(res)
	for _, want := range []string{"R003", "R004", "R005", "R006", "R020", "R040", "R060"} {
		if !got[want] {
			t.Errorf("expected rule %s to trigger, got %v", want, got)
		}
	}
	// R005 suppresses R001 on ORPHAN.
	for _, f := range res.Findings {
		if f.RuleID == "R001" && len(f.Location.Nets) > 0 && f.Location.Nets[0] == "ORPHAN" {
			t.Fatalf("R001 must be suppressed by R005 on ORPHAN")
		}
		if f.RuleID == "R002" && len(f.Location.Designators) > 0 && f.Location.Designators[0] == "U1" && f.Params["pin"] == "1" {
			t.Fatalf("R002 must be suppressed by R006 on U1.1")
		}
	}
	if res.Coverage.SuppressedFindings == 0 {
		t.Fatalf("expected non-zero suppressedFindings")
	}
}

func TestRulesFlightControllerTopologyRefinements(t *testing.T) {
	// 1. Active-low single-ended BEEPER- must NOT trigger R014, while USB_DP alone MUST trigger R014.
	// 2. Milliohm current sense resistor 1mΩ between VBAT and VBAT_SENSE must NOT trigger R029, while 0R MUST trigger R029.
	// 3. Bootstrap high-side gate drive (HO1 -> R_gate -> Q_HS.G, source on PHASE1) must NOT trigger R030.
	// 4. Buck regulator FB via 1 series damping resistor to 2-resistor divider must NOT trigger R033.
	// 5. Buck regulator SW -> L -> C_OUT must NOT trigger R036.
	comps := []Component{
		{UID: "u_mcu", Designator: "U1", Pins: []Pin{
			{Number: "1", Name: "VDD", Net: "3V3"},
			{Number: "2", Name: "GND", Net: "GND"},
			{Number: "3", Name: "PA0", Net: "BEEPER-"},
			{Number: "4", Name: "PA1", Net: "USB_DP"},
		}},
		{UID: "c_vdd", Designator: "C1", RawValue: strPtr("100nF"), Pins: []Pin{{Number: "1", Name: "1", Net: "3V3"}, {Number: "2", Name: "2", Net: "GND"}}},
		{UID: "r_shunt", Designator: "R1", RawValue: strPtr("1mΩ"), Pins: []Pin{{Number: "1", Name: "1", Net: "VBAT"}, {Number: "2", Name: "2", Net: "VBAT_SENSE"}}},
		{UID: "u_drv", Designator: "U2", Description: "半桥 MOSFET 栅极驱动", Pins: []Pin{{Number: "1", Name: "HO1", Net: "HO1_DRV"}, {Number: "2", Name: "VDD", Net: "3V3"}, {Number: "3", Name: "GND", Net: "GND"}}},
		{UID: "r_gate", Designator: "R2", RawValue: strPtr("10R"), Pins: []Pin{{Number: "1", Name: "1", Net: "HO1_DRV"}, {Number: "2", Name: "2", Net: "HS_GATE"}}},
		{UID: "q_hs", Designator: "Q1", Pins: []Pin{{Number: "1", Name: "G", Net: "HS_GATE"}, {Number: "2", Name: "D", Net: "VBAT"}, {Number: "3", Name: "S", Net: "PHASE1"}}},
		{UID: "u_buck", Designator: "U3", Description: "DC-DC 降压稳压器", Pins: []Pin{
			{Number: "1", Name: "VIN", Net: "VBAT"},
			{Number: "2", Name: "EN", Net: "VBAT"},
			{Number: "3", Name: "SW", Net: "BUCK_SW"},
			{Number: "4", Name: "FB", Net: "BUCK_FB"},
			{Number: "5", Name: "GND", Net: "GND"},
		}},
		{UID: "c_vin", Designator: "C2", RawValue: strPtr("10uF"), Pins: []Pin{{Number: "1", Name: "1", Net: "VBAT"}, {Number: "2", Name: "2", Net: "GND"}}},
		{UID: "l_buck", Designator: "L1", RawValue: strPtr("4.7uH"), Pins: []Pin{{Number: "1", Name: "1", Net: "BUCK_SW"}, {Number: "2", Name: "2", Net: "5V"}}},
		{UID: "c_out", Designator: "C3", RawValue: strPtr("22uF"), Pins: []Pin{{Number: "1", Name: "1", Net: "5V"}, {Number: "2", Name: "2", Net: "GND"}}},
		{UID: "r_damp", Designator: "R3", RawValue: strPtr("100R"), Pins: []Pin{{Number: "1", Name: "1", Net: "BUCK_FB"}, {Number: "2", Name: "2", Net: "FB_MID"}}},
		{UID: "r_top", Designator: "R4", RawValue: strPtr("10k"), Pins: []Pin{{Number: "1", Name: "1", Net: "5V"}, {Number: "2", Name: "2", Net: "FB_MID"}}},
		{UID: "r_bot", Designator: "R5", RawValue: strPtr("2k"), Pins: []Pin{{Number: "1", Name: "1", Net: "FB_MID"}, {Number: "2", Name: "2", Net: "GND"}}},
		{UID: "j_pwr", Designator: "J1", Pins: []Pin{{Number: "1", Name: "VBAT", Net: "VBAT"}, {Number: "2", Name: "GND", Net: "GND"}}},
		{UID: "r_bad0", Designator: "R9", RawValue: strPtr("0R"), Pins: []Pin{{Number: "1", Name: "1", Net: "3V3"}, {Number: "2", Name: "2", Net: "5V"}}},
	}
	m := buildTestModel(comps, nil, nil, false)
	res := LintModel(m, LintOptions{Mode: "standard"})
	for _, f := range res.Findings {
		switch f.RuleID {
		case "R014":
			if len(f.Location.Nets) > 0 && f.Location.Nets[0] == "BEEPER-" {
				t.Fatalf("active-low BEEPER- must not trigger R014: %+v", f)
			}
		case "R029":
			if len(f.Location.Designators) > 0 && f.Location.Designators[0] == "R1" {
				t.Fatalf("milliohm shunt R1 must not trigger R029: %+v", f)
			}
		case "R030":
			if len(f.Location.Designators) > 0 && f.Location.Designators[0] == "Q1" {
				t.Fatalf("bootstrap high-side MOSFET Q1 must not trigger R030: %+v", f)
			}
		case "R033":
			if len(f.Location.Designators) > 0 && f.Location.Designators[0] == "U3" {
				t.Fatalf("Buck FB with series damping resistor must not trigger R033: %+v", f)
			}
		case "R036":
			if len(f.Location.Designators) > 0 && f.Location.Designators[0] == "U3" {
				t.Fatalf("Buck SW->L->C must not trigger R036: %+v", f)
			}
		}
	}
	got := ruleIDSet(res)
	if !got["R014"] {
		t.Fatal("expected USB_DP alone to trigger R014")
	}
	if !got["R029"] {
		t.Fatal("expected 0R R9 between 3V3 and 5V to trigger R029")
	}
}

func TestRulesIgnoreAndRemainingRulesSmoke(t *testing.T) {
	comps := []Component{
		{UID: "led1", Designator: "LED1", Pins: []Pin{{Number: "1", Name: "A", Net: "GND"}, {Number: "2", Name: "K", Net: "LED_N"}}},
		{UID: "cpol", Designator: "C10", RawValue: strPtr("100uF"), Pins: []Pin{{Number: "1", Name: "+", Net: "GND"}, {Number: "2", Name: "-", Net: "5V"}}},
		{UID: "y1", Designator: "Y1", RawValue: strPtr("8MHz"), Pins: []Pin{{Number: "1", Name: "1", Net: "XTAL_IN"}, {Number: "2", Name: "2", Net: "XTAL_OUT"}}},
		{UID: "j2", Designator: "J2", Pins: []Pin{{Number: "1", Name: "1", Net: "XTAL_IN"}, {Number: "2", Name: "2", Net: "USB_D+"}}},
		{UID: "q_bjt", Designator: "Q10", Pins: []Pin{{Number: "1", Name: "B", Net: "B_NET"}, {Number: "2", Name: "C", Net: "5V"}, {Number: "3", Name: "E", Net: "GND"}}},
		{UID: "k1", Designator: "K1", Category: "relay", Description: "继电器", Pins: []Pin{{Number: "1", Name: "COIL1", Net: "5V"}, {Number: "2", Name: "COIL2", Net: "RLY_DRV"}}},
		{UID: "r_same", Designator: "R10", RawValue: strPtr("10k"), Pins: []Pin{{Number: "1", Name: "1", Net: "SIG1"}, {Number: "2", Name: "2", Net: "SIG1"}}},
		{UID: "r_dup1", Designator: "R20", RawValue: strPtr("10k"), SupplierPart: "C555", AddIntoBom: true, ConvertToPcb: true, Pins: []Pin{{Number: "1", Name: "1", Net: "N1"}, {Number: "2", Name: "2", Net: "N2"}}},
		{UID: "r_dup2", Designator: "R21", RawValue: strPtr("22k"), SupplierPart: "C555", AddIntoBom: true, ConvertToPcb: true, Pins: []Pin{{Number: "1", Name: "1", Net: "N3"}, {Number: "2", Name: "2", Net: "N4"}}},
		{UID: "u_rst", Designator: "U10", Pins: []Pin{{Number: "1", Name: "NRST", Net: "GND"}, {Number: "2", Name: "BOOT0", Net: ""}}},
		{UID: "j_cc", Designator: "J_USB", Description: "TYPE-C 16PIN", Pins: []Pin{{Number: "A5", Name: "CC1", Net: ""}, {Number: "B5", Name: "CC2", Net: "CC2_NET"}}},
		{UID: "u_uart1", Designator: "U11", Pins: []Pin{{Number: "1", Name: "TX1", Net: "UART_NET"}}},
		{UID: "u_uart2", Designator: "U12", Pins: []Pin{{Number: "1", Name: "TX2", Net: "UART_NET"}}},
		{UID: "u_i2c", Designator: "U13", Pins: []Pin{{Number: "1", Name: "SCL", Net: "I2C_SCL"}}},
		{UID: "u_core", Designator: "U14", Pins: []Pin{{Number: "1", Name: "VCAP1", Net: "VCAP_NET"}, {Number: "2", Name: "VREFH", Net: "VREF_NET"}}},
		{UID: "j_swd", Designator: "J_SWD", Pins: []Pin{{Number: "1", Name: "1", Net: "SWDIO"}, {Number: "2", Name: "2", Net: "SWCLK"}}},
	}
	m := buildTestModel(comps, nil, nil, false)
	res := LintModel(m, LintOptions{
		Mode:        "strict",
		IgnoreRules: []string{"R058"},
		IgnoreEntries: []IgnoreEntry{
			{RuleID: "R035", Designator: "R10", Reason: "intentional test"},
		},
	})
	got := ruleIDSet(res)
	for _, want := range []string{"R009", "R011", "R012", "R013", "R031", "R032", "R037", "R038", "R041", "R046", "R048", "R049", "R050", "R052", "R054"} {
		if !got[want] {
			t.Errorf("expected rule %s to trigger, got %v", want, got)
		}
	}
	if got["R058"] || got["R035"] {
		t.Fatalf("expected R058 and R035 to be ignored, got %v", got)
	}
	if len(res.Coverage.IgnoredRules) != 2 {
		t.Fatalf("expected 2 ignoredRules records, got %+v", res.Coverage.IgnoredRules)
	}
	foundR059 := false
	for _, q := range res.OpenQuestions {
		if q.Source == "R059" {
			foundR059 = true
		}
	}
	if !foundR059 {
		t.Fatalf("expected R059 SWD open question")
	}
}

func TestRulesExhaustive55Coverage(t *testing.T) {
	emptyStr := ""
	f := false
	tr := true
	comps := []Component{
		// R001 (single-pin net), R002 (control pin P1 + NC/SBU open questions)
		{UID: "c_ic1", Designator: "U1", Description: "双运放 op-amp", Pins: []Pin{
			{Number: "1", Name: "SOLO_PIN", Net: "SOLO_NET"},
			{Number: "2", Name: "EN", Net: ""},
			{Number: "3", Name: "NC", Net: ""},
			{Number: "4", Name: "SBU1", Net: ""},
			{Number: "5", Name: "IN1+", Net: ""},
			{Number: "6", Name: "IN", Net: ""},
			{Number: "7", Name: "VDD", Net: "3V3"},
			{Number: "8", Name: "VSS", Net: "GND"},
			{Number: "9", Name: "PA5", Net: ""},
		}},
		// R007 (power net without source), R008 (decoupling missing on 3V3)
		// R010 (reset pull-up missing on NRST -> RESET_NET)
		{UID: "c_mcu", Designator: "U2", Pins: []Pin{
			{Number: "1", Name: "VDD1", Net: "1V8"},
			{Number: "2", Name: "VDD2", Net: "1V8"},
			{Number: "3", Name: "NRST", Net: "RESET_NET"},
			{Number: "4", Name: "VOUT", Net: "RAIL_DUAL"},
			{Number: "5", Name: "GND", Net: "GND"},
		}},
		// R015 standalone: connector with power pin named via pinType (or non-R006 path): verify direct rule logic
		{UID: "c_j1", Designator: "J1", Pins: []Pin{
			{Number: "1", Name: "VIN", Net: ""},
			{Number: "2", Name: "DATA", Net: "5V"},
		}},
		// R016 missing value (BOM provides valid value -> P3), R016 dnpCandidate -> open question
		{UID: "c_r16a", Designator: "R16", RawValue: &emptyStr, AddIntoBom: true, ConvertToPcb: true, Pins: []Pin{{Number: "1", Name: "1", Net: "SIG_A"}, {Number: "2", Name: "2", Net: "GND"}}},
		{UID: "c_r16b", Designator: "R17", RawValue: &emptyStr, AddIntoBom: false, ConvertToPcb: false, DnpCandidate: true, Props: map[string]string{"Add into BOM": "no"}, Pins: []Pin{{Number: "1", Name: "1", Net: "SIG_A"}, {Number: "2", Name: "2", Net: "GND"}}},
		// R017 missing footprint (must construct explicitly with Footprint: " ")
		{UID: "c_r17", Designator: "R18", Footprint: " ", AddIntoBom: true, ConvertToPcb: true, Pins: []Pin{{Number: "1", Name: "1", Net: "SIG_A"}, {Number: "2", Name: "2", Net: "GND"}}},
		// R018 flags: addIntoBom=true & convertToPcb=false; false & true; false & false with connected pin
		{UID: "c_r18a", Designator: "R19", AddIntoBom: true, ConvertToPcb: false, Pins: []Pin{{Number: "1", Name: "1", Net: "GND"}}},
		{UID: "c_r18b", Designator: "R20", AddIntoBom: false, ConvertToPcb: true, Pins: []Pin{{Number: "1", Name: "1", Net: "GND"}}},
		// R023 power rail on connector without fuse/TVS (5V on J1)
		// R025 key rail without test point (3V3/5V/1V8)
		// R030 normal MOSFET gate without pulldown
		{UID: "c_q1", Designator: "Q1", Pins: []Pin{{Number: "1", Name: "G", Net: "GATE_NET"}, {Number: "2", Name: "D", Net: "LOAD"}, {Number: "3", Name: "S", Net: "GND"}}},
		// R033, R034, R036, R042 on bare regulator
		{UID: "c_reg1", Designator: "U3", Description: "LDO 稳压器", Pins: []Pin{
			{Number: "1", Name: "VIN", Net: "RAW_PWR"},
			{Number: "2", Name: "EN", Net: ""},
			{Number: "3", Name: "FB", Net: "FB_NET"},
			{Number: "4", Name: "VOUT", Net: "RAIL_DUAL"},
			{Number: "5", Name: "GND", Net: "GND"},
		}},
		// R039 relay flyback diode reversed (anode on power rail)
		{UID: "c_k1", Designator: "K1", Category: "relay", Description: "继电器", Pins: []Pin{{Number: "1", Name: "COIL1", Net: "5V"}, {Number: "2", Name: "COIL2", Net: "RLY_C"}}},
		{UID: "c_d1", Designator: "D1", Pins: []Pin{{Number: "1", Name: "A", Net: "5V"}, {Number: "2", Name: "K", Net: "RLY_C"}}},
		// R043 optocoupler with A/K missing series resistor + 4-pin numeric open question
		{UID: "c_op1", Designator: "OC1", Description: "optocoupler 光耦", Pins: []Pin{{Number: "1", Name: "A", Net: "OPTO_IN"}, {Number: "2", Name: "K", Net: "GND"}}},
		{UID: "c_op2", Designator: "OC2", Description: "optocoupler 光耦", Pins: []Pin{{Number: "1", Name: "1", Net: "OPTO_N1"}, {Number: "2", Name: "2", Net: "GND"}, {Number: "3", Name: "3", Net: "E1"}, {Number: "4", Name: "4", Net: "C1"}}},
		// R044 CAN bus missing termination
		{UID: "c_can", Designator: "U4", Pins: []Pin{{Number: "1", Name: "H", Net: "CAN_H"}, {Number: "2", Name: "L", Net: "CAN_L"}}},
		// R045 SWD incomplete (only SWDIO)
		{UID: "c_swd", Designator: "U5", Pins: []Pin{{Number: "1", Name: "IO", Net: "SWDIO"}}},
		// R051 power select jumper
		{UID: "c_jmp", Designator: "J2", Pins: []Pin{{Number: "1", Name: "1", Net: "3V3"}, {Number: "2", Name: "2", Net: "5V"}}},
		// R053 1V8 has 2 power pins (U2.VDD1/VDD2) and only 1 cap
		{UID: "c_c1v8", Designator: "C1", RawValue: strPtr("100nF"), Pins: []Pin{{Number: "1", Name: "1", Net: "1V8"}, {Number: "2", Name: "2", Net: "GND"}}},
		// R055 cross-power-domain direct IC link (1V8 IC <-> 5V IC)
		{UID: "c_ic5v", Designator: "U6", Pins: []Pin{{Number: "1", Name: "VDD", Net: "5V"}, {Number: "2", Name: "GND", Net: "GND"}, {Number: "3", Name: "IO", Net: "XDOM_SIG"}}},
		{UID: "c_ic18", Designator: "U7", Pins: []Pin{{Number: "1", Name: "VDD", Net: "1V8"}, {Number: "2", Name: "GND", Net: "GND"}, {Number: "3", Name: "IO", Net: "XDOM_SIG"}}},
		// R056 LED over-current (5V through 10R -> >170mA)
		{UID: "c_led", Designator: "LED1", Pins: []Pin{{Number: "1", Name: "A", Net: "5V"}, {Number: "2", Name: "K", Net: "LED_LOW"}}},
		{UID: "c_rled", Designator: "R_LED", RawValue: strPtr("10R"), Pins: []Pin{{Number: "1", Name: "1", Net: "LED_LOW"}, {Number: "2", Name: "2", Net: "GND"}}},
		// R058 crystal routed to connector
		{UID: "c_y1", Designator: "Y1", RawValue: strPtr("8MHz"), Pins: []Pin{{Number: "1", Name: "1", Net: "XTAL_X"}, {Number: "2", Name: "2", Net: "XTAL_Y"}}},
		{UID: "c_jy", Designator: "J3", Pins: []Pin{{Number: "1", Name: "1", Net: "XTAL_X"}}},
		// R029 reference net VREF tied via 0R to 3V3 must NOT trigger rail-to-rail short
		{UID: "c_rvref", Designator: "R_REF", RawValue: strPtr("0R"), Pins: []Pin{{Number: "1", Name: "1", Net: "VREF"}, {Number: "2", Name: "2", Net: "3V3"}}},
	}
	// Preserve explicit false flags where set.
	for i := range comps {
		if comps[i].UID == "c_r18a" {
			comps[i].AddIntoBom, comps[i].ConvertToPcb = tr, f
		} else if comps[i].UID == "c_r18b" {
			comps[i].AddIntoBom, comps[i].ConvertToPcb = f, tr
		} else if comps[i].UID == "c_r16b" {
			comps[i].AddIntoBom, comps[i].ConvertToPcb = f, f
		} else if comps[i].UID != "c_r16a" && comps[i].UID != "c_r17" {
			comps[i].AddIntoBom, comps[i].ConvertToPcb = true, true
		}
	}
	m := buildTestModel(comps, nil, nil, false)
	// Restore explicit empty/false fields that buildTestModel defaults.
	for i := range m.Components {
		switch m.Components[i].UID {
		case "c_r17":
			m.Components[i].Footprint = " "
		case "c_r18a":
			m.Components[i].AddIntoBom, m.Components[i].ConvertToPcb = true, false
		case "c_r18b":
			m.Components[i].AddIntoBom, m.Components[i].ConvertToPcb = false, true
		case "c_r16b":
			m.Components[i].AddIntoBom, m.Components[i].ConvertToPcb = false, false
		}
	}
	bom := BomData{
		Available: true,
		Rows: []BomRow{
			{Line: 2, Designators: []string{"R16"}, Value: "10k", SupplierPart: "C99999"},
			{Line: 3, Designators: []string{"EXTRA_X"}, Value: "1k"},
		},
		ByDesignator: map[string][]BomRow{
			"R16":     {{Line: 2, Designators: []string{"R16"}, Value: "10k", SupplierPart: "C99999"}},
			"EXTRA_X": {{Line: 3, Designators: []string{"EXTRA_X"}, Value: "1k"}},
		},
	}
	res := LintModel(m, LintOptions{Mode: "strict", Bom: &bom, MaxQuestions: 50})
	got := ruleIDSet(res)
	for _, want := range []string{
		"R001", "R002", "R007", "R008", "R010", "R016", "R017", "R018", "R019",
		"R023", "R025", "R026", "R027", "R028", "R030", "R033", "R034", "R036",
		"R039", "R042", "R043", "R044", "R045", "R047", "R051", "R053", "R055",
		"R056", "R058",
	} {
		if !got[want] {
			t.Errorf("expected rule %s to fire, got %v", want, got)
		}
	}
	// Verify R016 downgraded to P3 when BOM carries valid value.
	for _, fd := range res.Findings {
		if fd.RuleID == "R016" && fd.Severity != "P3" {
			t.Fatalf("expected R016 with valid BOM value to downgrade to P3, got %+v", fd)
		}
		if fd.RuleID == "R029" && len(fd.Location.Designators) > 0 && fd.Location.Designators[0] == "R_REF" {
			t.Fatalf("0R bridge to reference net VREF must not trigger R029: %+v", fd)
		}
	}
	// Verify R015 emits directly when evaluated (outside R006 suppression).
	mOnlyConn := buildTestModel([]Component{{UID: "cj", Designator: "J9", Pins: []Pin{{Number: "1", Name: "VCC", Net: ""}}}}, nil, nil, false)
	ctx := &lintCtx{model: mOnlyConn, mode: "quick", enabled: quickRules, netByName: map[string]Net{}, compByUID: map[string]Component{"cj": mOnlyConn.Components[0]}}
	evalConnectivityRules(ctx)
	hasR015 := false
	for _, fd := range ctx.findings {
		if fd.RuleID == "R015" {
			hasR015 = true
		}
	}
	if !hasR015 {
		t.Fatal("expected R015 to emit for floating connector power pin")
	}
}

func TestR016CategoryAndPartIdentity(t *testing.T) {
	emptyStr := ""
	tbdStr := "TBD"
	comps := []Component{
		// Part-number components with empty Value + MPN/LCSC -> EXEMPT.
		{UID: "c_ic_mpn", Designator: "U1", Category: "ic", RawValue: &emptyStr, ManufacturerPart: "ICM-42688-P", AddIntoBom: true, ConvertToPcb: true},
		{UID: "c_mos_lcsc", Designator: "Q1", Category: "mosfet", RawValue: &emptyStr, SupplierPart: "C238667", AddIntoBom: true, ConvertToPcb: true},
		{UID: "c_diode_both", Designator: "D1", Category: "diode", RawValue: &emptyStr, ManufacturerPart: "1N4148", SupplierPart: "C970035", AddIntoBom: true, ConvertToPcb: true},
		// Explicit placeholder on IC with MPN/LCSC -> MUST STILL FIRE.
		{UID: "c_ic_tbd", Designator: "U2", Category: "ic", RawValue: &tbdStr, ValuePlaceholder: true, ManufacturerPart: "STM32F411", SupplierPart: "C94355", AddIntoBom: true, ConvertToPcb: true},
		// IC with no Value AND no MPN/LCSC -> MUST STILL FIRE.
		{UID: "c_ic_bare", Designator: "U3", Category: "ic", RawValue: &emptyStr, AddIntoBom: true, ConvertToPcb: true},
		// Parametric passives with empty Value even when MPN/LCSC present -> MUST STILL FIRE.
		{UID: "c_res_empty", Designator: "R1", Category: "resistor", RawValue: &emptyStr, ManufacturerPart: "RC0402FR-0710KL", SupplierPart: "C12345", AddIntoBom: true, ConvertToPcb: true},
		{UID: "c_cap_empty", Designator: "C1", Category: "capacitor", RawValue: &emptyStr, SupplierPart: "C54321", AddIntoBom: true, ConvertToPcb: true},
	}
	m := buildTestModel(comps, nil, nil, false)
	res := LintModel(m, LintOptions{Mode: "standard"})
	flagged := map[string]bool{}
	for _, fd := range res.Findings {
		if fd.RuleID == "R016" {
			for _, d := range fd.Location.Designators {
				flagged[d] = true
			}
		}
	}
	for _, exempt := range []string{"U1", "Q1", "D1"} {
		if flagged[exempt] {
			t.Errorf("expected %s (part-number component with MPN/LCSC and empty Value) to be exempt from R016", exempt)
		}
	}
	for _, want := range []string{"U2", "U3", "R1", "C1"} {
		if !flagged[want] {
			t.Errorf("expected %s to trigger R016, flagged=%v", want, flagged)
		}
	}
}

func TestR020ConservativeMultiChannelAndEnumExemption(t *testing.T) {
	nets := []Net{
		// Multi-channel numeric family (>=2 pins each and/or >=3 nets) -> EXEMPT.
		{Name: "SPI1_SCK", PinCount: 2, Pins: []NetPinRef{{UID: "u1", Designator: "U1", Pin: "1"}, {UID: "u2", Designator: "U2", Pin: "1"}}},
		{Name: "SPI2_SCK", PinCount: 2, Pins: []NetPinRef{{UID: "u1", Designator: "U1", Pin: "2"}, {UID: "u3", Designator: "U3", Pin: "1"}}},
		{Name: "CH1_H01", PinCount: 1, Pins: []NetPinRef{{UID: "u1", Designator: "U1", Pin: "3"}}},
		{Name: "CH2_H01", PinCount: 1, Pins: []NetPinRef{{UID: "u1", Designator: "U1", Pin: "4"}}},
		{Name: "CH3_H01", PinCount: 1, Pins: []NetPinRef{{UID: "u1", Designator: "U1", Pin: "5"}}},
		// Standard separated enum groups -> EXEMPT.
		{Name: "PH1_A", PinCount: 2},
		{Name: "PH1_C", PinCount: 2},
		{Name: "MOT_U", PinCount: 2},
		{Name: "MOT_V", PinCount: 2},
		{Name: "LED_R", PinCount: 2},
		{Name: "LED_G", PinCount: 2},
		{Name: "ACC_X", PinCount: 2},
		{Name: "ACC_Y", PinCount: 2},
		// 2-net numeric pair where ONE net has only 1 pin (probable typo!) -> MUST FIRE.
		{Name: "UART1_TX", PinCount: 2},
		{Name: "UART2_TX", PinCount: 1},
		// Unseparated letter typo (not an enum suffix) -> MUST FIRE.
		{Name: "SENSOR_DATA", PinCount: 2},
		{Name: "SENSOR_DATC", PinCount: 2},
	}
	m := &Model{
		SchemaVersion: "1.0",
		Capabilities: InputCapabilities{
			HasRawValue:     true,
			HasBomFlags:     true,
			HasPartMetadata: true,
			HasDiffPairs:    true,
			HasNoConnect:    true,
		},
		Nets: nets,
	}
	res := LintModel(m, LintOptions{Mode: "standard"})
	var pairs []string
	for _, fd := range res.Findings {
		if fd.RuleID == "R020" {
			pairs = append(pairs, strings.Join(fd.Location.Nets, "/"))
		}
	}
	hasPair := func(a, b string) bool {
		for _, p := range pairs {
			if p == a+"/"+b || p == b+"/"+a {
				return true
			}
		}
		return false
	}
	for _, ex := range [][2]string{
		{"SPI1_SCK", "SPI2_SCK"},
		{"CH1_H01", "CH2_H01"},
		{"CH1_H01", "CH3_H01"},
		{"PH1_A", "PH1_C"},
		{"MOT_U", "MOT_V"},
		{"LED_R", "LED_G"},
		{"ACC_X", "ACC_Y"},
	} {
		if hasPair(ex[0], ex[1]) {
			t.Errorf("expected pair %s/%s to be exempt from R020, got pairs=%v", ex[0], ex[1], pairs)
		}
	}
	for _, want := range [][2]string{
		{"UART1_TX", "UART2_TX"},
		{"SENSOR_DATA", "SENSOR_DATC"},
	} {
		if !hasPair(want[0], want[1]) {
			t.Errorf("expected pair %s/%s to trigger R020, got pairs=%v", want[0], want[1], pairs)
		}
	}
}

func TestR007AndR023PowerPathTraversal(t *testing.T) {
	comps := []Component{
		// Buck regulator feeding +8V through auto net $3N2458 -> L3(4.7uH) -> +8V (must NOT trigger R007).
		{UID: "u_buck1", Designator: "U10", Description: "功能类型:降压型;输出类型:可调;", Pins: []Pin{
			{Number: "5", Name: "VIN", Net: "VIN"},
			{Number: "6", Name: "SW", Net: "$3N2458"},
			{Number: "2", Name: "GND", Net: "GND"},
		}},
		{UID: "l_3", Designator: "L3", Category: "inductor", RawValue: strPtr("4.7uH"), Pins: []Pin{
			{Number: "1", Name: "1", Net: "$3N2458"},
			{Number: "2", Name: "2", Net: "+8V"},
		}},
		{UID: "u_load8", Designator: "U14", Category: "ic", Pins: []Pin{
			{Number: "4", Name: "VCC", Net: "+8V"},
			{Number: "6", Name: "GND", Net: "GND"},
		}},
		// Buck + diode feeding +5V through $n1 -> L2 -> $n2 -> D2 -> +5V (must NOT trigger R007).
		{UID: "u_buck2", Designator: "U8", Description: "功能类型:降压型;输出类型:可调;", Pins: []Pin{
			{Number: "7", Name: "IN", Net: "VIN"},
			{Number: "6", Name: "SW", Net: "$n1"},
			{Number: "5", Name: "GND", Net: "GND"},
		}},
		{UID: "l_2", Designator: "L2", Category: "inductor", RawValue: strPtr("10uH"), Pins: []Pin{
			{Number: "1", Name: "1", Net: "$n1"},
			{Number: "2", Name: "2", Net: "$n2"},
		}},
		{UID: "d_2", Designator: "D2", Category: "diode", Pins: []Pin{
			{Number: "2", Name: "A", Net: "$n2"},
			{Number: "1", Name: "K", Net: "+5V"},
		}},
		{UID: "u_load5", Designator: "U7", Category: "ic", Pins: []Pin{
			{Number: "1", Name: "VDD", Net: "+5V"},
			{Number: "2", Name: "GND", Net: "GND"},
		}},
		// Truly sourceless 1V8 connected only to MCU VDD + 100k resistor to auto net + cap (MUST trigger R007).
		{UID: "u_mcu18", Designator: "U1", Category: "ic", Pins: []Pin{
			{Number: "1", Name: "VDD", Net: "1V8"},
			{Number: "2", Name: "GND", Net: "GND"},
		}},
		{UID: "r_pull18", Designator: "R_PU", Category: "resistor", RawValue: strPtr("100k"), Pins: []Pin{
			{Number: "1", Name: "1", Net: "1V8"},
			{Number: "2", Name: "2", Net: "$auto_sig"},
		}},
		{UID: "c_18", Designator: "C1", Category: "capacitor", RawValue: strPtr("100nF"), Pins: []Pin{
			{Number: "1", Name: "1", Net: "1V8"},
			{Number: "2", Name: "2", Net: "GND"},
		}},
		// R023: connector on VIN bridged via 1mΩ shunt R240 to VBAT protected by TVS D17 (must NOT trigger R023).
		{UID: "j_vin", Designator: "CN1", Category: "connector", Pins: []Pin{{Number: "1", Name: "1", Net: "VIN"}}},
		{UID: "r_shunt", Designator: "R240", Category: "resistor", RawValue: strPtr("1mΩ"), Pins: []Pin{
			{Number: "1", Name: "1", Net: "VBAT"},
			{Number: "2", Name: "2", Net: "VIN"},
		}},
		{UID: "d_tvs", Designator: "D17", Description: "极性:双向;钳位电压:29.2V;反向截止电压(Vrwm):18V;", Pins: []Pin{
			{Number: "1", Name: "A2", Net: "GND"},
			{Number: "2", Name: "A1", Net: "VBAT"},
		}},
		// R023: connector on 12V bridged via 10k resistor to a TVS-protected rail (MUST still trigger R023).
		{UID: "j_12v", Designator: "CN2", Category: "connector", Pins: []Pin{{Number: "1", Name: "1", Net: "12V"}}},
		{UID: "r_10k", Designator: "R_HIGH", Category: "resistor", RawValue: strPtr("10k"), Pins: []Pin{
			{Number: "1", Name: "1", Net: "12V"},
			{Number: "2", Name: "2", Net: "VBAT"},
		}},
	}
	m := buildTestModel(comps, nil, nil, false)
	res := LintModel(m, LintOptions{Mode: "standard"})
	r007Nets := map[string]bool{}
	r023Nets := map[string]bool{}
	for _, fd := range res.Findings {
		if fd.RuleID == "R007" {
			for _, n := range fd.Location.Nets {
				r007Nets[n] = true
			}
		}
		if fd.RuleID == "R023" {
			for _, n := range fd.Location.Nets {
				r023Nets[n] = true
			}
		}
	}
	if r007Nets["+8V"] || r007Nets["+5V"] {
		t.Errorf("expected +8V and +5V (regulator->SW->$auto->L[->D]) to have power source, got r007Nets=%v", r007Nets)
	}
	if !r007Nets["1V8"] {
		t.Errorf("expected truly sourceless 1V8 to still trigger R007, got r007Nets=%v", r007Nets)
	}
	if r023Nets["VIN"] {
		t.Errorf("expected VIN protected via 1mΩ shunt to VBAT+TVS to be exempted from R023, got r023Nets=%v", r023Nets)
	}
	if !r023Nets["12V"] {
		t.Errorf("expected 12V bridged only via 10k resistor to TVS to still trigger R023, got r023Nets=%v", r023Nets)
	}
}

func TestR020SymmetricFunctionalPairExemptions(t *testing.T) {
	comps := []Component{
		{UID: "u1", Designator: "U1", Pins: []Pin{
			{Number: "1", Name: "PA6", Net: "SPI1_MISO"},
			{Number: "2", Name: "PA7", Net: "SPI1_MOSI"},
			{Number: "3", Name: "PH0", Net: "HSE_IN"},
			{Number: "4", Name: "PC14", Net: "LSE_IN"},
			{Number: "5", Name: "PH1", Net: "HSE_OUT"},
			{Number: "6", Name: "PC15", Net: "LSE_OUT"},
			{Number: "7", Name: "PC13", Net: "USER_LED_A"},
			{Number: "8", Name: "GND", Net: "USER_LED_K"},
			{Number: "9", Name: "PB0", Net: "OSC_IN"},
			{Number: "10", Name: "PB1", Net: "OSC_OUT"},
			{Number: "11", Name: "PB2", Net: "SENSOR_DATA"},
			{Number: "12", Name: "PB3", Net: "SENSOR_DATK"},
			{Number: "13", Name: "PB4", Net: "SENSOR_DATC"},
			{Number: "14", Name: "PA9", Net: "UART1_TX"},
			{Number: "15", Name: "PA2", Net: "UART2_TX"},
		}},
	}
	m := buildTestModel(comps, nil, nil, false)
	for _, mode := range []string{"standard", "strict"} {
		res := LintModel(m, LintOptions{Mode: mode})
		var pairs [][2]string
		for _, fd := range res.Findings {
			if fd.RuleID == "R020" && len(fd.Location.Nets) == 2 {
				pairs = append(pairs, [2]string{fd.Location.Nets[0], fd.Location.Nets[1]})
			}
		}
		hasPair := func(a, b string) bool {
			for _, p := range pairs {
				if (p[0] == a && p[1] == b) || (p[0] == b && p[1] == a) {
					return true
				}
			}
			return false
		}
		for _, ex := range [][2]string{
			{"SPI1_MISO", "SPI1_MOSI"},
			{"HSE_IN", "LSE_IN"},
			{"HSE_OUT", "LSE_OUT"},
			{"USER_LED_A", "USER_LED_K"},
			{"OSC_IN", "OSC_OUT"},
		} {
			if hasPair(ex[0], ex[1]) {
				t.Errorf("mode=%s: expected %s/%s exempt from R020, got pairs=%v", mode, ex[0], ex[1], pairs)
			}
		}
		for _, want := range [][2]string{
			{"SENSOR_DATA", "SENSOR_DATK"},
			{"SENSOR_DATA", "SENSOR_DATC"},
			{"UART1_TX", "UART2_TX"},
		} {
			if !hasPair(want[0], want[1]) {
				t.Errorf("mode=%s: expected %s/%s to trigger R020, got pairs=%v", mode, want[0], want[1], pairs)
			}
		}
	}
}

func TestR023UpstreamProtectedRegulatorOutput(t *testing.T) {
	comps := []Component{
		// Protected chain: J1 -> VBUS -> F1(fuse) -> VBUS_PROT -> D1(diode) -> +5V -> U3(AMS1117-3.3) -> 3V3 -> J4
		{UID: "j1", Designator: "J1", Category: "connector", Pins: []Pin{{Number: "1", Name: "VBUS", Net: "VBUS"}}},
		{UID: "f1", Designator: "F1", Category: "fuse", Pins: []Pin{{Number: "1", Name: "1", Net: "VBUS"}, {Number: "2", Name: "2", Net: "VBUS_PROT"}}},
		{UID: "d1", Designator: "D1", Category: "diode", Pins: []Pin{{Number: "1", Name: "A", Net: "VBUS_PROT"}, {Number: "2", Name: "K", Net: "+5V"}}},
		{UID: "u3", Designator: "U3", Category: "regulator", Name: "AMS1117-3.3", Pins: []Pin{
			{Number: "1", Name: "GND", Net: "GND"},
			{Number: "2", Name: "OUT", Net: "3V3"},
			{Number: "3", Name: "IN", Net: "+5V"},
		}},
		{UID: "j4", Designator: "J4", Category: "connector", Pins: []Pin{{Number: "1", Name: "1", Net: "3V3"}}},

		// Unprotected chain: J2 -> 5V_RAW -> U4(LDO) -> 3V3_RAW -> J5 (no fuse/TVS anywhere upstream)
		{UID: "j2", Designator: "J2", Category: "connector", Pins: []Pin{{Number: "1", Name: "1", Net: "5V_RAW"}}},
		{UID: "u4", Designator: "U4", Category: "regulator", Name: "AMS1117-3.3", Pins: []Pin{
			{Number: "1", Name: "GND", Net: "GND"},
			{Number: "2", Name: "OUT", Net: "3V3_RAW"},
			{Number: "3", Name: "IN", Net: "5V_RAW"},
		}},
		{UID: "j5", Designator: "J5", Category: "connector", Pins: []Pin{{Number: "1", Name: "1", Net: "3V3_RAW"}}},

		// High-ohm resistor bridge to protected rail must NOT exempt.
		{UID: "j6", Designator: "J6", Category: "connector", Pins: []Pin{{Number: "1", Name: "1", Net: "12V_EXT"}}},
		{UID: "r_hi", Designator: "R99", Category: "resistor", RawValue: strPtr("10k"), Pins: []Pin{{Number: "1", Name: "1", Net: "12V_EXT"}, {Number: "2", Name: "2", Net: "VBUS"}}},
	}
	m := buildTestModel(comps, nil, nil, false)
	res := LintModel(m, LintOptions{Mode: "standard"})
	r023 := map[string]bool{}
	for _, fd := range res.Findings {
		if fd.RuleID == "R023" {
			for _, n := range fd.Location.Nets {
				r023[n] = true
			}
		}
	}
	for _, exempt := range []string{"VBUS", "+5V", "3V3"} {
		if r023[exempt] {
			t.Errorf("expected %s to be exempt from R023, got %v", exempt, r023)
		}
	}
	for _, want := range []string{"5V_RAW", "3V3_RAW", "12V_EXT"} {
		if !r023[want] {
			t.Errorf("expected %s to trigger R023, got %v", want, r023)
		}
	}
}

func TestR012BuiltInCapCeramicResonator(t *testing.T) {
	comps := []Component{
		// 3-pin ceramic resonator with GND pin and built-in load cap metadata -> EXEMPT.
		{UID: "x_res", Designator: "X1", Category: "crystal", RawValue: strPtr("8MHz"),
			Description: "频率:8MHz;内置负载电容:33pF;谐振阻抗:40Ω;",
			Pins: []Pin{
				{Number: "1", Name: "OSC1", Net: "$osc_out"},
				{Number: "2", Name: "GND", Net: "GND"},
				{Number: "3", Name: "OSC2", Net: "$osc_in"},
			}},
		// 2-pin quartz crystal without load caps -> MUST FIRE.
		{UID: "x_q2", Designator: "Y1", Category: "crystal", RawValue: strPtr("8MHz"),
			Pins: []Pin{
				{Number: "1", Name: "1", Net: "$q2_a"},
				{Number: "2", Name: "2", Net: "$q2_b"},
			}},
		// 4-pin quartz crystal with 2 GND case pins and no load caps -> MUST FIRE.
		{UID: "x_q4", Designator: "Y2", Category: "crystal", RawValue: strPtr("25MHz"),
			Description: "无源晶振 内置负载电容:无",
			Pins: []Pin{
				{Number: "1", Name: "OSC1", Net: "$q4_a"},
				{Number: "2", Name: "GND", Net: "GND"},
				{Number: "3", Name: "OSC2", Net: "$q4_b"},
				{Number: "4", Name: "GND", Net: "GND"},
			}},
		// 3-pin crystal WITHOUT built-in cap / ceramic resonator metadata -> MUST FIRE.
		{UID: "x_q3", Designator: "Y3", Category: "crystal", RawValue: strPtr("12MHz"),
			Description: "三脚晶体",
			Pins: []Pin{
				{Number: "1", Name: "1", Net: "$q3_a"},
				{Number: "2", Name: "GND", Net: "GND"},
				{Number: "3", Name: "3", Net: "$q3_b"},
			}},
	}
	m := buildTestModel(comps, nil, nil, false)
	res := LintModel(m, LintOptions{Mode: "standard"})
	flagged := map[string]bool{}
	for _, fd := range res.Findings {
		if fd.RuleID == "R012" {
			for _, d := range fd.Location.Designators {
				flagged[d] = true
			}
		}
	}
	if flagged["X1"] {
		t.Errorf("expected 3-pin built-in-cap ceramic resonator X1 to be exempt from R012, flagged=%v", flagged)
	}
	for _, want := range []string{"Y1", "Y2", "Y3"} {
		if !flagged[want] {
			t.Errorf("expected %s to trigger R012, flagged=%v", want, flagged)
		}
	}
}

func TestR013AndR025_PowerLedIntermediateNetNotMisclassified(t *testing.T) {
	comps := []Component{
		{UID: "r5", Designator: "R5", Category: "resistor", RawValue: strPtr("1k"), Pins: []Pin{
			{Number: "1", Name: "1", Net: "3V3"},
			{Number: "2", Name: "2", Net: "PWR_LED_A"},
		}},
		{UID: "led1", Designator: "LED1", Category: "led", Pins: []Pin{
			{Number: "1", Name: "A", Net: "PWR_LED_A"},
			{Number: "2", Name: "K", Net: "GND"},
		}},
		// Negative control: LED2 tied directly between 3V3 and GND must still trigger P1 R013.
		{UID: "led2", Designator: "LED2", Category: "led", Pins: []Pin{
			{Number: "1", Name: "A", Net: "3V3"},
			{Number: "2", Name: "K", Net: "GND"},
		}},
	}
	m := buildTestModel(comps, nil, nil, false)
	res := LintModel(m, LintOptions{Mode: "strict"})

	r013Flagged := map[string]bool{}
	r025Nets := map[string]bool{}
	for _, fd := range res.Findings {
		if fd.RuleID == "R013" {
			for _, d := range fd.Location.Designators {
				r013Flagged[d] = true
			}
		}
		if fd.RuleID == "R025" {
			for _, n := range fd.Location.Nets {
				r025Nets[n] = true
			}
		}
	}
	if r013Flagged["LED1"] {
		t.Fatalf("LED1 with series R5 through PWR_LED_A must not trigger R013, flagged=%v", r013Flagged)
	}
	if !r013Flagged["LED2"] {
		t.Fatalf("LED2 without series resistor must still trigger R013, flagged=%v", r013Flagged)
	}
	if r025Nets["PWR_LED_A"] {
		t.Fatalf("PWR_LED_A must not trigger R025, r025Nets=%v", r025Nets)
	}
	if !r025Nets["3V3"] {
		t.Fatalf("real power rail 3V3 must still trigger R025, r025Nets=%v", r025Nets)
	}
}
