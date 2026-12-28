package schreview

import (
	"bytes"
	"embed"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"html/template"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

//go:embed templates/report.css templates/report.js
var reportAssetsFS embed.FS

// ReportOptions configures offline single-file HTML and report.json generation.
type ReportOptions struct {
	OutDir        string
	Lang          string
	SelfContained bool
	ModelName     string
	TokensIn      int
	TokensOut     int
}

// ReportTokenUsage tracks exact or estimated review token usage.
type ReportTokenUsage struct {
	Input  int `json:"input"`
	Output int `json:"output"`
	Total  int `json:"total"`
}

// ReportMeta summarizes session metadata rendered in the report header.
type ReportMeta struct {
	Model           string            `json:"model"`
	GeneratedAt     string            `json:"generatedAt"`
	Tokens          *ReportTokenUsage `json:"tokens,omitempty"`
	TokensEstimated bool              `json:"tokensEstimated"`
}

// ReportJSON is persisted to <outDir>/report.json.
type ReportJSON struct {
	SchemaVersion string         `json:"schemaVersion"`
	Mode          string         `json:"mode"`
	Lang          string         `json:"lang"`
	Source        SourceMeta     `json:"source"`
	Stats         ModelStats     `json:"stats"`
	Findings      []Finding      `json:"findings"`
	OpenQuestions []OpenQuestion `json:"openQuestions"`
	Coverage      Coverage       `json:"coverage"`
	Review        ReportMeta     `json:"review"`
	Screenshots   CaptureSummary `json:"screenshots"`
}

type htmlEvidenceRow struct {
	Target string
	Type   string
	Detail string
}

type htmlEnhancement struct {
	Observation string
	Impact      string
	Suggestion  string
}

type htmlFinding struct {
	ID            string
	FindingKey    string
	Severity      string
	SevLower      string
	SevLabel      string
	RuleID        string
	Category      string
	CategoryLabel string
	Source        string
	SourceLabel   string
	Confidence    string
	Title         string
	Observation   string
	Impact        string
	Suggestion    string
	Compact       bool
	Search        string
	FirstPage     string
	Pages         []string
	Designators   []string
	Nets          []string
	EvidenceRows  []htmlEvidenceRow
	Enhancements  []htmlEnhancement
	HasShot       bool
	ShotSrc       template.URL
	ShotCaption   string
	ShotMissing   string
}

type htmlGroup struct {
	Key   string
	Cls   string
	Title string
	Hint  string
	Items []htmlFinding
}

type htmlMatrixRow struct {
	Type   string
	Key    string
	Label  string
	P0     int
	P1     int
	P2     int
	P3     int
	Total  int
}

type htmlQuestion struct {
	Num      int
	Question string
	Why      string
	Related  []string
}

type htmlReportData struct {
	LangCode      string
	BodyClass     string
	Title         string
	BrandSub      string
	RunID         string
	Total         int
	P0, P1, P2, P3 int
	OpenCount     int
	VerdictCls    string
	VerdictIcon   string
	VerdictText   string
	ModeLabel     string
	DateLabel     string
	ModelName     string
	TokensText    string
	HasProject    bool
	Project       string
	HasSchematic  bool
	Schematic     string
	HasPartial    bool
	PartialReason string
	Warnings      []string
	Categories    []struct{ Key, Label string }
	Pages         []string
	CatMatrix     []htmlMatrixRow
	PageMatrix    []htmlMatrixRow
	Groups        []htmlGroup
	Questions     []htmlQuestion
	SkippedRules  []SkippedRule
	IgnoredRules  []IgnoredRule
	AIRejected    []RejectedAIFinding
	Suppressed    int
	Omitted       int
	OmittedDetail string
	EmbeddedJSON  string
	CSS           template.CSS
	JS            template.JS
	// Localized static labels
	LOverview, LFindings, LQuestions, LCoverage, LAppendix, LDisclaimer string
	LAll, LCategory, LPage, LStatus, LOnlyShots, LExpandAll, LCollapseAll, LClear string
	LPending, LConfirmed, LWaived, LExport, LSearch, LEmpty, LEmptyHint string
	LFilterEmpty, LFilterEmptyHint, LStorageFail, LModel, LTokens, LMode, LDate string
	LEvTarget, LEvType, LEvDetail, LEvidence, LObs, LImp, LSug, LReviewLabel, LNotePlaceholder, LCopyLink string
	LSkipped, LIgnored, LSuppressed, LOmitted, LRejected, LClose, LFooter string
}

var reportHTMLTemplate = template.Must(template.New("report").Parse(`<!DOCTYPE html>
<html lang="{{.LangCode}}">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>{{.Title}} · {{.RunID}}</title>
<style>{{.CSS}}</style>
</head>
<body class="{{.BodyClass}}">
<header class="topbar">
  <div class="topbar-inner">
    <div class="brand">
      <span class="brand-mark" aria-hidden="true"><svg viewBox="0 0 20 20" width="16" height="16"><path d="M4 10.5l4 4 8-9" fill="none" stroke="currentColor" stroke-width="2.4" stroke-linecap="round" stroke-linejoin="round"/></svg></span>
      <div class="brand-text"><div class="brand-title">{{.Title}}</div><div class="brand-sub">{{.BrandSub}}</div></div>
    </div>
    <div class="sev-pills" role="group">
      <button class="sev-pill" type="button" data-severity="all" aria-pressed="true">{{.LAll}} <b>{{.Total}}</b></button>
      <button class="sev-pill p0" type="button" data-severity="P0" aria-pressed="false"><i></i>P0 <b>{{.P0}}</b></button>
      <button class="sev-pill p1" type="button" data-severity="P1" aria-pressed="false"><i></i>P1 <b>{{.P1}}</b></button>
      <button class="sev-pill p2" type="button" data-severity="P2" aria-pressed="false"><i></i>P2 <b>{{.P2}}</b></button>
      <button class="sev-pill p3" type="button" data-severity="P3" aria-pressed="false"><i></i>P3 <b>{{.P3}}</b></button>
    </div>
    <div class="topbar-tools">
      <label class="search"><input id="search" type="search" placeholder="{{.LSearch}}" aria-label="{{.LSearch}}"></label>
      <span class="progress" title="{{.LReviewLabel}}"><span id="progress-text">0 / {{.Total}}</span><span class="progress-bar"><b id="progress-fill"></b></span></span>
      <button id="export-minutes" class="btn btn-primary" type="button">{{.LExport}}</button>
    </div>
  </div>
</header>
<main class="container">
  <section class="hero" id="overview">
    <div class="card hero-main">
      <p class="eyebrow">{{.LOverview}}</p>
      <h1 class="verdict {{.VerdictCls}}"><span class="verdict-icon" aria-hidden="true">{{.VerdictIcon}}</span><span>{{.VerdictText}}</span></h1>
      <dl class="meta">
        {{if .HasProject}}<div><dt>Project</dt><dd>{{.Project}}</dd></div>{{end}}
        {{if .HasSchematic}}<div><dt>Schematic</dt><dd>{{.Schematic}}</dd></div>{{end}}
        <div><dt>{{.LMode}}</dt><dd>{{.ModeLabel}}</dd></div>
        <div><dt>{{.LDate}}</dt><dd>{{.DateLabel}}</dd></div>
        {{if .ModelName}}<div><dt>{{.LModel}}</dt><dd>{{.ModelName}}</dd></div>{{end}}
        <div><dt>{{.LTokens}}</dt><dd>{{.TokensText}}</dd></div>
      </dl>
      <nav class="jumps"><a href="#findings">{{.LFindings}}</a><a href="#questions">{{.LQuestions}}</a><a href="#coverage">{{.LCoverage}}</a><a href="#appendix">{{.LAppendix}}</a></nav>
      <p class="disclaimer">⚠ {{.LDisclaimer}}</p>
      {{if .HasPartial}}<div class="banner"><strong>!</strong><span>{{.PartialReason}}</span></div>{{end}}
      {{range .Warnings}}<div class="banner"><strong>i</strong><span>{{.}}</span></div>{{end}}
    </div>
    <aside class="card hero-side" id="coverage">
      <h2>{{.LCoverage}}</h2>
      <dl class="cov-list">
        <dt>{{.LFindings}}</dt><dd>{{.Total}}</dd>
        <dt>{{.LQuestions}}</dt><dd>{{.OpenCount}}</dd>
        <dt>{{.LSuppressed}}</dt><dd>{{.Suppressed}}</dd>
        <dt>{{.LOmitted}}</dt><dd>{{.Omitted}}{{if .OmittedDetail}}<small>{{.OmittedDetail}}</small>{{end}}</dd>
        <dt>{{.LSkipped}}</dt><dd>{{len .SkippedRules}}</dd>
        <dt>{{.LIgnored}}</dt><dd>{{len .IgnoredRules}}</dd>
        <dt>{{.LRejected}}</dt><dd>{{len .AIRejected}}</dd>
      </dl>
    </aside>
  </section>

  {{if or .CatMatrix .PageMatrix}}
  <section class="dash" id="matrix">
    {{if .CatMatrix}}
    <div class="card"><div class="dash-head"><h2>{{.LCategory}}</h2></div>
      <table class="matrix"><thead><tr><th>{{.LCategory}}</th><th class="p0">P0</th><th class="p1">P1</th><th class="p2">P2</th><th class="p3">P3</th><th>Total</th></tr></thead><tbody>
      {{range .CatMatrix}}<tr data-filter-type="category" data-filter-value="{{.Key}}" tabindex="0" aria-selected="false"><td>{{.Label}}</td><td class="p0">{{.P0}}</td><td class="p1">{{.P1}}</td><td class="p2">{{.P2}}</td><td class="p3">{{.P3}}</td><td class="total">{{.Total}}</td></tr>{{end}}
      </tbody></table>
    </div>
    {{end}}
    {{if .PageMatrix}}
    <div class="card"><div class="dash-head"><h2>{{.LPage}}</h2></div>
      <table class="matrix"><thead><tr><th>{{.LPage}}</th><th class="p0">P0</th><th class="p1">P1</th><th class="p2">P2</th><th class="p3">P3</th><th>Total</th></tr></thead><tbody>
      {{range .PageMatrix}}<tr data-filter-type="page" data-filter-value="{{.Key}}" tabindex="0" aria-selected="false"><td>{{.Label}}</td><td class="p0">{{.P0}}</td><td class="p1">{{.P1}}</td><td class="p2">{{.P2}}</td><td class="p3">{{.P3}}</td><td class="total">{{.Total}}</td></tr>{{end}}
      </tbody></table>
    </div>
    {{end}}
  </section>
  {{end}}

  <section id="findings">
    <div class="section-head">
      <h2>{{.LFindings}}</h2>
      <div class="filters">
        <select id="filter-category" class="select" aria-label="{{.LCategory}}"><option value="all">{{.LCategory}}</option>{{range .Categories}}<option value="{{.Key}}">{{.Label}}</option>{{end}}</select>
        <select id="filter-page" class="select" aria-label="{{.LPage}}"><option value="all">{{.LPage}}</option>{{range .Pages}}<option value="{{.}}">{{.}}</option>{{end}}</select>
        <select id="filter-status" class="select" aria-label="{{.LStatus}}"><option value="all">{{.LStatus}}</option><option value="pending">{{.LPending}}</option><option value="confirmed">{{.LConfirmed}}</option><option value="waived">{{.LWaived}}</option></select>
        <button id="only-shots" class="toggle-chip" type="button" aria-pressed="false">{{.LOnlyShots}}</button>
        <button id="toggle-all" class="btn btn-sm" type="button" data-state="collapsed">{{.LExpandAll}}</button>
        <button id="clear-filters" class="btn btn-sm" type="button">{{.LClear}}</button>
        <span class="visible-count"><b id="visible-count">{{.Total}}</b> / {{.Total}}</span>
      </div>
    </div>
    <div id="storage-hint" class="banner" hidden><strong>!</strong><span>{{.LStorageFail}}</span></div>
    {{if .Groups}}
      {{range .Groups}}
      <div class="group {{.Cls}}" data-group="{{.Key}}">
        <div class="group-head"><span class="group-title">{{.Title}}</span><span class="group-count">{{len .Items}}</span><span class="group-hint">{{.Hint}}</span></div>
        {{range .Items}}
        <article class="finding sev-{{.SevLower}}{{if .Compact}} compact{{end}}" id="{{.ID}}" data-id="{{.ID}}" data-finding-key="{{.FindingKey}}" data-severity="{{.Severity}}" data-category="{{.Category}}" data-page="{{.FirstPage}}" data-shot="{{if .HasShot}}1{{else}}0{{end}}" data-search="{{.Search}}">
          <header class="finding-head">
            <button class="finding-toggle" type="button" aria-expanded="{{if .Compact}}false{{else}}true{{end}}"><svg viewBox="0 0 16 16" aria-hidden="true"><path d="M6 3l5 5-5 5" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"/></svg></button>
            <span class="sev-badge">{{.Severity}} <em>{{.SevLabel}}</em></span>
            <h3 class="finding-title">{{.Title}}</h3>
            <span class="finding-chips">
              {{if .RuleID}}<span class="chip rule">{{.RuleID}}</span>{{end}}
              <span class="chip">{{.CategoryLabel}}</span>
              <span class="chip{{if eq .Source "ai"}} ai{{end}}">{{.SourceLabel}}</span>
              {{if .Confidence}}<span class="chip">{{.Confidence}}</span>{{end}}
            </span>
            <span class="status-pill" data-status="pending">{{$.LPending}}</span>
            <span class="finding-id">{{.ID}}</span>
          </header>
          {{if and .Compact .Observation}}<p class="finding-summary">{{.Observation}}</p>{{end}}
          <div class="finding-body{{if .HasShot}} has-media{{end}}">
            <div class="finding-main">
              {{if or .Observation .Impact .Suggestion}}
              <dl class="fields">
                {{if .Observation}}<div class="field f-obs"><dt>{{$.LObs}}</dt><dd>{{.Observation}}</dd></div>{{end}}
                {{if .Impact}}<div class="field f-imp"><dt>{{$.LImp}}</dt><dd>{{.Impact}}</dd></div>{{end}}
                {{if .Suggestion}}<div class="field f-sug"><dt>{{$.LSug}}</dt><dd>{{.Suggestion}}</dd></div>{{end}}
              </dl>
              {{end}}
              {{range .Enhancements}}
              <div class="ai-note"><span class="ai-label">AI</span>{{if .Observation}}<p>{{.Observation}}</p>{{end}}{{if .Impact}}<p>{{.Impact}}</p>{{end}}{{if .Suggestion}}<p>{{.Suggestion}}</p>{{end}}</div>
              {{end}}
              {{if .EvidenceRows}}
              <div class="evidence-block"><h4>{{$.LEvidence}}</h4>
                <table class="evidence"><thead><tr><th>{{$.LEvTarget}}</th><th>{{$.LEvType}}</th><th>{{$.LEvDetail}}</th></tr></thead><tbody>
                {{range .EvidenceRows}}<tr><td class="mono">{{.Target}}</td><td class="type">{{.Type}}</td><td class="mono">{{.Detail}}</td></tr>{{end}}
                </tbody></table>
              </div>
              {{end}}
              {{if .ShotMissing}}<p class="shot-missing">{{.ShotMissing}}</p>{{end}}
            </div>
            {{if .HasShot}}<div class="finding-media"><figure class="shot"><img src="{{.ShotSrc}}" alt="{{.Title}}" loading="lazy">{{if .ShotCaption}}<figcaption>{{.ShotCaption}}</figcaption>{{end}}</figure></div>{{end}}
          </div>
          <footer class="finding-foot">
            <span class="review-label">{{$.LReviewLabel}}</span>
            <span class="segmented" role="group">
              <button class="review-state-btn" data-status="pending" aria-pressed="true">{{$.LPending}}</button>
              <button class="review-state-btn" data-status="confirmed" aria-pressed="false">{{$.LConfirmed}}</button>
              <button class="review-state-btn" data-status="waived" aria-pressed="false">{{$.LWaived}}</button>
            </span>
            <input class="review-note" type="text" placeholder="{{$.LNotePlaceholder}}">
            <button class="btn btn-sm copy-link" type="button">{{$.LCopyLink}}</button>
          </footer>
        </article>
        {{end}}
      </div>
      {{end}}
    {{else}}
      <div class="empty-state"><strong>{{.LEmpty}}</strong>{{.LEmptyHint}}</div>
    {{end}}
    <div id="filter-empty" class="empty-state" hidden><strong>{{.LFilterEmpty}}</strong>{{.LFilterEmptyHint}}</div>
  </section>

  {{if .Questions}}
  <section class="section" id="questions">
    <h2>{{.LQuestions}}</h2>
    <ol class="q-list">
      {{range .Questions}}<li class="card q-item"><span class="q-num">{{.Num}}</span><div><p class="q-text">{{.Question}}</p>{{if .Why}}<p class="q-why">{{.Why}}</p>{{end}}{{if .Related}}<div class="q-related">{{range .Related}}<span class="chip mono">{{.}}</span>{{end}}</div>{{end}}</div></li>{{end}}
    </ol>
  </section>
  {{end}}

  <section class="section" id="appendix">
    <h2>{{.LAppendix}}</h2>
    <details class="card details-card"><summary>{{.LSkipped}} ({{len .SkippedRules}})</summary>
      <div class="details-body">{{if .SkippedRules}}<table class="kv-table"><thead><tr><th>Rule</th><th>Reason</th></tr></thead><tbody>{{range .SkippedRules}}<tr><td class="mono">{{.RuleID}}</td><td>{{.Reason}}</td></tr>{{end}}</tbody></table>{{else}}<p class="muted">—</p>{{end}}</div>
    </details>
    <details class="card details-card"><summary>{{.LIgnored}} ({{len .IgnoredRules}})</summary>
      <div class="details-body">{{if .IgnoredRules}}<table class="kv-table"><thead><tr><th>Rule</th><th>Count</th><th>Reason</th></tr></thead><tbody>{{range .IgnoredRules}}<tr><td class="mono">{{.RuleID}}</td><td>{{.Count}}</td><td>{{.Reason}}</td></tr>{{end}}</tbody></table>{{else}}<p class="muted">—</p>{{end}}</div>
    </details>
    {{if .AIRejected}}
    <details class="card details-card"><summary>{{.LRejected}} ({{len .AIRejected}})</summary>
      <div class="details-body"><table class="kv-table"><thead><tr><th>ID</th><th>File</th><th>Reason</th></tr></thead><tbody>{{range .AIRejected}}<tr><td class="mono">{{.ID}}</td><td class="mono">{{.File}}</td><td>{{.Reason}}</td></tr>{{end}}</tbody></table></div>
    </details>
    {{end}}
  </section>
  <footer class="report-footer">{{.LFooter}}</footer>
</main>
<div id="lightbox" class="lightbox" hidden><button class="lightbox-close" type="button" aria-label="{{.LClose}}">×</button><img id="lightbox-img" alt=""></div>
<div id="toast" class="toast"></div>
<script>window.__REPORT__ = JSON.parse({{.EmbeddedJSON}});</script>
<script>{{.JS}}</script>
</body>
</html>
`))

// RenderReport writes report.html (zero external CDN, auto-escaped) and report.json into opts.OutDir.
func RenderReport(model *Model, merged MergeResult, shots CaptureSummary, opts ReportOptions) (string, ReportJSON, error) {
	lang := strings.ToLower(strings.TrimSpace(opts.Lang))
	if lang != "en" {
		lang = "zh"
	}
	cssBytes, err := reportAssetsFS.ReadFile("templates/report.css")
	if err != nil {
		return "", ReportJSON{}, err
	}
	jsBytes, err := reportAssetsFS.ReadFile("templates/report.js")
	if err != nil {
		return "", ReportJSON{}, err
	}

	nowStr := time.Now().UTC().Format(time.RFC3339)
	var tok *ReportTokenUsage
	tokEst := false
	if opts.TokensIn > 0 || opts.TokensOut > 0 {
		tok = &ReportTokenUsage{Input: opts.TokensIn, Output: opts.TokensOut, Total: opts.TokensIn + opts.TokensOut}
	} else if est := estimateTokensFromOutDir(opts.OutDir); est != nil {
		tok = est
		tokEst = true
	}
	modelName := strings.TrimSpace(opts.ModelName)
	if modelName == "" {
		modelName = "deterministic"
	}
	meta := ReportMeta{
		Model:           modelName,
		GeneratedAt:     nowStr,
		Tokens:          tok,
		TokensEstimated: tokEst,
	}

	counts := CountBySeverity(merged.Findings)
	total := len(merged.Findings)
	vCls, vIcon, vKey, vCount := "ok", "✓", "report.verdict.clean", 0
	switch {
	case counts["P0"] > 0:
		vCls, vIcon, vKey, vCount = "p0", "!", "report.verdict.blocker", counts["P0"]
	case counts["P1"] > 0:
		vCls, vIcon, vKey, vCount = "p1", "!", "report.verdict.major", counts["P1"]
	case counts["P2"] > 0:
		vCls, vIcon, vKey, vCount = "p2", "i", "report.verdict.minor", counts["P2"]
	case counts["P3"] > 0:
		vCls, vIcon, vKey, vCount = "p3", "i", "report.verdict.info", counts["P3"]
	}
	verdictText := strings.ReplaceAll(Translate(lang, vKey, nil), "{count}", fmt.Sprintf("%d", vCount))

	tokensText := Translate(lang, "report.meta.unknown", nil)
	if tok != nil {
		tokensText = fmt.Sprintf("%s %d · %s %d · %s %d",
			Translate(lang, "report.tokens.input", nil), tok.Input,
			Translate(lang, "report.tokens.output", nil), tok.Output,
			Translate(lang, "report.tokens.total", nil), tok.Total)
		if tokEst {
			tokensText += " (" + Translate(lang, "report.tokens.estimated", nil) + ")"
		}
	}

	catSet := map[string]bool{}
	pageSet := map[string]bool{}
	var critItems, minorItems, infoItems []htmlFinding
	type embeddedItem struct {
		ID         string `json:"id"`
		FindingKey string `json:"findingKey"`
		Severity   string `json:"severity"`
		Category   string `json:"category"`
		Title      string `json:"title"`
	}
	embItems := make([]embeddedItem, 0, total)
	for _, f := range merged.Findings {
		cp := f
		if cp.Source == "rule" {
			MaterializeFinding(&cp, lang)
		}
		if cp.Category != "" {
			catSet[cp.Category] = true
		}
		firstPage := ""
		if len(cp.Location.Pages) > 0 {
			firstPage = cp.Location.Pages[0]
			for _, p := range cp.Location.Pages {
				pageSet[p] = true
			}
		}
		shotSrc := template.URL("")
		shotCap := ""
		shotMissing := ""
		hasShot := false
		if cp.Screenshot != nil {
			if cp.Screenshot.Status == "ok" && cp.Screenshot.Path != "" {
				hasShot = true
				// Only our own relative crop path or locally base64-encoded SVG bytes are allowed.
				rel := filepath.ToSlash(filepath.Clean(cp.Screenshot.Path))
				if strings.HasPrefix(rel, "screenshots/") && !strings.Contains(rel, "..") {
					shotSrc = template.URL(rel)
				}
				shotCap = cp.Screenshot.Caption
				if opts.SelfContained {
					if sb, rErr := os.ReadFile(filepath.Join(opts.OutDir, cp.Screenshot.Path)); rErr == nil {
						shotSrc = template.URL("data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString(sb))
					}
				}
			} else if cp.Screenshot.Reason != "" {
				shotMissing = cp.Screenshot.Reason
			}
		}
		var evRows []htmlEvidenceRow
		for _, e := range cp.Evidence {
			switch e.Kind {
			case "net":
				evRows = append(evRows, htmlEvidenceRow{Target: e.Net, Type: "net", Detail: strings.Join(e.Pins, ", ")})
			case "pin":
				evRows = append(evRows, htmlEvidenceRow{Target: fmt.Sprintf("%s.%s", firstNonEmpty(e.Designator, e.UID), e.Pin), Type: "pin", Detail: strings.TrimSpace(e.Name + " " + e.Net)})
			case "component":
				det := ""
				if e.Property != "" {
					det = fmt.Sprintf("%s=%s", e.Property, FormatParam(e.Value))
				}
				evRows = append(evRows, htmlEvidenceRow{Target: firstNonEmpty(e.Designator, e.UID), Type: "component", Detail: det})
			case "drc":
				evRows = append(evRows, htmlEvidenceRow{Target: firstNonEmpty(e.Name, "—"), Type: "drc", Detail: strings.TrimSpace(e.Rule + " " + e.PrimitiveID)})
			case "bom":
				evRows = append(evRows, htmlEvidenceRow{Target: strings.Join(e.Designators, ", "), Type: "bom", Detail: e.Detail})
			}
		}
		var enList []htmlEnhancement
		for _, en := range cp.AIEnhancements {
			enList = append(enList, htmlEnhancement{Observation: en.Observation, Impact: en.Impact, Suggestion: en.Suggestion})
		}
		searchParts := append([]string{cp.Title, cp.RuleID, cp.Category}, cp.Location.Designators...)
		searchParts = append(searchParts, cp.Location.Nets...)
		searchParts = append(searchParts, cp.Location.Pages...)
		hf := htmlFinding{
			ID:            cp.ID,
			FindingKey:    cp.FindingKey,
			Severity:      cp.Severity,
			SevLower:      strings.ToLower(cp.Severity),
			SevLabel:      Translate(lang, "report.severity."+strings.ToLower(cp.Severity), nil),
			RuleID:        cp.RuleID,
			Category:      cp.Category,
			CategoryLabel: Translate(lang, "report.category."+cp.Category, nil),
			Source:        cp.Source,
			SourceLabel:   Translate(lang, "report.source."+firstNonEmpty(cp.Source, "rule"), nil),
			Confidence:    cp.Confidence,
			Title:         cp.Title,
			Observation:   cp.Observation,
			Impact:        cp.Impact,
			Suggestion:    cp.Suggestion,
			Compact:       cp.Severity == "P2" || cp.Severity == "P3",
			Search:        strings.ToLower(strings.Join(searchParts, " ")),
			FirstPage:     firstPage,
			Pages:         cp.Location.Pages,
			Designators:   cp.Location.Designators,
			Nets:          cp.Location.Nets,
			EvidenceRows:  evRows,
			Enhancements:  enList,
			HasShot:       hasShot,
			ShotSrc:       shotSrc,
			ShotCaption:   shotCap,
			ShotMissing:   shotMissing,
		}
		embItems = append(embItems, embeddedItem{ID: cp.ID, FindingKey: cp.FindingKey, Severity: cp.Severity, Category: cp.Category, Title: cp.Title})
		switch cp.Severity {
		case "P0", "P1":
			critItems = append(critItems, hf)
		case "P2":
			minorItems = append(minorItems, hf)
		default:
			infoItems = append(infoItems, hf)
		}
	}

	var groups []htmlGroup
	if len(critItems) > 0 {
		groups = append(groups, htmlGroup{Key: "critical", Cls: "g-critical", Title: Translate(lang, "report.group.critical", nil), Hint: Translate(lang, "report.group.critical.hint", nil), Items: critItems})
	}
	if len(minorItems) > 0 {
		groups = append(groups, htmlGroup{Key: "minor", Cls: "g-minor", Title: Translate(lang, "report.group.minor", nil), Hint: Translate(lang, "report.group.minor.hint", nil), Items: minorItems})
	}
	if len(infoItems) > 0 {
		groups = append(groups, htmlGroup{Key: "info", Cls: "g-info", Title: Translate(lang, "report.group.info", nil), Hint: Translate(lang, "report.group.info.hint", nil), Items: infoItems})
	}

	catKeys := sortedKeys(catSet)
	var catOpts []struct{ Key, Label string }
	for _, k := range catKeys {
		catOpts = append(catOpts, struct{ Key, Label string }{Key: k, Label: Translate(lang, "report.category."+k, nil)})
	}
	pageKeys := sortedKeys(pageSet)

	runID := filepath.Base(opts.OutDir)
	embPayload := map[string]any{
		"runId":    runID,
		"lang":     lang,
		"findings": embItems,
		"i18n": map[string]string{
			"storageFailed":   Translate(lang, "report.review.localStorageFailed", nil),
			"statusPending":   Translate(lang, "report.review.status.pending", nil),
			"statusConfirmed": Translate(lang, "report.review.status.confirmed", nil),
			"statusWaived":    Translate(lang, "report.review.status.waived", nil),
			"progress":        Translate(lang, "report.review.progress", nil),
			"expandAll":       Translate(lang, "report.expandAll", nil),
			"collapseAll":     Translate(lang, "report.collapseAll", nil),
		},
	}
	embJSONBytes, _ := json.Marshal(embPayload)
	embJSONLiteral, _ := json.Marshal(string(embJSONBytes))

	qs := make([]htmlQuestion, 0, len(merged.OpenQuestions))
	for i, q := range merged.OpenQuestions {
		qs = append(qs, htmlQuestion{Num: i + 1, Question: q.Question, Why: q.Why, Related: q.Related})
	}

	langCode := "zh-CN"
	bodyCls := "lang-zh"
	if lang == "en" {
		langCode = "en"
		bodyCls = "lang-en"
	}
	data := htmlReportData{
		LangCode:         langCode,
		BodyClass:        bodyCls,
		Title:            Translate(lang, "report.title", nil),
		BrandSub:         firstNonEmpty(model.Source.Project, model.Source.Schematic, runID),
		RunID:            runID,
		Total:            total,
		P0:               counts["P0"],
		P1:               counts["P1"],
		P2:               counts["P2"],
		P3:               counts["P3"],
		OpenCount:        len(qs),
		VerdictCls:       vCls,
		VerdictIcon:      vIcon,
		VerdictText:      verdictText,
		ModeLabel:        Translate(lang, "report.mode."+merged.Mode, nil),
		DateLabel:        nowStr,
		ModelName:        modelName,
		TokensText:       tokensText,
		HasProject:       model.Source.Project != "",
		Project:          model.Source.Project,
		HasSchematic:     model.Source.Schematic != "",
		Schematic:        model.Source.Schematic,
		HasPartial:       merged.Coverage.Partial,
		PartialReason:    strings.Join(merged.Coverage.PartialReasons, "; "),
		Warnings:         merged.Warnings,
		Categories:       catOpts,
		Pages:            pageKeys,
		CatMatrix:        buildMatrix(merged.Findings, "category", lang),
		PageMatrix:       buildMatrix(merged.Findings, "page", lang),
		Groups:           groups,
		Questions:        qs,
		SkippedRules:     merged.Coverage.SkippedRules,
		IgnoredRules:     merged.Coverage.IgnoredRules,
		AIRejected:       merged.Coverage.AIRejected,
		Suppressed:       merged.Coverage.SuppressedFindings,
		Omitted:          merged.Coverage.OmittedFindings,
		OmittedDetail:    merged.Coverage.OmittedDetail,
		EmbeddedJSON:     string(embJSONLiteral),
		CSS:              template.CSS(cssBytes),
		JS:               template.JS(jsBytes),
		LOverview:        Translate(lang, "report.overview", nil),
		LFindings:        Translate(lang, "report.findings", nil),
		LQuestions:       Translate(lang, "report.questions", nil),
		LCoverage:        Translate(lang, "report.coverage", nil),
		LAppendix:        Translate(lang, "report.appendix", nil),
		LDisclaimer:      Translate(lang, "report.disclaimer", nil),
		LAll:             Translate(lang, "report.filters.all", nil),
		LCategory:        Translate(lang, "report.filters.category", nil),
		LPage:            Translate(lang, "report.filters.page", nil),
		LStatus:          Translate(lang, "report.filters.status", nil),
		LOnlyShots:       Translate(lang, "report.filters.onlyShots", nil),
		LExpandAll:       Translate(lang, "report.expandAll", nil),
		LCollapseAll:     Translate(lang, "report.collapseAll", nil),
		LClear:           Translate(lang, "report.filters.clear", nil),
		LPending:         Translate(lang, "report.review.status.pending", nil),
		LConfirmed:       Translate(lang, "report.review.status.confirmed", nil),
		LWaived:          Translate(lang, "report.review.status.waived", nil),
		LExport:          Translate(lang, "report.review.export", nil),
		LSearch:          Translate(lang, "report.search.placeholder", nil),
		LEmpty:           Translate(lang, "report.empty", nil),
		LEmptyHint:       Translate(lang, "report.empty.hint", nil),
		LFilterEmpty:     Translate(lang, "report.filterEmpty", nil),
		LFilterEmptyHint: Translate(lang, "report.filterEmpty.hint", nil),
		LStorageFail:     Translate(lang, "report.review.localStorageFailed", nil),
		LModel:           Translate(lang, "report.meta.model", nil),
		LTokens:          Translate(lang, "report.meta.tokens", nil),
		LMode:            Translate(lang, "report.meta.mode", nil),
		LDate:            Translate(lang, "report.meta.date", nil),
		LEvTarget:        Translate(lang, "report.evidence.target", nil),
		LEvType:          Translate(lang, "report.evidence.type", nil),
		LEvDetail:        Translate(lang, "report.evidence.detail", nil),
		LEvidence:        Translate(lang, "report.evidence", nil),
		LObs:             Translate(lang, "report.observation", nil),
		LImp:             Translate(lang, "report.impact", nil),
		LSug:             Translate(lang, "report.suggestion", nil),
		LReviewLabel:     Translate(lang, "report.review.label", nil),
		LNotePlaceholder: Translate(lang, "report.review.notePlaceholder", nil),
		LCopyLink:        Translate(lang, "report.review.copyLink", nil),
		LSkipped:         Translate(lang, "report.coverage.skipped", nil),
		LIgnored:         "Ignored",
		LSuppressed:      Translate(lang, "report.coverage.suppressed", nil),
		LOmitted:         Translate(lang, "report.coverage.omittedCount", nil),
		LRejected:        "AI Rejected",
		LClose:           Translate(lang, "report.lightbox.close", nil),
		LFooter:          fmt.Sprintf("easyeda-agent schreview · run %s · model %s", runID, modelName),
	}

	if err := os.MkdirAll(opts.OutDir, 0o755); err != nil {
		return "", ReportJSON{}, err
	}
	var buf bytes.Buffer
	if err := reportHTMLTemplate.Execute(&buf, data); err != nil {
		return "", ReportJSON{}, err
	}
	htmlPath := filepath.Join(opts.OutDir, "report.html")
	if err := os.WriteFile(htmlPath, buf.Bytes(), 0o644); err != nil {
		return "", ReportJSON{}, err
	}
	repJSON := ReportJSON{
		SchemaVersion: "1.0",
		Mode:          merged.Mode,
		Lang:          lang,
		Source:        model.Source,
		Stats:         model.Stats,
		Findings:      merged.Findings,
		OpenQuestions: merged.OpenQuestions,
		Coverage:      merged.Coverage,
		Review:        meta,
		Screenshots:   shots,
	}
	if err := writeJSONFile(filepath.Join(opts.OutDir, "report.json"), repJSON); err != nil {
		return "", ReportJSON{}, err
	}
	return htmlPath, repJSON, nil
}

func buildMatrix(findings []Finding, kind, lang string) []htmlMatrixRow {
	m := map[string]*htmlMatrixRow{}
	for _, f := range findings {
		key := f.Category
		label := Translate(lang, "report.category."+key, nil)
		if kind == "page" {
			key = ""
			if len(f.Location.Pages) > 0 {
				key = f.Location.Pages[0]
			}
			label = key
			if label == "" {
				label = Translate(lang, "report.matrix.unknownPage", nil)
			}
		}
		row, ok := m[key]
		if !ok {
			row = &htmlMatrixRow{Type: kind, Key: key, Label: label}
			m[key] = row
		}
		switch f.Severity {
		case "P0":
			row.P0++
		case "P1":
			row.P1++
		case "P2":
			row.P2++
		default:
			row.P3++
		}
		row.Total++
	}
	out := make([]htmlMatrixRow, 0, len(m))
	for _, r := range m {
		out = append(out, *r)
	}
	sort.Slice(out, func(i, j int) bool {
		ci, cj := out[i].P0+out[i].P1, out[j].P0+out[j].P1
		if ci != cj {
			return ci > cj
		}
		if out[i].Total != out[j].Total {
			return out[i].Total > out[j].Total
		}
		return out[i].Label < out[j].Label
	})
	return out
}

func estimateTokensFromOutDir(outDir string) *ReportTokenUsage {
	if outDir == "" {
		return nil
	}
	inTok := 0
	if manifest, err := LoadPacketManifest(outDir); err == nil && manifest != nil {
		for _, p := range manifest.Packets {
			if p.Status == "done" {
				inTok += p.EstimatedTokens
			}
		}
	}
	outTok := 0
	aiDir := filepath.Join(outDir, "ai")
	if entries, err := os.ReadDir(aiDir); err == nil {
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".json") {
				continue
			}
			if b, rErr := os.ReadFile(filepath.Join(aiDir, e.Name())); rErr == nil {
				outTok += EstimateTokens(string(b))
			}
		}
	}
	if inTok == 0 && outTok == 0 {
		return nil
	}
	return &ReportTokenUsage{Input: inTok, Output: outTok, Total: inTok + outTok}
}
