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

func TestDefinerMissingOnDestination(t *testing.T) {
	src, dst := baseSource(), baseDest()
	src.Definers = []string{"acct_olddev@localhost"}
	dst.Accounts = []string{"root@%", "restorer@%"}
	dst.Privileges = []string{"SELECT", "INSERT", "CREATE", "ALTER", "INDEX", "CREATE VIEW", "TRIGGER", "CREATE ROUTINE", "REFERENCES"}
	a := Assess(Input{Source: src, Destination: dst, Tools: mydumperTools()})
	f := hasCode(a, "objects.definer_missing")
	if f == nil || f.Severity != Warning {
		t.Fatalf("expected definer warning, got %+v", a.Findings)
	}

	dst.Accounts = append(dst.Accounts, "acct_olddev@localhost")
	a = Assess(Input{Source: src, Destination: dst, Tools: mydumperTools()})
	if hasCode(a, "objects.definer_missing") != nil {
		t.Error("no warning expected once the account exists")
	}
}

func TestPacketSize(t *testing.T) {
	src, dst := baseSource(), baseDest()
	src.LargeObjectColumns, src.MaxAllowedPacket, dst.MaxAllowedPacket = 2, 64<<20, 4<<20
	a := Assess(Input{Source: src, Destination: dst, Tools: mydumperTools()})
	if hasCode(a, "settings.max_allowed_packet") == nil {
		t.Fatal("expected max_allowed_packet warning")
	}
	dst.MaxAllowedPacket = 64 << 20
	a = Assess(Input{Source: src, Destination: dst, Tools: mydumperTools()})
	if hasCode(a, "settings.max_allowed_packet") != nil {
		t.Error("no warning expected with equal limits")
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
