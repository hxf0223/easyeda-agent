package schreview

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/transform"
)

// BomRow represents one parsed row from a CSV/TSV/semicolon BOM file.
type BomRow struct {
	Line          int      `json:"line"`
	Designators   []string `json:"designators"`
	Quantity      *float64 `json:"quantity"`
	Value         string   `json:"value,omitempty"`
	ExplicitValue string   `json:"explicitValue,omitempty"`
	SupplierPart  string   `json:"supplierPart,omitempty"`
	MPN           string   `json:"mpn,omitempty"`
}

// BomData stores parsed BOM content and lookup indexes.
type BomData struct {
	Available    bool                `json:"available"`
	Reason       string              `json:"reason,omitempty"`
	Headers      []string            `json:"headers,omitempty"`
	Delimiter    string              `json:"delimiter,omitempty"`
	Rows         []BomRow            `json:"rows,omitempty"`
	ByDesignator map[string][]BomRow `json:"-"`
	Warnings     []string            `json:"warnings,omitempty"`
}

// BomIssue describes one deterministic BOM/netlist inconsistency.
type BomIssue struct {
	Kind        string   `json:"kind"` // quantity-mismatch | missing-in-bom | supplier-mismatch | extra-in-bom | duplicate-part-values
	Designators []string `json:"designators"`
	Line        int      `json:"line,omitempty"`
	Detail      string   `json:"detail"`
}

// BomCompareResult is returned by CompareBOM.
type BomCompareResult struct {
	Available bool       `json:"available"`
	Reason    string     `json:"reason,omitempty"`
	Issues    []BomIssue `json:"issues"`
	Warnings  []string   `json:"warnings,omitempty"`
}

// DecodeText decodes UTF-8 BOM, UTF-16 LE/BE (with BOM or NUL heuristic), valid UTF-8,
// and falls back to GBK for legacy Chinese CSV exports.
func DecodeText(buf []byte) string {
	if len(buf) >= 3 && buf[0] == 0xef && buf[1] == 0xbb && buf[2] == 0xbf {
		return string(buf[3:])
	}
	if len(buf) >= 2 && buf[0] == 0xff && buf[1] == 0xfe {
		return decodeUTF16(buf[2:], binary.LittleEndian)
	}
	if len(buf) >= 2 && buf[0] == 0xfe && buf[1] == 0xff {
		return decodeUTF16(buf[2:], binary.BigEndian)
	}
	if utf8.Valid(buf) && !bytes.ContainsRune(buf, utf8.RuneError) {
		return string(buf)
	}
	// Try GBK before falling back to lossy UTF-8.
	decoded, err := io.ReadAll(transform.NewReader(bytes.NewReader(buf), simplifiedchinese.GBK.NewDecoder()))
	if err == nil && utf8.Valid(decoded) {
		return string(decoded)
	}
	return string(buf)
}

func decodeUTF16(b []byte, order binary.ByteOrder) string {
	n := len(b) / 2
	u16 := make([]uint16, n)
	for i := 0; i < n; i++ {
		u16[i] = order.Uint16(b[i*2 : i*2+2])
	}
	return string(utf16.Decode(u16))
}

// DetectDelimiter picks the most frequent separator among tab, comma, and semicolon on line 1.
func DetectDelimiter(text string) rune {
	line := text
	if idx := strings.IndexAny(text, "\r\n"); idx >= 0 {
		line = text[:idx]
	}
	best := ','
	bestCount := 0
	for _, d := range []rune{'\t', ',', ';'} {
		c := strings.Count(line, string(d))
		if c > bestCount {
			best = d
			bestCount = c
		}
	}
	return best
}

// ParseDelimited parses RFC-4180 style quoted fields with an arbitrary delimiter.
func ParseDelimited(text string, delimiter rune) [][]string {
	var rows [][]string
	var row []string
	var cell strings.Builder
	quoted := false
	runes := []rune(text)
	flushRow := func() {
		row = append(row, cell.String())
		cell.Reset()
		nonEmpty := false
		for _, c := range row {
			if strings.TrimSpace(c) != "" {
				nonEmpty = true
				break
			}
		}
		if nonEmpty {
			rows = append(rows, row)
		}
		row = nil
	}
	for i := 0; i < len(runes); i++ {
		ch := runes[i]
		if quoted {
			if ch == '"' {
				if i+1 < len(runes) && runes[i+1] == '"' {
					cell.WriteRune('"')
					i++
				} else {
					quoted = false
				}
			} else {
				cell.WriteRune(ch)
			}
			continue
		}
		if ch == '"' && cell.Len() == 0 {
			quoted = true
			continue
		}
		if ch == delimiter {
			row = append(row, cell.String())
			cell.Reset()
			continue
		}
		if ch == '\r' {
			if i+1 < len(runes) && runes[i+1] == '\n' {
				i++
			}
			flushRow()
			continue
		}
		if ch == '\n' {
			flushRow()
			continue
		}
		cell.WriteRune(ch)
	}
	if cell.Len() > 0 || len(row) > 0 {
		flushRow()
	}
	return rows
}

