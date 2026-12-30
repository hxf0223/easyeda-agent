package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"

	"github.com/spf13/cobra"
	"github.com/zhoushoujianwork/easyeda-agent/internal/connectivity"
	"github.com/zhoushoujianwork/easyeda-agent/pkg/schreview"
)

// newBomCmd returns the "bom" subcommand group.
func newBomCmd(cfg *appConfig, stdout, stderr io.Writer) *cobra.Command {
	var window string

	bom := &cobra.Command{
		Use:   "bom",
		Short: "BOM export, enrichment, and netlist consistency check",
	}
	bom.PersistentFlags().StringVar(&window, "window", "", "EasyEDA window ID")

	bom.AddCommand(
		newBomExportCmd(cfg, &window, stdout, stderr),
		newBomEnrichCmd(stdout, stderr),
		newBomCheckCmd(cfg, &window, stdout, stderr),
	)
	return bom
}

// ── bom export ────────────────────────────────────────────────────────────
// schematic.export.bom

func newBomExportCmd(cfg *appConfig, window *string, stdout, stderr io.Writer) *cobra.Command {
	var fileType, template, columnsJSON, partsPath, scriptPath string
	var enrich bool

	c := &cobra.Command{
		Use:   "export",
		Short: "Export schematic BOM as csv or xlsx artifact",
		Args:  cobra.NoArgs,
		Long: `Export the schematic BOM as a csv or xlsx artifact.

By default a csv export is enriched in place with LCSC C-numbers (joined from
standard-parts.json by Manufacturer Part) so the "Supplier Part" column is
directly orderable — EasyEDA's own export writes <MPN>.1 there, which is not.
Pass --enrich=false to keep the raw export. Enrichment is csv-only (xlsx is
binary) and best-effort: if it fails the exported file is left un-enriched and
a warning is printed, but the export itself still succeeds.`,
		Example: `  easyeda bom export --type csv
  easyeda bom export --type csv --enrich=false
  easyeda bom export --type xlsx --columns '["designator","value","footprint","lcsc"]'`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if fileType == "" {
				return fmt.Errorf("--type is required (csv or xlsx)")
			}
			payload := map[string]any{"fileType": fileType}
			if template != "" {
				payload["template"] = template
			}
			if columnsJSON != "" {
				var cols []any
				if err := json.Unmarshal([]byte(columnsJSON), &cols); err != nil {
					return fmt.Errorf("invalid --columns json (expected array): %w", err)
				}
				payload["columns"] = cols
			}

			res, err := dispatchCapture(cfg, "schematic.export.bom", *window, payload, stdout)
			if err != nil {
				return err
			}
			// An export that saved no file is a failure whatever --enrich says
			// (#407: run on a PCB tab it reported success with no file).
			bomPath := ""
			for _, a := range res.Artifacts {
				if a.Path != "" {
					bomPath = a.Path
					break
				}
			}
			if bomPath == "" {
				return bomNoFileError(res.Context)
			}
			if !enrich {
				return nil
			}

			// Enrichment joins LCSC C-numbers into a TEXT BOM; xlsx is binary.
			if fileType != "csv" {
				fmt.Fprintf(stderr, "note: --enrich skipped — C-number enrichment is csv-only (got %s); use --type csv for an orderable BOM\n", fileType)
				return nil
			}
			// Best-effort: a missing python / script must NOT fail an
			// already-exported BOM. Warn and keep the raw file.
			if err := enrichBomFile(scriptPath, bomPath, partsPath, stderr); err != nil {
				fmt.Fprintf(stderr, "warning: BOM exported but enrichment failed (file left un-enriched): %v\n", err)
			}
			return nil
		},
	}
	c.Flags().StringVar(&fileType, "type", "", "output file type: csv or xlsx (required)")
	c.Flags().StringVar(&template, "template", "", "BOM template name")
	c.Flags().StringVar(&columnsJSON, "columns", "", `JSON array of column names, e.g. '["designator","value"]'`)
	c.Flags().BoolVar(&enrich, "enrich", true, "enrich csv export in place with LCSC C-numbers (best-effort)")
	c.Flags().StringVar(&partsPath, "parts", "", "path to standard-parts.json (auto-detected if omitted)")
	c.Flags().StringVar(&scriptPath, "script", "", "path to bom-enrich.py (auto-detected if omitted)")
	return c
}

// bomNoFileError explains an export that produced no file. BOM export reads
// the schematic, so the usual cause is that the active document is not one.
func bomNoFileError(ctx *actionContext) error {
	if ctx != nil && ctx.DocumentType != "" && ctx.DocumentType != "schematic" {
		return fmt.Errorf("BOM export produced no file: the active document is a %s (%s), but BOM export reads the schematic; switch to a schematic page (`easyeda doc ls`, `easyeda doc switch <uuid>`) and retry", ctx.DocumentType, ctx.DocumentUUID)
	}
	return fmt.Errorf("BOM export produced no file; check that a schematic page of the target project is active (`easyeda health`, `easyeda doc ls`) and retry")
}

