package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// Migration is the local record of a migration started from this computer.
// The runner's state file on the server is the source of truth for progress;
// this record remembers where to find it.
type Migration struct {
	ID          string
	Source      string // connection names
	Destination string
	Strategy    string
	Status      string
	Config      MigrationConfig
	StartedAt   *time.Time
	CompletedAt *time.Time
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// MigrationConfig is stored as JSON in migrations.configuration.
type MigrationConfig struct {
	RunnerVia  string `json:"runner_via"`  // connection whose SSH settings reach the runner
	RunnerHost string `json:"runner_host"` // user@host:port, for display
	RunnerBin  string `json:"runner_bin"`
	LockMode   string `json:"lock_mode"`
	Definers   string `json:"definers"`
	Overwrite  bool   `json:"overwrite"`
	Workers    int    `json:"workers"`
}

// CreateMigration inserts a migration record.
func (s *Store) CreateMigration(ctx context.Context, m *Migration) error {
	cfg, err := json.Marshal(m.Config)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	_, err = s.db.ExecContext(ctx, `
		INSERT INTO migrations (id, name, source_connection_id, destination_connection_id, strategy, status, configuration, started_at, created_at, updated_at)
		VALUES (?, '', (SELECT id FROM connections WHERE name = ?), (SELECT id FROM connections WHERE name = ?), ?, ?, ?, ?, ?, ?)`,
		m.ID, m.Source, m.Destination, m.Strategy, m.Status, string(cfg), ts(m.StartedAt), now.Format(tsLayout), now.Format(tsLayout))
	if err != nil {
		return fmt.Errorf("record migration: %w", err)
	}
	m.CreatedAt, m.UpdatedAt = now, now
	return nil
}

// UpdateMigrationStatus records the latest known status.
func (s *Store) UpdateMigrationStatus(ctx context.Context, id, status string, completedAt *time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE migrations SET status = ?, completed_at = ?, updated_at = ? WHERE id = ?`,
		status, ts(completedAt), time.Now().UTC().Format(tsLayout), id)
	return err
}

// GetMigration loads one migration.
func (s *Store) GetMigration(ctx context.Context, id string) (*Migration, error) {
	m, err := scanMigration(s.db.QueryRowContext(ctx, selectMigration+" WHERE m.id = ?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("migration %q: %w", id, ErrNotFound)
	}
	return m, err
}

// ListMigrations returns migrations, newest first.
func (s *Store) ListMigrations(ctx context.Context) ([]*Migration, error) {
	rows, err := s.db.QueryContext(ctx, selectMigration+" ORDER BY m.created_at DESC")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Migration
	for rows.Next() {
		m, err := scanMigration(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

const selectMigration = `
	SELECT m.id, s.name, d.name, m.strategy, m.status, m.configuration, m.started_at, m.completed_at, m.created_at, m.updated_at
	FROM migrations m
	JOIN connections s ON s.id = m.source_connection_id
	JOIN connections d ON d.id = m.destination_connection_id`

func scanMigration(r scanner) (*Migration, error) {
	var (
		m                  Migration
		cfg                string
		started, completed sql.NullString
		created, updated   string
	)
	if err := r.Scan(&m.ID, &m.Source, &m.Destination, &m.Strategy, &m.Status, &cfg, &started, &completed, &created, &updated); err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(cfg), &m.Config); err != nil {
		return nil, fmt.Errorf("decode migration %s configuration: %w", m.ID, err)
	}
	m.StartedAt, m.CompletedAt = parseTS(started), parseTS(completed)
	m.CreatedAt, _ = time.Parse(tsLayout, created)
	m.UpdatedAt, _ = time.Parse(tsLayout, updated)
	return &m, nil
}

func ts(t *time.Time) any {
	if t == nil {
		return nil
	}
	return t.UTC().Format(tsLayout)
}

func parseTS(s sql.NullString) *time.Time {
	if !s.Valid {
		return nil
	}
	t, err := time.Parse(tsLayout, s.String)
	if err != nil {
		return nil
	}
	return &t
}
