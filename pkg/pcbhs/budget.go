package pcbhs

import (
	"fmt"
	"math"
	"sort"
	"strings"
)

// PathSegmentSpec names one routed net segment between two pads.
type PathSegmentSpec struct {
	Net      string `json:"net"`
	StartPad string `json:"startPad"`
	EndPad   string `json:"endPad"`
}

// PathSpec describes an ordered multi-segment signal path across series parts.
type PathSpec struct {
	Variant      string            `json:"variant,omitempty"`
	Segments     []PathSegmentSpec `json:"segments"`
	CorrectionMM float64           `json:"correctionMm,omitempty"`
}

// DelayModel maps per-physical-layer length and barrel depth to flight time (ps).
type DelayModel struct {
	Basis         string          `json:"basis"`
	LayerPsPerMM  map[int]float64 `json:"layerPsPerMm"` // key = 1-based physical layer ordinal
	BarrelPsPerMM float64         `json:"barrelPsPerMm"`
	ExtraPs       float64         `json:"extraPs"`
}

// TimingGroup declares one comparison group over named paths.
type TimingGroup struct {
	Name      string   `json:"name"`
	Unit      string   `json:"unit"` // mm | ps
	Mode      string   `json:"mode"` // each | mean | absolute | series-lead | longest-branch
	Members   []string `json:"members"`
	Reference []string `json:"reference,omitempty"`
	Limit     *float64 `json:"limit,omitempty"`
	Hard      bool     `json:"hard,omitempty"`
}

// BudgetConfig configures multi-segment path tracing and skew checks.
type BudgetConfig struct {
	Basis     string                `json:"basis"`
	Paths     map[string]PathSpec   `json:"paths"`
	LayersZMM map[int]float64       `json:"layersZMm,omitempty"` // key = CAD layer ID
	Models    map[string]DelayModel `json:"models,omitempty"`
	Groups    []TimingGroup         `json:"groups"`
}

// SpanResult captures one traced net segment between two pads.
type SpanResult struct {
	Path    string          `json:"path"`
	Number  int             `json:"number"`
	Net     string          `json:"net"`
	Start   string          `json:"start"`
	End     string          `json:"end"`
	Layers  []int           `json:"layers"`
	LayerMM map[int]float64 `json:"layerMm"`
	XYMM    float64         `json:"xyMm"`
	ZMM     float64         `json:"zMm"`
	ViaCnt  int             `json:"viaCount"`
	Notes   []string        `json:"notes,omitempty"`
}

// BranchLeaf reports one unambiguous off-path stub tree leaf.
type BranchLeaf struct {
	Path      string  `json:"path"`
	Net       string  `json:"net"`
	EndPad    string  `json:"endPad,omitempty"`
	XYMM      float64 `json:"xyMm"`
	ZMM       float64 `json:"zMm"`
	FullMM    float64 `json:"fullMm"`
	RootLayer int     `json:"rootLayer"`
	EndLayer  int     `json:"endLayer"`
}

// PathResult summarizes one evaluated multi-segment path.
type PathResult struct {
	Path            string       `json:"path"`
	Variant         string       `json:"variant,omitempty"`
	XYMM            float64      `json:"xyMm"`
	ZMM             float64      `json:"zMm"`
	TotalMM         float64      `json:"totalMm"`
	CorrectionMM    float64      `json:"correctionMm,omitempty"`
	ViaCount        int          `json:"viaCount"`
	LeadMM          *float64     `json:"leadMm,omitempty"`
	LongestBranchMM *float64     `json:"longestBranchMm,omitempty"`
	XYPs            *float64     `json:"xyPs,omitempty"`
	BarrelPs        *float64     `json:"barrelPs,omitempty"`
	ExtraPs         *float64     `json:"extraPs,omitempty"`
	TotalPs         *float64     `json:"totalPs,omitempty"`
	Spans           []SpanResult `json:"spans,omitempty"`
	Notes           []string     `json:"notes,omitempty"`
	Error           string       `json:"error,omitempty"`
}

