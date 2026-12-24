// Package verify compares a migrated database with its source (F13, F14):
// object lists, owners, exact row counts and, at the "checksum" level, the
// content of every row.
//
// It is TugDB's own verifier. The lab's oracle (tests/lab/cmd/oracle) checks
// the same thing with deliberately different code (ADR 0004); if the two ever
// disagree, that is a release-blocking bug.
package verify

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"sync"

	"golang.org/x/sync/errgroup"

	"github.com/williamug/tugdb/internal/database"
)

// Levels.
const (
	// Quick compares object lists, owners and exact row counts.
	Quick = "quick"
	// Checksum also compares the content of every row.
	Checksum = "checksum"
)

// Side is one database to compare.
type Side struct {
	DB       *sql.DB
	Database string
}

// Options control a comparison.
type Options struct {
	Level   string // Quick or Checksum (default)
	Workers int    // tables compared in parallel (default 4)
	// Tables limits the comparison to these tables; empty means every base table on the source.
	Tables []string
	// Wait, if set, is called before each table is compared and returns when
	// the source may be queried again: the migration's throttle (F16).
	Wait func(context.Context) error
	// SourceChanged, if set, is asked about each table whose rows differ:
	// was it modified on the source since the copy was made?
	SourceChanged func(ctx context.Context, table string) (bool, error)
}

// Result is the outcome of a comparison.
type Result struct {
	Level   string        `json:"level"`
	Passed  bool          `json:"passed"`
	Tables  []TableCheck  `json:"tables"`
	Objects []ObjectCheck `json:"objects"`
	// MissingDefiners are owners of destination objects that do not exist there (F6).
	MissingDefiners []string `json:"missing_definers,omitempty"`
	Note            string   `json:"note"`
}

// TableCheck compares one table.
type TableCheck struct {
	Name        string `json:"name"`
	SourceRows  int64  `json:"source_rows"`
	DestRows    int64  `json:"destination_rows"`
	Destination bool   `json:"present_on_destination"`
	// Content is "identical", "different" or "" (not compared: quick level, or rows already differ).
	Content string `json:"content,omitempty"`
	// Ranges lists key ranges whose content differs, when the table has a numeric key.
	Ranges []string `json:"differing_ranges,omitempty"`
	// Columns describes column differences that make the content incomparable.
	Columns string `json:"columns,omitempty"`
	// Indexes describes index differences: a restore stopped after a table's
	// rows but before its secondary indexes leaves identical content (F12).
	Indexes string `json:"indexes,omitempty"`
	// ForeignKeys describes foreign key differences: MyLoader adds them last,
	// so an interrupted restore can leave a complete table without them.
	ForeignKeys string `json:"foreign_keys,omitempty"`
	// SourceChanged: the rows differ, and the source modified the table after
	// the copy began, so they can't be compared.
	SourceChanged bool `json:"source_changed,omitempty"`
	Match         bool `json:"match"`
}

// ObjectCheck compares the names of one kind of object. It matches when the
// destination has every object of the source; it may have others.
type ObjectCheck struct {
	Kind        string   `json:"kind"`
	Source      []string `json:"source"`
	Destination []string `json:"destination"`
	Match       bool     `json:"match"`
	// Missing are the source's objects the destination lacks. Extra are the
	// destination's own, which a migration leaves alone.
	Missing []string `json:"missing,omitempty"`
	Extra   []string `json:"extra,omitempty"`
	// Unverifiable explains why the source's list can't be trusted (the
	// user may not see every object); such a check never passes.
	Unverifiable string `json:"unverifiable,omitempty"`
}

