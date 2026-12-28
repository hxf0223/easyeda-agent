package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/spf13/cobra"
	"github.com/zhoushoujianwork/easyeda-agent/internal/connectivity"
	"github.com/zhoushoujianwork/easyeda-agent/pkg/schreview"
)

// Exit code contract (priority: 10 > 6 > 5 > 4 > 3 > 2 > 1 > 0).
const (
	schExitOK        = 0
	schExitGeneral   = 1
	schExitConn      = 2
	schExitInput     = 3
	schExitParse     = 4
	schExitMerge     = 5
	schExitPartial   = 6
	schExitThreshold = 10
)

func schExitPriority(code int) int {
	switch code {
	case schExitThreshold:
		return 7
	case schExitPartial:
		return 6
	case schExitMerge:
		return 5
	case schExitParse:
		return 4
	case schExitInput:
		return 3
	case schExitConn:
		return 2
	case schExitGeneral:
		return 1
	default:
		return 0
	}
}

func maxSchExitCode(codes ...int) int {
	best := schExitOK
	bestP := 0
	for _, c := range codes {
		if p := schExitPriority(c); p > bestP {
			best, bestP = c, p
		}
	}
	return best
}

func schReviewErrExitCode(err error) int {
	if err == nil {
		return schExitOK
	}
	switch {
	case errors.Is(err, schreview.ErrInputMissing), errors.Is(err, schreview.ErrUnsupportedFormat):
		return schExitInput
	case errors.Is(err, schreview.ErrParseFailed):
		return schExitParse
	case errors.Is(err, schreview.ErrMergeFailed):
		return schExitMerge
	case errors.Is(err, schreview.ErrPartialCoverage):
		return schExitPartial
	default:
		return schExitGeneral
	}
}

type schReviewFlags struct {
	source           string
	netlist          string
	from             string
	bom              string
	drc              string
	mode             string
	lang             string
	outDir           string
	ignoreRules      []string
	ignoreFile       string
	maxP0            int
	maxP1            int
	strictExit       bool
	noAI             bool
	resume           bool
	full             bool
	failPartial      bool
	digest           bool
	asJSON           bool
	scope            string
	focus            string
	mapPages         bool
	noScreenshots    bool
	selfContained    bool
	maxFindings      int
	maxPackets       int
	packetTokenLimit int
	maxScreenshots   int
	model            string
	tokensIn         int
	tokensOut        int
}

func newSchReviewCmd(cfg *appConfig, window *string, stdout, stderr io.Writer) *cobra.Command {
	root := &cobra.Command{
		Use:          "review",
		Short:        "Read-only semantic schematic design review (55 rules, packets, merge, SVG crop, HTML report)",
		SilenceUsage: true,
	}
	root.AddCommand(
		newSchReviewLintCmd(stdout, stderr),
		newSchReviewRunCmd(cfg, window, stdout, stderr),
	)
	return root
}

func bindCommonSchReviewFlags(c *cobra.Command, f *schReviewFlags) {
	c.Flags().StringVar(&f.netlist, "netlist", "", "JLCEDA .enet netlist path")
	c.Flags().StringVar(&f.from, "from", "", "offline Connectivity IR v1.4 JSON path (degraded mode)")
	c.Flags().StringVar(&f.bom, "bom", "", "BOM file path (TSV/CSV/semicolon)")
	c.Flags().StringVar(&f.drc, "drc", "", "DRC JSON path")
	c.Flags().StringVar(&f.mode, "mode", "standard", "rule mode: quick|standard|strict")
	c.Flags().StringVar(&f.lang, "lang", "zh", "output language: zh|en")
	c.Flags().StringVar(&f.outDir, "out", "", "output directory for full JSON/HTML artifacts")
	c.Flags().StringSliceVar(&f.ignoreRules, "ignore-rules", nil, "comma-separated rule IDs to ignore (recorded in coverage.ignoredRules)")
	c.Flags().StringVar(&f.ignoreFile, "ignore-file", "", "JSON ignore file listing {ruleId, net, designator, reason}")
	c.Flags().IntVar(&f.maxP0, "max-p0", -1, "maximum allowed P0 findings before exit 10 (-1 disables)")
	c.Flags().IntVar(&f.maxP1, "max-p1", -1, "maximum allowed P1 findings before exit 10 (-1 disables)")
	c.Flags().BoolVar(&f.strictExit, "strict-exit", false, "exit 10 when any P0 or P1 finding exists")
	c.Flags().BoolVar(&f.digest, "digest", false, "output <5KB sanitized summary without long hex IDs")
	c.Flags().BoolVar(&f.asJSON, "json", false, "output JSON summary/result to stdout")
}

