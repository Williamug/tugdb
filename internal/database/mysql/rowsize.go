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
// dump tool will write it. Each column counts as quoted and escaped the way
// mysql_real_escape_string does it: QUOTE() escapes backslash, quote, NUL and
// Ctrl-Z; newline, carriage return and double quote are added on top.
//
// This reads every value of those columns once, so it is only worth running
// when a destination limit is in doubt, and under a deadline.
func (c *Conn) LargestRow(ctx context.Context, columns map[string][]string) (*database.RowSize, error) {
	tables := make([]string, 0, len(columns))
	for t := range columns {
		tables = append(tables, t)
	}
	sort.Strings(tables)

	best := &database.RowSize{}
	for _, t := range tables {
		var parts []string
		for _, col := range columns[t] {
			q := quoteIdent(col)
			parts = append(parts, fmt.Sprintf(
				"COALESCE(LENGTH(QUOTE(%[1]s)) + LENGTH(%[1]s) - LENGTH(REPLACE(REPLACE(REPLACE(%[1]s, '\\n', ''), '\\r', ''), '\"', '')), 4)", q))
		}
		query := fmt.Sprintf("SELECT COALESCE(MAX(%s), 0) FROM %s.%s",
			strings.Join(parts, " + "), quoteIdent(c.Database), quoteIdent(t))
		var n int64
		if err := c.DB.QueryRowContext(ctx, query).Scan(&n); err != nil {
			return nil, fmt.Errorf("measure rows of %s: %w", t, err)
		}
		if n+statementSlack > best.StatementBytes {
			best.Table, best.StatementBytes = t, n+statementSlack
		}
	}
	return best, nil
}

func quoteIdent(s string) string { return "`" + strings.ReplaceAll(s, "`", "``") + "`" }