// enrichBomFile rewrites a text BOM in place, joining LCSC C-numbers from
// standard-parts.json via bom-enrich.py. Best-effort: callers treat a returned
// error as non-fatal (the raw export already succeeded). The script's
// human-readable match report goes to stderr so stdout stays the action JSON.
func enrichBomFile(scriptOverride, bomPath, partsPath string, stderr io.Writer) error {
	script, err := findBomEnrichScript(scriptOverride)
	if err != nil {
		return err
	}
	cmdArgs := []string{bomPath, "--out", bomPath}
	if partsPath != "" {
		cmdArgs = append(cmdArgs, "--parts", partsPath)
	}
	py, err := pythonCommand(script, cmdArgs...)
	if err != nil {
		return err
	}
	py.Stdout = stderr // match report -> stderr, never the BOM file or action JSON
	py.Stderr = stderr
	return py.Run()
}

// ── bom enrich ────────────────────────────────────────────────────────────
// Shell out to bom-enrich.py

func newBomEnrichCmd(stdout, stderr io.Writer) *cobra.Command {
	var outFile, scriptPath string

	c := &cobra.Command{
		Use:   "enrich <bom.tsv>",
		Short: "Enrich a BOM TSV with LCSC C-numbers via bom-enrich.py",
		Args:  cobra.ExactArgs(1),
		Example: `  easyeda bom enrich bom.tsv
  easyeda bom enrich bom.tsv --out enriched.tsv
  easyeda bom enrich bom.tsv --script /path/to/bom-enrich.py`,
		RunE: func(cmd *cobra.Command, args []string) error {
			script, err := findBomEnrichScript(scriptPath)
			if err != nil {
				return err
			}

			cmdArgs := []string{args[0]}
			if outFile != "" {
				cmdArgs = append(cmdArgs, "--out", outFile)
			}

			py, err := pythonCommand(script, cmdArgs...)
			if err != nil {
				return err
			}
			py.Stdin = os.Stdin
			py.Stdout = stdout
			py.Stderr = stderr
			if err := py.Run(); err != nil {
				// exec.ExitError is already descriptive; wrap only generic errors.
				var exitErr *exec.ExitError
				if errors.As(err, &exitErr) {
					return errActionFailed // script printed its own error to stderr
				}
				return fmt.Errorf("bom-enrich: %w", err)
			}
			return nil
		},
	}
	c.Flags().StringVar(&outFile, "out", "", "output file path (default: stdout)")
	c.Flags().StringVar(&scriptPath, "script", "", "path to bom-enrich.py (auto-detected if omitted)")
	return c
}

// findBomEnrichScript resolves the bom-enrich.py script path (see
// resolveEnrichScript for the probe order).
func findBomEnrichScript(override string) (string, error) {
	return resolveEnrichScript(override)
}

// ── bom check ─────────────────────────────────────────────────────────────

