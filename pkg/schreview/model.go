package schreview

import (
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
)

// Sentinel errors mapped to CLI exit codes by internal/app.
var (
	ErrInputMissing      = errors.New("schreview: input file missing")
	ErrUnsupportedFormat = errors.New("schreview: unsupported input format")
	ErrParseFailed       = errors.New("schreview: parse failed")
	ErrMergeFailed       = errors.New("schreview: merge failed")
	ErrPartialCoverage   = errors.New("schreview: partial review coverage")
)

// InputCapabilities records which semantic fields were actually present in the input source
// so degraded inputs (e.g. Connectivity IR v1.4) skip rules honestly instead of guessing.
type InputCapabilities struct {
	HasRawValue     bool `json:"hasRawValue"`
	HasBomFlags     bool `json:"hasBomFlags"`
	HasPartMetadata bool `json:"hasPartMetadata"`
	HasDiffPairs    bool `json:"hasDiffPairs"`
	HasPinType      bool `json:"hasPinType"`
	HasNoConnect    bool `json:"hasNoConnect"`
	HasDrc          bool `json:"hasDrc"`
	HasBom          bool `json:"hasBom"`
}

// SourceMeta describes where a schematic model came from.
type SourceMeta struct {
	Mode           string `json:"mode"`
	Project        string `json:"project,omitempty"`
	Board          string `json:"board,omitempty"`
	Schematic      string `json:"schematic,omitempty"`
	NetlistType    string `json:"netlistType,omitempty"`
	NetlistVersion string `json:"netlistVersion,omitempty"`
	ExportedAt     string `json:"exportedAt,omitempty"`
}

// ModelStats holds summary counts for a schematic model.
type ModelStats struct {
	Components int `json:"components"`
	Nets       int `json:"nets"`
	Pins       int `json:"pins"`
}

// Model is the unified read-only schematic representation used by lint, packets, merge, capture, and report.
type Model struct {
	SchemaVersion     string              `json:"schemaVersion"`
	Source            SourceMeta          `json:"source"`
	Stats             ModelStats          `json:"stats"`
	Capabilities      InputCapabilities   `json:"capabilities"`
	Components        []Component         `json:"components"`
	Nets              []Net               `json:"nets"`
	DesignRule        map[string]any      `json:"designRule,omitempty"`
	DifferentialPairs map[string]any      `json:"differentialPairs,omitempty"`
	PinsAvailable     bool                `json:"pinsAvailable"`
	DrcAvailable      bool                `json:"drcAvailable"`
	Geometry          *Geometry           `json:"geometry,omitempty"`
	Drc               []DrcItem           `json:"drc,omitempty"`
	Warnings          []string            `json:"warnings,omitempty"`
}

// Component represents one placed schematic part in the netlist/model.
type Component struct {
	UID                string            `json:"uid"`
	Designator         string            `json:"designator"`
	Name               string            `json:"name"`
	DisplayValue       string            `json:"displayValue"`
	RawValue           *string           `json:"rawValue"`
	ValuePlaceholder   bool              `json:"valuePlaceholder"`
	Footprint          string            `json:"footprint"`
	SupplierPart       string            `json:"supplierPart"`
	Manufacturer       string            `json:"manufacturer"`
	ManufacturerPart   string            `json:"manufacturerPart"`
	LcscPartName       string            `json:"lcscPartName"`
	PartClass          string            `json:"partClass"`
	Datasheet          string            `json:"datasheet"`
	Description        string            `json:"description"`
	AddIntoBom         bool              `json:"addIntoBom"`
	ConvertToPcb       bool              `json:"convertToPcb"`
	Page               string            `json:"page,omitempty"`
	PageKey            string            `json:"pageKey,omitempty"`
	Pins               []Pin             `json:"pins"`
	Props              map[string]string `json:"props,omitempty"`
	GroupID            string            `json:"groupId"`
	Device             string            `json:"device"`
	DeviceName         string            `json:"deviceName"`
	ChannelID          string            `json:"channelId"`
	Dnp                *bool             `json:"dnp"`
	DnpConfidence      string            `json:"dnpConfidence,omitempty"`
	DnpSource          string            `json:"dnpSource,omitempty"`
	DnpCandidate       bool              `json:"dnpCandidate"`
	Category           string            `json:"category"`
	CategoryConfidence string            `json:"categoryConfidence"`
	CategoryBasis      []string          `json:"categoryBasis"`
	PinsAvailable      bool              `json:"pinsAvailable"`
}

