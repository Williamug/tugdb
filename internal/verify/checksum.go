package verify

import (
	"context"
	"database/sql"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// How rows are checksummed
//
// Each server hashes its own rows and only sums travel, so a large table is
// not copied to the verifier. Per row, every column is rendered as text that
// is identical on MariaDB and MySQL (measured in the lab across MariaDB 10.6,
// MariaDB 11.4 and MySQL 8.4):
//
//   - numbers, dates and times: CAST(c AS CHAR). Not DECIMAL for floats:
//     CAST(float AS DECIMAL) differed even between MariaDB 10.6 and 11.4.
//   - BIT: as a number.
//   - JSON (MySQL's type): MD5 of its text, which is what a dump writes and
//     what MariaDB stores as LONGTEXT.
//   - everything else (text, binary, ENUM, SET, spatial): MD5 of the bytes
//     as stored, so character sets are compared exactly, never converted.
//   - NULL: '~', which none of the renderings above (digits, dates, times,
//     lowercase hex) can produce. No backslash, so NO_BACKSLASH_ESCAPES on
//     either server changes nothing.
//
// The row is the MD5 of those parts joined by '#'. Rows are combined by
// adding two 60-bit slices of their hashes: the sums do not depend on row
// order (no key or sorting needed) and, unlike XOR, duplicate rows in tables
// without a key do not cancel out.

// column is one column as information_schema describes it.
type column struct {
	Name     string
	DataType string
}

// renderers by information_schema DATA_TYPE.
var asText = []string{
	"tinyint", "smallint", "mediumint", "int", "integer", "bigint",
	"decimal", "numeric",
	"date", "datetime", "timestamp", "time", "year",
}

// approximate lists FLOAT and DOUBLE. Both servers print them with the same
// shortest digits, but MySQL switches to e-notation for small values sooner:
// 3.15781e-6 on MySQL is 0.00000315781 on MariaDB (lab, MariaDB 10.6/11.4 and
// MySQL 8.0/8.4: 470 of 20,032 FLOAT and 296 DOUBLE values). plainDecimal
// writes every e-notation value out in full, so both servers give one text.
//
// The text of a DOUBLE is exact: it reads back to the stored value (lab: every
// DOUBLE in 27,156 test rows, every power of two and its neighbours included). A FLOAT is printed rounded
// to 6 significant digits, so it is compared at 6 digits: that text is all a
// logical dump (MyDumper, mysqldump) carries, so the copy keeps exactly those
// 6 digits and its last bits change (lab: 4,788 of 5,000 values). The plan
// warns about it (F30).
var approximate = []string{"float", "double", "real"}

// plainDecimal writes a number the server printed in e-notation (one digit
// before the point: 3.15781e-6, 1e15) as a plain decimal, the way the server writes the others: 3.15781e-6 becomes
// 0.00000315781, 1e15 becomes 1000000000000000. Values without an e pass
// through unchanged, so the rewriting only costs where it is needed.
func plainDecimal(t string) string {
	u := "TRIM(LEADING '-' FROM " + t + ")"
	digits := "REPLACE(SUBSTRING_INDEX(" + u + ",'e',1),'.','')"
	point := "(CAST(SUBSTRING_INDEX(" + u + ",'e',-1) AS SIGNED)+1)" // digits before the point
	return "IF(LOCATE('e'," + t + ")=0," + t + ",CONCAT(IF(LEFT(" + t + ",1)='-','-',''),CASE" +
		" WHEN " + point + "<=0 THEN CONCAT('0.',REPEAT('0',-" + point + ")," + digits + ")" +
		" WHEN " + point + ">=LENGTH(" + digits + ") THEN CONCAT(" + digits + ",REPEAT('0'," + point + "-LENGTH(" + digits + ")))" +
		" ELSE CONCAT(LEFT(" + digits + "," + point + "),'.',SUBSTRING(" + digits + "," + point + "+1)) END))"
}

// columnExpr renders one column for the row hash.
func columnExpr(c column) string {
	q := quoteIdent(c.Name)
	t := strings.ToLower(c.DataType)
	var e string
	switch {
	case slices.Contains(asText, t):
		e = "CAST(" + q + " AS CHAR)"
	case slices.Contains(approximate, t):
		e = plainDecimal("CAST(" + q + " AS CHAR)")
	case t == "bit":
		e = "CAST(" + q + "+0 AS CHAR)"
	case t == "json":
		e = "MD5(CAST(" + q + " AS CHAR))"
	default:
		e = "MD5(" + q + ")"
	}
	return "IFNULL(" + e + ", '~')"
}

// rowHash is the SQL expression for one row's hash.
func rowHash(cols []column) string {
	parts := make([]string, len(cols))
	for i, c := range cols {
		parts[i] = columnExpr(c)
	}
	return "MD5(CONCAT_WS('#', " + strings.Join(parts, ", ") + "))"
}

// aggregates sums two 60-bit slices of the row hashes. SUM over BIGINT
// UNSIGNED is exact (DECIMAL), so the result is the same on every server.
func aggregates(h string) string {
	return fmt.Sprintf("COUNT(*), "+
		"COALESCE(SUM(CAST(CONV(SUBSTRING(%[1]s, 1, 15), 16, 10) AS UNSIGNED)), 0), "+
		"COALESCE(SUM(CAST(CONV(SUBSTRING(%[1]s, 16, 15), 16, 10) AS UNSIGNED)), 0)", h)
}

// sum is a table's (or key range's) row count and checksum.
type sum struct {
	Rows int64
	A, B string
}

// rangeBuckets is how many key ranges a differing table is split into.
const rangeBuckets = 64

func compareTable(ctx context.Context, src, dst Side, table string, onDest bool, o Options) (TableCheck, error) {
	tc, err := compareContent(ctx, src, dst, table, onDest, o)
	if err != nil || !onDest {
		return tc, err
	}
	si, err := indexes(ctx, src.DB, src.Database, table)
	if err != nil {
		return tc, err
	}
	di, err := indexes(ctx, dst.DB, dst.Database, table)
	if err != nil {
		return tc, err
	}
	tc.Indexes = indexDiff(si, di)
	sf, err := foreignKeys(ctx, src.DB, src.Database, table)
	if err != nil {
		return tc, err
	}
	df, err := foreignKeys(ctx, dst.DB, dst.Database, table)
	if err != nil {
		return tc, err
	}
	tc.ForeignKeys = namedDiff("foreign key", "foreign keys", sf, df)
	if tc.Indexes != "" || tc.ForeignKeys != "" {
		tc.Match = false
	}
	return tc, nil
}

// foreignKeys describes the foreign keys of a table by name: the table they
// reference.
func foreignKeys(ctx context.Context, db *sql.DB, schema, table string) (map[string]string, error) {
	rows, err := db.QueryContext(ctx, `
		SELECT CONSTRAINT_NAME, REFERENCED_TABLE_NAME FROM information_schema.REFERENTIAL_CONSTRAINTS
		WHERE CONSTRAINT_SCHEMA = ? AND TABLE_NAME = ?`, schema, table)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var name, ref string
		if err := rows.Scan(&name, &ref); err != nil {
			return nil, err
		}
		out[name] = "→ " + ref
	}
	return out, rows.Err()
}