// Compare compares the destination with the source.
func Compare(ctx context.Context, src, dst Side, o Options) (*Result, error) {
	if o.Level == "" {
		o.Level = Checksum
	}
	if o.Workers < 1 {
		o.Workers = 4
	}
	r := &Result{Level: o.Level, Passed: true}
	switch o.Level {
	case Quick:
		r.Note = "Object lists, owners and exact row counts. Content was not compared (--verify quick)."
	case Checksum:
		r.Note = "Object lists, owners, exact row counts and a checksum of every row."
	default:
		return nil, fmt.Errorf("unknown verification level %q", o.Level)
	}

	srcTables, dstTables, err := compareObjects(ctx, src, dst, r)
	if err != nil {
		return nil, err
	}
	tables := srcTables
	if len(o.Tables) > 0 {
		for _, t := range o.Tables {
			if !slices.Contains(srcTables, t) {
				return nil, fmt.Errorf("the source has no table %q", t)
			}
		}
		tables = o.Tables
	}

	// One connection per worker and side, with the session time zone fixed so
	// TIMESTAMP values read the same on both servers.
	src.DB.SetMaxOpenConns(o.Workers + 2)
	dst.DB.SetMaxOpenConns(o.Workers + 2)
	checks := make([]TableCheck, len(tables))
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(o.Workers)
	var mu sync.Mutex
	for i, t := range tables {
		g.Go(func() error {
			if o.Wait != nil {
				if err := o.Wait(gctx); err != nil {
					return err
				}
			}
			tc, err := compareTable(gctx, src, dst, t, slices.Contains(dstTables, t), o)
			if err != nil {
				return fmt.Errorf("table %s: %w", t, err)
			}
			mu.Lock()
			checks[i] = tc
			mu.Unlock()
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		return nil, err
	}
	for _, tc := range checks {
		r.Tables = append(r.Tables, tc)
		r.Passed = r.Passed && tc.Match
	}

	if err := checkDefiners(ctx, dst, r); err != nil {
		return nil, err
	}
	return r, nil
}

func compareObjects(ctx context.Context, src, dst Side, r *Result) (srcTables, dstTables []string, err error) {
	objects := []struct{ kind, query string }{
		{"tables", "SELECT TABLE_NAME FROM information_schema.TABLES WHERE TABLE_SCHEMA = ? AND TABLE_TYPE IN ('BASE TABLE','SYSTEM VERSIONED')"},
		{"views", "SELECT TABLE_NAME FROM information_schema.VIEWS WHERE TABLE_SCHEMA = ?"},
		{"triggers", "SELECT TRIGGER_NAME FROM information_schema.TRIGGERS WHERE TRIGGER_SCHEMA = ?"},
		{"procedures", "SELECT ROUTINE_NAME FROM information_schema.ROUTINES WHERE ROUTINE_SCHEMA = ? AND ROUTINE_TYPE = 'PROCEDURE'"},
		{"functions", "SELECT ROUTINE_NAME FROM information_schema.ROUTINES WHERE ROUTINE_SCHEMA = ? AND ROUTINE_TYPE = 'FUNCTION'"},
		{"events", "SELECT EVENT_NAME FROM information_schema.EVENTS WHERE EVENT_SCHEMA = ?"},
		{"foreign keys", "SELECT CONSTRAINT_NAME FROM information_schema.REFERENTIAL_CONSTRAINTS WHERE CONSTRAINT_SCHEMA = ?"},
	}
	for _, o := range objects {
		a, err := list(ctx, src.DB, o.query, src.Database)
		if err != nil {
			return nil, nil, fmt.Errorf("list source %s: %w", o.kind, err)
		}
		b, err := list(ctx, dst.DB, o.query, dst.Database)
		if err != nil {
			return nil, nil, fmt.Errorf("list destination %s: %w", o.kind, err)
		}
		oc := ObjectCheck{Kind: o.kind, Source: a, Destination: b, Missing: without(a, b), Extra: without(b, a)}
		oc.Match = len(oc.Missing) == 0
		if o.kind == "procedures" || o.kind == "functions" {
			if !canSeeRoutines(ctx, src) {
				oc.Match = false
				oc.Unverifiable = "the source user can't see stored routines, so they can't be checked (and a migration with this user can't copy them). Grant it EXECUTE on the database, or SHOW_ROUTINE (MySQL 8) / SHOW CREATE ROUTINE (MariaDB 11)"
			}
		}
		r.Objects = append(r.Objects, oc)
		r.Passed = r.Passed && oc.Match
		if o.kind == "tables" {
			srcTables, dstTables = a, b
		}
	}
	oc, err := compareObjectModes(ctx, src, dst)
	if err != nil {
		return nil, nil, err
	}
	r.Objects = append(r.Objects, oc)
	r.Passed = r.Passed && oc.Match
	return srcTables, dstTables, nil
}

// without returns the names in a that are not in b.
func without(a, b []string) []string {
	var out []string
	for _, x := range a {
		if !slices.Contains(b, x) {
			out = append(out, x)
		}
	}
	return out
}

// Extras describes what the destination has beyond the source, or is empty.
func (r *Result) Extras() string {
	var parts []string
	for _, o := range r.Objects {
		if len(o.Extra) > 0 {
			parts = append(parts, o.Kind+" "+strings.Join(o.Extra, ", "))
		}
	}
	return strings.Join(parts, "; ")
}

// Problem describes why a kind of object does not match, or is empty.
func (o ObjectCheck) Problem() string {
	switch {
	case o.Unverifiable != "":
		return fmt.Sprintf("%s: %s", o.Kind, o.Unverifiable)
	case len(o.Missing) > 0:
		return fmt.Sprintf("%s missing on the destination: %s", o.Kind, strings.Join(o.Missing, ", "))
	case !o.Match:
		return fmt.Sprintf("%s differ (source %v, destination %v)", o.Kind, o.Source, o.Destination)
	}
	return ""
}

// compareObjectModes compares the sql_mode of each trigger, routine and
// event present on both sides. It changes how they behave (F27).
func compareObjectModes(ctx context.Context, src, dst Side) (ObjectCheck, error) {
	read := func(s Side) (map[string]string, error) {
		rows, err := s.DB.QueryContext(ctx, `
			SELECT CONCAT('trigger ', TRIGGER_NAME), SQL_MODE FROM information_schema.TRIGGERS WHERE TRIGGER_SCHEMA = ?
			UNION ALL SELECT CONCAT(LOWER(ROUTINE_TYPE), ' ', ROUTINE_NAME), SQL_MODE FROM information_schema.ROUTINES WHERE ROUTINE_SCHEMA = ?
			UNION ALL SELECT CONCAT('event ', EVENT_NAME), SQL_MODE FROM information_schema.EVENTS WHERE EVENT_SCHEMA = ?`,
			s.Database, s.Database, s.Database)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		out := map[string]string{}
		for rows.Next() {
			var name, mode string
			if err := rows.Scan(&name, &mode); err != nil {
				return nil, err
			}
			out[name] = NormalizeSQLMode(mode)
		}
		return out, rows.Err()
	}
	a, err := read(src)
	if err != nil {
		return ObjectCheck{}, fmt.Errorf("read source object sql_mode: %w", err)
	}
	b, err := read(dst)
	if err != nil {
		return ObjectCheck{}, fmt.Errorf("read destination object sql_mode: %w", err)
	}
	oc := ObjectCheck{Kind: "sql_mode of triggers/routines/events", Match: true}
	show := func(m string) string {
		if m == "" {
			return "''"
		}
		return m
	}
	for name, ma := range a {
		mb, ok := b[name]
		if !ok {
			continue // a missing object is reported with its kind
		}
		// Only differing objects are listed, to keep the message readable.
		if ma != mb {
			oc.Match = false
			oc.Source = append(oc.Source, name+"="+show(ma))
			oc.Destination = append(oc.Destination, name+"="+show(mb))
		}
	}
	slices.Sort(oc.Source)
	slices.Sort(oc.Destination)
	return oc, nil
}

// harmlessRemoved are sql_mode values MySQL 8 removed that never affected
// data or behaviour (F18); TugDB leaves them out on the way to MySQL 8.
var harmlessRemoved = []string{"NO_AUTO_CREATE_USER", "NO_FIELD_OPTIONS", "NO_KEY_OPTIONS", "NO_TABLE_OPTIONS"}

// NormalizeSQLMode returns mode in a form two servers can be compared by,
// and set: upper case, sorted, without the harmless values MySQL 8 removed.
// MariaDB reports ALLOW_INVALID_DATES of routines as INVALID_DATES (the
// old mysql.proc name, which it refuses in SET), so that is translated.
func NormalizeSQLMode(mode string) string {
	var out []string
	for _, m := range strings.Split(mode, ",") {
		m = strings.ToUpper(strings.TrimSpace(m))
		if m == "INVALID_DATES" {
			m = "ALLOW_INVALID_DATES"
		}
		if m != "" && !slices.Contains(harmlessRemoved, m) {
			out = append(out, m)
		}
	}
	slices.Sort(out)
	return strings.Join(slices.Compact(out), ",")
}

// checkDefiners: objects whose owner does not exist fail at runtime even
// though the data is identical (F6). The destination's own objects, which are
// not on the source, are not checked.
func checkDefiners(ctx context.Context, dst Side, r *Result) error {
	db := dst.Database
	rows, err := dst.DB.QueryContext(ctx, `
		SELECT 'views', TABLE_NAME, DEFINER FROM information_schema.VIEWS WHERE TABLE_SCHEMA = ?
		UNION SELECT 'triggers', TRIGGER_NAME, DEFINER FROM information_schema.TRIGGERS WHERE TRIGGER_SCHEMA = ?
		UNION SELECT CONCAT(LOWER(ROUTINE_TYPE), 's'), ROUTINE_NAME, DEFINER FROM information_schema.ROUTINES WHERE ROUTINE_SCHEMA = ?
		UNION SELECT 'events', EVENT_NAME, DEFINER FROM information_schema.EVENTS WHERE EVENT_SCHEMA = ?`, db, db, db, db)
	if err != nil {
		return err
	}
	defer rows.Close()
	extra := map[string]bool{}
	for _, o := range r.Objects {
		for _, name := range o.Extra {
			extra[o.Kind+" "+name] = true
		}
	}
	var definers []string
	for rows.Next() {
		var kind, name, definer string
		if err := rows.Scan(&kind, &name, &definer); err != nil {
			return err
		}
		if !extra[kind+" "+name] {
			definers = append(definers, definer)
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	slices.Sort(definers)
	definers = slices.Compact(definers)
	// Reading mysql.user needs a privilege many users lack; then owners can't be checked.
	accounts, err := list(ctx, dst.DB, "SELECT CONCAT(User, '@', Host) FROM mysql.user")
	if err != nil {
		return nil
	}
	for _, d := range definers {
		if !slices.Contains(accounts, d) {
			r.MissingDefiners = append(r.MissingDefiners, d)
		}
	}
	r.Passed = r.Passed && len(r.MissingDefiners) == 0
	return nil
}

// OnlySourceChanged reports whether everything that doesn't match are rows
// of tables the source modified after the copy began, and names the tables.
func (r *Result) OnlySourceChanged() ([]string, bool) {
	if len(r.MissingDefiners) > 0 {
		return nil, false
	}
	for _, o := range r.Objects {
		if !o.Match {
			return nil, false
		}
	}
	var tables []string
	for _, t := range r.Tables {
		switch {
		case t.Match:
		case t.SourceChanged && t.Indexes == "" && t.ForeignKeys == "":
			tables = append(tables, t.Name)
		default:
			return nil, false
		}
	}
	return tables, len(tables) > 0
}

// Describe summarises what failed, for error messages.
func (r *Result) Describe() string {
	var parts []string
	for _, o := range r.Objects {
		if p := o.Problem(); p != "" {
			parts = append(parts, p)
		}
	}
	for _, t := range r.Tables {
		if !t.Match {
			parts = append(parts, t.Problem())
		}
	}
	if len(r.MissingDefiners) > 0 {
		parts = append(parts, fmt.Sprintf("objects owned by missing account(s) %s will fail when used", strings.Join(r.MissingDefiners, ", ")))
	}
	return strings.Join(parts, "; ")
}

// Problem describes why a table does not match.
func (t TableCheck) Problem() string {
	switch {
	case !t.Destination:
		return fmt.Sprintf("table %s is missing on the destination", t.Name)
	case t.SourceChanged && t.Indexes == "" && t.ForeignKeys == "":
		return fmt.Sprintf("table %s: changed on the source since the copy began (%d rows there now, %d copied), so not verified", t.Name, t.SourceRows, t.DestRows)
	case t.SourceRows != t.DestRows:
		return fmt.Sprintf("table %s: %d rows on source, %d on destination", t.Name, t.SourceRows, t.DestRows)
	case t.Columns != "":
		return fmt.Sprintf("table %s: %s", t.Name, t.Columns)
	case t.Indexes != "" || t.ForeignKeys != "":
		return fmt.Sprintf("table %s: %s", t.Name, strings.Trim(t.Indexes+"; "+t.ForeignKeys, "; "))
	case t.Content == "different" && len(t.Ranges) > 0:
		return fmt.Sprintf("table %s: same number of rows, but content differs in %s", t.Name, strings.Join(t.Ranges, ", "))
	case t.Content == "different":
		return fmt.Sprintf("table %s: same number of rows, but content differs", t.Name)
	}
	return ""
}

func list(ctx context.Context, db *sql.DB, query string, args ...any) ([]string, error) {
	rows, err := db.QueryContext(ctx, query, args...)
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

// canSeeRoutines reads the current user's grants. When they can't be read,
// it assumes the routines are visible rather than fail every check.
func canSeeRoutines(ctx context.Context, s Side) bool {
	rows, err := s.DB.QueryContext(ctx, "SHOW GRANTS")
	if err != nil {
		return true
	}
	defer rows.Close()
	for rows.Next() {
		var g string
		if rows.Scan(&g) != nil {
			return true
		}
		if database.GrantCoversRoutines(g, s.Database) {
			return true
		}
	}
	return false
}