func normalizeHeader(h string) string {
	fields := strings.Fields(strings.TrimSpace(strings.ToLower(h)))
	return strings.Join(fields, " ")
}

func findHeaderCol(headers []string, exact []string, contains []string) int {
	for i, raw := range headers {
		h := normalizeHeader(raw)
		for _, a := range exact {
			if h == a {
				return i
			}
		}
	}
	for i, raw := range headers {
		h := normalizeHeader(raw)
		for _, a := range contains {
			if strings.Contains(h, a) {
				return i
			}
		}
	}
	return -1
}

var (
	desSplitRe = regexp.MustCompile(`[,;，；\s]+`)
	numStripRe = regexp.MustCompile(`[^\d.\-]+`)
)

// ReadBomFile reads and parses a BOM file (TSV/CSV/semicolon, UTF-8/UTF-16/GBK, ZH/EN headers).
func ReadBomFile(file string) BomData {
	if strings.TrimSpace(file) == "" {
		return BomData{Available: false, Reason: "not-provided"}
	}
	buf, err := os.ReadFile(file)
	if err != nil {
		return BomData{Available: false, Reason: "missing-file", Warnings: []string{fmt.Sprintf("BOM 文件不存在: %s", file)}}
	}
	text := DecodeText(buf)
	delim := DetectDelimiter(text)
	rawRows := ParseDelimited(text, delim)
	if len(rawRows) < 2 {
		return BomData{Available: false, Reason: "empty", Delimiter: string(delim), Warnings: []string{"BOM 无数据行"}}
	}
	headers := rawRows[0]
	// Exact match "ref" avoids accidentally matching "vref" or "reference voltage".
	desCol := findHeaderCol(headers,
		[]string{"ref", "位号", "器件位号", "designator", "designators", "refdes", "reference"},
		[]string{"位号", "器件位号", "designator", "refdes", "reference"},
	)
	qtyCol := findHeaderCol(headers,
		[]string{"数量", "qty", "quantity"},
		[]string{"数量", "qty", "quantity"},
	)
	valCol := findHeaderCol(headers,
		[]string{"值", "参数", "value", "comment"},
		[]string{"值", "参数", "value", "comment"},
	)
	explicitValCol := findHeaderCol(headers, []string{"value", "值"}, nil)
	supCol := findHeaderCol(headers,
		[]string{"供应商料号", "立创编号", "supplier part", "supplierpart", "lcsc part", "lcsc"},
		[]string{"供应商料号", "立创编号", "supplier part", "supplierpart", "lcsc part", "lcsc"},
	)
	mpnCol := findHeaderCol(headers,
		[]string{"制造商料号", "厂商料号", "manufacturer part", "mpn"},
		[]string{"制造商料号", "厂商料号", "manufacturer part", "mpn"},
	)

	var warnings []string
	if desCol < 0 {
		return BomData{
			Available: false,
			Reason:    "no-designator-column",
			Headers:   headers,
			Delimiter: string(delim),
			Warnings:  []string{"BOM 缺少位号列"},
		}
	}
	if qtyCol < 0 {
		warnings = append(warnings, "BOM 缺少数量列，数量一致性检查跳过")
	}

	cellAt := func(r []string, idx int) string {
		if idx < 0 || idx >= len(r) {
			return ""
		}
		return strings.TrimSpace(r[idx])
	}

	var rows []BomRow
	byDes := map[string][]BomRow{}
	for i := 1; i < len(rawRows); i++ {
		r := rawRows[i]
		desText := cellAt(r, desCol)
		if desText == "" {
			continue
		}
		parts := desSplitRe.Split(desText, -1)
		designators := make([]string, 0, len(parts))
		for _, p := range parts {
			p = strings.TrimSpace(p)
			if p != "" {
				designators = append(designators, p)
			}
		}
		var qty *float64
		if qtyCol >= 0 {
			numStr := numStripRe.ReplaceAllString(cellAt(r, qtyCol), "")
			if v, err := strconv.ParseFloat(numStr, 64); err == nil {
				qty = &v
			}
		}
		row := BomRow{
			Line:          i + 1,
			Designators:   designators,
			Quantity:      qty,
			Value:         cellAt(r, valCol),
			ExplicitValue: cellAt(r, explicitValCol),
			SupplierPart:  cellAt(r, supCol),
			MPN:           cellAt(r, mpnCol),
		}
		rows = append(rows, row)
		for _, d := range designators {
			byDes[d] = append(byDes[d], row)
		}
	}
	return BomData{
		Available:    true,
		Headers:      headers,
		Delimiter:    string(delim),
		Rows:         rows,
		ByDesignator: byDes,
		Warnings:     warnings,
	}
}

