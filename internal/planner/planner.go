// Package planner turns two inventories into a migration assessment: is the
// migration feasible, what could go wrong, and which strategy fits. It is pure
// logic with no I/O, so every rule is unit-testable.
package planner

import (
	"fmt"
	"slices"
	"strings"

	"github.com/williamug/tugdb/internal/database"
	"github.com/williamug/tugdb/internal/engines"
)

// Severity ranks a finding.
type Severity string

const (
	Blocker Severity = "blocker" // Migration cannot proceed until fixed.
	Warning Severity = "warning" // Migration can proceed; the user should understand the risk.
	Info    Severity = "info"    // Context worth knowing.
)

// Finding is one result of the assessment.
type Finding struct {
	Severity Severity `json:"severity"`
	Code     string   `json:"code"`
	Message  string   `json:"message"`
	Hint     string   `json:"hint,omitempty"`
}

// Strategy is the recommended migration method.
type Strategy string

const (
	StrategyNone            Strategy = "none"
	StrategyLogicalMyDumper Strategy = "logical-parallel"
	StrategyLogicalNative   Strategy = "logical-native"
)

// Assessment is the planner's output.
type Assessment struct {
	Feasible bool      `json:"feasible"`
	Strategy Strategy  `json:"strategy"`
	Reasons  []string  `json:"reasons"`
	Workers  int       `json:"workers"`
	Findings []Finding `json:"findings"`

	SourceBytes  int64 `json:"source_bytes"`
	SourceTables int   `json:"source_tables"`
}

// Count returns how many findings have severity s.
func (a *Assessment) Count(s Severity) int {
	n := 0
	for _, f := range a.Findings {
		if f.Severity == s {
			n++
		}
	}
	return n
}

// Input is everything the planner needs.
type Input struct {
	Source      *database.Inventory
	Destination *database.Inventory
	Tools       engines.Toolset
}

// Assess runs every rule and picks a strategy.
func Assess(in Input) *Assessment {
	a := &Assessment{
		SourceBytes:  in.Source.TotalBytes(),
		SourceTables: len(in.Source.Tables),
	}
	rules := []func(Input, *Assessment){
		checkSourceExists,
		checkCompatibility,
		checkCollations,
		checkSourcePrivileges,
		checkDestinationPrivileges,
		checkDestinationState,
		checkConsistency,
		checkChunking,
		checkServerSettings,
		checkCDCReadiness,
	}
	for _, r := range rules {
		r(in, a)
	}
	chooseStrategy(in, a)
	a.Feasible = a.Count(Blocker) == 0
	return a
}

func (a *Assessment) add(s Severity, code, msg, hint string) {
	a.Findings = append(a.Findings, Finding{Severity: s, Code: code, Message: msg, Hint: hint})
}

func checkSourceExists(in Input, a *Assessment) {
	if !in.Source.DatabaseExists {
		a.add(Blocker, "source.missing_database",
			fmt.Sprintf("Source database %q does not exist or is not visible to this user.", in.Source.Database), "")
	}
}

func checkCompatibility(in Input, a *Assessment) {
	s, d := in.Source, in.Destination
	if s.Flavor != d.Flavor {
		a.add(Warning, "compat.cross_flavor",
			fmt.Sprintf("Cross-engine migration: %s %s → %s %s. Compatibility is not guaranteed between MySQL and MariaDB.",
				s.Flavor, s.Version, d.Flavor, d.Version),
			"Test the restored application thoroughly; JSON columns, collations and system-versioned tables differ between engines.")
		return
	}
	if d.Version.Major < s.Version.Major || (d.Version.Major == s.Version.Major && d.Version.Minor < s.Version.Minor) {
		a.add(Warning, "compat.downgrade",
			fmt.Sprintf("Destination %s is older than source %s. Downgrades can fail on newer syntax or features.", d.Version, s.Version),
			"Prefer a destination on the same or a newer version.")
	}
}

func checkCollations(in Input, a *Assessment) {
	if len(in.Destination.CollationsSupported) == 0 {
		return
	}
	supported := map[string]bool{}
	for _, c := range in.Destination.CollationsSupported {
		supported[c] = true
	}
	var missing []string
	for _, c := range in.Source.CollationsUsed {
		if !supported[c] {
			missing = append(missing, c)
		}
	}
	if len(missing) == 0 {
		return
	}
	hint := "Convert the affected tables to a collation the destination supports, or choose a newer destination server."
	if slices.ContainsFunc(missing, func(c string) bool { return strings.Contains(c, "_0900_") }) && in.Destination.Flavor == database.FlavorMariaDB {
		hint = "MySQL 8 *_0900_* collations are missing on this MariaDB version; MariaDB 11.4.5+ accepts them, or map to utf8mb4_unicode_ci / utf8mb4_uca1400_ai_ci."
	}
	a.add(Blocker, "compat.collation",
		fmt.Sprintf("Destination does not support collation(s) used by the source: %s.", strings.Join(missing, ", ")), hint)
}

