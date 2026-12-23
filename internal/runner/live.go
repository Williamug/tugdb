package runner

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/williamug/tugdb/internal/database/mysql"
)

// Copying a source that is still being written to (a rehearsal while the site
// stays online). The copy then differs from the source by the time it is
// compared, which proves nothing about the copy itself. Such a migration ends
// as "copied", never "completed": its unchanged tables are verified, the
// changed ones are named.
//
// A difference is put down to the source only with evidence: the server says
// the table was modified after the copy began (UPDATE_TIME). Without it, a
// difference is a failure like any other.

// SourceTime is the source server's clock, in UTC.
func SourceTime(ctx context.Context, j *Job, sec Secrets) (string, error) {
	src, err := mysql.Open(ctx, endpointConn("source", j.Source), mysql.Secrets{Password: sec.SourcePassword})
	if err != nil {
		return "", fmt.Errorf("connect to source: %w", err)
	}
	defer src.Close()
	var now string
	err = src.DB.QueryRowContext(ctx, "SELECT CAST(UTC_TIMESTAMP() AS CHAR)").Scan(&now)
	return now, err
}

// sourceChanged reports whether a source table was modified since the copy
// began. Not knowing counts as unchanged.
func (r *Runner) sourceChanged(ctx context.Context, table string) (bool, error) {
	if r.copyBegan == "" {
		return false, nil
	}
	src, err := mysql.Open(ctx, endpointConn("source", r.job.Source), mysql.Secrets{Password: r.secrets.SourcePassword})
	if err != nil {
		return false, fmt.Errorf("connect to source: %w", err)
	}
	defer src.Close()
	c, err := src.DB.Conn(ctx)
	if err != nil {
		return false, err
	}
	defer c.Close()
	if _, err := c.ExecContext(ctx, "SET time_zone = '+00:00'"); err != nil {
		return false, err
	}
	// MySQL 8 caches UPDATE_TIME for a day unless told otherwise; the variable
	// doesn't exist elsewhere.
	c.ExecContext(ctx, "SET SESSION information_schema_stats_expiry = 0")
	var n int
	err = c.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM information_schema.TABLES
		WHERE TABLE_SCHEMA = ? AND TABLE_NAME = ? AND UPDATE_TIME >= ?`, r.job.Source.Database, table, r.copyBegan).Scan(&n)
	return n > 0, err
}

// allChanged reports whether every one of the tables was modified on the
// source since the copy began.
func (r *Runner) allChanged(ctx context.Context, tables []string) (bool, error) {
	for _, t := range tables {
		if changed, err := r.sourceChanged(ctx, t); err != nil || !changed {
			return false, err
		}
	}
	return len(tables) > 0, nil
}

// CheckDumpFinished reads MyDumper's log for evidence that it copied
// everything. When the source changes during the copy, row counts can't show
// that: a stopped MyDumper exits cleanly and writes its metadata (F20).
func CheckDumpFinished(logPath string) error {
	f, err := os.Open(logPath)
	if err != nil {
		return err
	}
	defer f.Close()
	finished := false
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if strings.HasSuffix(line, ": Shutting down gracefully") || strings.HasSuffix(line, ": Job has been cancelled") {
			return fmt.Errorf("MyDumper was stopped before it had copied everything (see extract.log)")
		}
		finished = finished || strings.Contains(line, ": Finished dump at: ")
	}
	if err := sc.Err(); err != nil {
		return err
	}
	if !finished {
		return fmt.Errorf("MyDumper's log doesn't say that it finished (see extract.log)")
	}
	return nil
}

// checkChangedTables accepts a verification whose only differences are tables
// the source changed meanwhile, if each of them holds exactly the rows that
// were dumped.
func checkChangedTables(v *Verify, dumped map[string]int64) error {
	var bad []string
	for _, t := range v.Tables {
		if want, ok := dumped[t.Name]; t.SourceChanged && (!ok || t.DestRows != want) {
			bad = append(bad, fmt.Sprintf("%s: %d rows in the dump, %d on the destination", t.Name, want, t.DestRows))
		}
	}
	if len(bad) > 0 {
		slices.Sort(bad)
		return fmt.Errorf("the restore is incomplete: %s", strings.Join(bad, "; "))
	}
	return nil
}
