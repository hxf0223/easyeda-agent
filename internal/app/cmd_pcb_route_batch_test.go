package app

import (
	"bytes"
	"github.com/zhoushoujianwork/easyeda-agent/pkg/pcbrouting/negotiated"
	"github.com/zhoushoujianwork/easyeda-agent/pkg/pcbrouting/negotiated/route"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func batchFixture() *boardSnapshot {
	_, s := routeSolverFixture()
	s.ComponentsAvailability = "available"
	s.Stackup = &boardStackup{CopperLayerCount: 2}
	s.Rules.ClearanceTrackTrackMil = 6
	return s
}
func TestPCBRouteBatchOffline(t *testing.T) {
	d := t.TempDir()
	in, out := filepath.Join(d, "board.json"), filepath.Join(d, "plan.json")
	s := batchFixture()
	writeRouteJSON(t, in, s)
	var stdout, stderr bytes.Buffer
	run := func(args ...string) error {
		stdout.Reset()
		stderr.Reset()
		cmd := newPcbRouteCmd(&stdout, &stderr)
		cmd.SilenceUsage = true
		cmd.SilenceErrors = true
		cmd.SetArgs(append([]string{"batch", "--board", in, "--out", out}, args...))
		return cmd.Execute()
	}
	if err := run("--net", "A", "--net", "B"); err != nil {
		t.Fatal(err, stdout.String(), stderr.String())
	}
	if !strings.Contains(stdout.String(), `"nativeDRC":"not-run"`) {
		t.Fatal(stdout.String())
	}
	target, err := loadPlanApplyTarget(out, map[int]int{0: 1, 1: 2}, nil)
	if err != nil || len(target.Replace) != 2 || len(target.Lines) == 0 {
		t.Fatal(target, err)
	}
	if err := run("--net", "A"); err == nil {
		t.Fatal("overwrote existing plan")
	}
	out = filepath.Join(d, "blocked.json")
	for _, args := range [][]string{{"--net", "A", "--movable", "A"}, {"--net", "unknown"}, {"--net", "A", "--width", "2"}, {"--net", "A", "--seeds", "0"}} {
		if err := run(args...); err == nil {
			t.Fatal(args)
		}
	}
	// Block both layers from edge to edge.
	for _, layer := range []int{1, 2} {
		s.Copper.Lines = append(s.Copper.Lines, map[string]any{"net": "wall", "layer": layer, "startX": 150, "startY": 0, "endX": 150, "endY": 200, "lineWidth": 20, "locked": true})
	}
	writeRouteJSON(t, in, s)
	if err := run("--net", "A"); err == nil || !strings.Contains(stdout.String(), `"planWritten":false`) {
		t.Fatal(err, stdout.String())
	}
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Fatal("partial plan exported")
	}
}

func TestPCBRouteBatchRejectsUnsupported(t *testing.T) {
	for _, mutate := range []func(*boardSnapshot){
		func(s *boardSnapshot) { s.CopperLayers = 4 },
		func(s *boardSnapshot) { s.Copper.ArcsAvailable = nil },
		func(s *boardSnapshot) { s.Copper.Availability["vias"] = "unknown" },
		func(s *boardSnapshot) { s.Copper.Lines = []any{map[string]any{"net": "A", "layer": 1, "locked": true}} },
		func(s *boardSnapshot) { s.Copper.Pours = []any{map[string]any{"net": "A", "layer": 1}} },
		func(s *boardSnapshot) { s.Partial = []string{"missing"} },
		func(s *boardSnapshot) { s.Rules = nil },
		func(s *boardSnapshot) { s.FootprintHoles = []boardFootprintHole{{Status: "unknown"}} },
	} {
		s := batchFixture()
		mutate(s)
		opt := negotiated.Options{Rules: route.DefaultRules()}
		if _, err := batchBoard(routeJSON(t, s), []string{"A"}, &opt); err == nil {
			t.Fatal("unsupported input accepted", s)
		}
	}
}

