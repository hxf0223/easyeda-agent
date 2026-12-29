package app

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
	"github.com/zhoushoujianwork/easyeda-agent/pkg/pcbhs"
)

type pcbHSJobConfig struct {
	Revision        string                  `json:"revision,omitempty"`
	Fanout          *pcbhs.FanoutConfig     `json:"fanout,omitempty"`
	Budget          *pcbhs.BudgetConfig     `json:"budget,omitempty"`
	PlaneWeb        []pcbhs.PlaneWebWindow  `json:"planeWeb,omitempty"`
	SilkProject     string                  `json:"silkProject,omitempty"`
	OutlineMarginMM float64                 `json:"outlineMarginMm,omitempty"`
	OutlineDrills   *pcbhs.OutlineDrillSpec `json:"outlineDrills,omitempty"`
	TolDeg          float64                 `json:"tolDeg,omitempty"`
	Nets            []string                `json:"nets,omitempty"`
}

type pcbHSRoundSpec struct {
	Mode       string            `json:"mode"` // rounded45 | rounded-pair | tune
	Net        string            `json:"net,omitempty"`
	LeftNet    string            `json:"leftNet,omitempty"`
	RightNet   string            `json:"rightNet,omitempty"`
	Layer      int               `json:"layer"`
	WidthMM    float64           `json:"widthMm"`
	GapMM      float64           `json:"gapMm,omitempty"`
	RadiusMM   float64           `json:"radiusMm,omitempty"`
	StraightMM float64           `json:"straightMm,omitempty"`
	MaxDiagMM  *float64          `json:"maxDiagMm,omitempty"`
	Spine      []pcbhs.Point     `json:"spine,omitempty"`
	Jobs       []pcbhs.TuneJob   `json:"jobs,omitempty"`
	PitchesMM  []float64         `json:"pitchesMm,omitempty"`
	RadiiMM    []float64         `json:"radiiMm,omitempty"`
	Limits     *pcbhs.TuneLimits `json:"limits,omitempty"`
}

func readJSONFile[T any](path string) (T, error) {
	var zero T
	raw, err := os.ReadFile(path)
	if err != nil {
		return zero, err
	}
	var out T
	if err := json.Unmarshal(raw, &out); err != nil {
		return zero, fmt.Errorf("decode %s: %w", path, err)
	}
	return out, nil
}

func writeJSONOut(stdout io.Writer, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(stdout, string(b))
	return err
}

