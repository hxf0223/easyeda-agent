package app

// cmd_pcb_tidy.go — `easyeda pcb tidy`：一键整理布局（推开重叠、留够装配间距、
// 收紧松散小件）。纯计算核在 pcb_tidy.go；本文件只负责读板、落笔、复核与回滚，
// 落笔/回滚复用 refine 的同一套 helper。

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"strings"

	"github.com/spf13/cobra"
)

type pcbTidyReport struct {
	OK      bool        `json:"ok"`
	DryRun  bool        `json:"dryRun"`
	Source  string      `json:"source"` // live | file
	Plan    pcbTidyPlan `json:"plan"`
	Applied int         `json:"applied"`
	// 落笔后的新回读复核（dry-run 为空）。
	ConflictsReadback *int     `json:"conflictsReadback,omitempty"`
	BlockingReadback  *int     `json:"blockingReadback,omitempty"`
	FindingsBefore    *int     `json:"checkFindingsBefore,omitempty"`
	FindingsAfter     *int     `json:"checkFindingsAfter,omitempty"`
	RolledBack        bool     `json:"rolledBack,omitempty"`
	RollbackReason    string   `json:"rollbackReason,omitempty"`
	RollbackCauses    []string `json:"rollbackCauses,omitempty"`
	CheckLimitations  []string `json:"checkLimitations,omitempty"`
	Restored          int      `json:"restored,omitempty"`
	Errors            []string `json:"errors,omitempty"`
	Summary           string   `json:"summary"`
	Next              string   `json:"next,omitempty"`
}

func newPcbTidyCmd(cfg *appConfig, window *string, stdout, stderr io.Writer) *cobra.Command {
	var (
		apply, asJSON, noCompact, moveConnectors, includeLocked, breakGroup, allowRouted bool
		gap, maxShift                                                                    float64
		fixed, boardPath                                                                 string
	)
	c := &cobra.Command{
		Use:   "tidy",
		Short: "一键整理布局：推开重叠、留够焊接间距、收紧松散小件（默认 dry-run，--apply 写入并复核）",
		Long: `布局完成后的一键整理。判据是器件的完整包络（渲染 bbox，含丝印外框与位号），
同装配面相邻包络至少留 --gap（默认 20mil = 0.5mm；项目设置了手焊 assembly
profile 且其 minGap 更大时取大）。layout-lint 的 overlap/tight 按焊盘判，
外框/本体互相压住它不报 —— 本命令就是修这一类的。

步骤（确定性，只平移不旋转）：
  1. 推开：冲突对沿穿透较小的轴最小推开，小件多让、大件少让，留在板框内；
  2. 收紧：非连接器、非主芯片的小件沿同网邻居方向走到最近的合法位置
     （--no-compact 关闭）；
  3. 落 5mil 格；单件位移超 --max-shift 的整件留在原位并报告；
  4. 用 layout-lint 同一纯核复算，任何 move 新引入短路/重叠/出板框即撤回。

不动的件：编辑器里锁定的件、虚拟 pcb group 成员、连接器与安装孔（板边定位件，
--move-connectors 放开）、--fixed 列出的位号。lint 判为有意堆叠（altFit）
和连接器壳下垫件的成对关系不拆。

--apply 写入后重新回读：包络冲突、blocking、pcb check finding 任一变坏即按步
回滚并回读证实。已有走线的板默认拒绝写入（搬件会扯断走线），确需整理用
--allow-routed。写入成功后仍须保存 → 重载 → 新回读 → layout-lint/预览复核。

--board <dump.json> 对 pcb dump 离线出方案（只读，不能与 --apply 同用）。`,
		Example: `  easyeda pcb tidy                       # 看方案（不写入）
  easyeda pcb tidy --apply               # 写入并复核
  easyeda pcb tidy --gap 40 --apply      # 手焊：包络留 1mm
  easyeda pcb tidy --board dump.json --json`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			opts := defaultPcbTidyOpts()
			opts.Compact = !noCompact
			opts.MoveConnectors = moveConnectors
			if maxShift > 0 {
				opts.MaxShiftMil = maxShift
			}
			opts.Fixed = map[string]string{}
			for _, d := range strings.Split(fixed, ",") {
				if d = strings.ToUpper(strings.TrimSpace(d)); d != "" {
					opts.Fixed[d] = "--fixed"
				}
			}
			rep := pcbTidyReport{DryRun: !apply}
			var err error
			if boardPath != "" {
				if apply {
					return fmt.Errorf("--board is offline planning only; drop --apply or drop --board")
				}
				if gap > 0 {
					opts.GapMil = gap
				}
				rep, err = runPcbTidyFile(boardPath, opts)
			} else {
				opts.GapMil = resolveTidyGap(cfg, *window, gap, stderr)
				for k, v := range loadPcbGroupFixed(cfg, *window, "pcb tidy", breakGroup, stderr) {
					opts.Fixed[strings.ToUpper(k)] = v
				}
				rep, err = runPcbTidyLive(cfg, *window, opts, apply, includeLocked, allowRouted, stderr)
			}
			if err != nil {
				return err
			}
			if asJSON {
				enc := json.NewEncoder(stdout)
				enc.SetIndent("", "  ")
				if eerr := enc.Encode(map[string]any{"tidy": rep}); eerr != nil {
					return eerr
				}
			} else {
				renderPcbTidy(rep, stdout)
			}
			if rep.RolledBack {
				return fmt.Errorf("pcb tidy rolled back: %s", rep.Summary)
			}
			return nil
		},
	}
	c.Flags().BoolVar(&apply, "apply", false, "write the moves, then re-read and verify (default: plan only)")
	c.Flags().BoolVar(&asJSON, "json", false, "emit the report as JSON")
	c.Flags().Float64Var(&gap, "gap", 0, "min gap between full part envelopes in mil (default 20 = 0.5mm, or the assembly profile's min-gap when larger)")
	c.Flags().Float64Var(&maxShift, "max-shift", 0, "per-part displacement budget in mil (default 400); parts needing more stay in place")
	c.Flags().BoolVar(&noCompact, "no-compact", false, "only clear overlaps/spacing; do not pull loose parts toward their neighbours")
	c.Flags().StringVar(&fixed, "fixed", "", "comma-separated designators that must not move")
	c.Flags().BoolVar(&moveConnectors, "move-connectors", false, "allow moving connectors and mounting holes (default: they are edge-placed anchors)")
	c.Flags().BoolVar(&includeLocked, "include-locked", false, "also move parts locked in the editor")
	c.Flags().BoolVar(&breakGroup, "break-group", false, "let tidy move virtual `pcb group` members individually")
	c.Flags().BoolVar(&allowRouted, "allow-routed", false, "allow --apply on a board that already has tracks (moving parts breaks them)")
	c.Flags().StringVar(&boardPath, "board", "", "offline: plan on a `pcb dump` JSON instead of the live board")
	return c
}