func checkSourcePrivileges(in Input, a *Assessment) {
	s := in.Source
	sev := Blocker
	if s.PrivilegesIncomplete {
		sev = Warning
	}
	if !s.HasPrivilege("SELECT") {
		a.add(sev, "source.privilege.select", "Source user lacks SELECT on the database.", "GRANT SELECT ON `db`.* TO the migration user.")
	}
	need := []struct {
		priv string
		has  bool
		what string
	}{
		{"SHOW VIEW", s.Views > 0, "views"},
		{"TRIGGER", s.Triggers > 0, "triggers"},
		{"EVENT", s.Events > 0, "events"},
	}
	for _, n := range need {
		if n.has && !s.HasPrivilege(n.priv) {
			a.add(Warning, "source.privilege."+strings.ToLower(strings.ReplaceAll(n.priv, " ", "_")),
				fmt.Sprintf("Source user lacks %s; %s cannot be exported.", n.priv, n.what), "")
		}
	}
	if s.PrivilegesIncomplete {
		a.add(Info, "source.privilege.roles", "An active role may grant privileges this check cannot see; privilege findings are advisory.", "")
	}
}

func checkDestinationPrivileges(in Input, a *Assessment) {
	d, s := in.Destination, in.Source
	sev := Blocker
	if d.PrivilegesIncomplete {
		sev = Warning
	}
	required := []string{"CREATE", "INSERT", "ALTER", "INDEX"}
	if s.ForeignKeys > 0 {
		required = append(required, "REFERENCES")
	}
	if s.Views > 0 {
		required = append(required, "CREATE VIEW")
	}
	if s.Triggers > 0 {
		required = append(required, "TRIGGER")
	}
	if s.Procedures+s.Functions > 0 {
		required = append(required, "CREATE ROUTINE")
	}
	if s.Events > 0 {
		required = append(required, "EVENT")
	}
	var missing []string
	for _, p := range required {
		if !d.HasPrivilege(p) {
			missing = append(missing, p)
		}
	}
	if len(missing) > 0 {
		a.add(sev, "destination.privileges",
			fmt.Sprintf("Destination user lacks: %s.", strings.Join(missing, ", ")),
			"Grant these on the destination database, or use a user with broader rights for the restore.")
	}
}

func checkDestinationState(in Input, a *Assessment) {
	d := in.Destination
	if d.ReadOnly {
		a.add(Blocker, "destination.read_only", "Destination server is read_only.", "Disable read_only, or point at the primary.")
	}
	if d.DatabaseExists && len(d.Tables) > 0 {
		a.add(Warning, "destination.not_empty",
			fmt.Sprintf("Destination database %q already contains %d table(s). Migration will require explicit confirmation before touching it.", d.Database, len(d.Tables)),
			"Use an empty database, or confirm the overwrite when migrating.")
	}
	if !d.DatabaseExists {
		a.add(Info, "destination.create_database", fmt.Sprintf("Destination database %q will be created.", d.Database), "")
	}
}

// checkConsistency flags conditions that break a single consistent snapshot.
func checkConsistency(in Input, a *Assessment) {
	s := in.Source
	var nonTx []string
	for _, t := range s.Tables {
		if !strings.EqualFold(t.Engine, "InnoDB") && t.Engine != "" {
			nonTx = append(nonTx, fmt.Sprintf("%s (%s)", t.Name, t.Engine))
		}
	}
	if len(nonTx) > 0 {
		a.add(Warning, "consistency.non_transactional",
			fmt.Sprintf("%d non-InnoDB table(s) cannot join a transactional snapshot: %s.", len(nonTx), summarize(nonTx, 5)),
			"Stop writes to these tables during migration, or convert them to InnoDB.")
	}
	if !s.HasPrivilege("RELOAD") {
		a.add(Info, "consistency.no_reload",
			"Source user lacks RELOAD, so a global read lock is unavailable. Extraction will rely on per-transaction snapshots (fine for InnoDB-only databases).",
			"Typical on shared hosting; stop application writes for an exact cut-off.")
	}
}