// RawValueString returns the dereferenced RawValue or empty string if nil.
func (c Component) RawValueString() string {
	if c.RawValue == nil {
		return ""
	}
	return *c.RawValue
}

// Pin represents one component pin.
type Pin struct {
	Number                string            `json:"number"`
	Name                  string            `json:"name"`
	Net                   string            `json:"net"`
	PinClass              string            `json:"pinClass,omitempty"`
	DifferentialPairClass string            `json:"differentialPairClass,omitempty"`
	PinType               string            `json:"pinType,omitempty"`
	NoConnect             bool              `json:"noConnect"`
	Props                 map[string]string `json:"props,omitempty"`
}

// NetPinRef identifies a pin connected to a net.
type NetPinRef struct {
	UID        string `json:"uid"`
	Designator string `json:"designator"`
	Pin        string `json:"pin"`
	PinName    string `json:"pinName,omitempty"`
}

// Net represents a named or auto-generated electrical net.
type Net struct {
	Name               string      `json:"name"`
	PinCount           int         `json:"pinCount"`
	Pins               []NetPinRef `json:"pins"`
	IsAuto             bool        `json:"isAuto"`
	IsPower            bool        `json:"isPower"`
	IsGround           bool        `json:"isGround"`
	PowerKind          string      `json:"powerKind"`
	NetClassConfidence string      `json:"netClassConfidence"`
	NetClassBasis      []string    `json:"netClassBasis"`
}

// DrcItem represents a grouped EDA schematic DRC item (V4.1.99 shape).
type DrcItem struct {
	Type       string         `json:"type,omitempty"`
	Rule       string         `json:"rule,omitempty"`
	Primitives []DrcPrimitive `json:"primitives,omitempty"`
}

// DrcPrimitive is one primitive violation inside a DrcItem.
type DrcPrimitive struct {
	PrimitiveID string `json:"primitiveId,omitempty"`
	Sheet       string `json:"sheet,omitempty"`
	Name        string `json:"name,omitempty"`
}

// BBox is a schematic-space axis-aligned bounding box (0.01 inch, Y-up).
type BBox struct {
	MinX float64 `json:"minX"`
	MinY float64 `json:"minY"`
	MaxX float64 `json:"maxX"`
	MaxY float64 `json:"maxY"`
}

// ComponentGeometry stores page-local geometry for a placed component.
type ComponentGeometry struct {
	UID         string `json:"uid"`
	Designator  string `json:"designator,omitempty"`
	PrimitiveID string `json:"primitiveId,omitempty"`
	BBox        *BBox  `json:"bbox,omitempty"`
}

// PageGeometry stores geometry and SVG cache metadata for one schematic page.
type PageGeometry struct {
	PageUUID        string                       `json:"pageUuid,omitempty"`
	PageName        string                       `json:"pageName,omitempty"`
	PageFileKey     string                       `json:"pageFileKey,omitempty"`
	SchematicUUID   string                       `json:"schematicUuid,omitempty"`
	SchematicName   string                       `json:"schematicName,omitempty"`
	PageWidth       *float64                     `json:"pageWidth,omitempty"`
	PageHeight      *float64                     `json:"pageHeight,omitempty"`
	SVGViewBox      string                       `json:"svgViewBox,omitempty"`
	SVGPath         string                       `json:"svgPath,omitempty"`
	PNGPath         string                       `json:"pngPath,omitempty"`
	Components      map[string]ComponentGeometry `json:"components,omitempty"`
	DesignatorIndex map[string][]string          `json:"designatorIndex,omitempty"`
	DrcPrimitives   map[string]any               `json:"drcPrimitives,omitempty"`
}

// Geometry stores multi-page schematic geometry indexed by schematic-dimensioned pageFileKey.
type Geometry struct {
	CurrentPage      string                  `json:"currentPage,omitempty"`
	CurrentSchematic string                  `json:"currentSchematic,omitempty"`
	Pages            map[string]PageGeometry `json:"pages"`
}

// PageLabel formats "Schematic / Page" when both are present.
func PageLabel(schematicName, pageName string) string {
	s := strings.TrimSpace(schematicName)
	p := strings.TrimSpace(pageName)
	if s != "" && p != "" {
		return s + " / " + p
	}
	if p != "" {
		return p
	}
	return s
}

