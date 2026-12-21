package mysql

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/williamug/tugdb/internal/database"
)

// statementSlack covers the columns that are not measured and the INSERT text
// around the row. Measured in the lab: the real statement was 65 bytes larger
// than the quoted blob.
const statementSlack = 64 << 10

// LargestRow measures, for the given large columns, the biggest row as the
// dump tool will write it: QUOTE() escapes backslash, quote, NUL and Ctrl-Z
// and adds the two quotes; the dump also escapes newline, carriage return
// and double quote, which are counted separately.
//
// It runs on its own session with SET NAMES binary: otherwise MySQL 8
// converts QUOTE()'s result of a BLOB to the connection character set and
// fails on binary data (Error 3854). Binary literals count bytes everywhere.
// (Counting all seven escaped bytes with REPLACE instead was exact too, but
// REPLACE of X'00' on large blobs took minutes on MariaDB 10.6.)
//
// This reads every value of those columns once, so it is only worth running
// when a destination limit is in doubt, and under a deadline.
func (c *Conn) LargestRow(ctx context.Context, columns map[string][]string) (*database.RowSize, error) {
	tables := make([]string, 0, len(columns))
	for t := range columns {
		tables = append(tables, t)
	}
	sort.Strings(tables)

	conn, err := c.DB.Conn(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, "SET NAMES binary"); err != nil {
		return nil, err
	}
	// The pool may hand this connection out again: reset it, whatever happened.
	defer conn.ExecContext(context.WithoutCancel(ctx), "SET NAMES utf8mb4")

	best := &database.RowSize{}
	for _, t := range tables {
		var parts []string
		for _, col := range columns[t] {
			q := quoteIdent(col)
			parts = append(parts, fmt.Sprintf(
				"COALESCE(LENGTH(QUOTE(%[1]s)) + LENGTH(%[1]s) - LENGTH(REPLACE(REPLACE(REPLACE(%[1]s, X'0A', X''), X'0D', X''), X'22', X'')), 4)", q))
		}
		query := fmt.Sprintf("SELECT COALESCE(MAX(%s), 0) FROM %s.%s",
			strings.Join(parts, " + "), quoteIdent(c.Database), quoteIdent(t))
		var n int64
		if err := conn.QueryRowContext(ctx, query).Scan(&n); err != nil {
			return nil, fmt.Errorf("measure rows of %s: %w", t, err)
		}
		if n+statementSlack > best.StatementBytes {
			best.Table, best.StatementBytes = t, n+statementSlack
		}
	}
	return best, nil
}

func quoteIdent(s string) string { return "`" + strings.ReplaceAll(s, "`", "``") + "`" }
