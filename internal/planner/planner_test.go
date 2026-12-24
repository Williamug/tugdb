package planner

import (
	"strings"
	"testing"

	"github.com/williamug/tugdb/internal/database"
	"github.com/williamug/tugdb/internal/engines"
)

func mydumperTools() engines.Toolset {
	return engines.Toolset{"mydumper": {Found: true}, "myloader": {Found: true}}
}

func baseSource() *database.Inventory {
	return &database.Inventory{
		Flavor: database.FlavorMySQL, Version: database.ParseVersion("8.0.36"),
		Database: "shop", DatabaseExists: true,
		Tables: []database.Table{
			{Name: "orders", Engine: "InnoDB", HasPrimaryKey: true, DataBytes: 1 << 20},
			{Name: "users", Engine: "InnoDB", HasPrimaryKey: true, DataBytes: 1 << 10},
		},
		CollationsUsed: []string{"utf8mb4_0900_ai_ci"},
		Privileges:     []string{"SELECT", "RELOAD"},
		MaxConnections: 151,
	}
}

func baseDest() *database.Inventory {
	return &database.Inventory{
		Flavor: database.FlavorMySQL, Version: database.ParseVersion("8.4.3"),
		Database:            "shop",
		CollationsSupported: []string{"utf8mb4_0900_ai_ci", "utf8mb4_unicode_ci"},
		Privileges:          []string{"ALL PRIVILEGES"},
		MaxConnections:      151,
	}
}

func hasCode(a *Assessment, code string) *Finding {
	for i := range a.Findings {
		if a.Findings[i].Code == code {
			return &a.Findings[i]
		}
	}
	return nil
}

func TestHealthyMigrationIsFeasible(t *testing.T) {
	a := Assess(Input{Source: baseSource(), Destination: baseDest(), Tools: mydumperTools()})
	if !a.Feasible {
		t.Fatalf("expected feasible, got findings %+v", a.Findings)
	}
	if a.Strategy != StrategyLogicalMyDumper {
		t.Errorf("strategy = %s", a.Strategy)
	}
	if a.Workers != 2 {
		t.Errorf("workers = %d, want 2 (capped by table count)", a.Workers)
	}
	if hasCode(a, "destination.create_database") == nil {
		t.Error("expected note that destination database will be created")
	}
}

func TestBlockers(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(src, dst *database.Inventory, tools engines.Toolset) engines.Toolset
		code   string
	}{
		{"missing source db", func(s, d *database.Inventory, t engines.Toolset) engines.Toolset {
			s.DatabaseExists = false
			return t
		}, "source.missing_database"},
		{"no select", func(s, d *database.Inventory, t engines.Toolset) engines.Toolset {
			s.Privileges = nil
			return t
		}, "source.privilege.select"},
		{"destination read only", func(s, d *database.Inventory, t engines.Toolset) engines.Toolset {
			d.ReadOnly = true
			return t
		}, "destination.read_only"},
		{"destination privileges", func(s, d *database.Inventory, t engines.Toolset) engines.Toolset {
			d.Privileges = []string{"SELECT"}
			return t
		}, "destination.privileges"},
		{"collation unsupported", func(s, d *database.Inventory, t engines.Toolset) engines.Toolset {
			d.Flavor = database.FlavorMariaDB
			d.CollationsSupported = []string{"utf8mb4_unicode_ci"}
			return t
		}, "compat.collation"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			src, dst := baseSource(), baseDest()
			tools := tc.mutate(src, dst, mydumperTools())
			a := Assess(Input{Source: src, Destination: dst, Tools: tools})
			f := hasCode(a, tc.code)
			if f == nil || f.Severity != Blocker {
				t.Fatalf("expected blocker %s, got %+v", tc.code, a.Findings)
			}
			if a.Feasible {
				t.Error("assessment with a blocker must not be feasible")
			}
		})
	}
}

