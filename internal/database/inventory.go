// Package database defines the engine-neutral view of a database server that
// the planner works from. Engine adapters (internal/database/mysql, later
// postgres) fill these types in.
package database

import (
	"context"
	"fmt"
	"strconv"
	"strings"
)

// Flavor is the server product.
type Flavor string

const (
	FlavorMySQL   Flavor = "mysql"
	FlavorMariaDB Flavor = "mariadb"
)

// Version is a parsed server version.
type Version struct {
	Major, Minor, Patch int
	Raw                 string // As reported by VERSION(), e.g. "10.11.6-MariaDB-log".
}

func (v Version) String() string { return fmt.Sprintf("%d.%d.%d", v.Major, v.Minor, v.Patch) }

// Less reports whether v is older than o.
func (v Version) Less(o Version) bool {
	if v.Major != o.Major {
		return v.Major < o.Major
	}
	if v.Minor != o.Minor {
		return v.Minor < o.Minor
	}
	return v.Patch < o.Patch
}

// ParseVersion reads the leading "X.Y.Z" of a VERSION() string.
// Some MariaDB builds report "5.5.5-10.x.y-MariaDB"; the 5.5.5 prefix is dropped.
func ParseVersion(raw string) Version {
	s := strings.TrimPrefix(raw, "5.5.5-")
	if i := strings.IndexFunc(s, func(r rune) bool { return r != '.' && (r < '0' || r > '9') }); i >= 0 {
		s = s[:i]
	}
	parts := strings.SplitN(s, ".", 3)
	v := Version{Raw: raw}
	nums := []*int{&v.Major, &v.Minor, &v.Patch}
	for i, p := range parts {
		n, _ := strconv.Atoi(p)
		*nums[i] = n
	}
	return v
}

// Table is one base table.
type Table struct {
	Name          string `json:"name"`
	Engine        string `json:"engine"`
	EstimatedRows int64  `json:"estimated_rows"` // From information_schema: an estimate for InnoDB.
	DataBytes     int64  `json:"data_bytes"`
	IndexBytes    int64  `json:"index_bytes"`
	Collation     string `json:"collation"`
	HasPrimaryKey bool   `json:"has_primary_key"`
	HasUniqueKey  bool   `json:"has_unique_key"` // A NOT NULL unique key can stand in for chunking.
}

// Binlog is the server's binary log and GTID setup, the base for later CDC.
type Binlog struct {
	Enabled  bool   `json:"enabled"`
	Format   string `json:"format,omitempty"`    // ROW, STATEMENT, MIXED.
	RowImage string `json:"row_image,omitempty"` // FULL, MINIMAL, NOBLOB.
	GTIDMode string `json:"gtid_mode,omitempty"` // MySQL only; MariaDB always has GTIDs.
	// TrustFunctionCreators is log_bin_trust_function_creators. With the log
	// on and this off, only SUPER may create triggers and functions, and
	// functions must be declared DETERMINISTIC, NO SQL or READS SQL DATA (F31).
	TrustFunctionCreators bool `json:"trust_function_creators,omitempty"`
}

// Inventory is everything the planner needs to know about one side.
type Inventory struct {
	Flavor  Flavor  `json:"flavor"`
	Version Version `json:"version"`

	Database       string `json:"database"`
	DatabaseExists bool   `json:"database_exists"`
	Charset        string `json:"charset,omitempty"`
	Collation      string `json:"collation,omitempty"`

	Tables      []Table `json:"tables"`
	Views       int     `json:"views"`
	Triggers    int     `json:"triggers"`
	Procedures  int     `json:"procedures"`
	Functions   int     `json:"functions"`
	Events      int     `json:"events"`
	ForeignKeys int     `json:"foreign_keys"`

	// CollationsUsed lists every table and column collation in the database.
	CollationsUsed []string `json:"collations_used,omitempty"`
	// CollationsSupported lists every collation the server knows.
	CollationsSupported []string `json:"-"`

	// Privileges held by the connecting user, global plus schema-level for Database.
	Privileges []string `json:"privileges"`
	// CurrentUser is the account the connection is logged in as ("user@host").
	CurrentUser string `json:"current_user,omitempty"`
	// PrivilegesIncomplete is true when roles may grant privileges we cannot see.
	PrivilegesIncomplete bool `json:"privileges_incomplete,omitempty"`

	// Definers are the distinct DEFINER accounts ("user@host") of views,
	// triggers, routines and events in Database.
	Definers []string `json:"definers,omitempty"`
	// HiddenRoutines are procedures/functions whose body the connecting user
	// cannot read (information_schema returns NULL). Dump tools export them as
	// broken statements, e.g. MyDumper writes "(null);".
	HiddenRoutines []string `json:"hidden_routines,omitempty"`
	// RoutinesInvisible is true when the connecting user's grants don't let
	// it see stored routines at all: information_schema then lists none, with
	// no error, and Procedures/Functions count only what it happens to own (F23).
	RoutinesInvisible bool `json:"routines_invisible,omitempty"`
	// UnsafeFunctions are functions declared with none of DETERMINISTIC,
	// NO SQL or READS SQL DATA: a server writing a binary log refuses to
	// create them, even for SUPER, unless it trusts function creators (F31).
	UnsafeFunctions []string `json:"unsafe_functions,omitempty"`
	// Accounts lists every "user@host" on the server, or is nil when the
	// connecting user cannot read mysql.user.
	Accounts []string `json:"-"`

	// MaxAllowedPacket is the largest packet (and so the largest single row) the server accepts.
	MaxAllowedPacket int64 `json:"max_allowed_packet"`
	// LargeObjectColumns counts MEDIUM/LONG BLOB and TEXT columns, which can hold rows above a small packet limit.
	LargeObjectColumns int `json:"large_object_columns"`
	// LargeObjects lists those columns by table (base tables only).
	LargeObjects map[string][]string `json:"large_objects,omitempty"`
	// FloatColumns lists FLOAT columns of base tables as "table.column": a
	// logical copy keeps their values to 6 significant digits (F30).
	FloatColumns []string `json:"float_columns,omitempty"`

	// ThreadsRunning is how many queries the server was running when
	// inspected, not counting the inspection's own: its load (F16).
	ThreadsRunning int `json:"threads_running"`

	Binlog         Binlog `json:"binlog"`
	MaxConnections int    `json:"max_connections"`
	ReadOnly       bool   `json:"read_only"`
	TimeZone       string `json:"time_zone,omitempty"`
	SQLMode        string `json:"sql_mode,omitempty"`
}

// TotalBytes is data plus index size of all tables.
func (i *Inventory) TotalBytes() int64 {
	var n int64
	for _, t := range i.Tables {
		n += t.DataBytes + t.IndexBytes
	}
	return n
}

// HasPrivilege reports whether the user holds p (or ALL PRIVILEGES).
func (i *Inventory) HasPrivilege(p string) bool {
	for _, have := range i.Privileges {
		if strings.EqualFold(have, p) || strings.EqualFold(have, "ALL PRIVILEGES") {
			return true
		}
	}
	return false
}

// RowSize is the measured size of the largest row as a dump statement.
type RowSize struct {
	Table string `json:"table"`
	// StatementBytes estimates the INSERT statement the dump tool writes for
	// the largest row: its large columns quoted and escaped the way
	// mysql_real_escape_string does, plus room for the other columns.
	StatementBytes int64 `json:"statement_bytes"`
}

// Inspector reads an Inventory from a live server.
type Inspector interface {
	Inspect(ctx context.Context) (*Inventory, error)
	Close() error
}
