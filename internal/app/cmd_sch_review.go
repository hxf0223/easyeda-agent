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
	"time"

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
		newSchReviewCollectCmd(cfg, window, stdout, stderr),
		newSchReviewLintCmd(stdout, stderr),
		newSchReviewPacketsCmd(stdout, stderr),
		newSchReviewAIDoneCmd(stdout, stderr),
		newSchReviewMergeCmd(stdout, stderr),
		newSchReviewCaptureCmd(stdout, stderr),
		newSchReviewReportCmd(stdout, stderr),
		newSchReviewRunCmd(cfg, window, stdout, stderr),
	)
	return root
}

func defaultReviewRequester(cfg *appConfig) reviewActionRequester {
	return func(action, window string, payload any) (*actionResult, error) {
		return requestActionTimed(cfg, action, window, payload, schReviewCollectTimeout)
	}
}

func newSchReviewCollectCmd(cfg *appConfig, window *string, stdout, stderr io.Writer) *cobra.Command {
	var outDir string
	var mapPages, noScreenshots bool
	c := &cobra.Command{
		Use:   "collect",
		Short: "Collect read-only live schematic artifacts (.enet, BOM, DRC, pins, geometry, SVGs)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if strings.TrimSpace(outDir) == "" {
				outDir = filepath.Join("artifacts", "sch-review-"+time.Now().Format("20060102-150405"))
			}
			res, err := collectSchReviewLive(defaultReviewRequester(cfg), schReviewCollectOptions{
				OutDir:        outDir,
				Window:        *window,
				MapPages:      mapPages,
				NoScreenshots: noScreenshots,
			})
			if err != nil {
				fmt.Fprintf(stderr, "error: %v\n", err)
				return exitCodeError{code: schExitConn}
			}
			b, _ := json.MarshalIndent(res, "", "  ")
			fmt.Fprintln(stdout, string(b))
			return nil
		},
	}
	c.Flags().StringVar(&outDir, "out", "", "output directory for collected artifacts")
	c.Flags().BoolVar(&mapPages, "map-pages", false, "cycle all schematic pages (restores original page)")
	c.Flags().BoolVar(&noScreenshots, "no-screenshots", false, "skip per-page SVG exports")
	return c
}

func newSchReviewPacketsCmd(stdout, stderr io.Writer) *cobra.Command {
	var f schReviewFlags
	c := &cobra.Command{
		Use:   "packets",
		Short: "Slice schematic model and lint findings into token-budgeted AI review packets",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if strings.TrimSpace(f.outDir) == "" {
				fmt.Fprintf(stderr, "error: --out is required\n")
				return exitCodeError{code: schExitInput}
			}
			model, err := loadSchReviewModel(&f)
			if err != nil {
				fmt.Fprintf(stderr, "error: %v\n", err)
				return exitCodeError{code: schReviewErrExitCode(err)}
			}
			lintRes, code, err := loadOrRunLint(model, &f)
			if err != nil {
				fmt.Fprintf(stderr, "error: %v\n", err)
				return exitCodeError{code: code}
			}
			pOpts := schreview.PacketOptions{
				MaxPackets:       f.maxPackets,
				PacketTokenLimit: f.packetTokenLimit,
				Focus:            f.focus,
				Scope:            f.scope,
			}
			packets := schreview.BuildPackets(model, lintRes, pOpts)
			manifest, err := schreview.WritePackets(f.outDir, packets, pOpts)
			if err != nil {
				fmt.Fprintf(stderr, "error: %v\n", err)
				return exitCodeError{code: schExitGeneral}
			}
			fmt.Fprintf(stdout, "packets written: %d -> %s\n", manifest.Count, filepath.Join(f.outDir, "packets"))
			return nil
		},
	}
	bindCommonSchReviewFlags(c, &f)
	c.Flags().StringVar(&f.scope, "scope", "", "packet scope filter (e.g. page:MCU, ref:U1, net:+5V)")
	c.Flags().StringVar(&f.focus, "focus", "", "packet focus filter")
	c.Flags().IntVar(&f.maxPackets, "max-packets", 20, "maximum number of packets")
	c.Flags().IntVar(&f.packetTokenLimit, "packet-token-limit", 6000, "approximate token budget per packet")
	return c
}

