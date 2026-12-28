package schreview

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
	"unicode/utf16"

	"golang.org/x/text/encoding/simplifiedchinese"
)

func TestBomDecodeAndDelimiter(t *testing.T) {
	// UTF-16LE TSV (EasyEDA Pro export format).
	rawText := "Designator\tQuantity\tValue\tSupplier Part\nR1, R2\t2\t10k\tC12345\n"
	u16 := utf16.Encode([]rune(rawText))
	buf := make([]byte, 2+len(u16)*2)
	buf[0], buf[1] = 0xff, 0xfe
	for i, v := range u16 {
		binary.LittleEndian.PutUint16(buf[2+i*2:], v)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "bom-utf16.csv")
	if err := os.WriteFile(path, buf, 0o644); err != nil {
		t.Fatal(err)
	}
	bom := ReadBomFile(path)
	if !bom.Available || bom.Delimiter != "\t" || len(bom.Rows) != 1 {
		t.Fatalf("unexpected UTF-16LE TSV parse: %+v", bom)
	}
	if len(bom.Rows[0].Designators) != 2 || bom.Rows[0].SupplierPart != "C12345" {
		t.Fatalf("unexpected row: %+v", bom.Rows[0])
	}

	// GBK CSV with Chinese headers.
	gbkRaw, err := simplifiedchinese.GBK.NewEncoder().Bytes([]byte("位号,数量,值,供应商料号\nC1,1,100nF,C77020\n"))
	if err != nil {
		t.Fatal(err)
	}
	gbkPath := filepath.Join(dir, "bom-gbk.csv")
	if err := os.WriteFile(gbkPath, gbkRaw, 0o644); err != nil {
		t.Fatal(err)
	}
	bomGbk := ReadBomFile(gbkPath)
	if !bomGbk.Available || len(bomGbk.Rows) != 1 || bomGbk.Rows[0].Designators[0] != "C1" {
		t.Fatalf("unexpected GBK parse: %+v", bomGbk)
	}
}

func TestBomRefAndMpnWithoutQuantityAndVrefNoCollision(t *testing.T) {
	dir := t.TempDir()
	// Exact header format used by derived BOM exports (ref,value,mpn,package,lcsc,sheets,pins)
	// plus a distractor column "vref" that must NOT be mistaken for the designator column.
	content := "vref,ref,value,mpn,package,lcsc,sheets,pins\n3.3V,C1,100nF,GRM155R71H104KE14D,0402,C77020,AIO/MCU,2\n3.3V,R1,10k,RC0402FR-0710KL,0402,C25744,AIO/MCU,2\n"
	path := filepath.Join(dir, "bom-ref.csv")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	bom := ReadBomFile(path)
	if !bom.Available {
		t.Fatalf("expected ref BOM available, got reason=%s warnings=%v", bom.Reason, bom.Warnings)
	}
	if len(bom.Rows) != 2 || bom.Rows[0].Designators[0] != "C1" || bom.Rows[0].MPN != "GRM155R71H104KE14D" || bom.Rows[0].SupplierPart != "C77020" {
		t.Fatalf("unexpected ref BOM rows: %+v", bom.Rows)
	}
	if len(bom.Warnings) == 0 {
		t.Fatal("expected warning when quantity column is absent")
	}
	_ = bytes.Buffer{}
}

func TestBomCompareColumnShiftWarningAndIssues(t *testing.T) {
	dir := t.TempDir()
	content := "Designator,Quantity,Value,Supplier Part\nR1,99999,10k,C111\nR2,2,10k,C222\nR9,1,1k,C999\n"
	path := filepath.Join(dir, "bom.csv")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	bom := ReadBomFile(path)
	model := &Model{
		Components: []Component{
			{UID: "u1", Designator: "R1", AddIntoBom: true, SupplierPart: "C111"},
			{UID: "u2", Designator: "R2", AddIntoBom: true, SupplierPart: "C999"},
			{UID: "u3", Designator: "R3", AddIntoBom: true, SupplierPart: "C333"},
		},
	}
	res := CompareBOM(model, bom)
	if !res.Available {
		t.Fatalf("expected available")
	}
	hasShiftWarn := false
	for _, w := range res.Warnings {
		if containsAll(w, "99999", "列错位") {
			hasShiftWarn = true
		}
	}
	if !hasShiftWarn {
		t.Fatalf("expected >10000 column-shift warning, got %v", res.Warnings)
	}
	kinds := map[string]bool{}
	for _, is := range res.Issues {
		kinds[is.Kind] = true
	}
	for _, want := range []string{"quantity-mismatch", "supplier-mismatch", "missing-in-bom", "extra-in-bom"} {
		if !kinds[want] {
			t.Fatalf("missing issue kind %s in %+v", want, res.Issues)
		}
	}

	// Verify extra-in-bom distinguishes Add into BOM=false vs absent from .enet.
	dir2 := t.TempDir()
	path2 := filepath.Join(dir2, "bom2.csv")
	_ = os.WriteFile(path2, []byte("Designator,Quantity\nDNP1,1\nTP1,1\n"), 0o644)
	bom2 := ReadBomFile(path2)
	model2 := &Model{
		Components: []Component{
			{UID: "u_dnp", Designator: "DNP1", AddIntoBom: false},
		},
	}
	res2 := CompareBOM(model2, bom2)
	var sawNoBom, sawAbsent bool
	for _, is := range res2.Issues {
		if is.Kind != "extra-in-bom" {
			continue
		}
		if containsAll(is.Detail, "DNP1", "Add into BOM=false") {
			sawNoBom = true
		}
		if containsAll(is.Detail, "TP1", "未出现在网表") {
			sawAbsent = true
		}
	}
	if !sawNoBom || !sawAbsent {
		t.Fatalf("expected distinct extra-in-bom messages, got %+v", res2.Issues)
	}
}

func containsAll(s string, subs ...string) bool {
	for _, sub := range subs {
		if !bytes.Contains([]byte(s), []byte(sub)) {
			return false
		}
	}
	return true
}
