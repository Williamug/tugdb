package mysql

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/williamug/tugdb/internal/database"
)

// Inspect reads the server and schema inventory. It only reads metadata
// (information_schema and server variables), never table contents.
func (c *Conn) Inspect(ctx context.Context) (*database.Inventory, error) {
	inv := &database.Inventory{Database: c.Database}

	steps := []struct {
		name string
		fn   func(context.Context, *database.Inventory) error
	}{
		{"server version", c.server},
		{"server variables", c.variables},
		{"schema", c.schema},
		{"tables", c.tables},
		{"keys", c.keys},
		{"objects", c.objects},
		{"collations", c.collations},
		{"float columns", c.floatColumns},
		{"privileges", c.privileges},
		{"definers", c.definers},
	}
	for _, s := range steps {
		if err := s.fn(ctx, inv); err != nil {
			return nil, fmt.Errorf("inspect %s: %w", s.name, err)
		}
	}
	return inv, nil
}

func (c *Conn) server(ctx context.Context, inv *database.Inventory) error {
	var version, comment string
	if err := c.DB.QueryRowContext(ctx, "SELECT VERSION(), @@version_comment").Scan(&version, &comment); err != nil {
		return err
	}
	inv.Version = database.ParseVersion(version)
	inv.Flavor = database.FlavorMySQL
	if strings.Contains(strings.ToLower(version+" "+comment), "mariadb") {
		inv.Flavor = database.FlavorMariaDB
	}
	return nil
}

func (c *Conn) variables(ctx context.Context, inv *database.Inventory) error {
	rows, err := c.DB.QueryContext(ctx, `SHOW GLOBAL VARIABLES WHERE Variable_name IN
		('log_bin','binlog_format','binlog_row_image','gtid_mode','log_bin_trust_function_creators','max_connections','read_only','time_zone','system_time_zone','sql_mode','max_allowed_packet')`)
	if err != nil {
		return err
	}
	defer rows.Close()
	vars := map[string]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return err
		}
		vars[k] = v
	}
	if err := rows.Err(); err != nil {
		return err
	}
	inv.Binlog = database.Binlog{
		Enabled:  isOn(vars["log_bin"]),
		Format:   vars["binlog_format"],
		RowImage: vars["binlog_row_image"],
		GTIDMode: vars["gtid_mode"],

		TrustFunctionCreators: isOn(vars["log_bin_trust_function_creators"]),
	}
	inv.MaxConnections, _ = strconv.Atoi(vars["max_connections"])
	inv.ReadOnly = isOn(vars["read_only"])
	inv.TimeZone = vars["time_zone"]
	if inv.TimeZone == "SYSTEM" && vars["system_time_zone"] != "" {
		inv.TimeZone = "SYSTEM (" + vars["system_time_zone"] + ")"
	}
	inv.SQLMode = vars["sql_mode"]
	inv.MaxAllowedPacket, _ = strconv.ParseInt(vars["max_allowed_packet"], 10, 64)
	var name string
	var running int
	if err := c.DB.QueryRowContext(ctx, "SHOW GLOBAL STATUS LIKE 'Threads_running'").Scan(&name, &running); err != nil {
		return err
	}
	inv.ThreadsRunning = max(running-1, 0) // this query is running too
	return nil
}

func (c *Conn) schema(ctx context.Context, inv *database.Inventory) error {
	err := c.DB.QueryRowContext(ctx,
		"SELECT DEFAULT_CHARACTER_SET_NAME, DEFAULT_COLLATION_NAME FROM information_schema.SCHEMATA WHERE SCHEMA_NAME = ?",
		c.Database).Scan(&inv.Charset, &inv.Collation)
	if errors.Is(err, sql.ErrNoRows) {
		inv.DatabaseExists = false
		return nil
	}
	if err != nil {
		return err
	}
	inv.DatabaseExists = true
	return nil
}