func TestRolesDowngradePrivilegeBlockersToWarnings(t *testing.T) {
	src, dst := baseSource(), baseDest()
	dst.Privileges = nil
	dst.PrivilegesIncomplete = true
	a := Assess(Input{Source: src, Destination: dst, Tools: mydumperTools()})
	if f := hasCode(a, "destination.privileges"); f == nil || f.Severity != Warning {
		t.Fatalf("expected warning, got %+v", f)
	}
}

func TestWarnings(t *testing.T) {
	src, dst := baseSource(), baseDest()
	src.Tables = append(src.Tables,
		database.Table{Name: "legacy_log", Engine: "MyISAM"},
	)
	dst.DatabaseExists = true
	dst.Tables = []database.Table{{Name: "old"}}
	dst.Version = database.ParseVersion("5.7.44")

	a := Assess(Input{Source: src, Destination: dst, Tools: mydumperTools()})
	for _, code := range []string{"consistency.non_transactional", "chunking.no_key", "destination.not_empty", "compat.downgrade"} {
		if f := hasCode(a, code); f == nil || f.Severity != Warning {
			t.Errorf("expected warning %s", code)
		}
	}
	if !a.Feasible {
		t.Error("warnings alone must not block")
	}
}

func TestCrossFlavorWarns(t *testing.T) {
	dst := baseDest()
	dst.Flavor = database.FlavorMariaDB
	dst.Version = database.ParseVersion("11.4.4-MariaDB")
	a := Assess(Input{Source: baseSource(), Destination: dst, Tools: mydumperTools()})
	if hasCode(a, "compat.cross_flavor") == nil {
		t.Error("expected cross-flavor warning")
	}
}

func TestMissingLocalToolsDoNotBlock(t *testing.T) {
	a := Assess(Input{Source: baseSource(), Destination: baseDest(), Tools: engines.Toolset{}})
	if !a.Feasible {
		t.Fatalf("tools belong on the runner, not this machine; got %+v", a.Findings)
	}
	for _, code := range []string{"strategy.tools_not_local", "strategy.fallback"} {
		if f := hasCode(a, code); f != nil {
			t.Fatalf("local tools are irrelevant since the runner exists; got %+v", f)
		}
	}
}

func TestDefiners(t *testing.T) {
	const owner = "acct_olddev@localhost"
	ordinary := []string{"SELECT", "INSERT", "CREATE", "ALTER", "INDEX", "CREATE VIEW", "TRIGGER", "CREATE ROUTINE", "REFERENCES"}
	with := func(p ...string) []string { return append(p, ordinary...) }
	for _, c := range []struct {
		name  string
		setup func(d *database.Inventory)
		want  string // the one definer finding, or ""
	}{
		{"ordinary user who can't list accounts", func(d *database.Inventory) { d.Privileges = ordinary }, "objects.definer_denied"},
		{"ordinary user, the account exists", func(d *database.Inventory) { d.Privileges, d.Accounts = ordinary, []string{owner} }, "objects.definer_denied"},
		{"a role may grant it", func(d *database.Inventory) { d.Privileges, d.PrivilegesIncomplete = ordinary, true }, "objects.definer_unknown"},
		{"may set owners, can't list accounts", func(d *database.Inventory) { d.Privileges = with("SET_ANY_DEFINER") }, "objects.definer_unknown"},
		{"may set owners, account missing", func(d *database.Inventory) { d.Privileges, d.Accounts = with("SUPER"), []string{"root@%"} }, "objects.definer_missing"},
		{"may set owners, account exists", func(d *database.Inventory) { d.Privileges, d.Accounts = with("SUPER"), []string{owner} }, ""},
		{"the owner is the destination user", func(d *database.Inventory) { d.Privileges, d.CurrentUser = ordinary, owner }, ""},
		{"SUPER is not enough on MariaDB 11", func(d *database.Inventory) {
			d.Privileges, d.Accounts, d.Flavor, d.Version = with("SUPER"), []string{owner}, database.FlavorMariaDB, database.ParseVersion("11.4.14")
		}, "objects.definer_denied"},
		{"SUPER is enough on MariaDB 10.6", func(d *database.Inventory) {
			d.Privileges, d.Accounts, d.Flavor, d.Version = with("SUPER"), []string{owner}, database.FlavorMariaDB, database.ParseVersion("10.6.28")
		}, ""},
	} {
		src, dst := baseSource(), baseDest()
		src.Definers = []string{owner}
		c.setup(dst)
		a := Assess(Input{Source: src, Destination: dst})
		for _, code := range []string{"objects.definer_denied", "objects.definer_unknown", "objects.definer_missing"} {
			f := hasCode(a, code)
			if (f != nil) != (code == c.want) {
				t.Errorf("%s: %s = %+v, want %q", c.name, code, f, c.want)
			}
			if f != nil && f.Severity != Warning {
				t.Errorf("%s: %s is %s", c.name, code, f.Severity)
			}
		}
	}
}

