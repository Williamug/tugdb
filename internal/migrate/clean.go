package migrate

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/williamug/tugdb/internal/remote"
	"github.com/williamug/tugdb/internal/runner"
)

// What a migration that didn't complete leaves in its run folder: the staged
// dump (a full copy of the data) and the tools' temporary files. The .cnf
// files hold passwords; runners up to v1.0.0-rc.2 left them when killed.
var (
	stagedFolders = []string{runner.DumpDir, "tmp"}
	stagedFiles   = []string{"source.cnf", "destination.cnf", runner.SecretsFile}
)

// Staged returns how many bytes each migration left on the server, by
// migration id. Migrations that left nothing are not in it.
func (s *Server) Staged(ctx context.Context) (map[string]int64, error) {
	// du reports KiB with -k everywhere; a missing path is not an error here.
	out, err := s.Host.Run(ctx, fmt.Sprintf(`cd "$HOME/.tugdb/runs" 2>/dev/null || exit 0
for id in *; do
  [ -d "$id" ] || continue
  (cd "$id" && du -sk %s 2>/dev/null | awk -v id="$id" '{n += $1} END {if (NR) print id, n}')
done; true`, strings.Join(append(append([]string{}, stagedFolders...), stagedFiles...), " ")), nil)
	if err != nil {
		return nil, fmt.Errorf("list what migrations left: %w", err)
	}
	return parseStaged(out)
}

func parseStaged(out string) (map[string]int64, error) {
	left := map[string]int64{}
	for _, l := range strings.Split(strings.TrimSpace(out), "\n") {
		if l == "" {
			continue
		}
		id, kib, ok := strings.Cut(l, " ")
		n, err := strconv.ParseInt(kib, 10, 64)
		if !ok || err != nil {
			return nil, fmt.Errorf("list what migrations left: unexpected answer %q", l)
		}
		left[id] = n * 1024
	}
	return left, nil
}

var idPattern = regexp.MustCompile(`^mig-[0-9a-f]+(-[0-9a-f]+)*$`)

// Discard deletes a migration's staged dump and temporary files from the
// server. Its logs, job and state stay, and it can still be resumed: the
// source is then copied again. The caller makes sure it isn't running.
func (s *Server) Discard(ctx context.Context, id string) error {
	cmd, err := discardCommand(id)
	if err != nil {
		return err
	}
	if _, err := s.Host.Run(ctx, cmd, nil); err != nil {
		return fmt.Errorf("delete what %s left: %w", id, err)
	}
	return nil
}

func discardCommand(id string) (string, error) {
	// The id becomes part of a path given to rm -rf.
	if !idPattern.MatchString(id) {
		return "", fmt.Errorf("%q is not a migration id", id)
	}
	// The record that the dump is complete goes first, so that a dump deleted
	// halfway is never reused. The state then no longer mentions a dump.
	return fmt.Sprintf(`cd %s && rm -f %s && rm -rf %s && rm -f %s && { [ ! -f %[5]s ] || sed -i 's/"staging_bytes": [0-9]*/"staging_bytes": 0/' %[5]s; }`,
		remote.Quote(runner.RunDir(id)), runner.DumpCompleteFile, strings.Join(stagedFolders, " "), strings.Join(stagedFiles, " "), runner.StateFile), nil
}