func (c *Conn) tables(ctx context.Context, inv *database.Inventory) error {
	if !inv.DatabaseExists {
		return nil
	}
	// MariaDB reports system-versioned tables with their own TABLE_TYPE.
	rows, err := c.DB.QueryContext(ctx, `
		SELECT TABLE_NAME, COALESCE(ENGINE,''), COALESCE(TABLE_ROWS,0), COALESCE(DATA_LENGTH,0),
		       COALESCE(INDEX_LENGTH,0), COALESCE(TABLE_COLLATION,'')
		FROM information_schema.TABLES
		WHERE TABLE_SCHEMA = ? AND TABLE_TYPE IN ('BASE TABLE','SYSTEM VERSIONED')
		ORDER BY TABLE_NAME`, c.Database)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var t database.Table
		if err := rows.Scan(&t.Name, &t.Engine, &t.EstimatedRows, &t.DataBytes, &t.IndexBytes, &t.Collation); err != nil {
			return err
		}
		inv.Tables = append(inv.Tables, t)
	}
	return rows.Err()
}

// keys marks tables that have a primary key or a unique key over NOT NULL columns.
// Either gives the deterministic boundary chunked extraction needs.
func (c *Conn) keys(ctx context.Context, inv *database.Inventory) error {
	if len(inv.Tables) == 0 {
		return nil
	}
	rows, err := c.DB.QueryContext(ctx, `
		SELECT tc.TABLE_NAME, tc.CONSTRAINT_TYPE, SUM(col.IS_NULLABLE = 'YES')
		FROM information_schema.TABLE_CONSTRAINTS tc
		JOIN information_schema.KEY_COLUMN_USAGE k
		  ON k.CONSTRAINT_SCHEMA = tc.CONSTRAINT_SCHEMA AND k.TABLE_SCHEMA = tc.TABLE_SCHEMA
		 AND k.TABLE_NAME = tc.TABLE_NAME AND k.CONSTRAINT_NAME = tc.CONSTRAINT_NAME
		JOIN information_schema.COLUMNS col
		  ON col.TABLE_SCHEMA = k.TABLE_SCHEMA AND col.TABLE_NAME = k.TABLE_NAME AND col.COLUMN_NAME = k.COLUMN_NAME
		WHERE tc.TABLE_SCHEMA = ? AND tc.CONSTRAINT_TYPE IN ('PRIMARY KEY','UNIQUE')
		GROUP BY tc.TABLE_NAME, tc.CONSTRAINT_NAME, tc.CONSTRAINT_TYPE`, c.Database)
	if err != nil {
		return err
	}
	defer rows.Close()
	idx := map[string]*database.Table{}
	for i := range inv.Tables {
		idx[inv.Tables[i].Name] = &inv.Tables[i]
	}
	for rows.Next() {
		var name, kind string
		var nullable int
		if err := rows.Scan(&name, &kind, &nullable); err != nil {
			return err
		}
		t := idx[name]
		if t == nil {
			continue
		}
		if kind == "PRIMARY KEY" {
			t.HasPrimaryKey = true
		} else if nullable == 0 {
			t.HasUniqueKey = true
		}
	}
	return rows.Err()
}

func (c *Conn) objects(ctx context.Context, inv *database.Inventory) error {
	if !inv.DatabaseExists {
		return nil
	}
	q := []struct {
		dst   *int
		query string
	}{
		{&inv.Views, "SELECT COUNT(*) FROM information_schema.VIEWS WHERE TABLE_SCHEMA = ?"},
		{&inv.Triggers, "SELECT COUNT(*) FROM information_schema.TRIGGERS WHERE TRIGGER_SCHEMA = ?"},
		{&inv.Procedures, "SELECT COUNT(*) FROM information_schema.ROUTINES WHERE ROUTINE_SCHEMA = ? AND ROUTINE_TYPE = 'PROCEDURE'"},
		{&inv.Functions, "SELECT COUNT(*) FROM information_schema.ROUTINES WHERE ROUTINE_SCHEMA = ? AND ROUTINE_TYPE = 'FUNCTION'"},
		{&inv.Events, "SELECT COUNT(*) FROM information_schema.EVENTS WHERE EVENT_SCHEMA = ?"},
		{&inv.ForeignKeys, "SELECT COUNT(*) FROM information_schema.REFERENTIAL_CONSTRAINTS WHERE CONSTRAINT_SCHEMA = ?"},
	}
	for _, x := range q {
		if err := c.DB.QueryRowContext(ctx, x.query, c.Database).Scan(x.dst); err != nil {
			return err
		}
	}
	unsafe, err := c.strings(ctx, `
		SELECT ROUTINE_NAME FROM information_schema.ROUTINES
		WHERE ROUTINE_SCHEMA = ? AND ROUTINE_TYPE = 'FUNCTION'
		  AND IS_DETERMINISTIC = 'NO' AND SQL_DATA_ACCESS NOT IN ('NO SQL', 'READS SQL DATA')
		ORDER BY ROUTINE_NAME`, c.Database)
	if err != nil {
		return err
	}
	inv.UnsafeFunctions = unsafe
	return nil
}

