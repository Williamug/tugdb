package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/williamug/tugdb/internal/connection"
)

// ErrNotFound means the requested record does not exist.
var ErrNotFound = errors.New("not found")

// ErrExists means a record with the same unique key already exists.
var ErrExists = errors.New("already exists")

const tsLayout = time.RFC3339Nano

// CreateConnection inserts a connection. The name must be unique.
func (s *Store) CreateConnection(ctx context.Context, c *connection.Connection) error {
	sshJSON, err := encodeSSH(c.SSH)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO connections (name, host, port, socket, database_name, username, tls_mode, timeout_ms, ssh_config, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		c.Name, c.Host, c.Port, c.Socket, c.Database, c.Username, string(c.TLS),
		c.Timeout.Milliseconds(), sshJSON, now.Format(tsLayout), now.Format(tsLayout))
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE constraint failed") {
			return fmt.Errorf("connection %q: %w", c.Name, ErrExists)
		}
		return fmt.Errorf("insert connection: %w", err)
	}
	c.ID, _ = res.LastInsertId()
	c.CreatedAt, c.UpdatedAt = now, now
	return nil
}

// GetConnection loads a connection by name.
func (s *Store) GetConnection(ctx context.Context, name string) (*connection.Connection, error) {
	row := s.db.QueryRowContext(ctx, selectConnection+" WHERE name = ?", name)
	c, err := scanConnection(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("connection %q: %w", name, ErrNotFound)
	}
	return c, err
}

// ListConnections returns all connections ordered by name.
func (s *Store) ListConnections(ctx context.Context) ([]*connection.Connection, error) {
	rows, err := s.db.QueryContext(ctx, selectConnection+" ORDER BY name")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*connection.Connection
	for rows.Next() {
		c, err := scanConnection(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// DeleteConnection removes a connection by name.
func (s *Store) DeleteConnection(ctx context.Context, name string) error {
	res, err := s.db.ExecContext(ctx, "DELETE FROM connections WHERE name = ?", name)
	if err != nil {
		if strings.Contains(err.Error(), "FOREIGN KEY constraint failed") {
			return fmt.Errorf("connection %q is used by recorded migrations", name)
		}
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("connection %q: %w", name, ErrNotFound)
	}
	return nil
}

const selectConnection = `SELECT id, name, host, port, socket, database_name, username, tls_mode, timeout_ms, ssh_config, created_at, updated_at FROM connections`

type scanner interface{ Scan(dest ...any) error }

func scanConnection(r scanner) (*connection.Connection, error) {
	var (
		c                connection.Connection
		tls              string
		timeoutMS        int64
		sshJSON          sql.NullString
		created, updated string
	)
	if err := r.Scan(&c.ID, &c.Name, &c.Host, &c.Port, &c.Socket, &c.Database, &c.Username,
		&tls, &timeoutMS, &sshJSON, &created, &updated); err != nil {
		return nil, err
	}
	c.TLS = connection.TLSMode(tls)
	c.Timeout = time.Duration(timeoutMS) * time.Millisecond
	if sshJSON.Valid && sshJSON.String != "" {
		c.SSH = &connection.SSH{}
		if err := json.Unmarshal([]byte(sshJSON.String), c.SSH); err != nil {
			return nil, fmt.Errorf("decode ssh config of %q: %w", c.Name, err)
		}
	}
	c.CreatedAt, _ = time.Parse(tsLayout, created)
	c.UpdatedAt, _ = time.Parse(tsLayout, updated)
	return &c, nil
}

func encodeSSH(s *connection.SSH) (any, error) {
	if s == nil {
		return nil, nil
	}
	b, err := json.Marshal(s)
	if err != nil {
		return nil, err
	}
	return string(b), nil
}
