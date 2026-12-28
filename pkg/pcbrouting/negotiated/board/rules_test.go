package board

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadEasyEDARules(t *testing.T) {
	dir := t.TempDir()
	drc := filepath.Join(dir, "drc.json")
	cls := filepath.Join(dir, "cls.json")
	os.WriteFile(drc, []byte(`{"ok":true,"result":{"rules":{"config":{
	 "Physics":{"Track":{
	  "base":{"unit":"mm","form":{"data":{"1":{"minValue":0.127}}},"isSetDefault":true},
	  "PWR12":{"unit":"mm","form":{"data":{"1":{"minValue":0.1524}}},"isSetDefault":false},
	  "RF":{"unit":"mm","form":{"data":{"1":{"minValue":0.2032}}},"isSetDefault":false}}},
	 "Spacing":{"Safe Spacing":{"base":{"unit":"mm","isSetDefault":true,"row":["Track","Copper/Plane Zone"],
	  "tables":{"1":{"content":[[0.102],[0.254,0.254]]}}}}}}}}}`), 0o644)
	os.WriteFile(cls, []byte(`{"result":{"classes":[{"name":"P","nets":["OUT_N","VDD"]}],
	 "netRules":[{"name":"P","Track":"PWR12","type":"netClass"},{"name":"SIG","Track":"default","type":"net"},
	  {"name":"VDD","Track":"RF","type":"net"}]}}`), 0o644)
	rs, err := LoadEasyEDARules(drc, cls)
	if err != nil {
		t.Fatal(err)
	}
	if rs.MinWidth != 5 || rs.PourClearance != 10 {
		t.Fatalf("default width %.2f, pour clearance %.2f", rs.MinWidth, rs.PourClearance)
	}
	if rs.WidthFor("OUT_N") != 6 || rs.WidthFor("VDD") != 8 || rs.WidthFor("SIG") != 5 {
		t.Fatalf("widths %.2f %.2f %.2f", rs.WidthFor("OUT_N"), rs.WidthFor("VDD"), rs.WidthFor("SIG"))
	}
}

func TestLoadEasyEDARulesMilAndSubInheritance(t *testing.T) {
	dir := t.TempDir()
	drc := filepath.Join(dir, "drc.json")
	os.WriteFile(drc, []byte(`{"ok":true,"result":{
	 "rules":{"config":{
	  "Physics":{"Track":{
	   "sig":{"unit":"mil","form":{"data":{"1":{"minValue":4.5}}},"isSetDefault":true},
	   "pwr":{"unit":"mil","form":{"data":{"1":{"minValue":12.0}}},"isSetDefault":false},
	   "hi":{"unit":"mil","form":{"data":{"1":{"minValue":20.0}}},"isSetDefault":false}}},
	  "Spacing":{"Safe Spacing":{"sp":{"unit":"mil","isSetDefault":true,"row":["Track","Copper/Plane Zone"],
	   "tables":{"1":{"content":[[4.5],[4.5,4.5]]}}}}}}},
	 "netRules":[
	  {"type":"netClass","name":"PWR","Track":"pwr","sub":[
	   {"type":"net","name":"+5V","Track":"default"},
	   {"type":"net","name":"VBAT","Track":"hi"}
	  ]},
	  {"type":"net","name":"SIG","Track":"default"}
	 ]}}`), 0o644)
	rs, err := LoadEasyEDARules(drc, "")
	if err != nil {
		t.Fatal(err)
	}
	if rs.MinWidth != 4.5 || rs.PourClearance != 4.5 {
		t.Fatalf("mil values inflated or wrong: min=%.2f pour=%.2f", rs.MinWidth, rs.PourClearance)
	}
	if rs.WidthFor("+5V") != 12 || rs.WidthFor("VBAT") != 20 || rs.WidthFor("SIG") != 4.5 {
		t.Fatalf("sub inheritance mismatch: +5V=%.2f VBAT=%.2f SIG=%.2f", rs.WidthFor("+5V"), rs.WidthFor("VBAT"), rs.WidthFor("SIG"))
	}
}

func TestLoadEasyEDARulesRejectsMissingUnit(t *testing.T) {
	dir := t.TempDir()
	drc := filepath.Join(dir, "drc.json")
	os.WriteFile(drc, []byte(`{"ok":true,"result":{"rules":{"config":{
	 "Physics":{"Track":{"base":{"form":{"data":{"1":{"minValue":4.5}}},"isSetDefault":true}}}}}}}`), 0o644)
	if _, err := LoadEasyEDARules(drc, ""); err == nil || !strings.Contains(err.Error(), "Track.base.unit") {
		t.Fatalf("expected missing unit error, got %v", err)
	}
}

func TestLoadEasyEDARulesFallbackWithoutDefaultAndKeepsDrcNetRules(t *testing.T) {
	dir := t.TempDir()
	drc := filepath.Join(dir, "drc.json")
	cls := filepath.Join(dir, "cls.json")
	os.WriteFile(drc, []byte(`{"ok":true,"result":{
	 "rules":{"config":{
	  "Physics":{"Track":{
	   "beta":{"unit":"mil","form":{"data":{"1":{"minValue":6.0}}}},
	   "alpha":{"unit":"mil","form":{"data":{"1":{"minValue":4.5}}}},
	   "pwr":{"unit":"mil","form":{"data":{"1":{"minValue":15.0}}}}}},
	  "Spacing":{"Safe Spacing":{"z":{"unit":"mil","row":["Track","Copper/Plane Zone"],
	   "tables":{"1":{"content":[[4.5],[5.0,5.0]]}}}}}}},
	 "netRules":[{"type":"net","name":"VCC","Track":"pwr"}]}}`), 0o644)
	os.WriteFile(cls, []byte(`{"result":{"classes":[],"netRules":[]}}`), 0o644)
	rs, err := LoadEasyEDARules(drc, cls)
	if err != nil {
		t.Fatal(err)
	}
	if rs.MinWidth != 4.5 || rs.PourClearance != 5.0 {
		t.Fatalf("expected deterministic sorted fallback without isSetDefault: min=%.2f pour=%.2f", rs.MinWidth, rs.PourClearance)
	}
	if rs.WidthFor("VCC") != 15.0 {
		t.Fatalf("empty cls.netRules must not wipe drc.netRules: VCC=%.2f", rs.WidthFor("VCC"))
	}
}
