package pcbhs

import (
	"math"
	"testing"
)

func fptr(v float64) *float64 { return &v }

func TestEstimateImpedance_GoldenParity(t *testing.T) {
	// Golden values captured live from upstream microstrip.py (step=0.004 mm).
	cases := []struct {
		name      string
		spec      ImpedanceSpec
		wantMode  string
		wantModal float64
		wantOhm   float64
		wantPsMM  float64
		wantEps   float64
	}{
		{
			name:      "surf-50",
			spec:      ImpedanceSpec{W: 0.16, H: 0.0994, T: 0.035, Er: 4.1, Mask: 0.015, MaskEr: 3.8, Step: 0.004},
			wantMode:  "single",
			wantModal: 50.407203889298835,
			wantOhm:   50.407203889298835,
			wantPsMM:  5.900553860156323,
			wantEps:   3.1291541906800466,
		},
		{
			name:      "diff-85-odd",
			spec:      ImpedanceSpec{W: 0.18, Gap: fptr(0.18), H: 0.0994, T: 0.035, Er: 4.1, Mask: 0.015, MaskEr: 3.8, Step: 0.004, Mode: "odd"},
			wantMode:  "odd pair",
			wantModal: 42.51184151795569,
			wantOhm:   85.02368303591138,
			wantPsMM:  5.674381942667485,
			wantEps:   2.893866787323397,
		},
		{
			name:      "diff-85-even",
			spec:      ImpedanceSpec{W: 0.18, Gap: fptr(0.18), H: 0.0994, T: 0.035, Er: 4.1, Mask: 0.015, MaskEr: 3.8, Step: 0.004, Mode: "even"},
			wantMode:  "even per conductor",
			wantModal: 52.02502275647355,
			wantOhm:   52.02502275647355,
			wantPsMM:  6.120400807558695,
			wantEps:   3.366674529997953,
		},
		{
			name:      "stripline-50",
			spec:      ImpedanceSpec{W: 0.13, H: 0.1088, T: 0.0152, Er: 4.16, Mask: 0, MaskEr: 1, CoverH: fptr(0.55), CoverEr: fptr(4.6), Step: 0.004},
			wantMode:  "single",
			wantModal: 50.6276684341848,
			wantOhm:   50.6276684341848,
			wantPsMM:  6.915428404781874,
			wantEps:   4.298130374547825,
		},
		{
			name:      "cpwg-single",
			spec:      ImpedanceSpec{W: 0.16, H: 0.0994, T: 0.035, Er: 4.1, Mask: 0.015, MaskEr: 3.8, Coplanar: fptr(0.20), Step: 0.004},
			wantMode:  "single",
			wantModal: 49.1189402330811,
			wantOhm:   49.1189402330811,
			wantPsMM:  5.806719586831528,
			wantEps:   3.0304220250241953,
		},
		{
			name:      "diff-stripline",
			spec:      ImpedanceSpec{W: 0.11, Gap: fptr(0.15), H: 0.1088, T: 0.0152, Er: 4.16, Mask: 0, MaskEr: 1, CoverH: fptr(0.55), CoverEr: fptr(4.6), Step: 0.004, Mode: "odd"},
			wantMode:  "odd pair",
			wantModal: 46.1240969649058,
			wantOhm:   92.2481939298116,
			wantPsMM:  6.940228689738566,
			wantEps:   4.32901378144982,
		},
	}

	const maxRelErr = 0.0005 // 0.05%
	relErr := func(got, want float64) float64 {
		return math.Abs(got-want) / want
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, err := EstimateImpedance(tc.spec)
			if err != nil {
				t.Fatalf("EstimateImpedance failed: %v", err)
			}
			if res.Mode != tc.wantMode {
				t.Fatalf("mode=%q want %q", res.Mode, tc.wantMode)
			}
			if e := relErr(res.ModalOhm, tc.wantModal); e > maxRelErr {
				t.Fatalf("modalOhm=%.6f want=%.6f relErr=%.5f%%", res.ModalOhm, tc.wantModal, e*100)
			}
			if e := relErr(res.Ohm, tc.wantOhm); e > maxRelErr {
				t.Fatalf("ohm=%.6f want=%.6f relErr=%.5f%%", res.Ohm, tc.wantOhm, e*100)
			}
			if e := relErr(res.PsPerMM, tc.wantPsMM); e > maxRelErr {
				t.Fatalf("psPerMm=%.6f want=%.6f relErr=%.5f%%", res.PsPerMM, tc.wantPsMM, e*100)
			}
			if e := relErr(res.EpsEff, tc.wantEps); e > maxRelErr {
				t.Fatalf("epsEff=%.6f want=%.6f relErr=%.5f%%", res.EpsEff, tc.wantEps, e*100)
			}
			t.Logf("%s: grid=%v iters=%v ohm=%.4f (err=%.2e) ps/mm=%.4f (err=%.2e) eps=%.4f (err=%.2e)",
				tc.name, res.Grid, res.Iterations, res.Ohm, relErr(res.Ohm, tc.wantOhm),
				res.PsPerMM, relErr(res.PsPerMM, tc.wantPsMM), res.EpsEff, relErr(res.EpsEff, tc.wantEps))
		})
	}
}

func TestEstimateImpedance_InvalidParams(t *testing.T) {
	if _, err := EstimateImpedance(ImpedanceSpec{W: 0.16, H: 0.1, T: 0.035, Er: 4.1, Mask: 0.015, MaskEr: 3.8, Mode: "even"}); err == nil {
		t.Fatal("expected single even mode error")
	}
	if _, err := EstimateImpedance(ImpedanceSpec{W: 0.16, H: 0.1, T: 0.035, Er: 4.1, Mask: 0.015, MaskEr: 3.8, CoverH: fptr(0.5), CoverEr: fptr(4.2)}); err == nil {
		t.Fatal("expected stripline with non-zero mask error")
	}
	if _, err := EstimateImpedance(ImpedanceSpec{W: 0.005, H: 0.1, T: 0.035, Er: 4.1, Mask: 0, MaskEr: 1}); err == nil {
		t.Fatal("expected out-of-range width error")
	}
}
