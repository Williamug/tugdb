package cli

import (
	"errors"
	"strings"
	"testing"

	"github.com/williamug/tugdb/internal/runner"
	"github.com/williamug/tugdb/internal/state/sqlite"
)

func TestWhyKept(t *testing.T) {
	for _, status := range []string{runner.StatusFailed, runner.StatusCompleted, runner.StatusCopied} {
		if why := whyKept(status, nil, nil); why != "" {
			t.Errorf("%s migration kept: %s", status, why)
		}
	}
	if whyKept(runner.StatusRunning, nil, nil) == "" {
		t.Error("a running migration's dump may be deleted")
	}
	if whyKept(runner.StatusFailed, []string{"12 myloader_loader"}, nil) == "" {
		t.Error("deleted under a MyLoader that is still working")
	}
	if whyKept(runner.StatusFailed, nil, errors.New("connection lost")) == "" {
		t.Error("deleted without knowing the state")
	}
}

func TestByServer(t *testing.T) {
	m := func(id, via, host string) *sqlite.Migration {
		return &sqlite.Migration{ID: id, Config: sqlite.MigrationConfig{RunnerVia: via, RunnerHost: host}}
	}
	g := byServer([]*sqlite.Migration{m("1", "vps", "a"), m("2", "other", "b"), m("3", "vps", "a"), m("4", "vps", "c")})
	if len(g) != 3 || len(g[0]) != 2 || g[0][1].ID != "3" || g[2][0].ID != "4" {
		t.Errorf("groups: %v", g)
	}
}

func TestResumeSummaryAfterClean(t *testing.T) {
	for bytes, want := range map[int64]string{0: "copied again", 500: "reused"} {
		var out strings.Builder
		st := &runner.State{StagingBytes: bytes, Stages: []runner.StageState{{Name: "extract", Status: "done"}, {Name: "restore", Status: "failed"}}}
		renderResumeSummary(&env{out: &out}, "mig-1", "a", "b", "host", st)
		if !strings.Contains(out.String(), want) {
			t.Errorf("%d bytes staged: want %q in:\n%s", bytes, want, out.String())
		}
	}
}