// resolveTidyGap：显式 --gap 优先；否则默认 20mil 与 assembly profile minGap 取大。
func resolveTidyGap(cfg *appConfig, window string, gap float64, stderr io.Writer) float64 {
	if gap > 0 {
		return gap
	}
	out := tidyDefaultGapMil
	if project, err := resolveStageProject(cfg, window); err == nil {
		if st, serr := loadPcbStageState(project); serr == nil && st != nil && st.Assembly != nil && st.Assembly.MinGapMil > out {
			out = st.Assembly.MinGapMil
			fmt.Fprintf(stderr, "pcb tidy: using assembly profile %q min-gap %.1f mil\n", st.Assembly.Profile, out)
		}
	}
	return out
}

func runPcbTidyFile(path string, opts pcbTidyOpts) (pcbTidyReport, error) {
	f, err := os.Open(path)
	if err != nil {
		return pcbTidyReport{}, err
	}
	defer f.Close()
	snap, err := loadBoardSnapshotFile(f)
	if err != nil {
		return pcbTidyReport{}, err
	}
	rep := pcbTidyReport{OK: true, DryRun: true, Source: "file", Plan: planPcbTidy(snap, opts)}
	rep.Summary = tidySummary(&rep)
	return rep, nil
}

func runPcbTidyLive(cfg *appConfig, window string, opts pcbTidyOpts, apply, includeLocked, allowRouted bool, stderr io.Writer) (pcbTidyReport, error) {
	rep := pcbTidyReport{DryRun: !apply, Source: "live"}
	if !apply {
		defer setDispatchDryRun(true)()
	}
	snap, err := fetchBoardSnapshot(cfg, window, boardSnapshotOpts{withRules: true})
	if err != nil {
		if isStaleRead(err) {
			return rep, fmt.Errorf("%w —— %s", err, staleReadNextStep("pcb tidy 的入口板面快照"))
		}
		return rep, err
	}
	immovable, _ := buildImmovableSet(snap, includeLocked)
	for k, v := range immovable {
		opts.Fixed[k] = v
	}
	rep.Plan = planPcbTidy(snap, opts)
	if snap.RoutedLines != nil && *snap.RoutedLines > 0 {
		rep.Plan.Warnings = append(rep.Plan.Warnings, fmt.Sprintf("board already has %d track segment(s); moving parts breaks them", *snap.RoutedLines))
		if apply && !allowRouted && len(rep.Plan.Moves) > 0 {
			return rep, fmt.Errorf("refusing --apply: the board already has %d track segment(s) and moving parts would break them — tidy before routing, or pass --allow-routed and re-route", *snap.RoutedLines)
		}
	}
	if !apply || len(rep.Plan.Moves) == 0 {
		rep.OK = true
		rep.Summary = tidySummary(&rep)
		if len(rep.Plan.Moves) > 0 {
			rep.Next = "review the plan, then re-run with --apply"
		}
		return rep, nil
	}

	beforeRes := measureGateableFindings(cfg, window, "pcb tidy · 写入前 check 基线", stderr)
	before := beforeRes.Count
	rep.FindingsBefore = &before
	moves, rejects := budgetMoves(rep.Plan.Moves, map[string]string{}, 0)
	for _, r := range rejects {
		rep.Errors = append(rep.Errors, r)
	}
	attempted, applied, aerr := applyRefineMoves(cfg, window, moves, stderr)
	rep.Applied = applied
	rollback := func(reason string, causes ...string) (pcbTidyReport, error) {
		rep.RolledBack = true
		rep.RollbackReason = reason
		rep.RollbackCauses = uniqueStrings(causes)
		rep.Summary = reason
		if len(rep.RollbackCauses) > 0 {
			rep.Summary += " (" + joinCapped(rep.RollbackCauses, 5) + ")"
		}
		var errs []string
		rep.Restored, errs = rollbackRefineMoves(cfg, window, attempted, stderr)
		rep.Errors = append(rep.Errors, errs...)
		return rep, nil
	}
	if aerr != nil {
		return rollback("apply failed: "+aerr.Error(), aerr.Error())
	}

	newSnap, ferr := fetchBoardSnapshot(staleReadOptIn(cfg, "pcb tidy · 写入后回读"), window, boardSnapshotOpts{withRules: true})
	if ferr != nil {
		return rollback("post-apply re-read failed: "+ferr.Error(), ferr.Error())
	}
	if miss := tidyReadbackMismatch(newSnap, moves); len(miss) > 0 {
		return rollback("readback does not match the written poses: "+strings.Join(miss, "; "), miss...)
	}
	check := planPcbTidy(newSnap, pcbTidyOpts{GapMil: opts.GapMil, MaxShiftMil: opts.MaxShiftMil, Fixed: opts.Fixed, MoveConnectors: opts.MoveConnectors})
	conf, blk := len(check.ConflictsBefore), check.BlockingBefore
	rep.ConflictsReadback, rep.BlockingReadback = &conf, &blk
	afterRes := measureGateableFindings(cfg, window, "pcb tidy · 写入后 check 复核", stderr)
	after := afterRes.Count
	rep.FindingsAfter = &after

	// D-15: on unrouted boards, Hole↔Track / footprint-drill unknown items are
	// unrelated to tracks; record them transparently as skipped limitations
	// rather than rejecting the layout verification.
	unrouted := snap.RoutedLines == nil || *snap.RoutedLines == 0
	if unrouted && (beforeRes.Incomplete || afterRes.Incomplete) {
		var skipped []string
		for _, lim := range append(append([]string(nil), beforeRes.Limitations...), afterRes.Limitations...) {
			if tidyIsHoleTrackLimitation(lim) {
				skipped = append(skipped, lim)
			}
		}
		skipped = uniqueStrings(skipped)
		if len(skipped) > 0 {
			rep.CheckLimitations = skipped
			rep.Plan.Warnings = append(rep.Plan.Warnings,
				"unrouted board: skipped track-related hole clearance limitations and compared known layout metrics: "+joinCapped(skipped, 4))
		}
	}

	switch {
	case blk > rep.Plan.BlockingBefore:
		causes := tidyBlockingCauses(newSnap, 5)
		return rollback(fmt.Sprintf("rolled back: blocking findings rose %d → %d on readback", rep.Plan.BlockingBefore, blk), causes...)
	case conf > len(rep.Plan.ConflictsBefore):
		causes := tidyNewConflictCauses(rep.Plan.ConflictsBefore, check.ConflictsBefore, 5)
		return rollback(fmt.Sprintf("rolled back: envelope conflicts rose %d → %d on readback", len(rep.Plan.ConflictsBefore), conf), causes...)
	case before < 0 || after < 0:
		var causes []string
		if before < 0 && beforeRes.Err != nil {
			msg := "before check failed: " + beforeRes.Err.Error()
			causes = append(causes, msg)
			rep.Errors = append(rep.Errors, msg)
		}
		if after < 0 && afterRes.Err != nil {
			msg := "after check failed: " + afterRes.Err.Error()
			causes = append(causes, msg)
			rep.Errors = append(rep.Errors, msg)
		}
		return rollback(fmt.Sprintf("rolled back: pcb check unreadable (before=%d after=%d) — cannot verify the moves did no harm", before, after), causes...)
	case after > before:
		deltas, causes := tidyGateableRegressionCauses(beforeRes, afterRes, 5)
		reason := fmt.Sprintf("rolled back: pcb check findings rose %d → %d", before, after)
		if len(deltas) > 0 {
			reason += " [" + strings.Join(deltas, ", ") + "]"
		}
		return rollback(reason, causes...)
	}
	rep.OK = true
	rep.Summary = tidySummary(&rep)
	rep.Next = "save → reload → fresh readback, then `pcb layout-lint` and a board preview before routing"
	return rep, nil
}

