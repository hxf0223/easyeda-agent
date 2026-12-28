package pcbhs

import (
	"fmt"
	"math"
	"sort"
	"strings"
)

// PlaneWebWindow defines one rectangular window on a physical copper layer
// where copper webs between foreign through-via antipads are screened.
type PlaneWebWindow struct {
	Name      string     `json:"name"`
	Basis     string     `json:"basis"`
	Layer     int        `json:"layer"` // 1-based physical layer ordinal
	Net       string     `json:"net"`
	BoxMM     [4]float64 `json:"boxMm"` // [xmin, ymin, xmax, ymax]
	MinWebMM  float64    `json:"minWebMm"`
	RadialMM  float64    `json:"radialMm"`
	CompareMM []float64  `json:"compareMm,omitempty"`
	Hard      bool       `json:"hard"`
}

// PlaneWebPairRow reports one foreign-via antipad pair that is closest or below threshold.
type PlaneWebPairRow struct {
	Name      string  `json:"name"`
	Layer     int     `json:"layer"`
	Net       string  `json:"net"`
	Trial     bool    `json:"trial"`
	ViaA      string  `json:"viaA"`
	ViaB      string  `json:"viaB"`
	NetA      string  `json:"netA"`
	NetB      string  `json:"netB"`
	X1        float64 `json:"x1"`
	Y1        float64 `json:"y1"`
	X2        float64 `json:"x2"`
	Y2        float64 `json:"y2"`
	PitchMM   float64 `json:"pitchMm"`
	ODAMM     float64 `json:"odAMm"`
	ODBMM     float64 `json:"odBMm"`
	RadialMM  float64 `json:"radialMm"`
	WebMM     float64 `json:"webMm"`
	MinimumMM float64 `json:"minimumMm"`
	Result    string  `json:"result"` // merged | thin | closest
}

// PlaneWebScenario summarizes one assumed radial clearance value in a window.
type PlaneWebScenario struct {
	Trial    bool    `json:"trial"`
	RadialMM float64 `json:"radialMm"`
	MinWebMM float64 `json:"minWebMm"`
	Below    int     `json:"below"`
	Merged   int     `json:"merged"`
}

// PlaneWebWindowResult holds coverage and scenario results for one window.
type PlaneWebWindowResult struct {
	Layer     int                `json:"layer"`
	Net       string             `json:"net"`
	Eligible  int                `json:"eligible"`
	Issues    []string           `json:"issues,omitempty"`
	Hard      bool               `json:"hard"`
	Scenarios []PlaneWebScenario `json:"scenarios"`
}

// PlaneWebReport aggregates all plane-web window analyses.
type PlaneWebReport struct {
	Windows    map[string]PlaneWebWindowResult `json:"windows"`
	Below      int                             `json:"below"`
	TrialBelow int                             `json:"trialBelow"`
	Unresolved []string                        `json:"unresolved,omitempty"`
	Blocking   []string                        `json:"blocking,omitempty"`
	Rows       []PlaneWebPairRow               `json:"rows"`
	Scope      string                          `json:"scope"`
}

