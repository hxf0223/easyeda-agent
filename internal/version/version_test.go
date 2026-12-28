package version

import "testing"

func TestCommitHash(t *testing.T) {
	old := Commit
	t.Cleanup(func() { Commit = old })

	Commit = "abc12345"
	if got := CommitHash(); got != "abc12345" {
		t.Fatalf("short commit: got %q, want %q", got, "abc12345")
	}

	Commit = "0123456789abcdef0123456789abcdef01234567"
	if got := CommitHash(); got != "01234567" {
		t.Fatalf("full hex commit: got %q, want %q", got, "01234567")
	}

	Commit = "0123456789abcdef-dirty"
	if got := CommitHash(); got != "01234567-dirty" {
		t.Fatalf("dirty commit: got %q, want %q", got, "01234567-dirty")
	}

	Commit = ""
	got := CommitHash()
	if got == "" {
		t.Fatal("empty Commit fallback must not return empty string")
	}
}

func TestNormalizeCommit(t *testing.T) {
	cases := []struct {
		name     string
		rev      string
		modified bool
		want     string
	}{
		{name: "empty", rev: "", modified: false, want: "unknown"},
		{name: "empty modified", rev: "  ", modified: true, want: "unknown"},
		{name: "dirty only", rev: "-dirty", modified: false, want: "unknown"},
		{name: "short hex", rev: "abc12345", modified: false, want: "abc12345"},
		{name: "long hex modified", rev: "0123456789abcdef0123456789abcdef01234567", modified: true, want: "01234567-dirty"},
		{name: "non-hex tag", rev: "custom-build-id", modified: false, want: "custom-build-id"},
		{name: "non-hex modified", rev: "custom-build-id", modified: true, want: "custom-build-id-dirty"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := normalizeCommit(tc.rev, tc.modified); got != tc.want {
				t.Fatalf("normalizeCommit(%q, %v) = %q, want %q", tc.rev, tc.modified, got, tc.want)
			}
		})
	}
}
