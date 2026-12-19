package sqlite

import (
	"context"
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
	if err != nil || v != 1 {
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
	if v, _ := s2.SchemaVersion(ctx); v != 1 {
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
