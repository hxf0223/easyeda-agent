package version

import (
	"runtime/debug"
	"strings"
)

// Version and Commit are overridden at build time via -ldflags for release and
// local builds.
var (
	Name    = "easyeda-agent"
	Version = "dev"
	Commit  = ""
)

// CommitHash returns the short commit hash (8 hex chars when hex), preserving
// any "-dirty" suffix. Falls back to Go VCS build info, then "unknown".
func CommitHash() string {
	if c := strings.TrimSpace(Commit); c != "" {
		return normalizeCommit(c, false)
	}
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return "unknown"
	}
	var rev string
	var modified bool
	for _, s := range info.Settings {
		switch s.Key {
		case "vcs.revision":
			rev = s.Value
		case "vcs.modified":
			modified = s.Value == "true"
		}
	}
	return normalizeCommit(rev, modified)
}

func normalizeCommit(rev string, modified bool) string {
	rev = strings.TrimSpace(rev)
	if rev == "" {
		return "unknown"
	}
	dirty := modified
	if strings.HasSuffix(rev, "-dirty") {
		dirty = true
		rev = strings.TrimSuffix(rev, "-dirty")
	}
	if rev == "" {
		return "unknown"
	}
	if len(rev) > 8 && isHexString(rev) {
		rev = rev[:8]
	}
	if dirty {
		return rev + "-dirty"
	}
	return rev
}

func isHexString(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return len(s) > 0
}
