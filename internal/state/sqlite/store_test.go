package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/williamug/tugdb/internal/connection"
)

func openTemp(t *testing.T) (*Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "state.db")
	s, err := Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s, path
}

func TestMigrateAndReopen(t *testing.T) {
	s, path := openTemp(t)
	ctx := context.Background()
	v, err := s.SchemaVersion(ctx)
	if err != nil || v != 2 {
		t.Fatalf("schema version = %d, %v", v, err)
	}
	st, _ := os.Stat(path)
	if st.Mode().Perm() != 0o600 {
		t.Errorf("state db mode = %o, want 600", st.Mode().Perm())
	}
	s.Close()

	// Reopening must not re-apply migrations.
	s2, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	if v, _ := s2.SchemaVersion(ctx); v != 2 {
		t.Fatalf("schema version after reopen = %d", v)
	}
}

func TestConnectionCRUD(t *testing.T) {
	s, _ := openTemp(t)
	ctx := context.Background()

	c := &connection.Connection{
		Name: "vps", Host: "127.0.0.1", Port: 3306, Database: "shop", Username: "root",
		TLS: connection.TLSRequired, Timeout: 5 * time.Second,
		SSH: &connection.SSH{Host: "vps.example.com", Port: 22, User: "deploy"},
	}
	if err := s.CreateConnection(ctx, c); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateConnection(ctx, c); !errors.Is(err, ErrExists) {
		t.Fatalf("duplicate insert err = %v", err)
	}

	got, err := s.GetConnection(ctx, "vps")
	if err != nil {
		t.Fatal(err)
	}
	if got.SSH == nil || got.SSH.User != "deploy" || got.Timeout != 5*time.Second || got.TLS != connection.TLSRequired {
		t.Fatalf("round trip mismatch: %+v", got)
	}

	list, _ := s.ListConnections(ctx)
	if len(list) != 1 {
		t.Fatalf("list len = %d", len(list))
	}
	if err := s.DeleteConnection(ctx, "vps"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetConnection(ctx, "vps"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("get after delete err = %v", err)
	}
}

func addConn(t *testing.T, s *Store, name string) {
	t.Helper()
	if err := s.CreateConnection(context.Background(), &connection.Connection{Name: name, Host: "h", Port: 3306, Database: "d", Username: "u"}); err != nil {
		t.Fatal(err)
	}
}

// A connection can be removed after a migration used it; the record stays,
// and finds the connection again if it is added under the same name.
func TestRemoveConnectionKeepsHistory(t *testing.T) {
	s, _ := openTemp(t)
	ctx := context.Background()
	addConn(t, s, "old")
	addConn(t, s, "new")
	now := time.Now().UTC()
	if err := s.CreateMigration(ctx, &Migration{ID: "mig-1", Source: "old", Destination: "new", Status: "completed", StartedAt: &now,
		Config: MigrationConfig{RunnerVia: "new"}}); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"old", "new"} {
		if err := s.DeleteConnection(ctx, n); err != nil {
			t.Fatalf("remove %s: %v", n, err)
		}
	}
	m, err := s.GetMigration(ctx, "mig-1")
	if err != nil || m.Source != "old" || m.Destination != "new" || m.Config.RunnerVia != "new" || m.StartedAt == nil {
		t.Fatalf("record after removal: %+v, %v", m, err)
	}
	if l, err := s.ListMigrations(ctx); err != nil || len(l) != 1 {
		t.Fatalf("list after removal: %v, %v", l, err)
	}
	addConn(t, s, "new")
}

// A state database from v1.0.0-rc.2 (schema 1) keeps its history.
func TestUpgradeFromSchema1(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.db")
	ctx := context.Background()
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	schema, err := migrationFiles.ReadFile("migrations/0001_initial.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{string(schema), "PRAGMA user_version = 1",
		`INSERT INTO connections (id, name, database_name, username, created_at, updated_at) VALUES (4, 'old', 'd', 'u', '', ''), (9, 'new', 'd', 'u', '', '')`,
		`INSERT INTO migrations (id, source_connection_id, destination_connection_id, strategy, status, configuration, started_at, created_at, updated_at)
		 VALUES ('mig-1', 4, 9, 'logical-parallel', 'completed', '{"runner_via":"new"}', '2026-12-22T10:00:00Z', '2026-12-22T10:00:00Z', ''),
		        ('mig-2', 9, 4, 'logical-parallel', 'failed', '{}', NULL, '2026-12-22T11:00:00Z', '')`} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()

	s, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	l, err := s.ListMigrations(ctx)
	if err != nil || len(l) != 2 || l[0].ID != "mig-2" || l[0].Source != "new" || l[1].Source != "old" || l[1].Destination != "new" ||
		l[1].Status != "completed" || l[1].Config.RunnerVia != "new" || l[1].StartedAt == nil {
		t.Fatalf("history after the upgrade: %+v, %v", l, err)
	}
	if err := s.DeleteConnection(ctx, "old"); err != nil {
		t.Errorf("remove after the upgrade: %v", err)
	}
	var bad int
	if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM pragma_foreign_key_check").Scan(&bad); err != nil || bad != 0 {
		t.Errorf("foreign key problems: %d, %v", bad, err)
	}
}