func newPcbHsCmd(stdout, stderr io.Writer) *cobra.Command {
	hs := &cobra.Command{
		Use:   "hs",
		Short: "Offline high-speed PCB checks, near-pad fanout gate, and round-arc/tuning tools (mm, y-UP)",
		Long: "Editor-independent high-speed PCB checks operating on `easyeda pcb dump --include-copper` JSON snapshots.\n" +
			"Internally converts mil coordinates to mm (1 mil = 0.0254 mm) and exports playbooks back in mil.\n" +
			"Exit codes: 0=clean, 2=blocking rework/hard failure, 3=review/unsupported/observed items present.",
	}

	// ── acute ─────────────────────────────────────────────────────────────
	{
		var boardPath string
		var asJSON bool
		c := &cobra.Command{
			Use:   "acute",
			Short: "Check same-net, same-layer acute angles, T-taps, crossings, and pad/via outlet pairs",
			Args:  cobra.NoArgs,
			RunE: func(cmd *cobra.Command, args []string) error {
				if boardPath == "" {
					return fmt.Errorf("--board is required")
				}
				board, notes, err := loadHSBoardFromFile(boardPath)
				if err != nil {
					return err
				}
				rep := pcbhs.CheckAcuteAngles(board)
				if asJSON {
					if err := writeJSONOut(stdout, struct {
						pcbhs.AcuteReport
						AdapterNotes []string `json:"adapterNotes,omitempty"`
					}{rep, notes}); err != nil {
						return err
					}
				} else {
					fmt.Fprintf(stdout, "acute: traces=%d contacts=%d outlets=%d blocking=%d review=%d unsupported=%d\n",
						rep.Traces, rep.Contacts, rep.OutletPairs, rep.Blocking, rep.Review, len(rep.Unsupported))
				}
				if rep.Blocking > 0 {
					return exitCodeError{code: 2}
				}
				if rep.Review > 0 || len(rep.Unsupported) > 0 {
					return exitCodeError{code: 3}
				}
				return nil
			},
		}
		c.Flags().StringVar(&boardPath, "board", "", "path to `pcb dump --include-copper` JSON snapshot")
		c.Flags().BoolVar(&asJSON, "json", false, "output structured JSON report")
		hs.AddCommand(c)
	}

	// ── corners ───────────────────────────────────────────────────────────
	{
		var boardPath string
		var tolDeg float64
		var asJSON bool
		c := &cobra.Command{
			Use:   "corners",
			Short: "Check copper polygon exterior and hole rings for right/acute tips and notches",
			Args:  cobra.NoArgs,
			RunE: func(cmd *cobra.Command, args []string) error {
				if boardPath == "" {
					return fmt.Errorf("--board is required")
				}
				board, notes, err := loadHSBoardFromFile(boardPath)
				if err != nil {
					return err
				}
				rep, err := pcbhs.CheckCopperCorners(board, tolDeg)
				if err != nil {
					return err
				}
				if asJSON {
					if err := writeJSONOut(stdout, struct {
						pcbhs.CopperCornerReport
						AdapterNotes []string `json:"adapterNotes,omitempty"`
					}{rep, notes}); err != nil {
						return err
					}
				} else {
					fmt.Fprintf(stdout, "corners: areas=%d tips=%d notches=%d blocking=%d unsupported=%d\n",
						rep.AreasChecked, rep.Tips, rep.Notches, rep.Blocking, len(rep.Unsupported))
				}
				if rep.Blocking > 0 {
					return exitCodeError{code: 2}
				}
				if len(rep.Unsupported) > 0 {
					return exitCodeError{code: 3}
				}
				return nil
			},
		}
		c.Flags().StringVar(&boardPath, "board", "", "path to `pcb dump --include-copper` JSON snapshot")
		c.Flags().Float64Var(&tolDeg, "tol-deg", 0.02, "angular tolerance beyond 90 degrees")
		c.Flags().BoolVar(&asJSON, "json", false, "output structured JSON report")
		hs.AddCommand(c)
	}

	// ── fanout-propose ────────────────────────────────────────────────────
	{
		var boardPath, padRef, cfgPath string
		var widthMM, drillMM, diamMM float64
		var bends, asJSON bool
		var limit int
		c := &cobra.Command{
			Use:   "fanout-propose",
			Short: "Search closest legal off-land via placements for a surface-mount pad (mm)",
			Long: "Config JSON (FanoutConfig, mm): ringGapMm, drillGapMm, copperGapMm, holeCopperMm, holeHoleMm, stepMm, searchMm;\n" +
				"optional: trackViaMm, trackHoleMm, edgeMm, keepoutsMm ([[{x,y}...]]), planeNets, mask {basis,sameMm,foreignMm,leadMm,expansionsMm}, proofs.",
			Args:  cobra.NoArgs,
			RunE: func(cmd *cobra.Command, args []string) error {
				if boardPath == "" || padRef == "" || cfgPath == "" {
					return fmt.Errorf("--board, --pad, and --config are required")
				}
				board, _, err := loadHSBoardFromFile(boardPath)
				if err != nil {
					return err
				}
				cfg, err := readJSONFile[pcbhs.FanoutConfig](cfgPath)
				if err != nil {
					return err
				}
				cands, err := pcbhs.ProposeNearFanout(board, padRef, widthMM, drillMM, diamMM, cfg, bends, nil)
				if err != nil {
					return err
				}
				if limit > 0 && len(cands) > limit {
					cands = cands[:limit]
				}
				if asJSON {
					return writeJSONOut(stdout, map[string]any{"pad": padRef, "count": len(cands), "candidates": cands})
				}
				fmt.Fprintf(stdout, "fanout-propose %s: %d candidate(s)\n", padRef, len(cands))
				for i, cand := range cands {
					fmt.Fprintf(stdout, "  #%d (%s) via=(%.4f, %.4f) ringGap=%.4fmm lead=%.4fmm\n",
						i+1, cand.Kind, cand.XY.X, cand.XY.Y, cand.RingGapMM, cand.LeadMM)
				}
				return nil
			},
		}
		c.Flags().StringVar(&boardPath, "board", "", "path to `pcb dump --include-copper` JSON snapshot")
		c.Flags().StringVar(&padRef, "pad", "", "target pad ref (REF.NUM)")
		c.Flags().Float64Var(&widthMM, "width-mm", 0.15, "escape trace width in mm")
		c.Flags().Float64Var(&drillMM, "drill-mm", 0.20, "via drill diameter in mm")
		c.Flags().Float64Var(&diamMM, "diam-mm", 0.40, "via outer diameter in mm")
		c.Flags().StringVar(&cfgPath, "config", "", "path to FanoutConfig JSON")
		c.Flags().BoolVar(&bends, "bends", false, "include 32-direction 45-degree dogbone bend candidates")
		c.Flags().IntVar(&limit, "limit", 10, "maximum candidates to return")
		c.Flags().BoolVar(&asJSON, "json", false, "output structured JSON")
		hs.AddCommand(c)
	}

	// ── fanout-gate ───────────────────────────────────────────────────────
	{
		var boardPath, cfgPath, netsCSV string
		var skipPlaneNets, asJSON bool
		c := &cobra.Command{
			Use:   "fanout-gate",
			Short: "Audit transition vias for nearest-land compliance and geometry-bound proofs",
			Long: "Config JSON (FanoutConfig, mm): ringGapMm, drillGapMm, copperGapMm, holeCopperMm, holeHoleMm, stepMm, searchMm;\n" +
				"optional: trackViaMm, trackHoleMm, edgeMm, keepoutsMm, planeNets, nets, skipPlaneNets, mask, proofs {geometrySha256,vias[...]}.\n" +
				"Use --skip-plane-nets or --nets to skip plane stitching vias on dense multi-layer boards.",
			Args:  cobra.NoArgs,
			RunE: func(cmd *cobra.Command, args []string) error {
				if boardPath == "" || cfgPath == "" {
					return fmt.Errorf("--board and --config are required")
				}
				board, _, err := loadHSBoardFromFile(boardPath)
				if err != nil {
					return err
				}
				cfg, err := readJSONFile[pcbhs.FanoutConfig](cfgPath)
				if err != nil {
					return err
				}
				if netsCSV != "" {
					for _, n := range strings.Split(netsCSV, ",") {
						if n = strings.TrimSpace(n); n != "" {
							cfg.Nets = append(cfg.Nets, n)
						}
					}
				}
				if skipPlaneNets {
					cfg.SkipPlaneNets = true
				}
				cfg.ProofBaseDir = filepath.Dir(cfgPath)
				rep, err := pcbhs.AssessFanoutGate(board, cfg)
				if err != nil {
					return err
				}
				if asJSON {
					if err := writeJSONOut(stdout, rep); err != nil {
						return err
					}
				} else {
					fmt.Fprintf(stdout, "fanout-gate: vias=%d skipped=%d blocked=%d review=%d sha=%s\n",
						len(rep.Vias), rep.SkippedVias, rep.Blocked, rep.Review, rep.GeometrySHA256[:12])
				}
				if rep.Blocked > 0 {
					return exitCodeError{code: 2}
				}
				if rep.Review > 0 {
					return exitCodeError{code: 3}
				}
				return nil
			},
		}
		c.Flags().StringVar(&boardPath, "board", "", "path to `pcb dump --include-copper` JSON snapshot")
		c.Flags().StringVar(&cfgPath, "config", "", "path to FanoutConfig JSON")
		c.Flags().StringVar(&netsCSV, "nets", "", "comma-separated net filter (empty = all nets)")
		c.Flags().BoolVar(&skipPlaneNets, "skip-plane-nets", false, "skip vias on plane nets (GND/AGND/DGND/VSS, planeNets, poured nets)")
		c.Flags().BoolVar(&asJSON, "json", false, "output structured JSON report")
		hs.AddCommand(c)
	}

	// ── round ─────────────────────────────────────────────────────────────
	{
		var specPath, playbookOut string
		var asJSON bool
		c := &cobra.Command{
			Use:   "round",
			Short: "Generate tangent 45° arcs, concentric diff pairs, or continuous round-crest tuning (mm)",
			Long: "Spec JSON (pcbHSRoundSpec, mm): mode=rounded45|rounded-pair|tune, layer, widthMm, straightMm, maxDiagMm;\n" +
				"  rounded45:    net, radiusMm, spine [{x,y},...]\n" +
				"  rounded-pair: leftNet, rightNet, gapMm, radiusMm, spine [{x,y},...]\n" +
				"  tune:         jobs [{name,layer,widthMm,start,end,extraMm,side,net}], pitchesMm, radiiMm (pitch=2*radius), limits {maxHeightMm,minGapMm,maxSpreadMm,preferredMm,maxLobes}.\n" +
				"Exports a strict `easyeda apply` playbook (version:1, meta, steps) in mil when --playbook is set.",
			Args:  cobra.NoArgs,
			RunE: func(cmd *cobra.Command, args []string) error {
				if specPath == "" {
					return fmt.Errorf("--from is required")
				}
				spec, err := readJSONFile[pcbHSRoundSpec](specPath)
				if err != nil {
					return err
				}
				if spec.StraightMM <= 0 {
					spec.StraightMM = 0.01
				}
				if spec.Layer == 0 {
					spec.Layer = 1
				}
				var routes []pcbhs.RoundedRoute
				var payload any
				switch spec.Mode {
				case "rounded45":
					r, err := pcbhs.MakeRounded45(spec.Spine, spec.WidthMM, spec.RadiusMM, 0, spec.StraightMM, spec.MaxDiagMM)
					if err != nil {
						return err
					}
					r.Net = spec.Net
					routes = []pcbhs.RoundedRoute{r}
					payload = map[string]any{"mode": spec.Mode, "routes": routes}
				case "rounded-pair":
					left, right, err := pcbhs.MakeRoundedPair(spec.Spine, spec.WidthMM, spec.GapMM, spec.RadiusMM, spec.StraightMM, spec.MaxDiagMM)
					if err != nil {
						return err
					}
					left.Net = spec.LeftNet
					right.Net = spec.RightNet
					routes = []pcbhs.RoundedRoute{left, right}
					payload = map[string]any{"mode": spec.Mode, "routes": routes}
				case "tune":
					if spec.Limits == nil {
						return fmt.Errorf("mode=tune requires limits")
					}
					sols, err := pcbhs.FitRoundTune(spec.Jobs, spec.PitchesMM, spec.RadiiMM, *spec.Limits)
					if err != nil {
						return err
					}
					if len(sols) == 0 {
						return fmt.Errorf("no feasible continuous round-crest tuning solution (pitch must equal 2*radius)")
					}
					for _, it := range sols[0].Items {
						routes = append(routes, it.Routes...)
					}
					payload = map[string]any{"mode": spec.Mode, "solutionCount": len(sols), "best": sols[0]}
				default:
					return fmt.Errorf("unsupported round mode %q (expected rounded45|rounded-pair|tune)", spec.Mode)
				}
				if playbookOut != "" {
					pb := roundedLegsToPlaybook(routes, spec.Layer, spec.WidthMM)
					raw, err := json.MarshalIndent(pb, "", "  ")
					if err != nil {
						return err
					}
					if err := os.WriteFile(playbookOut, raw, 0600); err != nil {
						return err
					}
				}
				if asJSON {
					return writeJSONOut(stdout, payload)
				}
				fmt.Fprintf(stdout, "round (%s): %d route(s)", spec.Mode, len(routes))
				if playbookOut != "" {
					fmt.Fprintf(stdout, " -> %s", playbookOut)
				}
				fmt.Fprintln(stdout)
				return nil
			},
		}
		c.Flags().StringVar(&specPath, "from", "", "path to round/tune spec JSON")
		c.Flags().StringVar(&playbookOut, "playbook", "", "optional output path for mil-unit easyeda apply playbook JSON")
		c.Flags().BoolVar(&asJSON, "json", false, "output structured JSON")
		hs.AddCommand(c)
	}

	// ── tune-audit ────────────────────────────────────────────────────────
	{
		var boardPath, netsCSV string
		var asJSON bool
		c := &cobra.Command{
			Use:   "tune-audit",
			Short: "Audit routed nets for flat-crest / trapezoidal tuning segments between like-direction arcs",
			Args:  cobra.NoArgs,
			RunE: func(cmd *cobra.Command, args []string) error {
				if boardPath == "" {
					return fmt.Errorf("--board is required")
				}
				board, _, err := loadHSBoardFromFile(boardPath)
				if err != nil {
					return err
				}
				var nets []string
				for _, n := range strings.Split(netsCSV, ",") {
					if n = strings.TrimSpace(n); n != "" {
						nets = append(nets, n)
					}
				}
				hits := pcbhs.AuditRoundTune(board, nets)
				if asJSON {
					if err := writeJSONOut(stdout, map[string]any{"count": len(hits), "findings": hits}); err != nil {
						return err
					}
				} else {
					fmt.Fprintf(stdout, "tune-audit: %d candidate flat-crest finding(s)\n", len(hits))
				}
				if len(hits) > 0 {
					return exitCodeError{code: 3}
				}
				return nil
			},
		}
		c.Flags().StringVar(&boardPath, "board", "", "path to `pcb dump --include-copper` JSON snapshot")
		c.Flags().StringVar(&netsCSV, "nets", "", "comma-separated net filter (empty = all nets)")
		c.Flags().BoolVar(&asJSON, "json", false, "output structured JSON report")
		hs.AddCommand(c)
	}

	// ── budget ────────────────────────────────────────────────────────────
	{
		var boardPath, cfgPath string
		var asJSON bool
		c := &cobra.Command{
			Use:   "budget",
			Short: "Evaluate multi-segment signal paths, per-layer delay models, and off-path branch stubs",
			Long: "Config JSON (BudgetConfig, mm/ps): basis, paths {<name>:{variant,segments:[{net,startPad,endPad}],correctionMm}},\n" +
				"optional layersZMm {<cadLayerId>:zMm}, models {<pathName>:{basis,layerPsPerMm:{<ordinal>:ps},barrelPsPerMm,extraPs}},\n" +
				"groups [{name,unit(mm|ps),mode(each|mean|absolute|series-lead|longest-branch),members,reference,limit,hard}].\n" +
				"Note: models keys MUST match path names; mode=each requires reference.",
			Args:  cobra.NoArgs,
			RunE: func(cmd *cobra.Command, args []string) error {
				if boardPath == "" || cfgPath == "" {
					return fmt.Errorf("--board and --config are required")
				}
				board, _, err := loadHSBoardFromFile(boardPath)
				if err != nil {
					return err
				}
				cfg, err := readJSONFile[pcbhs.BudgetConfig](cfgPath)
				if err != nil {
					return err
				}
				rep, err := pcbhs.EvaluateBudget(board, cfg)
				if err != nil {
					return err
				}
				if asJSON {
					if err := writeJSONOut(stdout, rep); err != nil {
						return err
					}
				} else {
					fmt.Fprintf(stdout, "budget: measured=%d/%d comparisons=%d hardViolations=%d hardUnresolved=%d outside=%d\n",
						rep.Measured, rep.Requested, rep.Comparisons, len(rep.HardViolations), len(rep.HardUnresolved), rep.Outside)
				}
				if len(rep.HardViolations) > 0 || len(rep.HardUnresolved) > 0 {
					return exitCodeError{code: 2}
				}
				if rep.Outside > 0 || rep.Observed > 0 || len(rep.Unresolved) > 0 || len(rep.UnresolvedBranches) > 0 || len(rep.Ungrouped) > 0 {
					return exitCodeError{code: 3}
				}
				return nil
			},
		}
		c.Flags().StringVar(&boardPath, "board", "", "path to `pcb dump --include-copper` JSON snapshot")
		c.Flags().StringVar(&cfgPath, "config", "", "path to BudgetConfig JSON")
		c.Flags().BoolVar(&asJSON, "json", false, "output structured JSON report")
		hs.AddCommand(c)
	}

	// ── plane-web ─────────────────────────────────────────────────────────
	{
		var boardPath, cfgPath string
		var asJSON bool
		c := &cobra.Command{
			Use:   "plane-web",
			Short: "Screen copper webs between foreign through-via antipads inside declared windows (mm)",
			Long: "Config JSON ([]PlaneWebWindow or {\"planeWeb\":[...]}): name, basis, layer (1-based physical ordinal), net,\n" +
				"boxMm [xmin,ymin,xmax,ymax], minWebMm, radialMm, optional compareMm [...], hard.",
			Args:  cobra.NoArgs,
			RunE: func(cmd *cobra.Command, args []string) error {
				if boardPath == "" || cfgPath == "" {
					return fmt.Errorf("--board and --config are required")
				}
				board, _, err := loadHSBoardFromFile(boardPath)
				if err != nil {
					return err
				}
				raw, err := os.ReadFile(cfgPath)
				if err != nil {
					return err
				}
				var windows []pcbhs.PlaneWebWindow
				if err := json.Unmarshal(raw, &windows); err != nil {
					var wrapped struct {
						PlaneWeb []pcbhs.PlaneWebWindow `json:"planeWeb"`
					}
					if err2 := json.Unmarshal(raw, &wrapped); err2 != nil || len(wrapped.PlaneWeb) == 0 {
						return fmt.Errorf("decode %s: expected []PlaneWebWindow or {\"planeWeb\":[...]}: %w", cfgPath, err)
					}
					windows = wrapped.PlaneWeb
				}
				rep, err := pcbhs.CheckPlaneWeb(board, windows)
				if err != nil {
					return err
				}
				if asJSON {
					if err := writeJSONOut(stdout, rep); err != nil {
						return err
					}
				} else {
					fmt.Fprintf(stdout, "plane-web: windows=%d below=%d trialBelow=%d blocking=%d unresolved=%d\n",
						len(rep.Windows), rep.Below, rep.TrialBelow, len(rep.Blocking), len(rep.Unresolved))
				}
				if len(rep.Blocking) > 0 {
					return exitCodeError{code: 2}
				}
				if rep.Below > 0 || len(rep.Unresolved) > 0 {
					return exitCodeError{code: 3}
				}
				return nil
			},
		}
		c.Flags().StringVar(&boardPath, "board", "", "path to `pcb dump --include-copper` JSON snapshot")
		c.Flags().StringVar(&cfgPath, "config", "", "path to PlaneWebWindow array or {\"planeWeb\":[...]} JSON")
		c.Flags().BoolVar(&asJSON, "json", false, "output structured JSON report")
		hs.AddCommand(c)
	}

	// ── silk-outlines ─────────────────────────────────────────────────────
	{
		var projectPath, boardPath, pcbUUID, windowCSV, drillsPath, svgOut string
		var marginMM float64
		var asJSON bool
		c := &cobra.Command{
			Use:   "silk-outlines",
			Short: "Check component footprint silkscreen outlines and optional via-bore clearance (.epro2/.epru/.epcb2)",
			Long: "Supports single-file archives (.epro2/.epru) and folder-based PCB files (.epcb2).\n" +
				"Multi-PCB archives match --pcb first, then --board capture.documentUuid.\n" +
				"Drills JSON (OutlineDrillSpec): {basis, gapMm, hard} (requires --board, no --window).",
			Args:  cobra.NoArgs,
			RunE: func(cmd *cobra.Command, args []string) error {
				if projectPath == "" {
					return fmt.Errorf("--project is required")
				}
				opts := pcbhs.SilkOutlineOptions{PCB: pcbUUID, MarginMM: marginMM}
				if windowCSV != "" {
					var vals [4]float64
					n, err := fmt.Sscanf(windowCSV, "%f,%f,%f,%f", &vals[0], &vals[1], &vals[2], &vals[3])
					if err != nil || n != 4 {
						return fmt.Errorf("--window must be x0,y0,x1,y1 in mm")
					}
					opts.WindowMM = &vals
				}
				if boardPath != "" {
					b, _, err := loadHSBoardFromFile(boardPath)
					if err != nil {
						return err
					}
					opts.Board = b
				}
				if drillsPath != "" {
					spec, err := readJSONFile[pcbhs.OutlineDrillSpec](drillsPath)
					if err != nil {
						return err
					}
					opts.Drills = &spec
				}
				rep, svg, err := pcbhs.AnalyzeSilkOutlinesFile(projectPath, opts)
				if err != nil {
					return err
				}
				if svgOut != "" && svg != "" {
					if err := os.WriteFile(svgOut, []byte(svg), 0600); err != nil {
						return err
					}
				}
				if asJSON {
					if err := writeJSONOut(stdout, rep); err != nil {
						return err
					}
				} else {
					fmt.Fprintf(stdout, "silk-outlines: checked=%d/%d pairs=%d contacts=%d issues=%d code=%d\n",
						rep.Checked, rep.Components, rep.Pairs, rep.Contacts, len(rep.Issues), rep.Code)
				}
				if rep.Code != 0 {
					return exitCodeError{code: rep.Code}
				}
				return nil
			},
		}
		c.Flags().StringVar(&projectPath, "project", "", "path to EasyEDA Pro .epro2, .epru, or .epcb2 file")
		c.Flags().StringVar(&boardPath, "board", "", "optional `pcb dump --include-copper` snapshot (for --drills / PCB UUID)")
		c.Flags().StringVar(&pcbUUID, "pcb", "", "PCB UUID when archive contains multiple boards")
		c.Flags().Float64Var(&marginMM, "margin-mm", 0.10, "minimum ink-to-ink clearance between distinct components (mm)")
		c.Flags().StringVar(&windowCSV, "window", "", "optional origin filter x0,y0,x1,y1 in mm")
		c.Flags().StringVar(&drillsPath, "drills", "", "optional OutlineDrillSpec JSON (requires --board, no --window)")
		c.Flags().StringVar(&svgOut, "svg", "", "optional output path for side-by-side T/B SVG visualization")
		c.Flags().BoolVar(&asJSON, "json", false, "output structured JSON report")
		hs.AddCommand(c)
	}

	// ── impedance ─────────────────────────────────────────────────────────
	{
		var specPath string
		var asJSON bool
		c := &cobra.Command{
			Use:   "impedance",
			Short: "Estimate 2D quasi-static impedance (ohms) and delay (ps/mm) via pure Go IC(0)-CG",
			Long: "Spec JSON (ImpedanceSpec object or array, mm): w, h, t, er, mask, maskEr;\n" +
				"optional: gap (diff pair), mode (odd|even), coplanar, coverH, coverEr (stripline), step (default 0.004), extent (default 26).",
			Args:  cobra.NoArgs,
			RunE: func(cmd *cobra.Command, args []string) error {
				if specPath == "" {
					return fmt.Errorf("--from is required")
				}
				raw, err := os.ReadFile(specPath)
				if err != nil {
					return err
				}
				var specs []pcbhs.ImpedanceSpec
				var isArray bool
				trimmed := strings.TrimSpace(string(raw))
				if strings.HasPrefix(trimmed, "[") {
					isArray = true
					if err := json.Unmarshal(raw, &specs); err != nil {
						return fmt.Errorf("decode %s: %w", specPath, err)
					}
				} else {
					var single pcbhs.ImpedanceSpec
					if err := json.Unmarshal(raw, &single); err != nil {
						return fmt.Errorf("decode %s: %w", specPath, err)
					}
					specs = []pcbhs.ImpedanceSpec{single}
				}
				results := make([]pcbhs.ImpedanceResult, 0, len(specs))
				for i, sp := range specs {
					res, err := pcbhs.EstimateImpedance(sp)
					if err != nil {
						return fmt.Errorf("spec[%d]: %w", i, err)
					}
					results = append(results, res)
				}
				if asJSON {
					if isArray {
						return writeJSONOut(stdout, results)
					}
					return writeJSONOut(stdout, results[0])
				}
				for i, res := range results {
					fmt.Fprintf(stdout, "impedance[%d] (%s): %.2f ohm (modal %.2f ohm), %.3f ps/mm, epsEff=%.3f, grid=%dx%d, iters=%v\n",
						i, res.Mode, res.Ohm, res.ModalOhm, res.PsPerMM, res.EpsEff, res.Grid[0], res.Grid[1], res.Iterations)
				}
				return nil
			},
		}
		c.Flags().StringVar(&specPath, "from", "", "path to ImpedanceSpec JSON object or array")
		c.Flags().BoolVar(&asJSON, "json", false, "output structured JSON")
		hs.AddCommand(c)
	}

	// ── check (combined gate) ─────────────────────────────────────────────
	{
		var boardPath, cfgPath string
		var asJSON bool
		c := &cobra.Command{
			Use:   "check",
			Short: "Run combined offline high-speed PCB checks (acute, corners, tune-audit, optional fanout/budget/plane-web/silk)",
			Long: "Job JSON (pcbHSJobConfig, optional): revision, fanout, budget, planeWeb, silkProject, outlineMarginMm,\n" +
				"outlineDrills {basis,gapMm,hard}, tolDeg, nets.",
			Args:  cobra.NoArgs,
			RunE: func(cmd *cobra.Command, args []string) error {
				if boardPath == "" {
					return fmt.Errorf("--board is required")
				}
				board, notes, err := loadHSBoardFromFile(boardPath)
				if err != nil {
					return err
				}
				var cfg pcbHSJobConfig
				if cfgPath != "" {
					cfg, err = readJSONFile[pcbHSJobConfig](cfgPath)
					if err != nil {
						return err
					}
				}
				tolDeg := cfg.TolDeg
				if tolDeg <= 0 {
					tolDeg = 0.02
				}
				acute := pcbhs.CheckAcuteAngles(board)
				corners, err := pcbhs.CheckCopperCorners(board, tolDeg)
				if err != nil {
					return err
				}
				tune := pcbhs.AuditRoundTune(board, cfg.Nets)
				var fanout *pcbhs.FanoutGateReport
				if cfg.Fanout != nil {
					cfg.Fanout.ProofBaseDir = filepath.Dir(cfgPath)
					fg, err := pcbhs.AssessFanoutGate(board, *cfg.Fanout)
					if err != nil {
						return err
					}
					fanout = &fg
				}
				var budget *pcbhs.BudgetReport
				if cfg.Budget != nil {
					bg, err := pcbhs.EvaluateBudget(board, *cfg.Budget)
					if err != nil {
						return err
					}
					budget = &bg
				}
				var planeWeb *pcbhs.PlaneWebReport
				if len(cfg.PlaneWeb) > 0 {
					pw, err := pcbhs.CheckPlaneWeb(board, cfg.PlaneWeb)
					if err != nil {
						return err
					}
					planeWeb = &pw
				}
				var silk *pcbhs.SilkOutlineReport
				if cfg.SilkProject != "" {
					silkPath := cfg.SilkProject
					if !filepath.IsAbs(silkPath) && cfgPath != "" {
						silkPath = filepath.Join(filepath.Dir(cfgPath), silkPath)
					}
					margin := cfg.OutlineMarginMM
					if margin <= 0 {
						margin = 0.10
					}
					sr, _, err := pcbhs.AnalyzeSilkOutlinesFile(silkPath, pcbhs.SilkOutlineOptions{
						MarginMM: margin,
						Board:    board,
						Drills:   cfg.OutlineDrills,
					})
					if err != nil {
						return err
					}
					silk = &sr
				}

				blocking := acute.Blocking > 0 || corners.Blocking > 0 ||
					(fanout != nil && fanout.Blocked > 0) ||
					(budget != nil && (len(budget.HardViolations) > 0 || len(budget.HardUnresolved) > 0)) ||
					(planeWeb != nil && len(planeWeb.Blocking) > 0) ||
					(silk != nil && silk.Code == 2)
				review := acute.Review > 0 || len(acute.Unsupported) > 0 ||
					len(corners.Unsupported) > 0 || len(tune) > 0 ||
					(fanout != nil && fanout.Review > 0) ||
					(budget != nil && (budget.Outside > 0 || budget.Observed > 0 || len(budget.Unresolved) > 0 || len(budget.UnresolvedBranches) > 0 || len(budget.Ungrouped) > 0)) ||
					(planeWeb != nil && (planeWeb.Below > 0 || len(planeWeb.Unresolved) > 0)) ||
					(silk != nil && silk.Code == 3)

				verdict := "pass"
				if blocking {
					verdict = "fail"
				} else if review {
					verdict = "review"
				}
				out := map[string]any{
					"verdict": verdict,
					"acute":   acute,
					"corners": corners,
					"tune":    tune,
				}
				if fanout != nil {
					out["fanout"] = fanout
				}
				if budget != nil {
					out["budget"] = budget
				}
				if planeWeb != nil {
					out["planeWeb"] = planeWeb
				}
				if silk != nil {
					out["silkOutlines"] = silk
				}
				if len(notes) > 0 {
					out["adapterNotes"] = notes
				}
				if asJSON {
					if err := writeJSONOut(stdout, out); err != nil {
						return err
					}
				} else {
					fmt.Fprintf(stdout, "pcb hs check: verdict=%s acute(b=%d,r=%d) corners(b=%d) tune=%d\n",
						verdict, acute.Blocking, acute.Review, corners.Blocking, len(tune))
				}
				if blocking {
					return exitCodeError{code: 2}
				}
				if review {
					return exitCodeError{code: 3}
				}
				return nil
			},
		}
		c.Flags().StringVar(&boardPath, "board", "", "path to `pcb dump --include-copper` JSON snapshot")
		c.Flags().StringVar(&cfgPath, "config", "", "optional combined job JSON (fanout, budget, planeWeb, silkProject, outlineDrills, tolDeg, nets)")
		c.Flags().BoolVar(&asJSON, "json", false, "output structured JSON report")
		hs.AddCommand(c)
	}

	_ = stderr
	return hs
}