// Collations lists every collation the server knows, by the names tables use.
// MariaDB 10.10+ lists its UCA 14.0.0 collations without their character set
// (uca1400_ai_ci), while tables name them in full (utf8mb4_uca1400_ai_ci, the
// default from 11.4 on); the full names are in another view.
func (c *Conn) Collations(ctx context.Context) ([]string, error) {
	out, err := c.strings(ctx, "SELECT COLLATION_NAME FROM information_schema.COLLATIONS")
	if err != nil {
		return nil, err
	}
	// The column doesn't exist on MySQL and older MariaDB.
	full, err := c.strings(ctx, "SELECT FULL_COLLATION_NAME FROM information_schema.COLLATION_CHARACTER_SET_APPLICABILITY")
	if err == nil {
		out = dedupe(append(out, full...))
	}
	return out, nil
}

func (c *Conn) collations(ctx context.Context, inv *database.Inventory) error {
	supported, err := c.Collations(ctx)
	if err != nil {
		return err
	}
	inv.CollationsSupported = supported
	if !inv.DatabaseExists {
		return nil
	}
	used, err := c.strings(ctx, `
		SELECT TABLE_COLLATION FROM information_schema.TABLES WHERE TABLE_SCHEMA = ? AND TABLE_COLLATION IS NOT NULL
		UNION
		SELECT COLLATION_NAME FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = ? AND COLLATION_NAME IS NOT NULL`,
		c.Database, c.Database)
	if err != nil {
		return err
	}
	if inv.Collation != "" {
		used = append(used, inv.Collation)
	}
	inv.CollationsUsed = dedupe(used)
	return nil
}

// floatColumns lists the FLOAT columns of base tables.
func (c *Conn) floatColumns(ctx context.Context, inv *database.Inventory) error {
	if !inv.DatabaseExists {
		return nil
	}
	cols, err := c.strings(ctx, `
		SELECT CONCAT(c.TABLE_NAME, '.', c.COLUMN_NAME) FROM information_schema.COLUMNS c
		JOIN information_schema.TABLES t ON t.TABLE_SCHEMA = c.TABLE_SCHEMA AND t.TABLE_NAME = c.TABLE_NAME
		WHERE c.TABLE_SCHEMA = ? AND t.TABLE_TYPE = 'BASE TABLE' AND c.DATA_TYPE = 'float'
		ORDER BY c.TABLE_NAME, c.ORDINAL_POSITION`, c.Database)
	if err != nil {
		return err
	}
	inv.FloatColumns = cols
	return nil
}