func compareContent(ctx context.Context, src, dst Side, table string, onDest bool, o Options) (TableCheck, error) {
	tc := TableCheck{Name: table, Destination: onDest}
	sc, err := session(ctx, src.DB)
	if err != nil {
		return tc, err
	}
	defer sc.Close()
	srcCols, err := columns(ctx, sc, src.Database, table)
	if err != nil {
		return tc, err
	}
	if !onDest {
		tc.SourceRows, err = count(ctx, sc, src.Database, table)
		return tc, err
	}
	dc, err := session(ctx, dst.DB)
	if err != nil {
		return tc, err
	}
	defer dc.Close()

	changed := func() (bool, error) {
		if o.SourceChanged == nil {
			return false, nil
		}
		return o.SourceChanged(ctx, table)
	}
	if o.Level == Quick {
		if tc.SourceRows, err = count(ctx, sc, src.Database, table); err != nil {
			return tc, err
		}
		if tc.DestRows, err = count(ctx, dc, dst.Database, table); err != nil {
			return tc, err
		}
		if tc.Match = tc.SourceRows == tc.DestRows; !tc.Match {
			tc.SourceChanged, err = changed()
		}
		return tc, err
	}

	dstCols, err := columns(ctx, dc, dst.Database, table)
	if err != nil {
		return tc, err
	}
	if diff := columnDiff(srcCols, dstCols); diff != "" {
		tc.Columns = diff
		tc.SourceRows, _ = count(ctx, sc, src.Database, table)
		tc.DestRows, _ = count(ctx, dc, dst.Database, table)
		return tc, nil
	}
	// Each side renders with its own column types (MySQL JSON vs MariaDB
	// LONGTEXT), in the source's column order.
	dstByName := map[string]column{}
	for _, c := range dstCols {
		dstByName[c.Name] = c
	}
	dstOrdered := make([]column, len(srcCols))
	for i, c := range srcCols {
		dstOrdered[i] = dstByName[c.Name]
	}

	s, err := tableSum(ctx, sc, src.Database, table, srcCols)
	if err != nil {
		return tc, fmt.Errorf("checksum on source: %w", err)
	}
	d, err := tableSum(ctx, dc, dst.Database, table, dstOrdered)
	if err != nil {
		return tc, fmt.Errorf("checksum on destination: %w", err)
	}
	tc.SourceRows, tc.DestRows = s.Rows, d.Rows
	if s == d {
		tc.Content, tc.Match = "identical", true
		return tc, nil
	}
	if s.Rows == d.Rows {
		tc.Content = "different"
	}
	// Where a source that moved on differs says nothing about the copy.
	if tc.SourceChanged, err = changed(); err != nil || tc.SourceChanged || s.Rows != d.Rows {
		return tc, err
	}

	// Narrow it down when the table has a single integer key.
	key, err := integerKey(ctx, sc, src.Database, table)
	if err != nil || key == "" {
		return tc, err
	}
	tc.Ranges, err = differingRanges(ctx, sc, dc, src.Database, dst.Database, table, key, srcCols, dstOrdered)
	return tc, err
}

