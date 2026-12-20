package runner

import (
	"context"
	"database/sql"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/williamug/tugdb/internal/database/mysql"
	"github.com/williamug/tugdb/internal/verify"
)

// Triggers, routines and events keep the sql_mode they were created with,
// and it changes how they behave: a trigger created under STRICT_TRANS_TABLES
// rejects an insert the original accepted. MyDumper writes them all under its
// one session sql_mode, so after the restore they carry the dump's mode
// instead of their own (F27). RestoreObjectModes recreates each one whose
// sql_mode differs, under the source's.

var identPattern = regexp.MustCompile(`^[A-Za-z0-9_]+$`)

// storedObject is a trigger, routine or event and the sql_mode it runs under.
type storedObject struct {
	Kind, Name, SQLMode string // Kind: TRIGGER, PROCEDURE, FUNCTION or EVENT
}

func (o storedObject) key() string { return o.Kind + " " + o.Name }

// objectModes lists the stored objects of db with their sql_mode.
func objectModes(ctx context.Context, db *sql.DB, schema string) (map[string]storedObject, error) {
	rows, err := db.QueryContext(ctx, `
		SELECT 'TRIGGER', TRIGGER_NAME, SQL_MODE FROM information_schema.TRIGGERS WHERE TRIGGER_SCHEMA = ?
		UNION ALL SELECT ROUTINE_TYPE, ROUTINE_NAME, SQL_MODE FROM information_schema.ROUTINES WHERE ROUTINE_SCHEMA = ?
		UNION ALL SELECT 'EVENT', EVENT_NAME, SQL_MODE FROM information_schema.EVENTS WHERE EVENT_SCHEMA = ?`,
		schema, schema, schema)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]storedObject{}
	for rows.Next() {
		var o storedObject
		if err := rows.Scan(&o.Kind, &o.Name, &o.SQLMode); err != nil {
			return nil, err
		}
		out[o.key()] = o
	}
	return out, rows.Err()
}

// targetMode is the sql_mode an object gets on the destination: the source's,
// without the values MySQL 8 removed when the destination is MySQL 8.
func targetMode(sourceMode string, dstIsMySQL8 bool) string {
	if dstIsMySQL8 {
		return verify.NormalizeSQLMode(sourceMode)
	}
	// Keep the values as they are, except MariaDB's old name for
	// ALLOW_INVALID_DATES, which can't be set.
	var out []string
	for _, m := range strings.Split(sourceMode, ",") {
		m = strings.TrimSpace(m)
		if strings.EqualFold(m, "INVALID_DATES") {
			m = "ALLOW_INVALID_DATES"
		}
		if m != "" {
			out = append(out, m)
		}
	}
	return strings.Join(out, ",")
}