func newSchReviewLintCmd(stdout, stderr io.Writer) *cobra.Command {
	var f schReviewFlags
	c := &cobra.Command{
		Use:   "lint",
		Short: "Run deterministic schematic semantic rules offline",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			model, err := loadSchReviewModel(&f)
			if err != nil {
				fmt.Fprintf(stderr, "error: %v\n", err)
				return exitCodeError{code: schReviewErrExitCode(err)}
			}
			res, code, err := runSchReviewLint(model, &f)
			if err != nil {
				fmt.Fprintf(stderr, "error: %v\n", err)
				return exitCodeError{code: code}
			}
			if f.outDir != "" {
				if err := writeReviewJSON(filepath.Join(f.outDir, "model.json"), model); err != nil {
					fmt.Fprintf(stderr, "error: %v\n", err)
					return exitCodeError{code: schExitGeneral}
				}
				if err := writeReviewJSON(filepath.Join(f.outDir, "findings.lint.json"), res); err != nil {
					fmt.Fprintf(stderr, "error: %v\n", err)
					return exitCodeError{code: schExitGeneral}
				}
			}
			emitSchReviewOutput(stdout, f, model, res.Findings, res.Coverage, res.OpenQuestions, "")
			if exitCode := checkThresholdExit(res.Findings, f); exitCode != 0 {
				return exitCodeError{code: exitCode}
			}
			return nil
		},
	}
	bindCommonSchReviewFlags(c, &f)
	return c
}

func newSchReviewRunCmd(cfg *appConfig, window *string, stdout, stderr io.Writer) *cobra.Command {
	var f schReviewFlags
	c := &cobra.Command{
		Use:   "run",
		Short: "Run the schematic review pipeline (file or live source)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			src := strings.ToLower(strings.TrimSpace(f.source))
			if src == "" {
				if f.netlist != "" || f.from != "" {
					src = "file"
				} else {
					src = "live"
				}
			}
			if src == "live" {
				fmt.Fprintf(stderr, "error: live collection is not yet wired in this stage; use --source file --netlist/--from\n")
				return exitCodeError{code: schExitConn}
			}
			model, err := loadSchReviewModel(&f)
			if err != nil {
				fmt.Fprintf(stderr, "error: %v\n", err)
				return exitCodeError{code: schReviewErrExitCode(err)}
			}
			res, code, err := runSchReviewLint(model, &f)
			if err != nil {
				fmt.Fprintf(stderr, "error: %v\n", err)
				return exitCodeError{code: code}
			}
			outDir := f.outDir
			if outDir != "" {
				if err := writeReviewJSON(filepath.Join(outDir, "model.json"), model); err != nil {
					fmt.Fprintf(stderr, "error: %v\n", err)
					return exitCodeError{code: schExitGeneral}
				}
				if err := writeReviewJSON(filepath.Join(outDir, "findings.lint.json"), res); err != nil {
					fmt.Fprintf(stderr, "error: %v\n", err)
					return exitCodeError{code: schExitGeneral}
				}
				if err := writeReviewJSON(filepath.Join(outDir, "findings.final.json"), res); err != nil {
					fmt.Fprintf(stderr, "error: %v\n", err)
					return exitCodeError{code: schExitGeneral}
				}
			}
			emitSchReviewOutput(stdout, f, model, res.Findings, res.Coverage, res.OpenQuestions, outDir)
			var codes []int
			if (f.full || f.failPartial) && !f.noAI {
				codes = append(codes, schExitPartial)
			}
			if tc := checkThresholdExit(res.Findings, f); tc != 0 {
				codes = append(codes, tc)
			}
			if final := maxSchExitCode(codes...); final != 0 {
				return exitCodeError{code: final}
			}
			return nil
		},
	}
	c.Flags().StringVar(&f.source, "source", "", "input source: file|live")
	c.Flags().BoolVar(&f.noAI, "no-ai", false, "deterministic rules only (skip AI packet requirement)")
	c.Flags().BoolVar(&f.resume, "resume", false, "resume an existing review directory")
	c.Flags().BoolVar(&f.full, "full", false, "exit 6 unless all AI review packets are complete")
	c.Flags().BoolVar(&f.failPartial, "fail-partial", false, "exit 6 on partial coverage")
	c.Flags().StringVar(&f.scope, "scope", "", "packet scope filter (e.g. page:MCU, ref:U1, net:+5V)")
	c.Flags().StringVar(&f.focus, "focus", "", "packet focus filter")
	c.Flags().BoolVar(&f.mapPages, "map-pages", false, "cycle all schematic pages during live collection (restores original page)")
	c.Flags().BoolVar(&f.noScreenshots, "no-screenshots", false, "skip SVG export and cropping")
	c.Flags().BoolVar(&f.selfContained, "self-contained", false, "inline cropped SVGs into HTML report")
	c.Flags().IntVar(&f.maxFindings, "max-findings", 0, "optional cap for P2/P3 rule findings (P0/P1/AI never truncated)")
	c.Flags().IntVar(&f.maxPackets, "max-packets", 0, "optional cap for generated AI packets")
	c.Flags().IntVar(&f.packetTokenLimit, "packet-token-limit", 12000, "approximate token budget per AI packet")
	c.Flags().IntVar(&f.maxScreenshots, "max-screenshots", 40, "max P2/P3 screenshots to crop (P0/P1 exempt)")
	c.Flags().StringVar(&f.model, "model", "", "model identifier recorded in report header")
	c.Flags().IntVar(&f.tokensIn, "tokens-in", 0, "input token count recorded in report header")
	c.Flags().IntVar(&f.tokensOut, "tokens-out", 0, "output token count recorded in report header")
	bindCommonSchReviewFlags(c, &f)
	return c
}