// CheckPlaneWeb screens declared copper webs between neighbouring circular
// foreign through-via antipads inside each window.
func CheckPlaneWeb(b *Board, windows []PlaneWebWindow) (PlaneWebReport, error) {
	if len(windows) == 0 {
		return PlaneWebReport{}, fmt.Errorf("define one or more plane-web windows")
	}
	netSet := map[string]bool{}
	for _, n := range b.AllNets() {
		netSet[n] = true
	}
	layerCount := len(b.Layers)
	rep := PlaneWebReport{
		Windows: map[string]PlaneWebWindowResult{},
		Rows:    []PlaneWebPairRow{},
		Scope:   "Assumed solid copper within each declared box. Counts pairs with both centres inside. Signed web uses full annuli minus 2*radialMm. Other features, thermal reliefs, unconnected rings, islands and actual plane coverage require CAM.",
	}
	for _, w := range windows {
		if strings.TrimSpace(w.Name) == "" || strings.TrimSpace(w.Basis) == "" || strings.TrimSpace(w.Net) == "" {
			return PlaneWebReport{}, fmt.Errorf("plane-web window requires non-empty name, basis, and net")
		}
		if _, dup := rep.Windows[w.Name]; dup {
			return PlaneWebReport{}, fmt.Errorf("duplicate plane-web window %q", w.Name)
		}
		if w.Layer < 1 || w.Layer > layerCount {
			return PlaneWebReport{}, fmt.Errorf("plane-web window %q layer %d out of range 1..%d", w.Name, w.Layer, layerCount)
		}
		if !netSet[w.Net] {
			return PlaneWebReport{}, fmt.Errorf("unknown plane net %q in window %q", w.Net, w.Name)
		}
		for _, v := range w.BoxMM {
			if !finite(v) {
				return PlaneWebReport{}, fmt.Errorf("non-finite boxMm in window %q", w.Name)
			}
		}
		if !(w.BoxMM[0] < w.BoxMM[2] && w.BoxMM[1] < w.BoxMM[3]) {
			return PlaneWebReport{}, fmt.Errorf("invalid boxMm bounds in window %q", w.Name)
		}
		radii := make([]float64, 0, 1+len(w.CompareMM))
		radii = append(radii, w.RadialMM)
		radii = append(radii, w.CompareMM...)
		seenR := map[float64]bool{}
		if !finite(w.MinWebMM) || w.MinWebMM <= 0 {
			return PlaneWebReport{}, fmt.Errorf("invalid minWebMm in window %q", w.Name)
		}
		for _, r := range radii {
			if !finite(r) || r <= 0 {
				return PlaneWebReport{}, fmt.Errorf("invalid radial clearance %v in window %q", r, w.Name)
			}
			if seenR[r] {
				return PlaneWebReport{}, fmt.Errorf("duplicate radial clearance %v in window %q", r, w.Name)
			}
			seenR[r] = true
		}

		inBox := func(pt Point) bool {
			return pt.X >= w.BoxMM[0] && pt.X <= w.BoxMM[2] && pt.Y >= w.BoxMM[1] && pt.Y <= w.BoxMM[3]
		}
		var sites []Via
		var issues []string
		for _, v := range b.Vias {
			if v.Net == w.Net {
				continue
			}
			if !finite(v.Center.X) || !finite(v.Center.Y) {
				return PlaneWebReport{}, fmt.Errorf("unknown drill location on via %s", v.ID)
			}
			if !inBox(v.Center) {
				continue
			}
			mode := v.Mode
			if mode == "" {
				mode = "NORMAL"
			}
			if mode != "NORMAL" || !finite(v.DiamMM) || !finite(v.DrillMM) || !(v.DrillMM > 0 && v.DrillMM < v.DiamMM) || v.Net == "" {
				issues = append(issues, "unsupported via "+v.ID)
				continue
			}
			sites = append(sites, v)
		}
		for _, p := range b.Pads {
			if (p.HasHole || p.IsMultiLayer()) && inBox(p.Center) {
				issues = append(issues, "through-hole land or slot within box")
				break
			}
		}
		if len(sites) < 2 {
			issues = append(issues, "fewer than two foreign through-vias")
		}
		if len(issues) > 0 {
			rep.Unresolved = append(rep.Unresolved, w.Name)
		}

		var scenarios []PlaneWebScenario
		if len(sites) >= 2 {
			type pairVal struct {
				i, j  int
				pitch float64
				raw   float64
			}
			closest := math.Inf(1)
			values := make([]pairVal, 0, len(sites)*(len(sites)-1)/2)
			for i := 0; i < len(sites); i++ {
				for j := i + 1; j < len(sites); j++ {
					pitch := Dist(sites[i].Center, sites[j].Center)
					raw := pitch - (sites[i].DiamMM+sites[j].DiamMM)/2
					if raw < closest {
						closest = raw
					}
					values = append(values, pairVal{i: i, j: j, pitch: pitch, raw: raw})
				}
			}
			for rIdx, radius := range radii {
				trial := rIdx > 0
				below, merged := 0, 0
				for _, pv := range values {
					web := pv.raw - 2*radius
					bad := web < w.MinWebMM-1e-6
					isMerged := web <= 1e-6
					if bad {
						below++
					}
					if isMerged {
						merged++
					}
					if !bad && pv.raw > closest+1e-6 {
						continue
					}
					res := "closest"
					if isMerged {
						res = "merged"
					} else if bad {
						res = "thin"
					}
					va, vb := sites[pv.i], sites[pv.j]
					rep.Rows = append(rep.Rows, PlaneWebPairRow{
						Name: w.Name, Layer: w.Layer, Net: w.Net, Trial: trial,
						ViaA: va.ID, ViaB: vb.ID, NetA: va.Net, NetB: vb.Net,
						X1: round6(va.Center.X), Y1: round6(va.Center.Y),
						X2: round6(vb.Center.X), Y2: round6(vb.Center.Y),
						PitchMM: round6(pv.pitch), ODAMM: round6(va.DiamMM), ODBMM: round6(vb.DiamMM),
						RadialMM: radius, WebMM: round6(web), MinimumMM: w.MinWebMM, Result: res,
					})
				}
				scenarios = append(scenarios, PlaneWebScenario{
					Trial: trial, RadialMM: radius, MinWebMM: round6(closest - 2*radius),
					Below: below, Merged: merged,
				})
				if !trial {
					rep.Below += below
				} else {
					rep.TrialBelow += below
				}
			}
		}
		if w.Hard && (len(issues) > 0 || (len(scenarios) > 0 && scenarios[0].Below > 0)) {
			rep.Blocking = append(rep.Blocking, w.Name)
		}
		rep.Windows[w.Name] = PlaneWebWindowResult{
			Layer: w.Layer, Net: w.Net, Eligible: len(sites),
			Issues: issues, Hard: w.Hard, Scenarios: scenarios,
		}
	}
	sort.Strings(rep.Unresolved)
	sort.Strings(rep.Blocking)
	return rep, nil
}