func TestSameDatabaseIsBlocked(t *testing.T) {
	a := Assess(Input{Source: baseSource(), Destination: baseDest(), SameDatabase: true})
	if f := hasCode(a, "destination.same_database"); f == nil || f.Severity != Blocker || a.Feasible {
		t.Fatalf("not blocked: %+v", a.Findings)
	}
}

func TestPacketSize(t *testing.T) {
	src, dst := baseSource(), baseDest()
	src.LargeObjectColumns, src.MaxAllowedPacket, dst.MaxAllowedPacket = 2, 64<<20, 4<<20
	if !NeedsRowMeasurement(src, dst) {
		t.Fatal("a smaller destination limit with large columns needs measuring")
	}
	a := Assess(Input{Source: src, Destination: dst, Tools: mydumperTools(), RowMeasureError: "it took longer than 1m0s"})
	if f := hasCode(a, "settings.max_allowed_packet"); f == nil || f.Severity != Warning || !strings.Contains(f.Message, "took longer") {
		t.Fatalf("unmeasured: expected the may-not-fit warning with the reason, got %+v", f)
	}

	// Measured in the lab: a 6 MiB blob becomes an 11 MB statement.
	big := &database.RowSize{Table: "attachments", StatementBytes: 11390157}
	a = Assess(Input{Source: src, Destination: dst, Tools: mydumperTools(), LargestRow: big})
	f := hasCode(a, "settings.max_allowed_packet")
	if f == nil || f.Severity != Blocker || a.Feasible || !strings.Contains(f.Message, "attachments") || !strings.Contains(f.Hint, "67108864") {
		t.Fatalf("a row that cannot fit must block, naming the table and a value: %+v", f)
	}

	dst.MaxAllowedPacket = 16 << 20
	a = Assess(Input{Source: src, Destination: dst, Tools: mydumperTools(), LargestRow: big})
	if hasCode(a, "settings.max_allowed_packet") != nil || hasCode(a, "settings.max_allowed_packet_ok") == nil || !a.Feasible {
		t.Fatalf("a row that fits is information only: %+v", a.Findings)
	}
	dst.MaxAllowedPacket = 4 << 20

	if got := suggestedPacket(11390157); got != 64<<20 {
		t.Errorf("suggestedPacket(11 MB) = %d, want 64 MiB", got)
	}
	if got := suggestedPacket(100 << 20); got != 128<<20 {
		t.Errorf("suggestedPacket(100 MiB) = %d, want 128 MiB", got)
	}
	dst.MaxAllowedPacket = 64 << 20
	a = Assess(Input{Source: src, Destination: dst, Tools: mydumperTools()})
	if hasCode(a, "settings.max_allowed_packet") != nil || NeedsRowMeasurement(src, dst) {
		t.Error("nothing to check with equal limits")
	}
}

func TestHiddenRoutinesBlock(t *testing.T) {
	src := baseSource()
	src.HiddenRoutines = []string{"function fn_order_total"}
	a := Assess(Input{Source: src, Destination: baseDest(), Tools: mydumperTools()})
	if f := hasCode(a, "source.routines_unreadable"); f == nil || f.Severity != Blocker {
		t.Fatalf("expected blocker, got %+v", a.Findings)
	}
}