func loadSchReviewModel(f *schReviewFlags) (*schreview.Model, error) {
	netlist := strings.TrimSpace(f.netlist)
	from := strings.TrimSpace(f.from)
	if netlist == "" && from == "" && f.outDir != "" {
		cand := filepath.Join(f.outDir, "design.enet")
		if _, err := os.Stat(cand); err == nil {
			netlist = cand
		}
	}
	if netlist == "" && from == "" {
		return nil, fmt.Errorf("%w: pass --netlist <design.enet> or --from <connectivity.json>", schreview.ErrInputMissing)
	}
	if from != "" {
		data, err := os.ReadFile(from)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil, fmt.Errorf("%w: %s", schreview.ErrInputMissing, from)
			}
			return nil, fmt.Errorf("%w: read %s: %v", schreview.ErrParseFailed, from, err)
		}
		var doc connectivity.Document
		if err := json.Unmarshal(data, &doc); err != nil {
			return nil, fmt.Errorf("%w: parse %s: %v", schreview.ErrParseFailed, from, err)
		}
		return schreview.FromConnectivityDocument(doc)
	}
	var opts schreview.ParseOptions
	drcPath := strings.TrimSpace(f.drc)
	if drcPath == "" && f.outDir != "" {
		cand := filepath.Join(f.outDir, "drc.json")
		if _, err := os.Stat(cand); err == nil {
			drcPath = cand
		}
	}
	if drcPath != "" {
		items, ok, err := schreview.ParseDrcFile(drcPath)
		if err != nil {
			return nil, err
		}
		opts.DrcItems = items
		opts.DrcProvided = ok
	}
	if f.outDir != "" {
		if _, err := os.Stat(filepath.Join(f.outDir, "pins.json")); err == nil {
			opts.PinsFile = filepath.Join(f.outDir, "pins.json")
		}
		if geo, err := schreview.LoadGeometryFile(filepath.Join(f.outDir, "geometry.json")); err == nil && geo != nil {
			opts.Geometry = geo
		}
	}
	return schreview.ParseNetlistFile(netlist, opts)
}