func tableSum(ctx context.Context, c *sql.Conn, db, table string, cols []column) (sum, error) {
	q := fmt.Sprintf("SELECT %s FROM %s.%s", aggregates(rowHash(cols)), quoteIdent(db), quoteIdent(table))
	var s sum
	err := c.QueryRowContext(ctx, q).Scan(&s.Rows, &s.A, &s.B)
	return s, err
}

// differingRanges splits the key range into buckets, checksums each on both
// sides and returns the ranges that differ (at most five).
func differingRanges(ctx context.Context, sc, dc *sql.Conn, srcDB, dstDB, table, key string, srcCols, dstCols []column) ([]string, error) {
	var lo, hi sql.NullString
	q := fmt.Sprintf("SELECT CAST(MIN(%[1]s) AS CHAR), CAST(MAX(%[1]s) AS CHAR) FROM %s.%s", quoteIdent(key), quoteIdent(srcDB), quoteIdent(table))
	if err := sc.QueryRowContext(ctx, q).Scan(&lo, &hi); err != nil || !lo.Valid {
		return nil, err
	}
	// Bucket arithmetic in DECIMAL, so BIGINT UNSIGNED keys and keys below the
	// source's minimum (rows only on the destination) work.
	bucket := fmt.Sprintf("FLOOR((CAST(%s AS DECIMAL(20,0)) - %s) / CEILING((%s - %s + 1) / %d))",
		quoteIdent(key), lo.String, hi.String, lo.String, rangeBuckets)
	step := fmt.Sprintf("CEILING((%s - %s + 1) / %d)", hi.String, lo.String, rangeBuckets)

	read := func(c *sql.Conn, db string, cols []column) (map[string]sum, error) {
		q := fmt.Sprintf("SELECT CAST(%s AS CHAR) AS b, %s FROM %s.%s GROUP BY b",
			bucket, aggregates(rowHash(cols)), quoteIdent(db), quoteIdent(table))
		rows, err := c.QueryContext(ctx, q)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		out := map[string]sum{}
		for rows.Next() {
			var b string
			var s sum
			if err := rows.Scan(&b, &s.Rows, &s.A, &s.B); err != nil {
				return nil, err
			}
			out[b] = s
		}
		return out, rows.Err()
	}
	a, err := read(sc, srcDB, srcCols)
	if err != nil {
		return nil, err
	}
	b, err := read(dc, dstDB, dstCols)
	if err != nil {
		return nil, err
	}
	var differ []string
	for k := range a {
		if a[k] != b[k] {
			differ = append(differ, k)
		}
	}
	for k := range b {
		if _, ok := a[k]; !ok {
			differ = append(differ, k)
		}
	}
	slices.SortFunc(differ, func(x, y string) int { return compareNumeric(x, y) })
	var stepN string
	if err := sc.QueryRowContext(ctx, "SELECT CAST("+step+" AS CHAR)").Scan(&stepN); err != nil {
		return nil, err
	}
	var out []string
	for i, k := range differ {
		if i == 5 {
			out = append(out, fmt.Sprintf("and %d more range(s)", len(differ)-5))
			break
		}
		var from, to string
		if err := sc.QueryRowContext(ctx, fmt.Sprintf("SELECT CAST(%s + %s * %s AS CHAR), CAST(%s + (%s + 1) * %s - 1 AS CHAR)",
			lo.String, k, stepN, lo.String, k, stepN)).Scan(&from, &to); err != nil {
			return nil, err
		}
		if from == to {
			out = append(out, fmt.Sprintf("%s %s", key, from))
		} else {
			out = append(out, fmt.Sprintf("%s %s–%s", key, from, to))
		}
	}
	return out, nil
}

