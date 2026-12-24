package cli

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"

	"github.com/williamug/tugdb/internal/connection"
	"github.com/williamug/tugdb/internal/runner"
	"github.com/williamug/tugdb/internal/secrets"
	"github.com/williamug/tugdb/internal/state/sqlite"
)

func TestConnectionRemove(t *testing.T) {
	ctx := context.Background()
	store, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	mem := secrets.Memory{}
	var out bytes.Buffer
	e := &env{store: store, secrets: mem, out: &out, errOut: io.Discard, log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	for _, n := range []string{"old", "new"} {
		if err := store.CreateConnection(ctx, &connection.Connection{Name: n, Host: "h", Port: 3306, Database: "d", Username: "u"}); err != nil {
			t.Fatal(err)
		}
		mem.Set(secrets.Key(n, connection.SecretPassword), "pw")
	}
	if err := store.CreateMigration(ctx, &sqlite.Migration{ID: "mig-1", Source: "old", Destination: "new", Status: runner.StatusRunning}); err != nil {
		t.Fatal(err)
	}
	remove := func(args ...string) error {
		cmd := newConnRemoveCmd(e)
		cmd.SetArgs(args)
		cmd.SilenceUsage, cmd.SilenceErrors = true, true
		return cmd.ExecuteContext(ctx)
	}

	if err := remove("old"); err == nil || !strings.Contains(err.Error(), "mig-1") {
		t.Fatalf("removed while a migration runs: %v", err)
	}
	if len(mem) != 2 {
		t.Fatal("a refused removal deleted a password")
	}
	if err := remove("new", "--force"); err != nil {
		t.Fatalf("--force: %v", err)
	}
	store.UpdateMigrationStatus(ctx, "mig-1", runner.StatusCompleted, nil)
	if err := remove("old"); err != nil {
		t.Fatalf("after the migration ended: %v", err)
	}
	if len(mem) != 0 {
		t.Errorf("passwords left: %d", len(mem))
	}
	if err := remove("old"); err == nil {
		t.Error("removing an unknown connection succeeded")
	}
}