// F23: a user that can't see routines gets an empty list, not an error.
func TestInvisibleRoutines(t *testing.T) {
	src := baseSource()
	if hasCode(Assess(Input{Source: src, Destination: baseDest(), Tools: mydumperTools()}), "source.routines_invisible") != nil {
		t.Fatal("reported without cause")
	}
	src.RoutinesInvisible = true
	a := Assess(Input{Source: src, Destination: baseDest(), Tools: mydumperTools()})
	if f := hasCode(a, "source.routines_invisible"); f == nil || f.Severity != Blocker || a.Feasible || !strings.Contains(f.Hint, "EXECUTE") {
		t.Fatalf("expected blocker with a hint, got %+v", a.Findings)
	}
	src.PrivilegesIncomplete = true // a role may grant it
	a = Assess(Input{Source: src, Destination: baseDest(), Tools: mydumperTools()})
	if f := hasCode(a, "source.routines_invisible"); f == nil || f.Severity != Warning {
		t.Fatalf("expected warning with roles, got %+v", a.Findings)
	}
}

func TestRemovedSQLModes(t *testing.T) {
	src := baseSource()
	src.SQLMode = "STRICT_TRANS_TABLES,ERROR_FOR_DIVISION_BY_ZERO,NO_AUTO_CREATE_USER,NO_ENGINE_SUBSTITUTION"
	a := Assess(Input{Source: src, Destination: baseDest(), Tools: mydumperTools()})
	f := hasCode(a, "settings.sql_mode_removed")
	if f == nil || f.Severity != Info || !a.Feasible {
		t.Fatalf("NO_AUTO_CREATE_USER is stripped, so it is information, not a risk: %+v", a.Findings)
	}
	dst := baseDest()
	dst.Flavor = database.FlavorMariaDB
	a = Assess(Input{Source: src, Destination: dst, Tools: mydumperTools()})
	if hasCode(a, "settings.sql_mode_removed") != nil {
		t.Error("MariaDB still accepts NO_AUTO_CREATE_USER")
	}
}

func TestIncompatibleSQLModesBlock(t *testing.T) {
	src := baseSource()
	src.SQLMode = "ORACLE,NO_AUTO_CREATE_USER"
	a := Assess(Input{Source: src, Destination: baseDest(), Tools: mydumperTools()})
	if f := hasCode(a, "settings.sql_mode_incompatible"); f == nil || f.Severity != Blocker || !strings.Contains(f.Message, "ORACLE") {
		t.Fatalf("ORACLE mode can't be dropped safely: %+v", a.Findings)
	}
}

func TestStripRemovedModes(t *testing.T) {
	for in, want := range map[string]string{
		"NO_AUTO_VALUE_ON_ZERO,ERROR_FOR_DIVISION_BY_ZERO,NO_AUTO_CREATE_USER,NO_ENGINE_SUBSTITUTION": "NO_AUTO_VALUE_ON_ZERO,ERROR_FOR_DIVISION_BY_ZERO,NO_ENGINE_SUBSTITUTION",
		"NO_AUTO_CREATE_USER": "",
		"STRICT_TRANS_TABLES,NO_TABLE_OPTIONS,no_key_options": "STRICT_TRANS_TABLES",
		"":                         "",
		"ORACLE,STRICT_ALL_TABLES": "ORACLE,STRICT_ALL_TABLES", // blocked by the planner, never stripped
	} {
		if got, _ := StripRemovedModes(in); got != want {
			t.Errorf("StripRemovedModes(%q) = %q, want %q", in, got, want)
		}
	}
}

