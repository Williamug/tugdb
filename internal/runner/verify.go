package runner

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/williamug/tugdb/internal/connection"
	"github.com/williamug/tugdb/internal/database/mysql"
	"github.com/williamug/tugdb/internal/verify"
)

// Verify is the verification result recorded in the state file.
type Verify = verify.Result

func endpointConn(name string, e Endpoint) *connection.Connection {
	c := &connection.Connection{Name: name, Host: e.Host, Port: e.Port, Database: e.Database, Username: e.User,
		TLS: connection.TLSMode(e.TLS), Timeout: 30 * time.Second}
	return c
}

// RunVerify compares the destination with the source after a restore, at
// the job's verification level (checksum unless --verify quick). wait is
// called before each table (the throttle, F16); changed tells whether the
// source modified a table since the copy began.
func RunVerify(ctx context.Context, j *Job, sec Secrets, wait func(context.Context) error, changed func(context.Context, string) (bool, error)) (*Verify, error) {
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
	return verify.Compare(ctx,
		verify.Side{DB: src.DB, Database: j.Source.Database},
		verify.Side{DB: dst.DB, Database: j.Destination.Database},
		verify.Options{Level: j.VerifyLevel, Workers: j.Workers, Wait: wait, SourceChanged: changed})
}

// SourceCounts returns exact row counts for every table on the source. wait
// is called before each count (the throttle, F16).
func SourceCounts(ctx context.Context, j *Job, sec Secrets, wait func(context.Context) error) (map[string]int64, error) {
	src, err := mysql.Open(ctx, endpointConn("source", j.Source), mysql.Secrets{Password: sec.SourcePassword})
	if err != nil {
		return nil, fmt.Errorf("connect to source: %w", err)
	}
	defer src.Close()
	out := map[string]int64{}
	for _, t := range j.SourceTables {
		if err := wait(ctx); err != nil {
			return nil, err
		}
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

// DestinationCollations returns the collations the destination knows, in
// lower case.
func DestinationCollations(ctx context.Context, j *Job, sec Secrets) (map[string]bool, error) {
	dst, err := mysql.Open(ctx, endpointConn("destination", j.Destination), mysql.Secrets{Password: sec.DestinationPassword})
	if err != nil {
		return nil, fmt.Errorf("connect to destination: %w", err)
	}
	defer dst.Close()
	names, err := dst.Collations(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, c := range names {
		out[strings.ToLower(c)] = true
	}
	return out, nil
}

// CheckReach connects to both databases from the runner host before anything
// runs. The laptop reaching a database proves nothing about the server (F10):
// cPanel's Remote MySQL allowlist and firewalls are per client address. It also
// refuses to copy a database onto itself: only from here is it certain which
// servers the two addresses lead to.
func CheckReach(ctx context.Context, j *Job, sec Secrets) error {
	var conns []*mysql.Conn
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
		defer conn.Close()
		conns = append(conns, conn)
	}
	same, err := mysql.SameDatabase(ctx, conns[0], conns[1])
	if err != nil {
		return fmt.Errorf("check that source and destination are different databases: %w", err)
	}
	if same {
		return fmt.Errorf("source and destination are the same database (%s on the same server), seen from this server. Nothing was changed", j.Destination.Database)
	}
	return nil
}