// GroupCheckRow holds one member-vs-reference comparison result.
type GroupCheckRow struct {
	Group          string   `json:"group"`
	Path           string   `json:"path"`
	Reference      string   `json:"reference,omitempty"`
	Mode           string   `json:"mode"`
	Unit           string   `json:"unit"`
	Value          float64  `json:"value"`
	ReferenceValue *float64 `json:"referenceValue,omitempty"`
	SignedDelta    float64  `json:"signedDelta"`
	Limit          *float64 `json:"limit,omitempty"`
	Margin         *float64 `json:"margin,omitempty"`
	Result         string   `json:"result"` // within | outside | observe
	Hard           bool     `json:"hard,omitempty"`
}

// HardUnresolvedItem records a hard group missing required path/model data.
type HardUnresolvedItem struct {
	Group  string   `json:"group"`
	Paths  []string `json:"paths"`
	Reason string   `json:"reason"`
}

// BudgetReport summarizes multi-segment path tracing and timing checks.
type BudgetReport struct {
	Requested          int                  `json:"requested"`
	Measured           int                  `json:"measured"`
	Comparisons        int                  `json:"comparisons"`
	Branches           int                  `json:"branches"`
	Outside            int                  `json:"outside"`
	Observed           int                  `json:"observed"`
	HardViolations     []GroupCheckRow      `json:"hardViolations,omitempty"`
	HardUnresolved     []HardUnresolvedItem `json:"hardUnresolved,omitempty"`
	Unresolved         map[string]string    `json:"unresolved,omitempty"`
	UnresolvedBranches map[string]string    `json:"unresolvedBranches,omitempty"`
	Ungrouped          []string             `json:"ungrouped,omitempty"`
	Paths              []PathResult         `json:"paths"`
	BranchLeaves       []BranchLeaf         `json:"branchLeaves,omitempty"`
	Checks             []GroupCheckRow      `json:"checks"`
	Scope              string               `json:"scope"`
}

type graphNode struct {
	x, y  int64
	layer int
}

type graphEdge struct {
	to     graphNode
	length float64
	isVia  bool
	layer  int // physical layer ordinal (0 for via)
}

func makeGraphNode(p Point, layer int) graphNode {
	return graphNode{
		x:     int64(math.Round(p.X / 0.002)),
		y:     int64(math.Round(p.Y / 0.002)),
		layer: layer,
	}
}

type netGraph struct {
	adj map[graphNode][]graphEdge
}

func buildNetGraph(b *Board, net string, layerZ map[int]float64) netGraph {
	g := netGraph{adj: map[graphNode][]graphEdge{}}
	addEdge := func(u, v graphNode, length float64, isVia bool, physLayer int) {
		if u == v {
			return
		}
		g.adj[u] = append(g.adj[u], graphEdge{to: v, length: length, isVia: isVia, layer: physLayer})
		g.adj[v] = append(g.adj[v], graphEdge{to: u, length: length, isVia: isVia, layer: physLayer})
	}
	for _, t := range b.Tracks {
		if t.Net != net || !b.HasCopperLayer(t.Layer) {
			continue
		}
		l := Dist(t.Start, t.End)
		addEdge(makeGraphNode(t.Start, t.Layer), makeGraphNode(t.End, t.Layer), l, false, b.LayerRank(t.Layer))
	}
	for _, a := range b.Arcs {
		if a.Net != net || !b.HasCopperLayer(a.Layer) {
			continue
		}
		l, err := ArcLength(a.Start, a.End, a.AngleDeg)
		if err != nil {
			continue
		}
		addEdge(makeGraphNode(a.Start, a.Layer), makeGraphNode(a.End, a.Layer), l, false, b.LayerRank(a.Layer))
	}
	// Connect through vias across every active copper layer that has copper at that XY.
	for _, v := range b.Vias {
		if v.Net != net {
			continue
		}
		var present []int
		for _, layer := range b.Layers {
			n := makeGraphNode(v.Center, layer.ID)
			if len(g.adj[n]) > 0 {
				present = append(present, layer.ID)
			}
		}
		// Also attach multi-layer pads at the same XY? Handled below via terminal lookup.
		for i := 0; i < len(present); i++ {
			for j := i + 1; j < len(present); j++ {
				zLen := math.Abs(layerZ[present[i]] - layerZ[present[j]])
				addEdge(makeGraphNode(v.Center, present[i]), makeGraphNode(v.Center, present[j]), zLen, true, 0)
			}
		}
	}
	return g
}