func checkChunking(in Input, a *Assessment) {
	var noKey []string
	for _, t := range in.Source.Tables {
		if !t.HasPrimaryKey && !t.HasUniqueKey {
			noKey = append(noKey, t.Name)
		}
	}
	if len(noKey) > 0 {
		a.add(Warning, "chunking.no_key",
			fmt.Sprintf("%d table(s) have no primary key or NOT NULL unique key and cannot be split into deterministic chunks: %s.", len(noKey), summarize(noKey, 5)),
			"These tables are copied whole and resume from the start of the table if interrupted.")
	}
}

func checkServerSettings(in Input, a *Assessment) {
	s, d := in.Source, in.Destination
	if s.TimeZone != "" && d.TimeZone != "" && s.TimeZone != d.TimeZone {
		a.add(Info, "settings.time_zone",
			fmt.Sprintf("Server time zones differ (source %s, destination %s). TIMESTAMP values are converted; check application assumptions.", s.TimeZone, d.TimeZone), "")
	}
	if s.SQLMode != d.SQLMode && s.SQLMode != "" && d.SQLMode != "" {
		a.add(Info, "settings.sql_mode", "sql_mode differs between source and destination; stricter modes can reject rows the source accepted.", "")
	}
}

func checkCDCReadiness(in Input, a *Assessment) {
	b := in.Source.Binlog
	switch {
	case !b.Enabled:
		a.add(Info, "cdc.unavailable", "Binary logging is off on the source: low-downtime (live) migration is not possible. Plan an offline cutover.", "")
	case !strings.EqualFold(b.Format, "ROW"):
		a.add(Info, "cdc.format", fmt.Sprintf("binlog_format is %s; live migration needs ROW.", b.Format), "")
	case !in.Source.HasPrivilege("REPLICATION SLAVE") && !in.Source.HasPrivilege("REPLICATION CLIENT"):
		a.add(Info, "cdc.privileges", "Binary logs are on, but the user lacks REPLICATION privileges needed for live migration.", "")
	default:
		a.add(Info, "cdc.ready", "Source looks capable of live migration (available in a later release).", "")
	}
}

func chooseStrategy(in Input, a *Assessment) {
	t := in.Tools
	switch {
	case t.Has("mydumper") && t.Has("myloader"):
		a.Strategy = StrategyLogicalMyDumper
		a.Reasons = append(a.Reasons,
			"MyDumper/MyLoader found: parallel logical extraction and restore.",
			"Logical migration only needs a database connection, so it works on shared hosting and managed databases.")
	case (t.Has("mysqldump") || t.Has("mariadb-dump")) && (t.Has("mysql") || t.Has("mariadb")):
		a.Strategy = StrategyLogicalNative
		a.Reasons = append(a.Reasons, "MyDumper/MyLoader not found: falling back to single-threaded native dump and restore.")
		a.add(Warning, "strategy.fallback",
			"Using the slower native fallback (mysqldump/mariadb-dump). Large databases will take noticeably longer.",
			"Install mydumper for parallel migration: https://github.com/mydumper/mydumper")
	default:
		a.Strategy = StrategyNone
		a.add(Blocker, "strategy.no_tools", "No supported extraction tool found (mydumper or mysqldump/mariadb-dump).",
			"Install mydumper, or the MySQL/MariaDB client tools.")
		return
	}
	a.Reasons = append(a.Reasons, "Tool detection checked this machine only; Phase 2 will place execution on a server so data does not pass through your computer.")

	a.Workers = suggestWorkers(in)
	if in.Source.Binlog.Enabled {
		a.Reasons = append(a.Reasons, "Offline cutover recommended for the MVP; live sync arrives with CDC support.")
	}
}

// suggestWorkers keeps concurrency modest: no more workers than tables, and
// a small share of the destination's connection limit.
func suggestWorkers(in Input) int {
	w := 4
	if n := len(in.Source.Tables); n > 0 && n < w {
		w = n
	}
	if mc := in.Destination.MaxConnections; mc > 0 && mc/10 < w {
		w = max(1, mc/10)
	}
	if mc := in.Source.MaxConnections; mc > 0 && mc/10 < w {
		w = max(1, mc/10)
	}
	return w
}

func summarize(items []string, n int) string {
	if len(items) <= n {
		return strings.Join(items, ", ")
	}
	return strings.Join(items[:n], ", ") + fmt.Sprintf(" and %d more", len(items)-n)
}