func newSchReviewAIDoneCmd(stdout, stderr io.Writer) *cobra.Command {
	var outDir, packetKey, status string
	c := &cobra.Command{
		Use:   "ai-done",
		Short: "Mark an AI review packet as done (or failed/pending) in manifest.json",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if strings.TrimSpace(outDir) == "" || strings.TrimSpace(packetKey) == "" {
				fmt.Fprintf(stderr, "error: --out and --packet are required\n")
				return exitCodeError{code: schExitInput}
			}
			if status == "" {
				status = "done"
			}
			if err := schreview.MarkPacketStatus(outDir, packetKey, status); err != nil {
				fmt.Fprintf(stderr, "error: %v\n", err)
				return exitCodeError{code: schReviewErrExitCode(err)}
			}
			fmt.Fprintf(stdout, "packet %s marked %s\n", packetKey, status)
			return nil
		},
	}
	c.Flags().StringVar(&outDir, "out", "", "review output directory")
	c.Flags().StringVar(&packetKey, "packet", "", "packet fileKey or packet_id")
	c.Flags().StringVar(&status, "status", "done", "status: done|failed|pending")
	return c
}

func newSchReviewMergeCmd(stdout, stderr io.Writer) *cobra.Command {
	var f schReviewFlags
	var aiDir string
	c := &cobra.Command{
		Use:   "merge",
		Short: "Validate AI packet outputs against real evidence and merge with lint findings",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if strings.TrimSpace(f.outDir) == "" {
				fmt.Fprintf(stderr, "error: --out is required\n")
				return exitCodeError{code: schExitInput}
			}
			model, err := loadSchReviewModel(&f)
			if err != nil {
				fmt.Fprintf(stderr, "error: %v\n", err)
				return exitCodeError{code: schReviewErrExitCode(err)}
			}
			lintRes, code, err := loadOrRunLint(model, &f)
			if err != nil {
				fmt.Fprintf(stderr, "error: %v\n", err)
				return exitCodeError{code: code}
			}
			manifest, err := schreview.LoadPacketManifest(f.outDir)
			if err != nil {
				fmt.Fprintf(stderr, "error: %v\n", err)
				return exitCodeError{code: schReviewErrExitCode(err)}
			}
			if aiDir == "" {
				aiDir = filepath.Join(f.outDir, "ai")
			}
			merged, mErr := schreview.MergeFindings(model, lintRes, manifest, schreview.MergeOptions{
				Lang:        f.lang,
				AIDir:       aiDir,
				Scope:       f.scope,
				MaxFindings: f.maxFindings,
				NoAI:        f.noAI,
				Full:        f.full,
				FailPartial: f.failPartial,
			})
			if wErr := writeReviewJSON(filepath.Join(f.outDir, "findings.final.json"), merged); wErr != nil {
				fmt.Fprintf(stderr, "error: %v\n", wErr)
				return exitCodeError{code: schExitGeneral}
			}
			emitSchReviewOutput(stdout, f, model, merged.Findings, merged.Coverage, merged.OpenQuestions, f.outDir)
			var codes []int
			if mErr != nil {
				fmt.Fprintf(stderr, "error: %v\n", mErr)
				codes = append(codes, schReviewErrExitCode(mErr))
			}
			if tc := checkThresholdExit(merged.Findings, f); tc != 0 {
				codes = append(codes, tc)
			}
			if final := maxSchExitCode(codes...); final != 0 {
				return exitCodeError{code: final}
			}
			return nil
		},
	}
	bindCommonSchReviewFlags(c, &f)
	c.Flags().StringVar(&aiDir, "ai-dir", "", "directory containing AI JSON outputs (default <out>/ai)")
	c.Flags().StringVar(&f.scope, "scope", "", "scope filter")
	c.Flags().IntVar(&f.maxFindings, "max-findings", 0, "optional cap for P2/P3 rule findings")
	c.Flags().BoolVar(&f.noAI, "no-ai", false, "skip AI completion requirement")
	c.Flags().BoolVar(&f.full, "full", false, "exit 6 unless all AI packets are complete")
	c.Flags().BoolVar(&f.failPartial, "fail-partial", false, "exit 6 on partial coverage")
	return c
}

func newSchReviewCaptureCmd(stdout, stderr io.Writer) *cobra.Command {
	var outDir string
	var maxShots int
	c := &cobra.Command{
		Use:   "capture",
		Short: "Crop per-finding local SVGs with strict UID/designator and viewBox verification",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if strings.TrimSpace(outDir) == "" {
				fmt.Fprintf(stderr, "error: --out is required\n")
				return exitCodeError{code: schExitInput}
			}
			model, err := readModelJSON(filepath.Join(outDir, "model.json"))
			if err != nil {
				fmt.Fprintf(stderr, "error: %v\n", err)
				return exitCodeError{code: schReviewErrExitCode(err)}
			}
			merged, err := readMergeJSON(filepath.Join(outDir, "findings.final.json"))
			if err != nil {
				fmt.Fprintf(stderr, "error: %v\n", err)
				return exitCodeError{code: schReviewErrExitCode(err)}
			}
			updated, sum := schreview.CaptureScreenshots(model, merged.Findings, schreview.CaptureOptions{
				OutDir:         outDir,
				MaxScreenshots: maxShots,
			})
			merged.Findings = updated
			merged.Coverage.ScreenshotsOK = sum.Generated
			merged.Coverage.ScreenshotsFailed = sum.Failed
			if err := writeReviewJSON(filepath.Join(outDir, "findings.final.json"), merged); err != nil {
				fmt.Fprintf(stderr, "error: %v\n", err)
				return exitCodeError{code: schExitGeneral}
			}
			fmt.Fprintf(stdout, "screenshots: generated=%d failed=%d skipped=%d\n", sum.Generated, sum.Failed, sum.Skipped)
			return nil
		},
	}
	c.Flags().StringVar(&outDir, "out", "", "review output directory containing model.json and findings.final.json")
	c.Flags().IntVar(&maxShots, "max-screenshots", 40, "max P2/P3 screenshots to crop (P0/P1 exempt)")
	return c
}

