package runner

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/williamug/tugdb/internal/connection"
	"github.com/williamug/tugdb/internal/database/mysql"
)

// Verify is the result of the quick verification run after a restore.
//
// It is deliberately called "quick": it proves every table has exactly the same
// number of rows and every object exists and has a valid owner. It does not yet
// prove the contents are identical; chunk checksums arrive in Phase 3 (F13).
type Verify struct {
	Level   string        `json:"level"` // "quick"
	Passed  bool          `json:"passed"`
	Tables  []TableCheck  `json:"tables"`
	Objects []ObjectCheck `json:"objects"`
	// MissingDefiners are owners of destination objects that do not exist there (F6).
	MissingDefiners []string `json:"missing_definers,omitempty"`
	Note            string   `json:"note"`
}

// TableCheck compares exact row counts.
type TableCheck struct {
	Name        string `json:"name"`
	SourceRows  int64  `json:"source_rows"`
	DestRows    int64  `json:"destination_rows"`
	Match       bool   `json:"match"`
	Destination bool   `json:"present_on_destination"`
}

// ObjectCheck compares the names of one kind of object.
type ObjectCheck struct {
	Kind        string   `json:"kind"`
	Source      []string `json:"source"`
	Destination []string `json:"destination"`
	Match       bool     `json:"match"`
}

func endpointConn(name string, e Endpoint) *connection.Connection {
	c := &connection.Connection{Name: name, Host: e.Host, Port: e.Port, Database: e.Database, Username: e.User,
		TLS: connection.TLSMode(e.TLS), Timeout: 30 * time.Second}
	return c
}

// QuickVerify compares source and destination after a restore.
func QuickVerify(ctx context.Context, j *Job, sec Secrets) (*Verify, error) {
	src, err := mysql.Open(ctx, endpointConn("source", j.Source), mysql.Secrets{Password: sec.SourcePassword})
	if err != nil {
		return nil, fmt.Errorf("connect to source: %w", err)
	}
	defer src.Close()
	dst, err := mysql.Open(ctx, endpointConn("destination", j.Destination), mysql.Secrets{Password: sec.DestinationPassword})
	if err != nil {
		return nil, fmt.Errorf("connect to destination: %w", err)
	}
	defer dst.Close()

	v := &Verify{Level: "quick", Passed: true,
		Note: "Exact row counts and object lists. Content checksums arrive in a later release."}

	objects := []struct{ kind, query string }{
		{"tables", "SELECT TABLE_NAME FROM information_schema.TABLES WHERE TABLE_SCHEMA = ? AND TABLE_TYPE IN ('BASE TABLE','SYSTEM VERSIONED')"},
		{"views", "SELECT TABLE_NAME FROM information_schema.VIEWS WHERE TABLE_SCHEMA = ?"},
		{"triggers", "SELECT TRIGGER_NAME FROM information_schema.TRIGGERS WHERE TRIGGER_SCHEMA = ?"},
		{"procedures", "SELECT ROUTINE_NAME FROM information_schema.ROUTINES WHERE ROUTINE_SCHEMA = ? AND ROUTINE_TYPE = 'PROCEDURE'"},
		{"functions", "SELECT ROUTINE_NAME FROM information_schema.ROUTINES WHERE ROUTINE_SCHEMA = ? AND ROUTINE_TYPE = 'FUNCTION'"},
		{"events", "SELECT EVENT_NAME FROM information_schema.EVENTS WHERE EVENT_SCHEMA = ?"},
		{"foreign keys", "SELECT CONSTRAINT_NAME FROM information_schema.REFERENTIAL_CONSTRAINTS WHERE CONSTRAINT_SCHEMA = ?"},
	}
	var srcTables, dstTables []string
	for _, o := range objects {
		a, err := list(ctx, src, o.query, j.Source.Database)
		if err != nil {
			return nil, fmt.Errorf("list source %s: %w", o.kind, err)
		}
		b, err := list(ctx, dst, o.query, j.Destination.Database)
		if err != nil {
			return nil, fmt.Errorf("list destination %s: %w", o.kind, err)
		}
		oc := ObjectCheck{Kind: o.kind, Source: a, Destination: b, Match: slices.Equal(a, b)}
		v.Objects = append(v.Objects, oc)
		v.Passed = v.Passed && oc.Match
		if o.kind == "tables" {
			srcTables, dstTables = a, b
		}
	}

	for _, t := range srcTables {
		tc := TableCheck{Name: t, Destination: slices.Contains(dstTables, t)}
		if tc.SourceRows, err = count(ctx, src, j.Source.Database, t); err != nil {
			return nil, err
		}
		if tc.Destination {
			if tc.DestRows, err = count(ctx, dst, j.Destination.Database, t); err != nil {
				return nil, err
			}
		}
		tc.Match = tc.Destination && tc.SourceRows == tc.DestRows
		v.Tables = append(v.Tables, tc)
		v.Passed = v.Passed && tc.Match
	}

	// Objects whose owner does not exist fail at runtime even though the data is identical (F6).
	definers, err := list(ctx, dst, `
		SELECT DEFINER FROM information_schema.VIEWS WHERE TABLE_SCHEMA = ?
		UNION SELECT DEFINER FROM information_schema.TRIGGERS WHERE TRIGGER_SCHEMA = ?
		UNION SELECT DEFINER FROM information_schema.ROUTINES WHERE ROUTINE_SCHEMA = ?
		UNION SELECT DEFINER FROM information_schema.EVENTS WHERE EVENT_SCHEMA = ?`,
		j.Destination.Database, j.Destination.Database, j.Destination.Database, j.Destination.Database)
	if err != nil {
		return nil, err
	}
	if accounts, err := list(ctx, dst, "SELECT CONCAT(User, '@', Host) FROM mysql.user"); err == nil {
		for _, d := range definers {
			if !slices.Contains(accounts, d) {
				v.MissingDefiners = append(v.MissingDefiners, d)
			}
		}
		v.Passed = v.Passed && len(v.MissingDefiners) == 0
	}
	return v, nil
}