func TestPCBRouteBatchFourLayerPureInnerPlanes(t *testing.T) {
	s := batchFixture()
	s.CopperLayers = 4
	s.Stackup = &boardStackup{
		CopperLayerCount: 4,
		Layers: []boardStackupLayer{
			{ID: 1, Name: "Top Layer", Type: "TOP"},
			{ID: 15, Name: "Inner1", Type: "SIGNAL"},
			{ID: 16, Name: "Inner2", Type: "SIGNAL"},
			{ID: 2, Name: "Bottom Layer", Type: "BOTTOM"},
		},
	}
	s.Copper.Pours = []any{
		map[string]any{"layer": 15, "net": "GND"},
		map[string]any{"layer": 16, "net": "3V3"},
	}

	d := t.TempDir()
	in, out := filepath.Join(d, "board4l.json"), filepath.Join(d, "plan4l.json")
	writeRouteJSON(t, in, s)

	var stdout, stderr bytes.Buffer
	run := func(args ...string) error {
		stdout.Reset()
		stderr.Reset()
		cmd := newPcbRouteCmd(&stdout, &stderr)
		cmd.SilenceUsage = true
		cmd.SilenceErrors = true
		cmd.SetArgs(append([]string{"batch", "--board", in, "--out", out}, args...))
		return cmd.Execute()
	}

	// Auto-detects inner reference planes on L15/L16 and solves on L1/L2.
	if err := run("--net", "A", "--net", "B"); err != nil {
		t.Fatalf("auto 4L inner-plane batch failed: %v\nstdout=%s\nstderr=%s", err, stdout.String(), stderr.String())
	}
	if !strings.Contains(stdout.String(), `"copperLayers":4`) || !strings.Contains(stdout.String(), `"innerPlaneNets":["3V3","GND"]`) {
		t.Fatalf("unexpected 4L summary: %s", stdout.String())
	}

	// Reject routing an inner plane net.
	opt := negotiated.Options{Rules: route.DefaultRules()}
	if _, err := batchBoard(routeJSON(t, s), []string{"GND"}, &opt); err == nil || !strings.Contains(err.Error(), "plane net GND") {
		t.Fatalf("expected inner plane net rejection, got %v", err)
	}

	// Reject inner-layer track even with --signal-layers 1,2.
	sWithInnerTrack := batchFixture()
	*sWithInnerTrack = *s
	sWithInnerTrack.Copper = &boardCopperSnapshot{
		Availability:  s.Copper.Availability,
		ArcsAvailable: s.Copper.ArcsAvailable,
		Lines:         []any{map[string]any{"net": "A", "layer": 15, "locked": false}},
		Pours:         s.Copper.Pours,
	}
	if _, _, err := batchBoardWithOptions(routeJSON(t, sWithInnerTrack), []string{"A"}, &opt, []int{1, 2}); err == nil || !strings.Contains(err.Error(), "layer 15") {
		t.Fatalf("expected inner track rejection, got %v", err)
	}

	// 4L board with no inner pours requires explicit --signal-layers 1,2.
	sNoInnerPour := batchFixture()
	*sNoInnerPour = *s
	sNoInnerPour.Copper = &boardCopperSnapshot{
		Availability:  s.Copper.Availability,
		ArcsAvailable: s.Copper.ArcsAvailable,
		Lines:         s.Copper.Lines,
	}
	if _, _, err := batchBoardWithOptions(routeJSON(t, sNoInnerPour), []string{"A"}, &opt, nil); err == nil || !strings.Contains(err.Error(), "--signal-layers 1,2") {
		t.Fatalf("expected --signal-layers hint, got %v", err)
	}
	if _, meta, err := batchBoardWithOptions(routeJSON(t, sNoInnerPour), []string{"A"}, &opt, []int{1, 2}); err != nil || meta.copperLayers != 4 {
		t.Fatalf("expected explicit --signal-layers 1,2 to succeed, got meta=%+v err=%v", meta, err)
	}
}
