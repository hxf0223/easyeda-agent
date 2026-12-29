package app

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/zhoushoujianwork/easyeda-agent/pkg/pcbrouting/negotiated"
	"github.com/zhoushoujianwork/easyeda-agent/pkg/pcbrouting/negotiated/board"
	"github.com/zhoushoujianwork/easyeda-agent/pkg/pcbrouting/negotiated/check"
	"github.com/zhoushoujianwork/easyeda-agent/pkg/pcbrouting/negotiated/geom"
	"github.com/zhoushoujianwork/easyeda-agent/pkg/pcbrouting/negotiated/plane"
	"github.com/zhoushoujianwork/easyeda-agent/pkg/pcbrouting/negotiated/route"
)

// Deliberately independent of the editor and of the plan-apply write path.
func newPCBRouteBatchCmd(stdout, stderr io.Writer) *cobra.Command {
	var input, out, signalLayersFlag string
	var nets, movable []string
	var writePartial bool
	var escapeGuardMil float64
	var opts negotiated.Options
	opts.Rules = route.DefaultRules()
	opts.Rules.ViaD = 0 // 0 uses the board's measured ViaDiameterMil (do not inflate to 24)
	cmd := &cobra.Command{Use: "batch", Args: cobra.NoArgs, Short: "Offline experimental two-layer negotiated routing with optional local rip-up",
		Long:    "Read a complete pcb dump --include-copper (2-layer, or 4-layer whose inner layers are pure reference planes with signals on L1/L2). Route the named nets together. Only movable nets may be additionally rerouted. Prints a JSON summary even for partial search results. Writes a new plan-apply candidate on complete offline success (or a verified conflict-free subset with --write-partial). Never edits the board. Review widths, vias and pours, then require dry-run, approval and native DRC.",
		Example: "  easyeda pcb route batch --board board.json --net PA2 --net PA3 --movable PA1 --width 6 --out candidate.json",
		RunE: func(cmd *cobra.Command, _ []string) error {
			if input == "" || out == "" || len(nets) == 0 {
				return fmt.Errorf("--board, --net and --out are required")
			}
			sigLayers, err := parseBatchSignalLayers(signalLayersFlag)
			if err != nil {
				return err
			}
			if !allFinite(escapeGuardMil) || escapeGuardMil < 0 {
				return fmt.Errorf("--escape-guard must be finite and >= 0")
			}
			if err := pcbRouteOutputSafe(out, []string{input}); err != nil {
				return err
			}
			if _, err := os.Lstat(out); !os.IsNotExist(err) {
				return fmt.Errorf("use a new --out path: %s", out)
			}
			raw, err := readUTF8File(input)
			if err != nil {
				return err
			}
			opts.Movable = movable
			opts.Log = func(f string, a ...any) { fmt.Fprintf(stderr, f, a...) }
			b, meta, err := batchBoardWithOptions(raw, append(append([]string{}, nets...), movable...), &opts, sigLayers)
			if err != nil {
				return err
			}
			protectedPads := 0
			if escapeGuardMil > 0 {
				active := map[string]bool{}
				for _, n := range nets {
					active[n] = true
				}
				for _, n := range movable {
					active[n] = true
				}
				guards := negotiated.ReserveUnroutedFinePitchEscapes(b, active, escapeGuardMil, opts.Rules.Width, opts.Rules.Clr)
				protectedPads = len(guards)
				b.Blocks = append(b.Blocks, guards...)
			}
			var req []negotiated.NetSpec
			for _, n := range nets {
				req = append(req, negotiated.NetSpec{Net: n})
			}
			res, err := negotiated.Solve(b, req, opts)
			if err != nil {
				return err
			}
			if err := cmd.Context().Err(); err != nil {
				return err
			}
			complete := len(res.Plans) == len(req)+len(res.Moved) && len(res.Failed) == 0 && len(res.Violations) == 0
			for _, p := range res.Plans {
				if len(p.Lines) == 0 {
					complete = false
				}
			}
			stampVia := func(plans []route.PlanNet) {
				for i := range plans {
					if !plans[i].Failed {
						plans[i].ViaDiameter = opts.Rules.ViaD
						plans[i].ViaDrill = meta.viaDrillMil
					}
				}
			}
			writePlan := func(plans []route.PlanNet) error {
				data, err := json.MarshalIndent(plans, "", "  ")
				if err != nil {
					return err
				}
				f, err := os.OpenFile(out, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
				if err != nil {
					return err
				}
				_, err = f.Write(data)
				closeErr := f.Close()
				if err != nil || closeErr != nil {
					os.Remove(out)
					if err != nil {
						return err
					}
					return closeErr
				}
				return nil
			}
			status := "incomplete"
			planWritten := false
			partialWritten := false
			writtenNets := 0
			violations := res.Violations
			if complete {
				stampVia(res.Plans)
				if err := writePlan(res.Plans); err != nil {
					return err
				}
				status = "candidate"
				planWritten = true
				writtenNets = len(res.Plans)
			} else if writePartial && len(res.Violations) == 0 && len(res.Lost) == 0 && len(res.Gained) > 0 {
				var routedPlans []route.PlanNet
				strip := map[string]bool{}
				for _, p := range res.Plans {
					if !p.Failed && len(p.Lines) > 0 {
						routedPlans = append(routedPlans, p)
						strip[p.Net] = true
					}
				}
				if len(routedPlans) > 0 {
					partialBoard := b.Clone()
					partialBoard.Strip(strip)
					po := plane.DefaultOptions()
					po.ViaD = opts.Rules.ViaD
					if opts.Classes != nil && opts.Classes.PourClearance > 0 {
						po.Clr = opts.Classes.PourClearance
					}
					limits := check.Limits{Clr: opts.Rules.Clr, ClrTT: opts.Rules.ClrTT, Edge: opts.Rules.Edge, ViaD: opts.Rules.ViaD, Plane: &po, MinWidth: opts.Classes.WidthFor}
					pv := check.Plan(partialBoard, routedPlans, limits)
					if len(pv) == 0 {
						stampVia(routedPlans)
						if err := writePlan(routedPlans); err != nil {
							return err
						}
						status = "partial-candidate"
						planWritten = true
						partialWritten = true
						writtenNets = len(routedPlans)
						fmt.Fprintf(stderr, "batch: wrote partial conflict-free candidate (%d routed net(s), %d failed)\n", writtenNets, len(res.Failed))
					} else {
						violations = pv
						fmt.Fprintf(stderr, "batch: refused --write-partial because subset check found %d violation(s)\n", len(pv))
					}
				}
			}
			summary := map[string]any{
				"status": status, "boardSha256": sha256String(raw),
				"copperLayers": meta.copperLayers, "signalLayers": meta.signalLayers,
				"viaDiameterMil": opts.Rules.ViaD, "viaDrillMil": meta.viaDrillMil,
				"requested": len(nets), "routedRequested": res.Gained,
				"moved": res.Moved, "lost": res.Lost, "rejectedLosses": res.RejectedLosses,
				"failed": res.Failed, "violations": violations, "timedOut": res.TimedOut,
				"planWritten": planWritten, "nativeDRC": "not-run",
			}
			if partialWritten {
				summary["partial"] = true
				summary["writtenNets"] = writtenNets
			}
			if escapeGuardMil > 0 {
				summary["escapeGuardMil"] = escapeGuardMil
				summary["protectedPads"] = protectedPads
			}
			if len(b.InnerPlaneNets) > 0 {
				summary["innerPlaneNets"] = b.InnerPlaneNets
			}
			if err := json.NewEncoder(stdout).Encode(summary); err != nil {
				return err
			}
			if !complete && !partialWritten {
				return fmt.Errorf("incomplete or invalid batch; no plan written")
			}
			return nil
		}}
	f := cmd.Flags()
	f.StringVar(&input, "board", "", "complete 2-layer (or inner-plane 4-layer) board snapshot")
	f.StringVar(&out, "out", "", "new candidate plan file")
	f.StringVar(&signalLayersFlag, "signal-layers", "", "restrict routing layers on 4-layer boards (e.g. 1,2); empty auto-detects pure inner reference planes")
	f.StringArrayVar(&nets, "net", nil, "signal to route (repeatable, replaces this net's copper in the candidate)")
	f.StringArrayVar(&movable, "movable", nil, "additional routed signal allowed to move (repeatable)")
	f.Float64Var(&opts.Rules.Width, "width", 0, "signal width in mil (0 uses measured minimum)")
	f.Float64Var(&opts.Rules.ViaD, "via-dia", 0, "via outer diameter in mil (0 uses measured Via Size rule)")
	f.BoolVar(&writePartial, "write-partial", false, "write a conflict-free routed subset if independent check.Plan passes")
	f.Float64Var(&escapeGuardMil, "escape-guard", 0, "keepout stub length in mil protecting unrouted fine-pitch SMD pad exits (0 disables)")
	f.IntVar(&opts.Seeds, "seeds", 1, "parallel orderings (1-8)")
	f.DurationVar(&opts.Budget, "budget", time.Minute, "negotiation budget; final checks may run longer")
	return cmd
}

type batchBoardMeta struct {
	copperLayers int
	signalLayers []int
	viaDrillMil  float64
}

func parseBatchSignalLayers(spec string) ([]int, error) {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return nil, nil
	}
	parts := strings.Split(spec, ",")
	var out []int
	seen := map[int]bool{}
	for _, p := range parts {
		v, err := strconv.Atoi(strings.TrimSpace(p))
		if err != nil {
			return nil, fmt.Errorf("invalid --signal-layers entry %q", p)
		}
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	sort.Ints(out)
	if len(out) != 2 || out[0] != 1 || out[1] != 2 {
		return nil, fmt.Errorf("unsupported --signal-layers %q: only 1,2 is supported", spec)
	}
	return out, nil
}

func batchBoard(raw []byte, nets []string, o *negotiated.Options) (*board.Board, error) {
	b, _, err := batchBoardWithOptions(raw, nets, o, nil)
	return b, err
}

func batchBoardWithOptions(raw []byte, nets []string, o *negotiated.Options, signalLayers []int) (*board.Board, batchBoardMeta, error) {
	var s boardSnapshot
	var meta batchBoardMeta
	if err := decodePCBRouteJSON(raw, &s, false); err != nil {
		return nil, meta, err
	}
	c, r := s.Copper, s.Rules
	if s.Stackup == nil || s.Outline == nil || s.Outline.Source != "polygon" || s.ComponentsAvailability != "available" || c == nil || r == nil || r.Source != "live" {
		var why []string
		if s.Stackup == nil {
			why = append(why, "missing stackup")
		}
		if s.Outline == nil || s.Outline.Source != "polygon" {
			why = append(why, "missing polygon outline")
		}
		if s.ComponentsAvailability != "available" {
			why = append(why, "components unavailable")
		}
		if c == nil {
			why = append(why, "missing copper")
		}
		if r == nil || r.Source != "live" {
			why = append(why, "missing live rules")
		}
		return nil, meta, fmt.Errorf("need complete measured pcb dump --include-copper (%s)", strings.Join(why, "; "))
	}
	if len(s.Partial) > 0 {
		return nil, meta, fmt.Errorf("snapshot is partial: %s", strings.Join(s.Partial, "; "))
	}
	if s.CopperLayers != s.Stackup.CopperLayerCount {
		return nil, meta, fmt.Errorf("copperLayers=%d disagrees with stackup.copperLayerCount=%d", s.CopperLayers, s.Stackup.CopperLayerCount)
	}
	meta.copperLayers = s.CopperLayers
	var parseOpts board.ParseOptions
	switch s.CopperLayers {
	case 2:
		meta.signalLayers = []int{1, 2}
		if len(signalLayers) > 0 {
			parseOpts.SignalLayers = signalLayers
		}
	case 4:
		// Validate that no routed track or inner-only pad occupies inner layers.
		for _, rawLine := range c.Lines {
			if m, ok := rawLine.(map[string]any); ok {
				if l, ok := asFloatOK(m["layer"]); ok && int(l) != 1 && int(l) != 2 {
					return nil, meta, fmt.Errorf("4-layer batch requires all tracks on L1/L2, found track on layer %d", int(l))
				}
			}
		}
		for _, comp := range s.Components {
			for _, p := range comp.Pads {
				if p.Layer != 1 && p.Layer != 2 && p.Layer != 12 {
					return nil, meta, fmt.Errorf("4-layer batch requires pads on L1/L2/Multi, found %s.%s on layer %d", comp.Designator, p.Number, p.Layer)
				}
			}
		}
		if len(signalLayers) == 0 {
			hasInnerPlane := false
			for _, rawPour := range c.Pours {
				if m, ok := rawPour.(map[string]any); ok {
					if l, ok := asFloatOK(m["layer"]); ok && int(l) != 1 && int(l) != 2 {
						hasInnerPlane = true
						break
					}
				}
			}
			if !hasInnerPlane {
				for _, l := range s.Stackup.Layers {
					if l.ID != 1 && l.ID != 2 && strings.EqualFold(l.Type, "PLANE") {
						hasInnerPlane = true
						break
					}
				}
			}
			if !hasInnerPlane {
				return nil, meta, fmt.Errorf("4-layer board has no detected inner reference plane; pass --signal-layers 1,2 to route on L1/L2 only")
			}
		}
		meta.signalLayers = []int{1, 2}
		parseOpts.SignalLayers = []int{1, 2}
	default:
		return nil, meta, fmt.Errorf("unsupported copper layer count %d (supported: 2, or 4 with pure inner reference planes)", s.CopperLayers)
	}
	if err := validateCrystalFenceContour(s.Outline.Points); err != nil {
		return nil, meta, err
	}
	for _, k := range []string{"routing", "vias", "pours", "regions", "fills"} {
		if c.Availability[k] != "available" {
			return nil, meta, fmt.Errorf("missing %s", k)
		}
	}
	if c.ArcsAvailable == nil || !*c.ArcsAvailable || len(c.Arcs) > 0 || len(c.Regions) > 0 || len(c.Fills) > 0 {
		return nil, meta, fmt.Errorf("batch requires straight tracks without fills or rule regions")
	}
	if issues, _ := pcbRouteGeometryIssues(&s, ""); len(issues) > 0 {
		return nil, meta, issues
	}
	if r.TrackWidthMinMil <= 0 || r.ClearanceMil <= 0 || r.ClearanceTrackTrackMil <= 0 || r.CopperToEdgeMil <= 0 || r.ViaDiameterMil <= 0 || r.ViaDrillMil <= 0 {
		return nil, meta, fmt.Errorf("incomplete measured rules")
	}
	rules := &o.Rules
	if rules.Width == 0 {
		rules.Width = r.TrackWidthMinMil
	}
	if !allFinite(rules.Width) || rules.Width < r.TrackWidthMinMil {
		return nil, meta, fmt.Errorf("invalid or undersized track width")
	}
	if rules.ViaD == 0 {
		rules.ViaD = r.ViaDiameterMil
	}
	if !allFinite(rules.ViaD) || rules.ViaD < r.ViaDiameterMil || rules.ViaD <= r.ViaDrillMil {
		return nil, meta, fmt.Errorf("invalid or undersized via diameter %.2f mil (measured min %.2f mil, drill %.2f mil)", rules.ViaD, r.ViaDiameterMil, r.ViaDrillMil)
	}
	if rules.PadVia > rules.ViaD/2+1 {
		rules.PadVia = rules.ViaD/2 + 1
	}
	meta.viaDrillMil = r.ViaDrillMil
	rules.Clr = math.Max(rules.Clr, r.ClearanceMil)
	rules.ClrTT = math.Max(rules.ClrTT, r.ClearanceTrackTrackMil)
	rules.Edge = math.Max(rules.Edge, r.CopperToEdgeMil)
	// 铜皮网格只有一个间距参数。取参与栅格化的铜面规则中最严格者，
	// 不用线到线间距代替铺铜间距，也不把板边规则混入铜间距。
	const zone = "Copper/Plane Zone"
	clearance := plane.DefaultOptions().Clr
	for _, kind := range []string{"Track", "Via", "SMD Pad", "TH Pad"} {
		clearance = max(clearance, r.SpacingMil[zone+"↔"+kind], r.SpacingMil[kind+"↔"+zone])
	}
	if clearance > plane.DefaultOptions().Clr {
		if o.Classes == nil {
			o.Classes = &board.RuleSet{}
		}
		o.Classes.PourClearance = max(o.Classes.PourClearance, clearance)
	}
	b, err := board.ParseEasyEDAWithOptions(raw, parseOpts)
	if err != nil {
		return nil, meta, err
	}
	wanted := map[string]bool{}
	for _, n := range nets {
		if strings.TrimSpace(n) == "" {
			return nil, meta, fmt.Errorf("empty net")
		}
		wanted[n] = true
	}
	for _, p := range b.Planes {
		if wanted[p.Net] {
			return nil, meta, fmt.Errorf("plane net %s requires separate return-path verification", p.Net)
		}
	}
	for _, n := range b.InnerPlaneNets {
		if wanted[n] {
			return nil, meta, fmt.Errorf("plane net %s requires separate return-path verification", n)
		}
	}
	for _, xs := range [][]any{c.Lines, c.Vias} {
		for _, x := range xs {
			m, ok := x.(map[string]any)
			n, _ := m["net"].(string)
			if !ok {
				return nil, meta, fmt.Errorf("malformed copper")
			}
			if wanted[n] && m["locked"] != false {
				return nil, meta, fmt.Errorf("locked or unknown lock on %s", n)
			}
		}
	}
	for _, h := range s.FootprintHoles {
		g := h.HoleGeometry
		if h.Status != "available" || g == nil || g.Status != "available" || g.Kind != "ROUND" || g.DiameterMil <= 0 || r.HoleToTrackMil <= 0 {
			return nil, meta, fmt.Errorf("unsupported footprint drill")
		}
		d := g.DiameterMil/2 + math.Max(0, r.HoleToTrackMil-rules.Clr)
		b.Blocks = append(b.Blocks, board.Block{Layers: 3, Kind: "cut", Rect: geom.Rect{X0: g.CenterX - d, Y0: g.CenterY - d, X1: g.CenterX + d, Y1: g.CenterY + d}})
	}
	return b, meta, nil
}