func (g netGraph) findTerminalNodes(b *Board, pad Pad) []graphNode {
	var hits []graphNode
	seen := map[graphNode]bool{}
	for node := range g.adj {
		if !pad.IsMultiLayer() && pad.Layer != node.layer {
			continue
		}
		pt := Point{float64(node.x) * 0.002, float64(node.y) * 0.002}
		if PadContainsPoint(pad, pt, 0.01) && !seen[node] {
			seen[node] = true
			hits = append(hits, node)
		}
	}
	return hits
}

type tracedSpan struct {
	nodes   []graphNode
	layerMM map[int]float64
	xyMM    float64
	zMM     float64
	viaCnt  int
	layers  []int
}

func (g netGraph) shortestPath(starts, goals []graphNode) (tracedSpan, error) {
	if len(starts) == 0 || len(goals) == 0 {
		return tracedSpan{}, fmt.Errorf("start or end pad has no connected routed copper")
	}
	goalSet := map[graphNode]bool{}
	for _, gn := range goals {
		goalSet[gn] = true
	}
	dist := map[graphNode]float64{}
	prev := map[graphNode]graphNode{}
	prevEdge := map[graphNode]graphEdge{}
	visited := map[graphNode]bool{}
	var queue []graphNode
	for _, sn := range starts {
		dist[sn] = 0
		queue = append(queue, sn)
	}
	var reached *graphNode
	for len(queue) > 0 {
		// Simple Dijkstra over small per-net graphs.
		bestIdx := 0
		for i := 1; i < len(queue); i++ {
			if dist[queue[i]] < dist[queue[bestIdx]] {
				bestIdx = i
			}
		}
		u := queue[bestIdx]
		queue = append(queue[:bestIdx], queue[bestIdx+1:]...)
		if visited[u] {
			continue
		}
		visited[u] = true
		if goalSet[u] {
			uc := u
			reached = &uc
			break
		}
		for _, e := range g.adj[u] {
			nd := dist[u] + e.length
			if old, ok := dist[e.to]; !ok || nd < old {
				dist[e.to] = nd
				prev[e.to] = u
				prevEdge[e.to] = e
				queue = append(queue, e.to)
			}
		}
	}
	if reached == nil {
		return tracedSpan{}, fmt.Errorf("no explicit routed path between endpoints")
	}
	var nodes []graphNode
	var edges []graphEdge
	cur := *reached
	startSet := map[graphNode]bool{}
	for _, s := range starts {
		startSet[s] = true
	}
	for {
		nodes = append(nodes, cur)
		if startSet[cur] {
			break
		}
		e := prevEdge[cur]
		edges = append(edges, e)
		cur = prev[cur]
	}
	// Reverse to start -> end order.
	for i, j := 0, len(nodes)-1; i < j; i, j = i+1, j-1 {
		nodes[i], nodes[j] = nodes[j], nodes[i]
	}
	for i, j := 0, len(edges)-1; i < j; i, j = i+1, j-1 {
		edges[i], edges[j] = edges[j], edges[i]
	}
	res := tracedSpan{
		nodes:   nodes,
		layerMM: map[int]float64{},
	}
	layerSeen := map[int]bool{}
	for _, e := range edges {
		if e.isVia {
			res.zMM += e.length
			res.viaCnt++
		} else {
			res.xyMM += e.length
			res.layerMM[e.layer] += e.length
			if !layerSeen[e.layer] {
				layerSeen[e.layer] = true
				res.layers = append(res.layers, e.layer)
			}
		}
	}
	return res, nil
}