// Evidence anchors a finding to concrete netlist/DRC/BOM objects.
type Evidence struct {
	Kind        string   `json:"kind"`
	UID         string   `json:"uid,omitempty"`
	Designator  string   `json:"designator,omitempty"`
	Designators []string `json:"designators,omitempty"`
	Pin         string   `json:"pin,omitempty"`
	Name        string   `json:"name,omitempty"`
	Net         string   `json:"net,omitempty"`
	Pins        []string `json:"pins,omitempty"`
	Property    string   `json:"property,omitempty"`
	Value       any      `json:"value,omitempty"`
	Rule        string   `json:"rule,omitempty"`
	PrimitiveID string   `json:"primitiveId,omitempty"`
	Detail      string   `json:"detail,omitempty"`
}

// Location groups display and screenshot crop targets for a finding.
type Location struct {
	Pages       []string `json:"pages"`
	Designators []string `json:"designators"`
	UIDs        []string `json:"uids"`
	Nets        []string `json:"nets"`
}

// ScreenshotRef describes either a captured SVG crop or an explicit placeholder failure.
type ScreenshotRef struct {
	Status  string `json:"status"` // ok | failed | skipped
	Path    string `json:"path,omitempty"`
	DataURI string `json:"dataUri,omitempty"`
	Page    string `json:"page,omitempty"`
	Reason  string `json:"reason,omitempty"`
	Caption string `json:"caption,omitempty"`
}

// AIEnhancement records an AI finding merged onto an existing rule finding.
type AIEnhancement struct {
	ID          string     `json:"id"`
	PacketID    string     `json:"packetId,omitempty"`
	Severity    string     `json:"severity"`
	Confidence  string     `json:"confidence"`
	Title       string     `json:"title"`
	Observation string     `json:"observation,omitempty"`
	Impact      string     `json:"impact,omitempty"`
	Suggestion  string     `json:"suggestion,omitempty"`
	Evidence    []Evidence `json:"evidence,omitempty"`
}

// Finding represents a rule or AI review finding.
type Finding struct {
	ID                    string          `json:"id"`
	FindingKey            string          `json:"findingKey"`
	Source                string          `json:"source"` // rule | ai
	RuleID                string          `json:"ruleId,omitempty"`
	PacketID              string          `json:"packetId,omitempty"`
	MessageKey            string          `json:"messageKey,omitempty"`
	Params                map[string]any  `json:"params,omitempty"`
	Severity              string          `json:"severity"`   // P0 | P1 | P2 | P3
	Confidence            string          `json:"confidence"` // high | medium | low
	Category              string          `json:"category"`
	Title                 string          `json:"title,omitempty"`
	Observation           string          `json:"observation,omitempty"`
	Impact                string          `json:"impact,omitempty"`
	Suggestion            string          `json:"suggestion,omitempty"`
	Evidence              []Evidence      `json:"evidence"`
	Location              Location        `json:"location"`
	Heuristic             bool            `json:"heuristic,omitempty"`
	DrcRule               string          `json:"drcRule,omitempty"`
	EnhancesRuleFindingID string          `json:"enhancesRuleFindingId,omitempty"`
	AIEnhancements        []AIEnhancement `json:"aiEnhancements,omitempty"`
	Screenshot            *ScreenshotRef  `json:"screenshot,omitempty"`

	// Internal fields stripped during JSON serialization.
	subjects   []string
	suppressed bool
}

// OpenQuestion records an item needing datasheet or design-intent confirmation.
type OpenQuestion struct {
	Question string   `json:"question"`
	Related  []string `json:"related,omitempty"`
	Why      string   `json:"why,omitempty"`
	Source   string   `json:"source,omitempty"`
}

// SkippedRule documents why a deterministic rule was not evaluated.
type SkippedRule struct {
	RuleID string   `json:"ruleId"`
	Reason string   `json:"reason"`
	UIDs   []string `json:"uids"`
}

// IgnoredRule records explicit user/project suppressions so nothing disappears silently.
type IgnoredRule struct {
	RuleID      string   `json:"ruleId"`
	Count       int      `json:"count"`
	Reason      string   `json:"reason,omitempty"`
	Designators []string `json:"designators,omitempty"`
	Nets        []string `json:"nets,omitempty"`
}

