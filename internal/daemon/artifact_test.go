package daemon

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"path/filepath"
	"testing"
	"time"

	"github.com/zhoushoujianwork/easyeda-agent/internal/protocol"
)

func TestArtifactFileName(t *testing.T) {
	ts := time.Date(2026, 6, 27, 14, 30, 22, 0, time.Local)
	cases := []struct {
		a    protocol.Artifact
		want string
	}{
		{protocol.Artifact{ID: "art_1a2b3c4d5e6f", Kind: "schematic_snapshot", FileName: "snap.png"},
			"20260627-143022-schematic_snapshot-1a2b3c4d.png"},
		{protocol.Artifact{ID: "art_x", FileName: "bom.tsv"}, // short id, no kind
			"20260627-143022-x.tsv"},
		{protocol.Artifact{ID: "", Kind: "", FileName: "f.csv"}, // nothing but timestamp
			"20260627-143022.csv"},
	}
	for _, c := range cases {
		if got := artifactFileName(&c.a, ts); got != c.want {
			t.Errorf("artifactFileName(%+v) = %q, want %q", c.a, got, c.want)
		}
	}
}

func TestArtifactDir(t *testing.T) {
	s := &Server{opts: Options{ArtifactDir: "/cfg/dir"}}
	// CLI cwd wins → hidden subdir
	if got := s.artifactDir("/home/me/proj"); got != filepath.Join("/home/me/proj", ".easyeda", "artifacts") {
		t.Errorf("cwd case: %q", got)
	}
	// no cwd → configured dir
	if got := s.artifactDir(""); got != "/cfg/dir" {
		t.Errorf("configured case: %q", got)
	}
	// no cwd, no config → fallback
	if got := (&Server{}).artifactDir(""); got != "artifacts" {
		t.Errorf("fallback case: %q", got)
	}
}

func TestPersistArtifactsBackfillsNullSha256(t *testing.T) {
	payload := []byte("fake-png-bytes")
	sum := sha256.Sum256(payload)
	wantHash := hex.EncodeToString(sum[:])
	b64 := base64.StdEncoding.EncodeToString(payload)
	s := &Server{}

	cases := []struct {
		name    string
		result  map[string]any
		wantKey bool
		wantVal any
	}{
		{"nil slot backfilled", map[string]any{"sha256": nil}, true, wantHash},
		{"empty string slot backfilled", map[string]any{"sha256": ""}, true, wantHash},
		{"non-empty hash preserved", map[string]any{"sha256": "already-set"}, true, "already-set"},
		{"absent key not added", map[string]any{"other": 1}, false, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp := &protocol.Response{
				Envelope: protocol.Envelope{CreatedAt: time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)},
				Result:   tc.result,
				Artifacts: []protocol.Artifact{
					{ID: "art_test1234", Kind: "pcb_snapshot", FileName: "snap.png", InlineBase64: b64},
				},
			}
			s.persistArtifacts(resp, t.TempDir())
			got, ok := resp.Result["sha256"]
			if ok != tc.wantKey {
				t.Fatalf("sha256 key present=%v, want %v (result=%v)", ok, tc.wantKey, resp.Result)
			}
			if tc.wantKey && got != tc.wantVal {
				t.Fatalf("result.sha256 = %v, want %v", got, tc.wantVal)
			}
			if resp.Artifacts[0].SHA256 != wantHash {
				t.Fatalf("artifact.SHA256 = %q, want %q", resp.Artifacts[0].SHA256, wantHash)
			}
		})
	}
}