// F28: MySQL 8's default collation on an older MariaDB.
func TestCollationConversion(t *testing.T) {
	setup := func() (*database.Inventory, *database.Inventory) {
		src, dst := baseSource(), baseDest()
		src.CollationsUsed = []string{"utf8mb4_0900_ai_ci", "utf8mb4_unicode_ci"}
		dst.Flavor = database.FlavorMariaDB
		dst.CollationsSupported = []string{"utf8mb4_unicode_ci", "utf8mb4_unicode_520_ci", "utf8mb4_unicode_520_nopad_ci"}
		return src, dst
	}
	src, dst := setup()
	a := Assess(Input{Source: src, Destination: dst, Tools: mydumperTools()})
	f := hasCode(a, "compat.collation")
	if f == nil || f.Severity != Blocker || !strings.Contains(f.Hint, "--convert-collations") || !strings.Contains(f.Hint, "utf8mb4_0900_ai_ci → utf8mb4_unicode_520_nopad_ci") {
		t.Fatalf("expected a blocker offering the conversion, got %+v", a.Findings)
	}

	a = Assess(Input{Source: src, Destination: dst, Tools: mydumperTools(), ConvertCollations: true})
	if hasCode(a, "compat.collation") != nil || !a.Feasible {
		t.Fatalf("conversion agreed, still blocked: %+v", a.Findings)
	}
	if f := hasCode(a, "compat.collation_converted"); f == nil || f.Severity != Warning || !strings.Contains(f.Message, "utf8mb4_unicode_520_nopad_ci") {
		t.Fatalf("expected a warning naming the conversion, got %+v", a.Findings)
	}

	// No faithful equivalent: blocked even with the flag.
	src, dst = setup()
	src.CollationsUsed = []string{"utf8mb4_0900_as_cs"}
	a = Assess(Input{Source: src, Destination: dst, Tools: mydumperTools(), ConvertCollations: true})
	if f := hasCode(a, "compat.collation"); f == nil || f.Severity != Blocker || strings.Contains(f.Hint, "--convert-collations") {
		t.Fatalf("expected a plain blocker, got %+v", a.Findings)
	}
}

func TestFloatPrecisionWarns(t *testing.T) {
	src := baseSource()
	if hasCode(Assess(Input{Source: src, Destination: baseDest(), Tools: mydumperTools()}), "data.float_precision") != nil {
		t.Error("warned without FLOAT columns")
	}
	src.FloatColumns = []string{"orders.ratio"}
	f := hasCode(Assess(Input{Source: src, Destination: baseDest(), Tools: mydumperTools()}), "data.float_precision")
	if f == nil || f.Severity != Warning || !strings.Contains(f.Message, "orders.ratio") {
		t.Fatalf("expected a warning naming orders.ratio, got %+v", f)
	}
}

func TestLoadReportsTheDefaultLimit(t *testing.T) {
	src := baseSource()
	src.ThreadsRunning = 40
	f := hasCode(Assess(Input{Source: src, Destination: baseDest(), Tools: mydumperTools()}), "source.load")
	if f == nil || f.Severity != Info || !strings.Contains(f.Message, "running 40 queries") || !strings.Contains(f.Message, "more than 48") {
		t.Fatalf("expected the load and a limit of 48, got %+v", f)
	}
}