// RejectedAIFinding records an AI finding rejected by merge evidence verification.
type RejectedAIFinding struct {
	ID       string `json:"id,omitempty"`
	PacketID string `json:"packetId,omitempty"`
	File     string `json:"file,omitempty"`
	Title    string `json:"title,omitempty"`
	Reason   string `json:"reason"`
}

// Coverage summarizes what was evaluated, skipped, ignored, rejected, or truncated.
type Coverage struct {
	SkippedRules       []SkippedRule       `json:"skippedRules"`
	IgnoredRules       []IgnoredRule       `json:"ignoredRules,omitempty"`
	SuppressedFindings int                 `json:"suppressedFindings"`
	OmittedFindings    int                 `json:"omittedFindings,omitempty"`
	OmittedDetail      string              `json:"omittedDetail,omitempty"`
	RulesEvaluated     []string            `json:"rulesEvaluated"`
	Capabilities       *InputCapabilities  `json:"capabilities,omitempty"`
	PacketsTotal       int                 `json:"packetsTotal,omitempty"`
	PacketsReviewed    int                 `json:"packetsReviewed,omitempty"`
	PacketsPending     []string            `json:"packetsPending,omitempty"`
	AIRejected         []RejectedAIFinding `json:"aiRejected,omitempty"`
	ScreenshotsOK      int                 `json:"screenshotsOk,omitempty"`
	ScreenshotsFailed  int                 `json:"screenshotsFailed,omitempty"`
	Partial            bool                `json:"partial,omitempty"`
	PartialReasons     []string            `json:"partialReasons,omitempty"`
}

// LintResult is the output of deterministic rule checking.
type LintResult struct {
	SchemaVersion string         `json:"schemaVersion"`
	Mode          string         `json:"mode"`
	Findings      []Finding      `json:"findings"`
	OpenQuestions []OpenQuestion `json:"openQuestions"`
	Coverage      Coverage       `json:"coverage"`
	Warnings      []string       `json:"warnings,omitempty"`
}

// ComputeFindingKey computes a stable cross-stage identity matching upstream SHA-1[:12].
func ComputeFindingKey(f Finding) string {
	refSet := map[string]struct{}{}
	for _, e := range f.Evidence {
		if e.UID != "" {
			refSet[e.UID] = struct{}{}
		}
		if e.Designator != "" {
			refSet[e.Designator] = struct{}{}
		}
		if e.Kind == "pin" && e.UID != "" && e.Pin != "" {
			refSet[e.UID+":"+e.Pin] = struct{}{}
		}
		if e.Kind == "net" && e.Net != "" {
			refSet[e.Net] = struct{}{}
		}
		if e.Kind == "drc" && e.Name != "" {
			refSet[e.Name] = struct{}{}
		}
	}
	keys := make([]string, 0, len(refSet))
	for k := range refSet {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if f.RuleID != "" {
		return f.RuleID + ":" + stableHashJSON(keys)
	}
	src := f.PacketID
	if src == "" {
		src = f.Source
	}
	if src == "" {
		src = "ai"
	}
	subject := f.Title
	payload := struct {
		Subject  string   `json:"subject"`
		Evidence []string `json:"evidence"`
	}{Subject: subject, Evidence: keys}
	return src + ":" + stableHashJSON(payload)
}

func stableHashJSON(v any) string {
	b, _ := json.Marshal(v)
	sum := sha1.Sum(b)
	return hex.EncodeToString(sum[:])[:12]
}

// SeverityRank returns sort priority for P0..P3 (lower is more severe).
func SeverityRank(sev string) int {
	switch strings.ToUpper(sev) {
	case "P0":
		return 0
	case "P1":
		return 1
	case "P2":
		return 2
	case "P3":
		return 3
	default:
		return 9
	}
}

// ConfidenceRank returns sort priority for high/medium/low.
func ConfidenceRank(c string) int {
	switch strings.ToLower(c) {
	case "high":
		return 0
	case "medium":
		return 1
	case "low":
		return 2
	default:
		return 3
	}
}

// CountBySeverity returns P0/P1/P2/P3 counts.
func CountBySeverity(findings []Finding) map[string]int {
	out := map[string]int{"P0": 0, "P1": 0, "P2": 0, "P3": 0}
	for _, f := range findings {
		out[strings.ToUpper(f.Severity)]++
	}
	return out
}

// FormatParam formats a parameter value for message templates.
func FormatParam(v any) string {
	if v == nil {
		return ""
	}
	return fmt.Sprint(v)
}