func tidyIsHoleTrackLimitation(lim string) bool {
	return strings.Contains(lim, "Hole↔Track") || strings.Contains(lim, "footprint drill")
}

func tidyBlockingCauses(snap *boardSnapshot, limit int) []string {
	if snap == nil {
		return nil
	}
	outline := outlineBBoxOf(snap)
	minGap := 0.0
	if snap.Rules != nil {
		minGap = snap.Rules.toPcbRules().clearanceMil
	}
	comps, pads := snap.toLayoutComps()
	lint := analyzePcbLayout(comps, pads, outline, minGap)
	var out []string
	for _, s := range lint.Shorts {
		out = append(out, fmt.Sprintf("short: %s (%s) ↔ %s (%s) on %s overlap %.1f×%.1f mil", s.A, s.NetA, s.B, s.NetB, s.Layer, s.OvX, s.OvY))
		if len(out) >= limit {
			return out
		}
	}
	for _, f := range lint.Overlaps {
		out = append(out, fmt.Sprintf("overlap: %s ↔ %s overlap %.1f×%.1f mil", f.A, f.B, f.OvX, f.OvY))
		if len(out) >= limit {
			return out
		}
	}
	for _, f := range lint.OutsideOutline {
		out = append(out, fmt.Sprintf("off-board: %s (side %s, gap %.1f mil)", f.A, f.Side, f.Gap))
		if len(out) >= limit {
			return out
		}
	}
	return out
}