// compareNumeric orders integer strings, including negative ones.
func compareNumeric(x, y string) int {
	nx, ny := strings.HasPrefix(x, "-"), strings.HasPrefix(y, "-")
	switch {
	case nx && !ny:
		return -1
	case !nx && ny:
		return 1
	}
	c := len(x) - len(y)
	if c == 0 {
		c = strings.Compare(x, y)
	}
	if nx {
		return -c
	}
	return c
}

// session takes one connection with the time zone fixed to UTC, so
// TIMESTAMP values read the same on both servers.
func session(ctx context.Context, db *sql.DB) (*sql.Conn, error) {
	c, err := db.Conn(ctx)
	if err != nil {
		return nil, err
	}
	if _, err := c.ExecContext(ctx, "SET time_zone = '+00:00'"); err != nil {
		c.Close()
		return nil, err
	}
	return c, nil
}

func columns(ctx context.Context, c *sql.Conn, db, table string) ([]column, error) {
	rows, err := c.QueryContext(ctx, `
		SELECT COLUMN_NAME, DATA_TYPE FROM information_schema.COLUMNS
		WHERE TABLE_SCHEMA = ? AND TABLE_NAME = ? ORDER BY ORDINAL_POSITION`, db, table)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []column
	for rows.Next() {
		var col column
		if err := rows.Scan(&col.Name, &col.DataType); err != nil {
			return nil, err
		}
		out = append(out, col)
	}
	return out, rows.Err()
}

// indexes describes each index of a table: unique or not, and its columns in
// order, with prefix lengths. An expression index (MySQL 8) shows as
// "(expression)" for that part.
func indexes(ctx context.Context, db *sql.DB, schema, table string) (map[string]string, error) {
	rows, err := db.QueryContext(ctx, `
		SELECT INDEX_NAME, NON_UNIQUE, COALESCE(COLUMN_NAME, '(expression)'), COALESCE(SUB_PART, 0)
		FROM information_schema.STATISTICS
		WHERE TABLE_SCHEMA = ? AND TABLE_NAME = ? ORDER BY INDEX_NAME, SEQ_IN_INDEX`, schema, table)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var name, col string
		var nonUnique, sub int
		if err := rows.Scan(&name, &nonUnique, &col, &sub); err != nil {
			return nil, err
		}
		if sub > 0 {
			col = fmt.Sprintf("%s(%d)", col, sub)
		}
		if _, ok := out[name]; !ok {
			kind := "unique "
			if nonUnique != 0 {
				kind = ""
			}
			out[name] = kind + "(" + col
		} else {
			out[name] += ", " + col
		}
	}
	for k := range out {
		out[k] += ")"
	}
	return out, rows.Err()
}