func newSchReviewReportCmd(stdout, stderr io.Writer) *cobra.Command {
	var outDir, lang, modelName string
	var selfContained bool
	var tokensIn, tokensOut int
	c := &cobra.Command{
		Use:   "report",
		Short: "Render offline single-file HTML interactive report and report.json",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if strings.TrimSpace(outDir) == "" {
				fmt.Fprintf(stderr, "error: --out is required\n")
				return exitCodeError{code: schExitInput}
			}
			model, err := readModelJSON(filepath.Join(outDir, "model.json"))
			if err != nil {
				fmt.Fprintf(stderr, "error: %v\n", err)
				return exitCodeError{code: schReviewErrExitCode(err)}
			}
			merged, err := readMergeJSON(filepath.Join(outDir, "findings.final.json"))
			if err != nil {
				fmt.Fprintf(stderr, "error: %v\n", err)
				return exitCodeError{code: schReviewErrExitCode(err)}
			}
			var shots schreview.CaptureSummary
			if data, rErr := readUTF8File(filepath.Join(outDir, "screenshots", "index.json")); rErr == nil {
				_ = json.Unmarshal(data, &shots)
			}
			htmlPath, _, err := schreview.RenderReport(model, merged, shots, schreview.ReportOptions{
				OutDir:        outDir,
				Lang:          lang,
				SelfContained: selfContained,
				ModelName:     modelName,
				TokensIn:      tokensIn,
				TokensOut:     tokensOut,
			})
			if err != nil {
				fmt.Fprintf(stderr, "error: %v\n", err)
				return exitCodeError{code: schExitGeneral}
			}
			fmt.Fprintf(stdout, "report written: %s\n", htmlPath)
			return nil
		},
	}
	c.Flags().StringVar(&outDir, "out", "", "review output directory")
	c.Flags().StringVar(&lang, "lang", "zh", "report language: zh|en")
	c.Flags().BoolVar(&selfContained, "self-contained", false, "inline SVG screenshots as base64 data URIs")
	c.Flags().StringVar(&modelName, "model", "", "model identifier recorded in report header")
	c.Flags().IntVar(&tokensIn, "tokens-in", 0, "input token count")
	c.Flags().IntVar(&tokensOut, "tokens-out", 0, "output token count")
	return c
}

func readModelJSON(path string) (*schreview.Model, error) {
	data, err := readUTF8File(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("%w: %s", schreview.ErrInputMissing, path)
		}
		return nil, fmt.Errorf("%w: %v", schreview.ErrParseFailed, err)
	}
	var m schreview.Model
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("%w: parse %s: %v", schreview.ErrParseFailed, path, err)
	}
	return &m, nil
}

func readMergeJSON(path string) (schreview.MergeResult, error) {
	var m schreview.MergeResult
	data, err := readUTF8File(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return m, fmt.Errorf("%w: %s", schreview.ErrInputMissing, path)
		}
		return m, fmt.Errorf("%w: %v", schreview.ErrParseFailed, err)
	}
	if err := json.Unmarshal(data, &m); err != nil {
		return m, fmt.Errorf("%w: parse %s: %v", schreview.ErrParseFailed, path, err)
	}
	return m, nil
}