func tidyNewConflictCauses(before, after []pcbTidyConflict, limit int) []string {
	seen := make(map[string]bool, len(before))
	for _, c := range before {
		seen[tidyPairKey(c.A, c.B)] = true
	}
	var out []string
	for _, c := range after {
		if seen[tidyPairKey(c.A, c.B)] {
			continue
		}
		out = append(out, fmt.Sprintf("%s ↔ %s (gap %.1f mil)", c.A, c.B, c.Gap))
		if len(out) >= limit {
			break
		}
	}
	return out
}

func tidyGateableKey(f pcbCheckFinding) string {
	return fmt.Sprintf("%s|%s|%s|%s|%s", f.Level, f.Type, f.Designator, f.Net, f.Message)
}

func tidyIsGateableFinding(f pcbCheckFinding) bool {
	if strings.EqualFold(f.Level, "ERROR") {
		return true
	}
	switch f.Type {
	case "power-not-poured", "width-under-spec", "silk-over-pad":
		return true
	}
	return false
}

func tidyGateableRegressionCauses(before, after gateableCheckResult, limit int) (deltas, causes []string) {
	addDelta := func(name string, b, a int) {
		if a > b {
			deltas = append(deltas, fmt.Sprintf("%s %d→%d", name, b, a))
		}
	}
	addDelta("errors", before.Breakdown.Errors, after.Breakdown.Errors)
	addDelta("powerNotPoured", before.Breakdown.PowerNotPoured, after.Breakdown.PowerNotPoured)
	addDelta("widthUnderSpec", before.Breakdown.WidthUnderSpec, after.Breakdown.WidthUnderSpec)
	addDelta("silkOverPad", before.Breakdown.SilkOverPad, after.Breakdown.SilkOverPad)

	counts := map[string]int{}
	for _, f := range before.Findings {
		if tidyIsGateableFinding(f) {
			counts[tidyGateableKey(f)]++
		}
	}
	for _, f := range after.Findings {
		if !tidyIsGateableFinding(f) {
			continue
		}
		k := tidyGateableKey(f)
		if counts[k] > 0 {
			counts[k]--
			continue
		}
		target := f.Designator
		if target == "" {
			target = f.Net
		}
		if target != "" {
			causes = append(causes, fmt.Sprintf("%s (%s): %s", f.Type, target, f.Message))
		} else {
			causes = append(causes, fmt.Sprintf("%s: %s", f.Type, f.Message))
		}
		if len(causes) >= limit {
			break
		}
	}
	if after.Incomplete && len(after.Limitations) > 0 {
		for _, lim := range after.Limitations {
			causes = append(causes, "incomplete: "+lim)
		}
	}
	return deltas, causes
}