// indexDiff reports indexes missing, extra or defined differently on the
// destination.
func indexDiff(src, dst map[string]string) string { return namedDiff("index", "indexes", src, dst) }

// namedDiff compares named definitions (indexes, foreign keys) of a table.
func namedDiff(one, many string, src, dst map[string]string) string {
	var missing, extra, differ []string
	for _, name := range slices.Sorted(maps.Keys(src)) {
		d, ok := dst[name]
		switch {
		case !ok:
			missing = append(missing, name)
		case d != src[name]:
			differ = append(differ, fmt.Sprintf("%s is %s, on the source %s", name, d, src[name]))
		}
	}
	for _, name := range slices.Sorted(maps.Keys(dst)) {
		if _, ok := src[name]; !ok {
			extra = append(extra, name)
		}
	}
	var parts []string
	if len(missing) > 0 {
		parts = append(parts, many+" missing on the destination: "+strings.Join(missing, ", "))
	}
	if len(extra) > 0 {
		parts = append(parts, "extra "+many+" on the destination: "+strings.Join(extra, ", "))
	}
	if len(differ) > 0 {
		parts = append(parts, one+" "+strings.Join(differ, "; "))
	}
	return strings.Join(parts, "; ")
}

// columnDiff reports columns present on only one side.
func columnDiff(src, dst []column) string {
	names := func(cs []column) []string {
		out := make([]string, len(cs))
		for i, c := range cs {
			out[i] = c.Name
		}
		return out
	}
	s, d := names(src), names(dst)
	var missing, extra []string
	for _, n := range s {
		if !slices.Contains(d, n) {
			missing = append(missing, n)
		}
	}
	for _, n := range d {
		if !slices.Contains(s, n) {
			extra = append(extra, n)
		}
	}
	var parts []string
	if len(missing) > 0 {
		parts = append(parts, "column(s) missing on the destination: "+strings.Join(missing, ", "))
	}
	if len(extra) > 0 {
		parts = append(parts, "extra column(s) on the destination: "+strings.Join(extra, ", "))
	}
	return strings.Join(parts, "; ")
}

// integerKey returns the table's primary key column when it is a single
// integer column, else "".
func integerKey(ctx context.Context, c *sql.Conn, db, table string) (string, error) {
	rows, err := c.QueryContext(ctx, `
		SELECT k.COLUMN_NAME, col.DATA_TYPE
		FROM information_schema.KEY_COLUMN_USAGE k
		JOIN information_schema.COLUMNS col
		  ON col.TABLE_SCHEMA = k.TABLE_SCHEMA AND col.TABLE_NAME = k.TABLE_NAME AND col.COLUMN_NAME = k.COLUMN_NAME
		WHERE k.TABLE_SCHEMA = ? AND k.TABLE_NAME = ? AND k.CONSTRAINT_NAME = 'PRIMARY'`, db, table)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	var name, typ string
	n := 0
	for rows.Next() {
		if err := rows.Scan(&name, &typ); err != nil {
			return "", err
		}
		n++
	}
	if err := rows.Err(); err != nil || n != 1 {
		return "", err
	}
	switch strings.ToLower(typ) {
	case "tinyint", "smallint", "mediumint", "int", "integer", "bigint":
		return name, nil
	}
	return "", nil
}

func count(ctx context.Context, c *sql.Conn, db, table string) (int64, error) {
	var n int64
	err := c.QueryRowContext(ctx, fmt.Sprintf("SELECT COUNT(*) FROM %s.%s", quoteIdent(db), quoteIdent(table))).Scan(&n)
	return n, err
}

func quoteIdent(s string) string { return "`" + strings.ReplaceAll(s, "`", "``") + "`" }