func runSchReviewLint(model *schreview.Model, f *schReviewFlags) (schreview.LintResult, int, error) {
	var entries []schreview.IgnoreEntry
	if strings.TrimSpace(f.ignoreFile) != "" {
		var err error
		entries, err = schreview.LoadIgnoreFile(f.ignoreFile)
		if err != nil {
			return schreview.LintResult{}, schReviewErrExitCode(err), err
		}
	}
	bomPath := strings.TrimSpace(f.bom)
	if bomPath == "" && f.outDir != "" {
		cand := filepath.Join(f.outDir, "bom.csv")
		if _, err := os.Stat(cand); err == nil {
			bomPath = cand
		}
	}
	res := schreview.LintModel(model, schreview.LintOptions{
		Mode:          f.mode,
		Lang:          f.lang,
		BomFile:       bomPath,
		IgnoreRules:   f.ignoreRules,
		IgnoreEntries: entries,
	})
	return res, schExitOK, nil
}

func checkThresholdExit(findings []schreview.Finding, f schReviewFlags) int {
	counts := schreview.CountBySeverity(findings)
	if f.strictExit && (counts["P0"] > 0 || counts["P1"] > 0) {
		return schExitThreshold
	}
	if f.maxP0 >= 0 && counts["P0"] > f.maxP0 {
		return schExitThreshold
	}
	if f.maxP1 >= 0 && counts["P1"] > f.maxP1 {
		return schExitThreshold
	}
	return schExitOK
}

func writeReviewJSON(path string, v any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	return os.WriteFile(path, b, 0o644)
}

func emitSchReviewOutput(stdout io.Writer, f schReviewFlags, model *schreview.Model, findings []schreview.Finding, cov schreview.Coverage, questions []schreview.OpenQuestion, outDir string) {
	if f.digest {
		writeSchReviewDigest(stdout, f.mode, model, findings, cov, questions, outDir)
		return
	}
	if f.asJSON {
		out := struct {
			Mode          string                   `json:"mode"`
			Stats         schreview.ModelStats     `json:"stats"`
			Findings      []schreview.Finding      `json:"findings"`
			OpenQuestions []schreview.OpenQuestion `json:"openQuestions"`
			Coverage      schreview.Coverage       `json:"coverage"`
		}{
			Mode:          f.mode,
			Stats:         model.Stats,
			Findings:      findings,
			OpenQuestions: questions,
			Coverage:      cov,
		}
		b, _ := json.MarshalIndent(out, "", "  ")
		fmt.Fprintln(stdout, string(b))
		return
	}
	counts := schreview.CountBySeverity(findings)
	fmt.Fprintf(stdout, "sch review (%s): comps=%d nets=%d pins=%d | P0=%d P1=%d P2=%d P3=%d | openQ=%d suppressed=%d skipped=%d ignored=%d\n",
		f.mode, model.Stats.Components, model.Stats.Nets, model.Stats.Pins,
		counts["P0"], counts["P1"], counts["P2"], counts["P3"],
		len(questions), cov.SuppressedFindings, len(cov.SkippedRules), len(cov.IgnoredRules))
	for _, fd := range findings {
		fmt.Fprintf(stdout, "  [%s] %-4s %s — %s\n", fd.Severity, fd.RuleID, fd.ID, sanitizeHexIDs(fd.Title))
	}
	if outDir != "" {
		fmt.Fprintf(stdout, "artifacts written: %s\n", outDir)
	}
}