func traceOffPathBranches(b *Board, g netGraph, pathName, net string, mainNodes []graphNode) ([]BranchLeaf, error) {
	mainSet := map[graphNode]bool{}
	for _, n := range mainNodes {
		mainSet[n] = true
	}
	type edgePair struct {
		a, b graphNode
	}
	normPair := func(u, v graphNode) edgePair {
		if u.x < v.x || (u.x == v.x && (u.y < v.y || (u.y == v.y && u.layer < v.layer))) {
			return edgePair{u, v}
		}
		return edgePair{v, u}
	}
	excluded := map[edgePair]bool{}
	for i := 0; i+1 < len(mainNodes); i++ {
		excluded[normPair(mainNodes[i], mainNodes[i+1])] = true
	}
	seen := map[graphNode]bool{}
	for n := range mainSet {
		seen[n] = true
	}
	padAt := func(n graphNode) string {
		pt := Point{float64(n.x) * 0.002, float64(n.y) * 0.002}
		var labels []string
		for _, p := range b.Pads {
			if p.Net != net {
				continue
			}
			if !p.IsMultiLayer() && p.Layer != n.layer {
				continue
			}
			if PadContainsPoint(p, pt, 0.01) {
				labels = append(labels, p.Label())
			}
		}
		sort.Strings(labels)
		return strings.Join(labels, " ")
	}
	type frame struct {
		prev, cur graphNode
		rootLayer int
		xy, z     float64
	}
	var leaves []BranchLeaf
	for _, origin := range mainNodes {
		var stack []frame
		for _, e := range g.adj[origin] {
			if excluded[normPair(origin, e.to)] {
				continue
			}
			xy, z := 0.0, 0.0
			if e.isVia {
				z = e.length
			} else {
				xy = e.length
			}
			stack = append(stack, frame{origin, e.to, b.LayerRank(origin.layer), xy, z})
		}
		for len(stack) > 0 {
			fr := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if seen[fr.cur] {
				return nil, fmt.Errorf("bridged or looped branch on net %s", net)
			}
			seen[fr.cur] = true
			var nexts []graphEdge
			for _, e := range g.adj[fr.cur] {
				if e.to == fr.prev || excluded[normPair(fr.cur, e.to)] {
					continue
				}
				nexts = append(nexts, e)
			}
			if len(nexts) == 0 {
				leaves = append(leaves, BranchLeaf{
					Path: pathName, Net: net, EndPad: padAt(fr.cur),
					XYMM: round6(fr.xy), ZMM: round6(fr.z), FullMM: round6(fr.xy + fr.z),
					RootLayer: fr.rootLayer, EndLayer: b.LayerRank(fr.cur.layer),
				})
				continue
			}
			for _, e := range nexts {
				xy, z := fr.xy, fr.z
				if e.isVia {
					z += e.length
				} else {
					xy += e.length
				}
				stack = append(stack, frame{fr.cur, e.to, fr.rootLayer, xy, z})
			}
		}
	}
	if len(seen) < len(g.adj) {
		return nil, fmt.Errorf("detached copper on net %s", net)
	}
	return leaves, nil
}