// F31: a destination writing a binary log refuses triggers and functions from
// a user without SUPER (ERROR 1419), and functions without DETERMINISTIC, NO
// SQL or READS SQL DATA from anyone (ERROR 1418), unless it trusts function
// creators.
func TestBinlogRoutines(t *testing.T) {
	ordinary := []string{"CREATE", "INSERT", "ALTER", "INDEX", "TRIGGER", "CREATE ROUTINE", "SELECT", "DROP"}
	tests := []struct {
		name          string
		mutate        func(s, d *database.Inventory)
		routines      Severity // "": no finding
		unsafe        bool
		wantFeasible  bool
		wantInMessage string
	}{
		{"binlog on, ordinary user, trigger and function", func(s, d *database.Inventory) {
			s.Triggers, s.Functions = 2, 1
		}, Blocker, false, false, "2 trigger(s) and 1 function(s)"},
		{"binlog on, ordinary user, only a trigger", func(s, d *database.Inventory) {
			s.Triggers = 1
		}, Blocker, false, false, "1 trigger(s) with ERROR 1419"},
		{"binlog on, ordinary user, only procedures, events and views", func(s, d *database.Inventory) {
			s.Procedures, s.Events, s.Views = 3, 1, 2
			d.Privileges = append(d.Privileges, "EVENT", "CREATE VIEW")
		}, "", false, true, ""},
		{"binlog on, user with SUPER", func(s, d *database.Inventory) {
			s.Triggers, s.Functions = 2, 1
			d.Privileges = append(d.Privileges, "SUPER")
		}, "", false, true, ""},
		{"binlog on but function creators trusted", func(s, d *database.Inventory) {
			s.Triggers, s.Functions = 2, 1
			s.UnsafeFunctions = []string{"f"}
			d.Binlog.TrustFunctionCreators = true
		}, "", false, true, ""},
		{"binlog off", func(s, d *database.Inventory) {
			s.Triggers, s.Functions = 2, 1
			s.UnsafeFunctions = []string{"f"}
			d.Binlog.Enabled = false
		}, "", false, true, ""},
		{"roles may grant SUPER: warning only", func(s, d *database.Inventory) {
			s.Triggers = 1
			d.PrivilegesIncomplete = true
		}, Warning, false, true, "ERROR 1419"},
		{"unsafe function blocks even with SUPER", func(s, d *database.Inventory) {
			s.Functions = 2
			s.UnsafeFunctions = []string{"price_with_tax", "slugify"}
			d.Privileges = append(d.Privileges, "SUPER")
		}, "", true, false, "price_with_tax, slugify"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, d := baseSource(), baseDest()
			d.Privileges = append([]string(nil), ordinary...)
			d.Binlog = database.Binlog{Enabled: true}
			tt.mutate(s, d)
			a := Assess(Input{Source: s, Destination: d, Tools: mydumperTools()})
			f := hasCode(a, "destination.binlog_routines")
			switch {
			case tt.routines == "" && f != nil:
				t.Errorf("unexpected finding: %s", f.Message)
			case tt.routines != "" && f == nil:
				t.Errorf("no destination.binlog_routines finding; got %+v", a.Findings)
			case f != nil && f.Severity != tt.routines:
				t.Errorf("severity %v, want %v", f.Severity, tt.routines)
			}
			u := hasCode(a, "destination.binlog_unsafe_functions")
			if (u != nil) != tt.unsafe {
				t.Errorf("unsafe-function finding = %v, want %v", u != nil, tt.unsafe)
			}
			if tt.wantInMessage != "" {
				var msg string
				for _, x := range []*Finding{f, u} {
					if x != nil {
						msg += x.Message + " " + x.Hint
					}
				}
				if !strings.Contains(msg, tt.wantInMessage) || !strings.Contains(msg, "log_bin_trust_function_creators = 1") {
					t.Errorf("message %q lacks %q or the fix", msg, tt.wantInMessage)
				}
			}
			if a.Feasible != tt.wantFeasible {
				t.Errorf("feasible = %v, want %v; findings %+v", a.Feasible, tt.wantFeasible, a.Findings)
			}
		})
	}
}

// Live migration is built only if people ask for it (ADR 0002).
func TestPlanPromisesNoLiveMigration(t *testing.T) {
	src, dst := baseSource(), baseDest()
	src.Binlog = database.Binlog{Enabled: true, Format: "ROW"}
	src.Privileges = append(src.Privileges, "REPLICATION SLAVE")
	a := Assess(Input{Source: src, Destination: dst, Tools: mydumperTools()})
	text := strings.Join(a.Reasons, "\n")
	for _, f := range a.Findings {
		text += "\n" + f.Message
	}
	if !strings.Contains(text, "does not offer it") || !strings.Contains(text, "stop the application's writes") {
		t.Errorf("the plan does not say the copy is offline:\n%s", text)
	}
	for _, promise := range []string{"later release", "arrives with", "MVP"} {
		if strings.Contains(text, promise) {
			t.Errorf("the plan promises live migration (%q):\n%s", promise, text)
		}
	}
}