// tidyReadbackMismatch 核对回读坐标与写入值一致（0.05mil 内）。
func tidyReadbackMismatch(snap *boardSnapshot, moves []refineMove) []string {
	byID := map[string]boardComp{}
	for _, c := range snap.Components {
		byID[c.ID] = c
	}
	var out []string
	for _, m := range moves {
		c, ok := byID[m.ID]
		if !ok {
			out = append(out, m.Designator+" missing")
			continue
		}
		if math.Abs(c.X-m.ToX) > refineCoordEps || math.Abs(c.Y-m.ToY) > refineCoordEps {
			out = append(out, fmt.Sprintf("%s at (%.2f,%.2f) not (%.2f,%.2f)", m.Designator, c.X, c.Y, m.ToX, m.ToY))
		}
	}
	return out
}

func tidySummary(rep *pcbTidyReport) string {
	p := rep.Plan
	var b strings.Builder
	if rep.DryRun {
		b.WriteString("plan only — ")
	}
	fmt.Fprintf(&b, "envelope conflicts %d → %d (gap %.0f mil), %d part(s) to move",
		len(p.ConflictsBefore), len(p.ConflictsAfter), p.GapMil, len(p.Moves))
	if !rep.DryRun {
		fmt.Fprintf(&b, ", %d applied", rep.Applied)
		if rep.ConflictsReadback != nil {
			fmt.Fprintf(&b, ", readback conflicts %d", *rep.ConflictsReadback)
		}
	}
	if p.SpreadBefore > 0 {
		fmt.Fprintf(&b, "; neighbour distance %.0f → %.0f mil", p.SpreadBefore, p.SpreadAfter)
	}
	if len(p.Kept) > 0 {
		fmt.Fprintf(&b, "; %d part(s) kept in place by guards", len(p.Kept))
	}
	return b.String()
}

func renderPcbTidy(rep pcbTidyReport, w io.Writer) {
	head := "一键整理布局"
	if rep.DryRun {
		head += "（只出方案，未写入；加 --apply 写入）"
	}
	p := rep.Plan
	fmt.Fprintf(w, "\n%s\n%s\n", head, strings.Repeat("─", 72))
	fmt.Fprintf(w, "包络间距 %.0f mil · %d 件 · 可动 %d 件\n", p.GapMil, p.Components, p.Movable)
	fmt.Fprintf(w, "重叠/太挤 %d → %d 对 · blocking %d → %d · 邻居距离和 %.0f → %.0f mil\n",
		len(p.ConflictsBefore), len(p.ConflictsAfter), p.BlockingBefore, p.BlockingAfter, p.SpreadBefore, p.SpreadAfter)
	for i, m := range p.Moves {
		if i >= 12 {
			fmt.Fprintf(w, "   … 另有 %d 件\n", len(p.Moves)-i)
			break
		}
		fmt.Fprintf(w, "   %-8s (%.1f,%.1f) → (%.1f,%.1f)  %s\n", m.Designator, m.FromX, m.FromY, m.ToX, m.ToY, m.Why)
	}
	for _, c := range p.ConflictsAfter {
		fmt.Fprintf(w, "   ⚠️  仍冲突 %s ↔ %s（间距 %.1f mil）\n", c.A, c.B, c.Gap)
	}
	for _, k := range p.Kept {
		fmt.Fprintf(w, "   · %s\n", k)
	}
	for _, x := range p.Warnings {
		fmt.Fprintf(w, "   ⚠️  %s\n", x)
	}
	for _, l := range rep.CheckLimitations {
		fmt.Fprintf(w, "   · 跳过检查限制：%s\n", l)
	}
	if rep.RolledBack {
		for _, c := range rep.RollbackCauses {
			fmt.Fprintf(w, "   ↩ 回滚原因：%s\n", c)
		}
	}
	for _, e := range rep.Errors {
		fmt.Fprintf(w, "   ❌ %s\n", e)
	}
	fmt.Fprintf(w, "\n%s\n", rep.Summary)
	if rep.Next != "" {
		fmt.Fprintf(w, "下一步：%s\n", rep.Next)
	}
}
