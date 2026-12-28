package pcbhs

import (
	"fmt"
	"math"
	"sort"
)

const (
	eps0Vacuum   = 8.8541878128e-12
	speedOfLight = 299792458.0
)

// ImpedanceSpec describes a uniform 2D cross-section in mm for quasi-static
// electrostatic impedance and propagation-delay estimation.
type ImpedanceSpec struct {
	W        float64  `json:"w"`
	Gap      *float64 `json:"gap,omitempty"` // nil = single-ended trace
	H        float64  `json:"h"`
	T        float64  `json:"t"`
	Er       float64  `json:"er"`
	Mask     float64  `json:"mask"`
	MaskEr   float64  `json:"maskEr"`
	Step     float64  `json:"step,omitempty"`     // default 0.004 mm
	Extent   float64  `json:"extent,omitempty"`   // default 26
	Coplanar *float64 `json:"coplanar,omitempty"` // outer edge-to-ground gap
	CoverH   *float64 `json:"coverH,omitempty"`   // upper plane height for stripline
	CoverEr  *float64 `json:"coverEr,omitempty"`  // upper dielectric Er for stripline
	Mode     string   `json:"mode,omitempty"`     // odd (default) | even
}

// ImpedanceResult reports solved modal/differential impedance and delay.
type ImpedanceResult struct {
	Mode       string     `json:"mode"`
	ModalOhm   float64    `json:"modalOhm"`
	Ohm        float64    `json:"ohm"`
	PsPerMM    float64    `json:"psPerMm"`
	EpsEff     float64    `json:"epsEff"`
	Grid       [2]int     `json:"grid"`
	StepMM     float64    `json:"stepMm"`
	Iterations [2]int     `json:"iterations"`
	Residual   [2]float64 `json:"residual"`
	Scope      string     `json:"scope"`
}

func buildStretchedMesh(features []float64, d, far float64) []float64 {
	fs := make([]float64, len(features))
	copy(fs, features)
	sort.Float64s(fs)
	dedup := fs[:0]
	for _, f := range fs {
		if len(dedup) == 0 || f-dedup[len(dedup)-1] > 1e-12 {
			dedup = append(dedup, f)
		}
	}
	var out []float64
	for i := 0; i+1 < len(dedup); i++ {
		a, b := dedup[i], dedup[i+1]
		n := int(math.Ceil((b - a) / d))
		if n < 1 {
			n = 1
		}
		for k := 0; k < n; k++ {
			out = append(out, a+(b-a)*float64(k)/float64(n))
		}
	}
	out = append(out, dedup[len(dedup)-1])
	curD := d
	for out[len(out)-1] < far {
		curD *= 1.13
		out = append(out, out[len(out)-1]+curD)
	}
	return out
}