// EvaluateBudget traces every declared multi-segment path on routed copper
// (tracks, arcs, vias), evaluates optional ps/mm delay models and off-path
// branch stubs, and checks every timing group.
func EvaluateBudget(b *Board, cfg BudgetConfig) (BudgetReport, error) {
	if strings.TrimSpace(cfg.Basis) == "" || len(cfg.Groups) == 0 {
		return BudgetReport{}, fmt.Errorf("timing budget requires non-empty basis and groups")
	}
	layerZ := map[int]float64{}
	for _, l := range b.Layers {
		layerZ[l.ID] = l.ZMM
	}
	for id, z := range cfg.LayersZMM {
		layerZ[id] = z
	}
	rep := BudgetReport{
		Requested:          len(cfg.Paths),
		Unresolved:         map[string]string{},
		UnresolvedBranches: map[string]string{},
		Scope:              "XY and used barrel Z lengths are tracked separately on explicit tracks/arcs/vias (0.002 mm snap). Copper pours are excluded. Estimates never prove eye or timing signoff.",
	}
	for name := range cfg.Models {
		if _, ok := cfg.Paths[name]; !ok {
			return BudgetReport{}, fmt.Errorf("delay model references unknown path %q", name)
		}
	}
	graphs := map[string]netGraph{}
	getGraph := func(net string) netGraph {
		if g, ok := graphs[net]; ok {
			return g
		}
		g := buildNetGraph(b, net, layerZ)
		graphs[net] = g
		return g
	}
	names := make([]string, 0, len(cfg.Paths))
	for n := range cfg.Paths {
		names = append(names, n)
	}
	sort.Strings(names)
	results := map[string]PathResult{}
	for _, name := range names {
		spec := cfg.Paths[name]
		pr := PathResult{Path: name, Variant: spec.Variant, CorrectionMM: spec.CorrectionMM}
		if len(spec.Segments) == 0 {
			pr.Error = "path has no segments"
			rep.Unresolved[name] = pr.Error
			rep.Paths = append(rep.Paths, pr)
			continue
		}
		var allLeaves []BranchLeaf
		failed := false
		for idx, seg := range spec.Segments {
			spPad, err := b.FindPad(seg.StartPad)
			if err != nil {
				pr.Error = err.Error()
				failed = true
				break
			}
			epPad, err := b.FindPad(seg.EndPad)
			if err != nil {
				pr.Error = err.Error()
				failed = true
				break
			}
			if spPad.Net != seg.Net || epPad.Net != seg.Net {
				pr.Error = fmt.Sprintf("segment %d pad net mismatch for %s", idx+1, seg.Net)
				failed = true
				break
			}
			g := getGraph(seg.Net)
			tr, err := g.shortestPath(g.findTerminalNodes(b, spPad), g.findTerminalNodes(b, epPad))
			if err != nil {
				pr.Error = fmt.Sprintf("segment %d (%s): %v", idx+1, seg.Net, err)
				failed = true
				break
			}
			pr.Spans = append(pr.Spans, SpanResult{
				Path: name, Number: idx + 1, Net: seg.Net,
				Start: seg.StartPad, End: seg.EndPad,
				Layers: tr.layers, LayerMM: tr.layerMM,
				XYMM: round6(tr.xyMM), ZMM: round6(tr.zMM), ViaCnt: tr.viaCnt,
			})
			pr.XYMM += tr.xyMM
			pr.ZMM += tr.zMM
			pr.ViaCount += tr.viaCnt
			leaves, berr := traceOffPathBranches(b, g, name, seg.Net, tr.nodes)
			if berr != nil {
				rep.UnresolvedBranches[name] = berr.Error()
			} else {
				allLeaves = append(allLeaves, leaves...)
			}
		}
		if failed {
			rep.Unresolved[name] = pr.Error
			rep.Paths = append(rep.Paths, pr)
			continue
		}
		pr.XYMM = round6(pr.XYMM)
		pr.ZMM = round6(pr.ZMM)
		pr.TotalMM = round6(pr.XYMM + pr.ZMM + pr.CorrectionMM)
		if len(pr.Spans) > 1 {
			lead := round6(pr.Spans[0].XYMM + pr.Spans[0].ZMM)
			pr.LeadMM = &lead
		}
		longest := 0.0
		for _, lf := range allLeaves {
			if lf.FullMM > longest {
				longest = lf.FullMM
			}
		}
		if _, hasErr := rep.UnresolvedBranches[name]; !hasErr {
			l := round6(longest)
			pr.LongestBranchMM = &l
		}
		rep.BranchLeaves = append(rep.BranchLeaves, allLeaves...)
		rep.Branches += len(allLeaves)
		if model, ok := cfg.Models[name]; ok {
			if strings.TrimSpace(model.Basis) == "" {
				rep.Unresolved[name+" / model"] = "missing delay model basis"
			} else if pr.CorrectionMM != 0 {
				rep.Unresolved[name+" / model"] = "cannot combine correctionMm with ps delay model"
			} else {
				xyPs := 0.0
				mErr := ""
				for _, sp := range pr.Spans {
					for layer, dist := range sp.LayerMM {
						slope, ok := model.LayerPsPerMM[layer]
						if !ok || !finite(slope) || slope <= 0 {
							mErr = fmt.Sprintf("missing layerPsPerMm for layer %d", layer)
							break
						}
						xyPs += slope * dist
					}
					if mErr != "" {
						break
					}
				}
				barrelPs := 0.0
				if mErr == "" && pr.ViaCount > 0 {
					if !finite(model.BarrelPsPerMM) || model.BarrelPsPerMM <= 0 {
						mErr = "missing positive barrelPsPerMm"
					} else {
						barrelPs = model.BarrelPsPerMM * pr.ZMM
					}
				}
				if mErr != "" {
					rep.Unresolved[name+" / model"] = mErr
				} else if !finite(model.ExtraPs) {
					rep.Unresolved[name+" / model"] = "invalid extraPs"
				} else {
					x, bPs, ePs, tot := round6(xyPs), round6(barrelPs), round6(model.ExtraPs), round6(xyPs+barrelPs+model.ExtraPs)
					pr.XYPs, pr.BarrelPs, pr.ExtraPs, pr.TotalPs = &x, &bPs, &ePs, &tot
				}
			}
		}
		results[name] = pr
		rep.Paths = append(rep.Paths, pr)
		rep.Measured++
	}

	seenGroups := map[string]bool{}
	usedPaths := map[string]bool{}
	metricValue := func(pr PathResult, unit, mode string) (float64, error) {
		switch mode {
		case "series-lead":
			if pr.LeadMM == nil {
				return 0, fmt.Errorf("path %s has no series lead", pr.Path)
			}
			return *pr.LeadMM, nil
		case "longest-branch":
			if pr.LongestBranchMM == nil {
				return 0, fmt.Errorf("path %s branch length unresolved", pr.Path)
			}
			return *pr.LongestBranchMM, nil
		default:
			if unit == "ps" {
				if pr.TotalPs == nil {
					return 0, fmt.Errorf("path %s missing ps delay model", pr.Path)
				}
				return *pr.TotalPs, nil
			}
			return pr.TotalMM, nil
		}
	}

	for _, g := range cfg.Groups {
		if g.Name == "" || seenGroups[g.Name] {
			return BudgetReport{}, fmt.Errorf("timing group names must be unique and non-empty (got %q)", g.Name)
		}
		seenGroups[g.Name] = true
		if g.Unit != "mm" && g.Unit != "ps" {
			return BudgetReport{}, fmt.Errorf("invalid unit %q in group %s", g.Unit, g.Name)
		}
		switch g.Mode {
		case "each", "mean", "absolute", "series-lead", "longest-branch":
		default:
			return BudgetReport{}, fmt.Errorf("invalid mode %q in group %s", g.Mode, g.Name)
		}
		if len(g.Members) == 0 {
			return BudgetReport{}, fmt.Errorf("group %s has no members", g.Name)
		}
		needRef := g.Mode == "each" || g.Mode == "mean"
		if needRef != (len(g.Reference) > 0) {
			return BudgetReport{}, fmt.Errorf("group %s reference list mismatches mode %s", g.Name, g.Mode)
		}
		if (g.Mode == "series-lead" || g.Mode == "longest-branch") && g.Unit != "mm" {
			return BudgetReport{}, fmt.Errorf("group %s mode %s requires unit=mm", g.Name, g.Mode)
		}
		if g.Hard && g.Limit == nil {
			return BudgetReport{}, fmt.Errorf("hard group %s requires a limit", g.Name)
		}
		for _, p := range append(append([]string(nil), g.Members...), g.Reference...) {
			usedPaths[p] = true
		}
		// Reject mixing assembly variants within one group.
		variants := map[string]bool{}
		for _, p := range append(append([]string(nil), g.Members...), g.Reference...) {
			if spec, ok := cfg.Paths[p]; ok {
				variants[spec.Variant] = true
			}
		}
		if len(variants) > 1 {
			reason := "cannot mix assembly variants in one group"
			rep.Unresolved["group "+g.Name] = reason
			if g.Hard {
				rep.HardUnresolved = append(rep.HardUnresolved, HardUnresolvedItem{Group: g.Name, Paths: append(append([]string(nil), g.Members...), g.Reference...), Reason: reason})
			}
			continue
		}
		refVals := map[string]float64{}
		refFailed := false
		for _, ref := range g.Reference {
			pr, ok := results[ref]
			if !ok {
				reason := "unresolved reference path " + ref
				rep.Unresolved["group "+g.Name] = reason
				if g.Hard {
					rep.HardUnresolved = append(rep.HardUnresolved, HardUnresolvedItem{Group: g.Name, Paths: []string{ref}, Reason: reason})
				}
				refFailed = true
				break
			}
			val, err := metricValue(pr, g.Unit, g.Mode)
			if err != nil {
				rep.Unresolved["group "+g.Name] = err.Error()
				if g.Hard {
					rep.HardUnresolved = append(rep.HardUnresolved, HardUnresolvedItem{Group: g.Name, Paths: []string{ref}, Reason: err.Error()})
				}
				refFailed = true
				break
			}
			refVals[ref] = val
		}
		if refFailed {
			continue
		}
		for _, member := range g.Members {
			pr, ok := results[member]
			if !ok {
				reason := "unresolved member path " + member
				rep.Unresolved["group "+g.Name+" / "+member] = reason
				if g.Hard {
					rep.HardUnresolved = append(rep.HardUnresolved, HardUnresolvedItem{Group: g.Name, Paths: []string{member}, Reason: reason})
				}
				continue
			}
			val, err := metricValue(pr, g.Unit, g.Mode)
			if err != nil {
				rep.Unresolved["group "+g.Name+" / "+member] = err.Error()
				if g.Hard {
					rep.HardUnresolved = append(rep.HardUnresolved, HardUnresolvedItem{Group: g.Name, Paths: []string{member}, Reason: err.Error()})
				}
				continue
			}
			type refOpt struct {
				name string
				val  *float64
			}
			var opts []refOpt
			switch g.Mode {
			case "each":
				for _, r := range g.Reference {
					rv := refVals[r]
					opts = append(opts, refOpt{name: r, val: &rv})
				}
			case "mean":
				sum := 0.0
				for _, r := range g.Reference {
					sum += refVals[r]
				}
				avg := sum / float64(len(g.Reference))
				opts = append(opts, refOpt{name: strings.Join(g.Reference, " "), val: &avg})
			default:
				opts = append(opts, refOpt{})
			}
			for _, opt := range opts {
				rv := 0.0
				if opt.val != nil {
					rv = *opt.val
				}
				delta := val - rv
				row := GroupCheckRow{
					Group: g.Name, Path: member, Reference: opt.name,
					Mode: g.Mode, Unit: g.Unit, Value: round6(val),
					ReferenceValue: opt.val, SignedDelta: round6(delta),
					Limit: g.Limit, Hard: g.Hard,
				}
				if g.Limit == nil {
					row.Result = "observe"
					rep.Observed++
				} else {
					m := round6(*g.Limit - math.Abs(delta))
					row.Margin = &m
					if m < -1e-9 {
						row.Result = "outside"
						rep.Outside++
						if g.Hard {
							rep.HardViolations = append(rep.HardViolations, row)
						}
					} else {
						row.Result = "within"
					}
				}
				rep.Checks = append(rep.Checks, row)
				rep.Comparisons++
			}
		}
	}
	for _, n := range names {
		if !usedPaths[n] {
			rep.Ungrouped = append(rep.Ungrouped, n)
		}
	}
	return rep, nil
}