func normalizePartID(s string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(s) {
		if r == ' ' || r == '\t' || r == '\r' || r == '\n' {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// CompareBOM runs deterministic consistency checks between Model and BomData.
func CompareBOM(model *Model, bom BomData) BomCompareResult {
	if !bom.Available {
		reason := bom.Reason
		if reason == "" {
			reason = "unavailable"
		}
		return BomCompareResult{Available: false, Reason: reason, Issues: []BomIssue{}, Warnings: append([]string(nil), bom.Warnings...)}
	}
	warnings := append([]string(nil), bom.Warnings...)
	issues := []BomIssue{}

	expected := map[string]Component{}
	allByDes := map[string]Component{}
	for _, c := range model.Components {
		if c.Designator != "" {
			if _, ok := allByDes[c.Designator]; !ok {
				allByDes[c.Designator] = c
			}
		}
		if c.AddIntoBom && c.Designator != "" {
			expected[c.Designator] = c
		}
	}
	for _, row := range bom.Rows {
		if row.Quantity != nil && len(row.Designators) > 0 && *row.Quantity != float64(len(row.Designators)) {
			if *row.Quantity > 10000 {
				warnings = append(warnings, fmt.Sprintf("BOM 第 %d 行数量 %.0f 异常，疑似列错位，数量检查跳过", row.Line, *row.Quantity))
				continue
			}
			issues = append(issues, BomIssue{
				Kind:        "quantity-mismatch",
				Designators: append([]string(nil), row.Designators...),
				Line:        row.Line,
				Detail:      fmt.Sprintf("BOM 第 %d 行数量 %.0f 与位号数 %d 不一致", row.Line, *row.Quantity, len(row.Designators)),
			})
		}
	}
	for _, c := range model.Components {
		if !c.AddIntoBom || c.Designator == "" {
			continue
		}
		rows := bom.ByDesignator[c.Designator]
		if len(rows) == 0 {
			issues = append(issues, BomIssue{
				Kind:        "missing-in-bom",
				Designators: []string{c.Designator},
				Detail:      fmt.Sprintf("网表器件 %s 不在 BOM 中", c.Designator),
			})
			continue
		}
		if c.SupplierPart != "" {
			want := normalizePartID(c.SupplierPart)
			for _, row := range rows {
				if row.SupplierPart != "" && normalizePartID(row.SupplierPart) != want {
					issues = append(issues, BomIssue{
						Kind:        "supplier-mismatch",
						Designators: []string{c.Designator},
						Line:        row.Line,
						Detail:      fmt.Sprintf("BOM 料号 %s 与网表 %s 不一致", row.SupplierPart, c.SupplierPart),
					})
				}
			}
		}
	}
	seenExtra := map[string]bool{}
	for _, row := range bom.Rows {
		for _, d := range row.Designators {
			if _, ok := expected[d]; !ok && !seenExtra[d] {
				seenExtra[d] = true
				detail := fmt.Sprintf("BOM 位号 %s 未出现在网表（未导出到 .enet，如单脚测试点/机械件或原理图已删）", d)
				if _, inNetlist := allByDes[d]; inNetlist {
					detail = fmt.Sprintf("BOM 位号 %s 在网表中存在但 Add into BOM=false", d)
				}
				issues = append(issues, BomIssue{
					Kind:        "extra-in-bom",
					Designators: []string{d},
					Line:        row.Line,
					Detail:      detail,
				})
			}
		}
	}
	return BomCompareResult{Available: true, Issues: issues, Warnings: warnings}
}