// solveIC0CG solves the 2D 5-point SPD Laplacian on free nodes using IC(0)-CG.
// Nodes i in [0, n) with fixed[i]==true hold Dirichlet values in pot[i].
// wLeft[i] is the positive conductance between node i and i-1 (zero on x=0);
// wDown[i] is the positive conductance between node i and i-nx (zero on y=0).
func solveIC0CG(nx, ny int, wLeft, wDown []float64, fixed []bool, pot []float64) (int, float64, error) {
	n := nx * ny
	diag := make([]float64, n)
	rhs := make([]float64, n)
	for i := 0; i < n; i++ {
		if fixed[i] {
			continue
		}
		d := 0.0
		b := 0.0
		x := i % nx
		if x > 0 {
			w := wLeft[i]
			d += w
			if fixed[i-1] {
				b += w * pot[i-1]
			}
		}
		if x+1 < nx {
			w := wLeft[i+1]
			d += w
			if fixed[i+1] {
				b += w * pot[i+1]
			}
		}
		if i >= nx {
			w := wDown[i]
			d += w
			if fixed[i-nx] {
				b += w * pot[i-nx]
			}
		}
		if i+nx < n {
			w := wDown[i+nx]
			d += w
			if fixed[i+nx] {
				b += w * pot[i+nx]
			}
		}
		diag[i] = d
		rhs[i] = b
	}

	// IC(0) lower-triangular factor on free nodes in row-major order:
	//   L[i, i]    = lDiag[i]
	//   L[i, i-1]  = -wLeft[i] / lDiag[i-1]   (if left free)
	//   L[i, i-nx] = -wDown[i] / lDiag[i-nx]  (if down free)
	lDiag := make([]float64, n)
	lLeft := make([]float64, n)
	lDown := make([]float64, n)
	for i := 0; i < n; i++ {
		if fixed[i] {
			continue
		}
		s := diag[i]
		x := i % nx
		if x > 0 && !fixed[i-1] {
			v := -wLeft[i] / lDiag[i-1]
			lLeft[i] = v
			s -= v * v
		}
		if i >= nx && !fixed[i-nx] {
			v := -wDown[i] / lDiag[i-nx]
			lDown[i] = v
			s -= v * v
		}
		// Floor guard for extreme aspect-ratio floating-point cancellation.
		if s <= 1e-18*diag[i] {
			s = 1e-18 * diag[i]
		}
		lDiag[i] = math.Sqrt(s)
	}

	applyPrecond := func(r, z []float64) {
		// Forward substitution: L y = r (stored in z).
		for i := 0; i < n; i++ {
			if fixed[i] {
				z[i] = 0
				continue
			}
			val := r[i]
			if (i%nx) > 0 && !fixed[i-1] {
				val -= lLeft[i] * z[i-1]
			}
			if i >= nx && !fixed[i-nx] {
				val -= lDown[i] * z[i-nx]
			}
			z[i] = val / lDiag[i]
		}
		// Backward substitution: L^T z = y.
		for i := n - 1; i >= 0; i-- {
			if fixed[i] {
				continue
			}
			val := z[i]
			if (i%nx)+1 < nx && !fixed[i+1] {
				val -= lLeft[i+1] * z[i+1]
			}
			if i+nx < n && !fixed[i+nx] {
				val -= lDown[i+nx] * z[i+nx]
			}
			z[i] = val / lDiag[i]
		}
	}

	r := make([]float64, n)
	z := make([]float64, n)
	p := make([]float64, n)
	ap := make([]float64, n)
	bNorm2 := 0.0
	rNorm2 := 0.0
	for i := 0; i < n; i++ {
		if fixed[i] {
			continue
		}
		r[i] = rhs[i]
		bNorm2 += rhs[i] * rhs[i]
		rNorm2 += r[i] * r[i]
	}
	bNorm := math.Sqrt(bNorm2)
	if bNorm == 0 {
		return 0, 0, nil
	}
	applyPrecond(r, z)
	copy(p, z)
	rz := 0.0
	for i := 0; i < n; i++ {
		if !fixed[i] {
			rz += r[i] * z[i]
		}
	}
	const (
		tol     = 1e-11
		maxIter = 6000
	)
	rel := math.Sqrt(rNorm2) / bNorm
	for it := 1; it <= maxIter; it++ {
		pAp := 0.0
		for i := 0; i < n; i++ {
			if fixed[i] {
				continue
			}
			val := diag[i] * p[i]
			x := i % nx
			if x > 0 && !fixed[i-1] {
				val -= wLeft[i] * p[i-1]
			}
			if x+1 < nx && !fixed[i+1] {
				val -= wLeft[i+1] * p[i+1]
			}
			if i >= nx && !fixed[i-nx] {
				val -= wDown[i] * p[i-nx]
			}
			if i+nx < n && !fixed[i+nx] {
				val -= wDown[i+nx] * p[i+nx]
			}
			ap[i] = val
			pAp += p[i] * val
		}
		if pAp == 0 {
			return it, rel, fmt.Errorf("IC(0)-CG breakdown at iter %d", it)
		}
		alpha := rz / pAp
		rNorm2 = 0.0
		for i := 0; i < n; i++ {
			if fixed[i] {
				continue
			}
			pot[i] += alpha * p[i]
			r[i] -= alpha * ap[i]
			rNorm2 += r[i] * r[i]
		}
		rel = math.Sqrt(rNorm2) / bNorm
		if rel <= tol {
			return it, rel, nil
		}
		applyPrecond(r, z)
		rzNew := 0.0
		for i := 0; i < n; i++ {
			if !fixed[i] {
				rzNew += r[i] * z[i]
			}
		}
		beta := rzNew / rz
		rz = rzNew
		for i := 0; i < n; i++ {
			if !fixed[i] {
				p[i] = z[i] + beta*p[i]
			}
		}
	}
	return maxIter, rel, fmt.Errorf("IC(0)-CG did not converge after %d iterations (residual=%.3e)", maxIter, rel)
}