// RestoreObjectModes gives every trigger, routine and event on the
// destination the sql_mode it has on the source. It returns how many it
// recreated.
func RestoreObjectModes(ctx context.Context, j *Job, sec Secrets) (int, error) {
	src, err := mysql.Open(ctx, endpointConn("source", j.Source), mysql.Secrets{Password: sec.SourcePassword})
	if err != nil {
		return 0, fmt.Errorf("connect to source: %w", err)
	}
	defer src.Close()
	dst, err := mysql.Open(ctx, endpointConn("destination", j.Destination), mysql.Secrets{Password: sec.DestinationPassword})
	if err != nil {
		return 0, fmt.Errorf("connect to destination: %w", err)
	}
	defer dst.Close()

	want, err := objectModes(ctx, src.DB, j.Source.Database)
	if err != nil {
		return 0, fmt.Errorf("read object sql_mode on the source: %w", err)
	}
	have, err := objectModes(ctx, dst.DB, j.Destination.Database)
	if err != nil {
		return 0, fmt.Errorf("read object sql_mode on the destination: %w", err)
	}
	var version string
	if err := dst.DB.QueryRowContext(ctx, "SELECT VERSION()").Scan(&version); err != nil {
		return 0, err
	}
	mysql8 := !strings.Contains(strings.ToLower(version), "mariadb") && !strings.HasPrefix(version, "5.")

	keys := make([]string, 0, len(want))
	for k := range want {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	n := 0
	for _, k := range keys {
		got, ok := have[k]
		if !ok {
			continue // missing objects are verification's to report
		}
		mode := targetMode(want[k].SQLMode, mysql8)
		if verify.NormalizeSQLMode(got.SQLMode) == verify.NormalizeSQLMode(mode) {
			continue
		}
		if err := recreate(ctx, dst.DB, j.Destination.Database, got, mode); err != nil {
			return n, fmt.Errorf("give %s %s its source sql_mode %q: %w", strings.ToLower(got.Kind), got.Name, mode, err)
		}
		n++
	}
	return n, nil
}

// recreate drops an object and creates it again from its own definition on
// the destination, under mode. If the new definition is refused, the object
// is put back as it was.
func recreate(ctx context.Context, db *sql.DB, schema string, o storedObject, mode string) error {
	if !sqlModePattern.MatchString(mode) {
		return fmt.Errorf("unexpected sql_mode %q", mode)
	}
	c, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer c.Close()
	// CREATE statements from SHOW CREATE name the object without its schema.
	if _, err := c.ExecContext(ctx, "USE "+quote(schema)); err != nil {
		return err
	}
	def, err := showCreate(ctx, c, o)
	if err != nil {
		return err
	}
	session := func(m string) error {
		q := fmt.Sprintf("SET SESSION sql_mode = '%s', character_set_client = %s, collation_connection = %s", m, def.charset, def.collation)
		if def.timeZone != "" {
			q += ", time_zone = '" + strings.ReplaceAll(def.timeZone, "'", "''") + "'"
		}
		_, err := c.ExecContext(ctx, q)
		return err
	}
	if err := session(mode); err != nil {
		return err
	}
	if _, err := c.ExecContext(ctx, fmt.Sprintf("DROP %s %s.%s", o.Kind, quote(schema), quote(o.Name))); err != nil {
		return err
	}
	if _, err := c.ExecContext(ctx, def.statement); err != nil {
		// Put the object back as it was rather than leave it missing.
		if session(targetMode(o.SQLMode, false)) == nil {
			c.ExecContext(ctx, def.statement)
		}
		return err
	}
	return nil
}

type definition struct {
	statement, charset, collation, timeZone string
}

// showCreate reads an object's CREATE statement and the session settings it
// was created with.
func showCreate(ctx context.Context, c *sql.Conn, o storedObject) (*definition, error) {
	rows, err := c.QueryContext(ctx, fmt.Sprintf("SHOW CREATE %s %s", o.Kind, quote(o.Name)))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	if !rows.Next() {
		return nil, fmt.Errorf("SHOW CREATE %s %s returned nothing", o.Kind, o.Name)
	}
	vals := make([]sql.NullString, len(cols))
	ptrs := make([]any, len(cols))
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	if err := rows.Scan(ptrs...); err != nil {
		return nil, err
	}
	d := &definition{}
	for i, col := range cols {
		switch strings.ToLower(col) {
		case "sql original statement", "create procedure", "create function", "create event":
			d.statement = vals[i].String
		case "character_set_client":
			d.charset = vals[i].String
		case "collation_connection":
			d.collation = vals[i].String
		case "time_zone":
			d.timeZone = vals[i].String
		}
	}
	switch {
	case d.statement == "":
		return nil, fmt.Errorf("the destination user can't read the definition of %s %s", strings.ToLower(o.Kind), o.Name)
	case !identPattern.MatchString(d.charset) || !identPattern.MatchString(d.collation):
		return nil, fmt.Errorf("unexpected character set %q / collation %q", d.charset, d.collation)
	}
	return d, rows.Err()
}

func quote(name string) string { return "`" + strings.ReplaceAll(name, "`", "``") + "`" }
