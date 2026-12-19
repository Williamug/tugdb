package planner

import (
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
		{"no tools", func(s, d *database.Inventory, t engines.Toolset) engines.Toolset {
			return engines.Toolset{}
		}, "strategy.no_tools"},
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

func TestNativeFallbackIsExplicit(t *testing.T) {
	tools := engines.Toolset{"mysqldump": {Found: true}, "mysql": {Found: true}}
	a := Assess(Input{Source: baseSource(), Destination: baseDest(), Tools: tools})
	if a.Strategy != StrategyLogicalNative {
		t.Fatalf("strategy = %s", a.Strategy)
	}
	if hasCode(a, "strategy.fallback") == nil {
		t.Error("falling back to a slower strategy must be reported")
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