// SourceCounts returns exact row counts for every table on the source.
func SourceCounts(ctx context.Context, j *Job, sec Secrets) (map[string]int64, error) {
	src, err := mysql.Open(ctx, endpointConn("source", j.Source), mysql.Secrets{Password: sec.SourcePassword})
	if err != nil {
		return nil, fmt.Errorf("connect to source: %w", err)
	}
	defer src.Close()
	out := map[string]int64{}
	for _, t := range j.SourceTables {
		if out[t], err = count(ctx, src, j.Source.Database, t); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func list(ctx context.Context, c *mysql.Conn, query string, args ...any) ([]string, error) {
	rows, err := c.DB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	slices.Sort(out)
	return slices.Compact(out), rows.Err()
}

func count(ctx context.Context, c *mysql.Conn, db, table string) (int64, error) {
	var n int64
	q := fmt.Sprintf("SELECT COUNT(*) FROM `%s`.`%s`", strings.ReplaceAll(db, "`", "``"), strings.ReplaceAll(table, "`", "``"))
	if err := c.DB.QueryRowContext(ctx, q).Scan(&n); err != nil {
		return 0, fmt.Errorf("count %s.%s: %w", db, table, err)
	}
	return n, nil
}

// DestinationPacket returns the destination's max_allowed_packet.
func DestinationPacket(ctx context.Context, j *Job, sec Secrets) (int64, error) {
	dst, err := mysql.Open(ctx, endpointConn("destination", j.Destination), mysql.Secrets{Password: sec.DestinationPassword})
	if err != nil {
		return 0, fmt.Errorf("connect to destination: %w", err)
	}
	defer dst.Close()
	var n int64
	err = dst.DB.QueryRowContext(ctx, "SELECT @@GLOBAL.max_allowed_packet").Scan(&n)
	return n, err
}

// CheckReach connects to both databases from the runner host before anything
// runs. The laptop reaching a database proves nothing about the server (F10):
// cPanel's Remote MySQL allowlist and firewalls are per client address.
func CheckReach(ctx context.Context, j *Job, sec Secrets) error {
	for _, side := range []struct {
		name string
		e    Endpoint
		pw   string
		hint string
	}{
		{"source", j.Source, sec.SourcePassword, "on cPanel, add this server's IP address under Databases → Remote MySQL; elsewhere, check the firewall and the user's allowed host"},
		{"destination", j.Destination, sec.DestinationPassword, "check that the database accepts connections from this server and the user's allowed host"},
	} {
		c := endpointConn(side.name, side.e)
		c.Timeout = 15 * time.Second
		conn, err := mysql.Open(ctx, c, mysql.Secrets{Password: side.pw})
		if err != nil {
			return fmt.Errorf("the %s database %s:%d is not reachable from this server: %w (%s)", side.name, side.e.Host, side.e.Port, err, side.hint)
		}
		conn.Close()
	}
	return nil
}