// EstimateImpedance computes quasi-static 2D electrostatic impedance (ohms) and
// propagation delay (ps/mm) for a single microstrip, offset stripline, CPWG, or
// symmetric edge-coupled differential pair (odd or even mode).
func EstimateImpedance(spec ImpedanceSpec) (ImpedanceResult, error) {
	step := spec.Step
	if step == 0 {
		step = 0.004
	}
	extent := spec.Extent
	if extent == 0 {
		extent = 26
	}
	mode := spec.Mode
	if mode == "" {
		mode = "odd"
	}
	if !finite(spec.W) || !finite(spec.H) || !finite(spec.T) || !finite(spec.Er) ||
		!finite(spec.Mask) || !finite(spec.MaskEr) || !finite(step) || !finite(extent) ||
		!(spec.W >= 0.02 && spec.W <= 2 && spec.H >= 0.01 && spec.H <= 2 &&
			spec.T >= 0.001 && spec.T <= 0.2 && spec.Er >= 1 && spec.Er <= 20 &&
			spec.Mask >= 0 && spec.Mask <= 0.15 && spec.MaskEr >= 1 && spec.MaskEr <= 20 &&
			step >= 0.0007 && step <= 0.05 && extent >= 6 && extent <= 100) {
		return ImpedanceResult{}, fmt.Errorf("unsupported cross-section parameters")
	}
	if mode != "odd" && mode != "even" {
		return ImpedanceResult{}, fmt.Errorf("mode must be odd or even (got %q)", mode)
	}
	if spec.Gap == nil && mode != "odd" {
		return ImpedanceResult{}, fmt.Errorf("even mode symmetry applies only to a symmetric pair")
	}
	if spec.Gap != nil && (!finite(*spec.Gap) || *spec.Gap < 0.02 || *spec.Gap > 3) {
		return ImpedanceResult{}, fmt.Errorf("pair edge gap must be in [0.02, 3] mm")
	}
	if spec.Coplanar != nil && (!finite(*spec.Coplanar) || *spec.Coplanar < 0.03 || *spec.Coplanar > 2) {
		return ImpedanceResult{}, fmt.Errorf("coplanar ground gap must be in [0.03, 2] mm")
	}
	if spec.CoverH != nil {
		if spec.Mask != 0 || !finite(*spec.CoverH) || *spec.CoverH < 0.01 || *spec.CoverH > 1.6 ||
			spec.CoverEr == nil || !finite(*spec.CoverEr) || *spec.CoverEr < 1 || *spec.CoverEr > 20 {
			return ImpedanceResult{}, fmt.Errorf("stripline requires coverH in [0.01,1.6], coverEr in [1,20], and mask=0")
		}
	} else if spec.CoverEr != nil {
		return ImpedanceResult{}, fmt.Errorf("coverEr supplied without coverH")
	}

	var a, b float64
	if spec.Gap != nil {
		a = *spec.Gap / 2
		b = a + spec.W
	} else {
		a = 0
		b = spec.W / 2
	}
	features := []float64{0, a, b, b + math.Max(2*step, spec.Mask)}
	if spec.Coplanar != nil {
		features = append(features, b+*spec.Coplanar)
	}
	farX := features[0]
	for _, f := range features[1:] {
		if f > farX {
			farX = f
		}
	}
	xs := buildStretchedMesh(features, step, farX+extent*spec.H)
	var ys []float64
	if spec.CoverH != nil {
		ys = buildStretchedMesh([]float64{0, spec.H, spec.H + spec.T, spec.H + spec.T + *spec.CoverH}, step, spec.H+spec.T+*spec.CoverH)
	} else {
		ys = buildStretchedMesh([]float64{0, spec.H, spec.H + spec.Mask, spec.H + spec.T, spec.H + spec.T + spec.Mask}, step, spec.H+spec.T+spec.Mask+extent*spec.H)
	}
	nx, ny := len(xs), len(ys)
	if nx*ny > 550000 {
		return ImpedanceResult{}, fmt.Errorf("grid too large (%dx%d > 550000)", nx, ny)
	}
	n := nx * ny
	fixed := make([]bool, n)
	initPot := make([]float64, n)
	for j := 0; j < ny; j++ {
		y := ys[j]
		for i := 0; i < nx; i++ {
			x := xs[i]
			k := j*nx + i
			pos := x >= a && x <= b && y >= spec.H && y <= spec.H+spec.T
			if pos {
				fixed[k] = true
				initPot[k] = 1.0
				continue
			}
			if y == 0 || (spec.CoverH != nil && j == ny-1) ||
				(spec.Gap != nil && mode == "odd" && x == 0) ||
				(spec.Coplanar != nil && x >= b+*spec.Coplanar && y >= spec.H && y <= spec.H+spec.T) {
				fixed[k] = true
			}
		}
	}

	cellEr := func(j, i int) float64 {
		if spec.CoverH != nil {
			if ys[j] < spec.H+spec.T {
				return spec.Er
			}
			return *spec.CoverEr
		}
		if ys[j] < spec.H {
			return spec.Er
		}
		maskX := (xs[i] >= a && xs[i] < b) || (spec.Coplanar != nil && xs[i] >= b+*spec.Coplanar)
		top := spec.H + spec.Mask
		if maskX {
			top = spec.H + spec.T + spec.Mask
		}
		if ys[j] >= top {
			return 1.0
		}
		return spec.MaskEr
	}

	solveCap := func(useDielectric bool) (float64, int, float64, error) {
		wLeft := make([]float64, n)
		wDown := make([]float64, n)
		for j := 0; j < ny-1; j++ {
			dy := ys[j+1] - ys[j]
			for i := 0; i < nx-1; i++ {
				dx := xs[i+1] - xs[i]
				e := 1.0
				if useDielectric {
					e = cellEr(j, i)
				}
				cx := e * dy / dx / 2
				cy := e * dx / dy / 2
				k := j*nx + i
				wLeft[k+1] += cx
				wLeft[k+nx+1] += cx
				wDown[k+nx] += cy
				wDown[k+nx+1] += cy
			}
		}
		pot := make([]float64, n)
		copy(pot, initPot)
		iters, res, err := solveIC0CG(nx, ny, wLeft, wDown, fixed, pot)
		if err != nil {
			return 0, iters, res, err
		}
		energy := 0.0
		for j := 0; j < ny; j++ {
			for i := 0; i < nx; i++ {
				k := j*nx + i
				if i > 0 {
					diff := pot[k] - pot[k-1]
					energy += wLeft[k] * diff * diff
				}
				if j > 0 {
					diff := pot[k] - pot[k-nx]
					energy += wDown[k] * diff * diff
				}
			}
		}
		symScale := 2.0
		if spec.Gap != nil {
			symScale = 1.0
		}
		return eps0Vacuum * energy * symScale, iters, res, nil
	}

	c1, it1, res1, err := solveCap(true)
	if err != nil {
		return ImpedanceResult{}, fmt.Errorf("dielectric solve: %w", err)
	}
	c0, it0, res0, err := solveCap(false)
	if err != nil {
		return ImpedanceResult{}, fmt.Errorf("vacuum solve: %w", err)
	}
	epsEff := c1 / c0
	delay := 1e9 * math.Sqrt(epsEff) / speedOfLight
	zModal := 1.0 / (speedOfLight * math.Sqrt(c1*c0))
	zOut := zModal
	modeLabel := "single"
	if spec.Gap != nil {
		if mode == "odd" {
			modeLabel = "odd pair"
			zOut = 2 * zModal
		} else {
			modeLabel = "even per conductor"
		}
	}
	return ImpedanceResult{
		Mode:       modeLabel,
		ModalOhm:   zModal,
		Ohm:        zOut,
		PsPerMM:    delay,
		EpsEff:     epsEff,
		Grid:       [2]int{nx, ny},
		StepMM:     step,
		Iterations: [2]int{it1, it0},
		Residual:   [2]float64{res1, res0},
		Scope:      "2D quasi-static electrostatic estimate (IC(0)-CG). Uniform straight cross-section only; ignores dispersion, etch trapezoid, surface roughness, glass weave, vias, pads, and plane cutouts.",
	}, nil
}