// writeSchReviewDigest prints a <5KB sanitized summary with zero raw long hex IDs / SHA256.
func writeSchReviewDigest(w io.Writer, mode string, model *schreview.Model, findings []schreview.Finding, cov schreview.Coverage, questions []schreview.OpenQuestion, outDir string) {
	counts := schreview.CountBySeverity(findings)
	byRule := map[string]int{}
	for _, f := range findings {
		key := f.RuleID
		if key == "" {
			key = "AI"
		}
		byRule[key]++
	}
	type ruleCount struct {
		Rule  string `json:"rule"`
		Count int    `json:"count"`
	}
	topRules := make([]ruleCount, 0, len(byRule))
	for r, c := range byRule {
		topRules = append(topRules, ruleCount{Rule: r, Count: c})
	}
	sort.Slice(topRules, func(i, j int) bool {
		if topRules[i].Count != topRules[j].Count {
			return topRules[i].Count > topRules[j].Count
		}
		return topRules[i].Rule < topRules[j].Rule
	})
	if len(topRules) > 12 {
		topRules = topRules[:12]
	}

	type sampleItem struct {
		Severity string `json:"severity"`
		Rule     string `json:"rule,omitempty"`
		Title    string `json:"title"`
		Refs     string `json:"refs,omitempty"`
	}
	samples := make([]sampleItem, 0, min(len(findings), pcbDigestMaxSamples))
	for _, f := range findings {
		if len(samples) >= pcbDigestMaxSamples {
			break
		}
		refs := strings.Join(append(append([]string{}, f.Location.Designators...), f.Location.Nets...), ",")
		samples = append(samples, sampleItem{
			Severity: f.Severity,
			Rule:     f.RuleID,
			Title:    truncateDigestText(sanitizeHexIDs(f.Title), pcbDigestMaxMsgRune),
			Refs:     truncateDigestText(sanitizeHexIDs(refs), 80),
		})
	}
	skipped := make([]string, 0, len(cov.SkippedRules))
	for _, s := range cov.SkippedRules {
		skipped = append(skipped, s.RuleID)
	}
	ignored := make([]string, 0, len(cov.IgnoredRules))
	for _, ig := range cov.IgnoredRules {
		ignored = append(ignored, fmt.Sprintf("%s(%d)", ig.RuleID, ig.Count))
	}

	build := func(sLim, rLim, skLim, igLim int, compact bool) []byte {
		s := samples
		if sLim < len(s) {
			s = s[:sLim]
		}
		tr := topRules
		if rLim < len(tr) {
			tr = tr[:rLim]
		}
		sk := skipped
		if skLim < len(sk) {
			sk = sk[:skLim]
		}
		ig := ignored
		if igLim < len(ig) {
			ig = ig[:igLim]
		}
		payload := struct {
			Mode          string               `json:"mode"`
			Stats         schreview.ModelStats `json:"stats"`
			Severity      map[string]int       `json:"severity"`
			OpenQuestions int                  `json:"openQuestions"`
			Suppressed    int                  `json:"suppressed"`
			SkippedRules  []string             `json:"skippedRules,omitempty"`
			IgnoredRules  []string             `json:"ignoredRules,omitempty"`
			AIRejected    int                  `json:"aiRejected,omitempty"`
			Partial       bool                 `json:"partial,omitempty"`
			TopRules      []ruleCount          `json:"topRules,omitempty"`
			Samples       []sampleItem         `json:"samples,omitempty"`
			OutDir        string               `json:"outDir,omitempty"`
		}{
			Mode:          mode,
			Stats:         model.Stats,
			Severity:      counts,
			OpenQuestions: len(questions),
			Suppressed:    cov.SuppressedFindings,
			SkippedRules:  sk,
			IgnoredRules:  ig,
			AIRejected:    len(cov.AIRejected),
			Partial:       cov.Partial,
			TopRules:      tr,
			Samples:       s,
			OutDir:        outDir,
		}
		if compact {
			b, _ := json.Marshal(payload)
			return b
		}
		b, _ := json.MarshalIndent(payload, "", "  ")
		return b
	}
	var out []byte
	for lim := len(samples); lim >= 0; lim-- {
		out = build(lim, len(topRules), len(skipped), len(ignored), false)
		if len(out) <= pcbDigestMaxBytes {
			break
		}
	}
	if len(out) > pcbDigestMaxBytes {
		for rLim := len(topRules); rLim >= 0 && len(out) > pcbDigestMaxBytes; rLim-- {
			out = build(0, rLim, len(skipped), len(ignored), false)
		}
	}
	if len(out) > pcbDigestMaxBytes {
		out = build(0, 0, min(len(skipped), 8), min(len(ignored), 8), true)
	}
	if len(out) > pcbDigestMaxBytes {
		out = build(0, 0, 0, 0, true)
	}
	fmt.Fprintln(w, sanitizeHexIDs(string(out)))
}
