package app

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/zhoushoujianwork/easyeda-agent/internal/daemon"
)

// defaultAuditDir mirrors the daemon's write-side resolution
// (daemon.EnvAuditDir, else ~/.easyeda-agent/audit) so reads always land where
// the writes went — an env override that only one side honoured would silently
// show an empty log.
func defaultAuditDir() string {
	if dir := os.Getenv(daemon.EnvAuditDir); dir != "" {
		return dir
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		home = os.Getenv("HOME")
	}
	return filepath.Join(home, ".easyeda-agent", "audit")
}

// newAuditCmd returns the "audit" subcommand group.
func newAuditCmd(stdout, stderr io.Writer) *cobra.Command {
	audit := &cobra.Command{
		Use:   "audit",
		Short: "Inspect the action audit log",
	}
	audit.AddCommand(newAuditTailCmd(stdout, stderr))
	audit.AddCommand(newAuditExportCmd(stdout, stderr))
	audit.AddCommand(newAuditCostCmd(stdout, stderr))
	return audit
}

// newAuditTailCmd returns "audit tail [-n N] [--dir <dir>]".
func newAuditTailCmd(stdout, stderr io.Writer) *cobra.Command {
	var n int
	var dir string

	cmd := &cobra.Command{
		Use:   "tail",
		Short: "Show the most recent dispatches from the JSONL audit log",
		Args:  cobra.NoArgs,
		Example: `  easyeda audit tail
  easyeda audit tail -n 50
  easyeda audit tail --dir /path/to/audit`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if dir == "" {
				dir = defaultAuditDir()
			}

			lines, err := readLastLines(dir, n)
			if err != nil {
				return err
			}
			for _, line := range lines {
				fmt.Fprintln(stdout, line)
			}
			return nil
		},
	}

	cmd.Flags().IntVarP(&n, "lines", "n", 20, "number of lines to show")
	cmd.Flags().StringVar(&dir, "dir", "", "audit log directory (default ~/.easyeda-agent/audit)")
	return cmd
}

// readLastLines walks the audit directory in reverse chronological order
// (newest day first) and accumulates up to n lines from the most recent files.
func readLastLines(dir string, n int) ([]string, error) {
	if n <= 0 {
		return nil, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("no audit log directory at %s (run the daemon first)", dir)
		}
		return nil, err
	}
	files := make([]string, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".jsonl") {
			continue
		}
		files = append(files, e.Name())
	}
	sort.Sort(sort.Reverse(sort.StringSlice(files)))

	var collected []string
	for _, name := range files {
		if len(collected) >= n {
			break
		}
		path := filepath.Join(dir, name)
		need := n - len(collected)
		lines, err := readLastFileLines(path, need)
		if err != nil {
			return nil, err
		}
		// Older lines first within the file.
		collected = append(lines, collected...)
	}
	return collected, nil
}

// readLastFileLines streams path with no fixed line-length cap and keeps only
// the final limit lines in a ring buffer so large JSONL files never exhaust
// bufio.Scanner's token limit or memory.
func readLastFileLines(path string, limit int) ([]string, error) {
	if limit <= 0 {
		return nil, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	reader := bufio.NewReaderSize(f, 64*1024)
	ring := make([]string, limit)
	pos := 0
	count := 0
	push := func(line string) {
		line = strings.TrimSuffix(line, "\n")
		line = strings.TrimSuffix(line, "\r")
		ring[pos] = line
		pos = (pos + 1) % limit
		count++
	}
	for {
		line, err := reader.ReadString('\n')
		if len(line) > 0 {
			push(line)
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return nil, err
		}
	}
	if count == 0 {
		return nil, nil
	}
	if count <= limit {
		out := make([]string, count)
		copy(out, ring[:count])
		return out, nil
	}
	out := make([]string, limit)
	copy(out, ring[pos:])
	copy(out[limit-pos:], ring[:pos])
	return out, nil
}

// (unused but available for a future `audit since <duration>` subcommand)
var _ = time.Now