func newBomCheckCmd(cfg *appConfig, window *string, stdout, stderr io.Writer) *cobra.Command {
	var bomPath, netlistPath, fromPath string
	var asJSON, digest, strict bool

	c := &cobra.Command{
		Use:          "check",
		Short:        "Check BOM consistency against a schematic netlist (.enet) or Connectivity IR",
		Args:         cobra.NoArgs,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if bomPath == "" {
				return fmt.Errorf("--bom is required")
			}
			var model *schreview.Model
			switch {
			case netlistPath != "":
				m, err := schreview.ParseNetlistFile(netlistPath, schreview.ParseOptions{})
				if err != nil {
					fmt.Fprintf(stderr, "error: %v\n", err)
					return exitCodeError{code: schReviewErrExitCode(err)}
				}
				model = m
			case fromPath != "":
				raw, err := readUTF8File(fromPath)
				if err != nil {
					fmt.Fprintf(stderr, "error: read --from %s: %v\n", fromPath, err)
					return exitCodeError{code: schExitInput}
				}
				var doc connectivity.Document
				if err := json.Unmarshal(raw, &doc); err != nil {
					fmt.Fprintf(stderr, "error: parse --from %s: %v\n", fromPath, err)
					return exitCodeError{code: schExitParse}
				}
				m, err := schreview.FromConnectivityDocument(doc)
				if err != nil {
					fmt.Fprintf(stderr, "error: %v\n", err)
					return exitCodeError{code: schReviewErrExitCode(err)}
				}
				model = m
			default:
				netRes, err := requestActionTimed(cfg, "schematic.export.netlist", *window, map[string]any{
					"fileName":    "design",
					"netlistType": "JLCEDA",
				}, schReviewCollectTimeout)
				if err != nil {
					var ae *actionError
					if errors.As(err, &ae) && ae.Code == "PRECONDITION_REFUSED" {
						fmt.Fprintf(stderr, "error: %s\n", ae.Message)
						return exitCodeError{code: schExitInput}
					}
					fmt.Fprintf(stderr, "error: live netlist export failed: %v\n", err)
					return exitCodeError{code: schExitConn}
				}
				netBytes, err := readArtifactBytes(netRes)
				if err != nil || len(netBytes) == 0 {
					fmt.Fprintf(stderr, "error: live netlist export returned no file: %v\n", err)
					return exitCodeError{code: schExitConn}
				}
				tmpFile, err := os.CreateTemp("", "easyeda-bom-check-*.enet")
				if err != nil {
					return exitCodeError{code: schExitGeneral}
				}
				tmpPath := tmpFile.Name()
				_, _ = tmpFile.Write(netBytes)
				_ = tmpFile.Close()
				defer os.Remove(tmpPath)
				m, err := schreview.ParseNetlistFile(tmpPath, schreview.ParseOptions{})
				if err != nil {
					fmt.Fprintf(stderr, "error: %v\n", err)
					return exitCodeError{code: schReviewErrExitCode(err)}
				}
				model = m
			}

			bomData := schreview.ReadBomFile(bomPath)
			res := schreview.CompareBOM(model, bomData)
			if !res.Available {
				fmt.Fprintf(stderr, "error: BOM unavailable (%s): %v\n", res.Reason, res.Warnings)
				return exitCodeError{code: schExitInput}
			}

			if digest {
				writeSchBomDigest(stdout, res)
			} else if asJSON {
				enc, err := json.MarshalIndent(res, "", "  ")
				if err != nil {
					return err
				}
				fmt.Fprintln(stdout, string(enc))
			} else {
				fmt.Fprintf(stdout, "bom check: %d issue(s), %d warning(s) (delimiter=%q, rows=%d)\n",
					len(res.Issues), len(res.Warnings), bomData.Delimiter, len(bomData.Rows))
				for _, w := range res.Warnings {
					fmt.Fprintf(stdout, "  WARN  %s\n", w)
				}
				for _, is := range res.Issues {
					fmt.Fprintf(stdout, "  %-18s %s\n", is.Kind, is.Detail)
				}
			}

			if len(res.Issues) > 0 || (strict && len(res.Warnings) > 0) {
				return exitCodeError{code: schExitThreshold}
			}
			return nil
		},
	}
	c.Flags().StringVar(&bomPath, "bom", "", "BOM file path (TSV/CSV/semicolon; UTF-8/UTF-16/GBK)")
	c.Flags().StringVar(&netlistPath, "netlist", "", "JLCEDA .enet netlist path")
	c.Flags().StringVar(&fromPath, "from", "", "offline Connectivity IR v1.4 JSON path")
	c.Flags().BoolVar(&asJSON, "json", false, "output structured JSON report")
	c.Flags().BoolVar(&digest, "digest", false, "output <5KB sanitized summary without long hex IDs")
	c.Flags().BoolVar(&strict, "strict", false, "treat warnings as failures")
	return c
}

func writeSchBomDigest(w io.Writer, res schreview.BomCompareResult) {
	counts := map[string]int{}
	for _, is := range res.Issues {
		counts[is.Kind]++
	}
	type sample struct {
		Kind   string `json:"kind"`
		Detail string `json:"detail"`
	}
	samples := make([]sample, 0, min(len(res.Issues), 10))
	for _, is := range res.Issues {
		if len(samples) >= 10 {
			break
		}
		samples = append(samples, sample{
			Kind:   is.Kind,
			Detail: truncateDigestText(sanitizeHexIDs(is.Detail), 120),
		})
	}
	build := func(lim int, compact bool) []byte {
		s := samples
		if lim < len(s) {
			s = s[:lim]
		}
		payload := struct {
			Available bool           `json:"available"`
			Issues    int            `json:"issues"`
			Warnings  int            `json:"warnings"`
			ByKind    map[string]int `json:"byKind"`
			Samples   []sample       `json:"samples,omitempty"`
		}{
			Available: res.Available,
			Issues:    len(res.Issues),
			Warnings:  len(res.Warnings),
			ByKind:    counts,
			Samples:   s,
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
		out = build(lim, false)
		if len(out) <= pcbDigestMaxBytes {
			break
		}
	}
	if len(out) > pcbDigestMaxBytes {
		out = build(0, true)
	}
	fmt.Fprintln(w, sanitizeHexIDs(string(out)))
}