// privileges collects global and schema-level privileges of CURRENT_USER().
// Privileges granted through an active role or at table level are not visible
// here, so PrivilegesIncomplete is set when a role is active.
func (c *Conn) privileges(ctx context.Context, inv *database.Inventory) error {
	const grantee = `CONCAT("'", SUBSTRING_INDEX(CURRENT_USER(), '@', 1), "'@'", SUBSTRING_INDEX(CURRENT_USER(), '@', -1), "'")`
	privs, err := c.strings(ctx, `
		SELECT PRIVILEGE_TYPE FROM information_schema.USER_PRIVILEGES WHERE GRANTEE = `+grantee+`
		UNION
		SELECT PRIVILEGE_TYPE FROM information_schema.SCHEMA_PRIVILEGES WHERE GRANTEE = `+grantee+` AND ? LIKE TABLE_SCHEMA`,
		c.Database)
	if err != nil {
		return err
	}
	// USAGE means "no privileges"; listing it only confuses.
	privs = slices.DeleteFunc(privs, func(p string) bool { return p == "USAGE" })
	inv.Privileges = dedupe(privs)

	if err := c.DB.QueryRowContext(ctx, "SELECT CURRENT_USER()").Scan(&inv.CurrentUser); err != nil {
		return err
	}
	var role sql.NullString
	if err := c.DB.QueryRowContext(ctx, "SELECT CURRENT_ROLE()").Scan(&role); err == nil {
		inv.PrivilegesIncomplete = role.Valid && role.String != "" && role.String != "NONE"
	}
	return nil
}

// definers collects object DEFINERs, the server's accounts (when readable),
// and the number of large-object columns.
func (c *Conn) definers(ctx context.Context, inv *database.Inventory) error {
	if inv.DatabaseExists {
		defs, err := c.strings(ctx, `
			SELECT DEFINER FROM information_schema.VIEWS WHERE TABLE_SCHEMA = ?
			UNION SELECT DEFINER FROM information_schema.TRIGGERS WHERE TRIGGER_SCHEMA = ?
			UNION SELECT DEFINER FROM information_schema.ROUTINES WHERE ROUTINE_SCHEMA = ?
			UNION SELECT DEFINER FROM information_schema.EVENTS WHERE EVENT_SCHEMA = ?`,
			c.Database, c.Database, c.Database, c.Database)
		if err != nil {
			return err
		}
		inv.Definers = dedupe(defs)

		hidden, err := c.strings(ctx, `
			SELECT CONCAT(LOWER(ROUTINE_TYPE), ' ', ROUTINE_NAME) FROM information_schema.ROUTINES
			WHERE ROUTINE_SCHEMA = ? AND ROUTINE_DEFINITION IS NULL`, c.Database)
		if err != nil {
			return err
		}
		inv.HiddenRoutines = dedupe(hidden)

		// SHOW GRANTS needs no privilege; if it fails anyway, assume visible
		// rather than block on a guess.
		if grants, err := c.strings(ctx, "SHOW GRANTS"); err == nil {
			inv.RoutinesInvisible = !slices.ContainsFunc(grants, func(g string) bool { return database.GrantCoversRoutines(g, c.Database) })
		}

		rows, err := c.DB.QueryContext(ctx, `
			SELECT c.TABLE_NAME, c.COLUMN_NAME FROM information_schema.COLUMNS c
			JOIN information_schema.TABLES t ON t.TABLE_SCHEMA = c.TABLE_SCHEMA AND t.TABLE_NAME = c.TABLE_NAME
			WHERE c.TABLE_SCHEMA = ? AND t.TABLE_TYPE = 'BASE TABLE'
			  AND c.DATA_TYPE IN ('mediumblob','longblob','mediumtext','longtext','json')
			ORDER BY c.TABLE_NAME, c.ORDINAL_POSITION`, c.Database)
		if err != nil {
			return err
		}
		inv.LargeObjects = map[string][]string{}
		for rows.Next() {
			var table, column string
			if err := rows.Scan(&table, &column); err != nil {
				rows.Close()
				return err
			}
			inv.LargeObjects[table] = append(inv.LargeObjects[table], column)
			inv.LargeObjectColumns++
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
	}
	// Reading mysql.user needs a privilege many users lack; that is not an error.
	if accts, err := c.strings(ctx, "SELECT CONCAT(User, '@', Host) FROM mysql.user"); err == nil {
		inv.Accounts = dedupe(accts)
	}
	return nil
}

func (c *Conn) strings(ctx context.Context, query string, args ...any) ([]string, error) {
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
	return out, rows.Err()
}

func isOn(v string) bool {
	switch strings.ToUpper(v) {
	case "ON", "1", "YES", "TRUE":
		return true
	}
	return false
}

func dedupe(in []string) []string {
	seen := map[string]bool{}
	out := in[:0]
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	sort.Strings(out)
	return out
}