func loadOrRunLint(model *schreview.Model, f *schReviewFlags) (schreview.LintResult, int, error) {
	if f.outDir != "" {
		lintPath := filepath.Join(f.outDir, "findings.lint.json")
		if data, err := readUTF8File(lintPath); err == nil {
			var res schreview.LintResult
			if json.Unmarshal(data, &res) == nil && res.SchemaVersion != "" && strings.EqualFold(res.Mode, f.mode) {
				return res, schExitOK, nil
			}
		}
	}
	return runSchReviewLint(model, f)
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
				if f.netlist != "" || f.from != "" || f.resume {
					src = "file"
				} else {
					src = "live"
				}
			}
			outDir := f.outDir
			if src == "live" {
				if strings.TrimSpace(outDir) == "" {
					outDir = filepath.Join("artifacts", "sch-review-"+time.Now().Format("20060102-150405"))
					f.outDir = outDir
				}
				cRes, err := collectSchReviewLive(defaultReviewRequester(cfg), schReviewCollectOptions{
					OutDir:        outDir,
					Window:        *window,
					MapPages:      f.mapPages,
					NoScreenshots: f.noScreenshots,
				})
				if err != nil {
					fmt.Fprintf(stderr, "error: live collect failed: %v\n", err)
					return exitCodeError{code: schExitConn}
				}
				if f.netlist == "" {
					f.netlist = cRes.NetlistPath
				}
				if f.bom == "" && cRes.BomPath != "" {
					f.bom = cRes.BomPath
				}
				if f.drc == "" && cRes.DrcPath != "" {
					f.drc = cRes.DrcPath
				}
			}
			model, err := loadSchReviewModel(&f)
			if err != nil {
				fmt.Fprintf(stderr, "error: %v\n", err)
				return exitCodeError{code: schReviewErrExitCode(err)}
			}
			var res schreview.LintResult
			var code int
			if f.resume {
				res, code, err = loadOrRunLint(model, &f)
			} else {
				res, code, err = runSchReviewLint(model, &f)
			}
			if err != nil {
				fmt.Fprintf(stderr, "error: %v\n", err)
				return exitCodeError{code: code}
			}
			var manifest *schreview.PacketManifest
			if outDir != "" {
				if err := writeReviewJSON(filepath.Join(outDir, "model.json"), model); err != nil {
					fmt.Fprintf(stderr, "error: %v\n", err)
					return exitCodeError{code: schExitGeneral}
				}
				if err := writeReviewJSON(filepath.Join(outDir, "findings.lint.json"), res); err != nil {
					fmt.Fprintf(stderr, "error: %v\n", err)
					return exitCodeError{code: schExitGeneral}
				}
				if !f.noAI {
					if f.resume {
						manifest, _ = schreview.LoadPacketManifest(outDir)
					}
					if manifest == nil {
						pOpts := schreview.PacketOptions{
							MaxPackets:       f.maxPackets,
							PacketTokenLimit: f.packetTokenLimit,
							Focus:            f.focus,
							Scope:            f.scope,
						}
						pkts := schreview.BuildPackets(model, res, pOpts)
						m, wErr := schreview.WritePackets(outDir, pkts, pOpts)
						if wErr != nil {
							fmt.Fprintf(stderr, "error: %v\n", wErr)
							return exitCodeError{code: schExitGeneral}
						}
						manifest = &m
					}
				}
			}
			aiDir := ""
			if outDir != "" {
				aiDir = filepath.Join(outDir, "ai")
			}
			merged, mErr := schreview.MergeFindings(model, res, manifest, schreview.MergeOptions{
				Lang:        f.lang,
				AIDir:       aiDir,
				Scope:       f.scope,
				MaxFindings: f.maxFindings,
				NoAI:        f.noAI,
				Full:        f.full,
				FailPartial: f.failPartial,
			})
			if outDir != "" {
				var shots schreview.CaptureSummary
				if !f.noScreenshots {
					merged.Findings, shots = schreview.CaptureScreenshots(model, merged.Findings, schreview.CaptureOptions{
						OutDir:         outDir,
						MaxScreenshots: f.maxScreenshots,
					})
					merged.Coverage.ScreenshotsOK = shots.Generated
					merged.Coverage.ScreenshotsFailed = shots.Failed
				}
				if err := writeReviewJSON(filepath.Join(outDir, "findings.final.json"), merged); err != nil {
					fmt.Fprintf(stderr, "error: %v\n", err)
					return exitCodeError{code: schExitGeneral}
				}
				if _, _, rErr := schreview.RenderReport(model, merged, shots, schreview.ReportOptions{
					OutDir:        outDir,
					Lang:          f.lang,
					SelfContained: f.selfContained,
					ModelName:     f.model,
					TokensIn:      f.tokensIn,
					TokensOut:     f.tokensOut,
				}); rErr != nil {
					fmt.Fprintf(stderr, "error: render report failed: %v\n", rErr)
					return exitCodeError{code: schExitGeneral}
				}
			}
			emitSchReviewOutput(stdout, f, model, merged.Findings, merged.Coverage, merged.OpenQuestions, outDir)
			var codes []int
			if mErr != nil {
				fmt.Fprintf(stderr, "error: %v\n", mErr)
				codes = append(codes, schReviewErrExitCode(mErr))
			}
			if tc := checkThresholdExit(merged.Findings, f); tc != 0 {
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
		data, err := readUTF8File(from)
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
