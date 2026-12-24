// Package planner turns two inventories into a migration assessment: is the
// migration feasible, what could go wrong, and which strategy fits. It is pure
// logic with no I/O, so every rule is unit-testable.
package planner

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/williamug/tugdb/internal/database"
	"github.com/williamug/tugdb/internal/engines"
	"github.com/williamug/tugdb/internal/throttle"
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
	// LargestRow is the measured largest source row (see NeedsRowMeasurement),
	// or nil when it was not measured; RowMeasureError then says why.
	LargestRow      *database.RowSize
	RowMeasureError string
	// ConvertCollations: the user agreed to convert collations the destination
	// lacks to their closest equivalent (--convert-collations, F28).
	ConvertCollations bool
	// SameDatabase: both connections lead to one database on one server.
	SameDatabase bool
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
		checkBinlogRoutines,
		checkDestinationState,
		checkConsistency,
		checkChunking,
		checkFloats,
		checkLoad,
		checkServerSettings,
		checkCDCReadiness,
		checkDefiners,
		checkPacketSize,
		checkHiddenRoutines,
		checkRemovedSQLModes,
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

// CollationConversions splits the source collations the destination lacks
// into those with a faithful equivalent (convert) and those without (F28).
func CollationConversions(src, dst *database.Inventory) (convert map[string]string, unmapped []string) {
	if len(dst.CollationsSupported) == 0 {
		return nil, nil
	}
	supported := map[string]bool{}
	for _, c := range dst.CollationsSupported {
		supported[strings.ToLower(c)] = true
	}
	has := func(c string) bool { return supported[strings.ToLower(c)] }
	convert = map[string]string{}
	for _, c := range src.CollationsUsed {
		if has(c) {
			continue
		}
		if to := database.CollationEquivalent(c, has); to != "" {
			convert[c] = to
		} else {
			unmapped = append(unmapped, c)
		}
	}
	return convert, unmapped
}

func checkCollations(in Input, a *Assessment) {
	convert, unmapped := CollationConversions(in.Source, in.Destination)
	if len(unmapped) > 0 {
		hint := "Convert the affected tables to a collation the destination supports, or choose a newer destination server."
		if slices.ContainsFunc(unmapped, func(c string) bool { return strings.Contains(c, "_0900_") }) && in.Destination.Flavor == database.FlavorMariaDB {
			hint = "MariaDB 11.4.5+ accepts MySQL 8's *_0900_* collations. Otherwise change these on the source; TugDB has no faithful equivalent for them on this server."
		}
		a.add(Blocker, "compat.collation",
			fmt.Sprintf("Destination does not support collation(s) used by the source: %s.", strings.Join(unmapped, ", ")), hint)
	}
	if len(convert) == 0 {
		return
	}
	var pairs []string
	for from, to := range convert {
		pairs = append(pairs, from+" → "+to)
	}
	slices.Sort(pairs)
	const differences = "Measured on every character: Latin and Greek letters, accents, digits and trailing spaces compare and sort the same. Differences: 2 rare symbols (U+06DE, U+108D) become ignored, so values differing only by them would collide in a unique index (the restore then stops with a duplicate-key error); about 2,300 rarer characters, mostly added to Unicode after 2009, and Ukrainian І/Ї no longer equal each other or their base letter, so some searches match less; ` and ^ sort differently."
	if in.ConvertCollations {
		a.add(Warning, "compat.collation_converted",
			fmt.Sprintf("Tables and columns will be converted on the destination: %s. %s", strings.Join(pairs, ", "), differences),
			"Check queries that depend on sort order. The data itself is copied unchanged and verified.")
		return
	}
	a.add(Blocker, "compat.collation",
		fmt.Sprintf("Destination does not support collation(s) used by the source: %s.", strings.Join(slices.Sorted(maps.Keys(convert)), ", ")),
		fmt.Sprintf("Options: migrate into MariaDB 11.4.5+ or MySQL, which have them; change the collation on the source; or pass --convert-collations to use the closest equivalent (%s). %s", strings.Join(pairs, ", "), differences))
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

// checkBinlogRoutines catches triggers and functions a destination that writes
// a binary log will refuse (F31). Measured on MySQL 8.0 and 8.4 and MariaDB
// 10.6 and 11.4 with log_bin on and log_bin_trust_function_creators off:
// creating a trigger or function needs SUPER (ERROR 1419), and a function
// declared with none of DETERMINISTIC, NO SQL or READS SQL DATA is refused
// even with SUPER (ERROR 1418). Procedures, events and views are unaffected.
func checkBinlogRoutines(in Input, a *Assessment) {
	d, s := in.Destination, in.Source
	if !d.Binlog.Enabled || d.Binlog.TrustFunctionCreators {
		return
	}
	const fix = "On the destination: SET GLOBAL log_bin_trust_function_creators = 1; and log_bin_trust_function_creators = 1 under [mysqld] in its configuration, so it survives a restart (on a managed database: its parameter group). Then plan again."
	if n := s.Triggers + s.Functions; n > 0 && !d.HasPrivilege("SUPER") {
		sev := Blocker
		if d.PrivilegesIncomplete {
			sev = Warning
		}
		a.add(sev, "destination.binlog_routines",
			fmt.Sprintf("The destination writes a binary log and doesn't trust function creators (log_bin_trust_function_creators = OFF), so only a user with SUPER may create triggers and functions. The destination user lacks SUPER: the restore would fail on the first of %s with ERROR 1419.",
				objectCount(s.Triggers, s.Functions)),
			fix+" Or restore as a user with SUPER.")
	}
	if len(s.UnsafeFunctions) > 0 {
		a.add(Blocker, "destination.binlog_unsafe_functions",
			fmt.Sprintf("Function(s) %s are declared with none of DETERMINISTIC, NO SQL or READS SQL DATA. The destination writes a binary log, so it refuses to create them, even for an administrator (ERROR 1418).",
				strings.Join(s.UnsafeFunctions, ", ")),
			fix+" Or, on the source, re-create them with the characteristic that describes them (e.g. DETERMINISTIC or READS SQL DATA).")
	}
}

// objectCount names "2 trigger(s) and 1 function(s)", leaving out zeros.
func objectCount(triggers, functions int) string {
	var parts []string
	if triggers > 0 {
		parts = append(parts, fmt.Sprintf("%d trigger(s)", triggers))
	}
	if functions > 0 {
		parts = append(parts, fmt.Sprintf("%d function(s)", functions))
	}
	return strings.Join(parts, " and ")
}

func checkDestinationState(in Input, a *Assessment) {
	d := in.Destination
	if in.SameDatabase {
		a.add(Blocker, "destination.same_database",
			fmt.Sprintf("Source and destination are the same database (%q on the same server) under two connection names. Migrating would replace the source's own tables.", d.Database),
			"Point the destination at another server or another database name.")
		return
	}
	if d.ReadOnly {
		a.add(Blocker, "destination.read_only", "Destination server is read_only.", "Disable read_only, or point at the primary.")
	}
	if d.DatabaseExists && len(d.Tables) > 0 {
		a.add(Warning, "destination.not_empty",
			fmt.Sprintf("Destination database %q already contains %d table(s). `tug migrate` will not touch it without --overwrite.", d.Database, len(d.Tables)),
			"Use an empty database, or pass --overwrite to tug migrate (tables with the same names are replaced).")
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

// checkFloats warns that FLOAT values are copied to 6 significant digits:
// the server prints a FLOAT rounded to 6 digits, and that text is all a
// logical dump carries (F30; lab: 4,788 of 5,000 values changed in their
// last bits).
func checkFloats(in Input, a *Assessment) {
	if n := len(in.Source.FloatColumns); n > 0 {
		a.add(Warning, "data.float_precision",
			fmt.Sprintf("%d FLOAT column(s) will be copied to 6 significant digits; values with more digits are rounded (0.14430007 becomes 0.1443): %s.", n, summarize(in.Source.FloatColumns, 5)),
			"Every logical dump (MyDumper, mysqldump) does this. Verification compares FLOAT at those 6 digits. If the extra digits matter, change the columns to DOUBLE on the source before migrating.")
	}
}

// checkLoad reports the source's load and the default throttle limit (F16).
func checkLoad(in Input, a *Assessment) {
	n := in.Source.ThreadsRunning
	a.add(Info, "source.load",
		fmt.Sprintf("The source is running %d quer%s right now. By default the migration pauses its work on the source while it runs more than %d (--max-load).", n, map[bool]string{true: "y", false: "ies"}[n == 1], throttle.Limit(n)),
		"")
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
		a.add(Info, "cdc.ready", "The source is set up for live migration, but TugDB does not offer it. Plan an offline cutover.", "")
	}
}

// checkDefiners catches objects owned by accounts other than the destination
// user (F6). Creating them needs a privilege of its own (SET_USER_ID or
// SET_ANY_DEFINER on MySQL 8, SET USER on MariaDB, or SUPER); without it the
// restore fails with ERROR 1227. With it, they are created even if the account
// doesn't exist, and then fail at runtime.
func checkDefiners(in Input, a *Assessment) {
	s, d := in.Source, in.Destination
	var owners, missing []string
	for _, def := range s.Definers {
		if def == d.CurrentUser {
			continue
		}
		owners = append(owners, def)
		if !slices.Contains(d.Accounts, def) {
			missing = append(missing, def)
		}
	}
	if len(owners) == 0 {
		return
	}
	const reown = "When migrating, pass --definers reown (the destination user owns them; recommended)"
	canSetDefiner := slices.ContainsFunc([]string{"SET_USER_ID", "SET_ANY_DEFINER", "SET USER"}, d.HasPrivilege)
	// SUPER includes it, except on MariaDB 11 (lab: enough on 10.6, not on 11.4).
	if d.HasPrivilege("SUPER") && !(d.Flavor == database.FlavorMariaDB && d.Version.Major >= 11) {
		canSetDefiner = true
	}
	switch {
	case !canSetDefiner && !d.PrivilegesIncomplete:
		a.add(Warning, "objects.definer_denied",
			fmt.Sprintf("Views, triggers or routines are owned by %s. The destination user may not create objects for other accounts, so restoring them with their owners would fail (ERROR 1227).", strings.Join(owners, ", ")),
			reown+". Keeping the owners needs a destination user with SET USER (MariaDB) or SET_USER_ID / SET_ANY_DEFINER (MySQL 8).")
	case !canSetDefiner || d.Accounts == nil:
		msg := fmt.Sprintf("Views, triggers or routines are owned by %s.", strings.Join(owners, ", "))
		if !canSetDefiner {
			msg += " Whether the destination user may create objects for other accounts depends on its role."
		}
		if d.Accounts == nil {
			msg += " The destination user can't list accounts, so whether they exist there is unknown; objects whose owner is missing fail when used."
		}
		a.add(Warning, "objects.definer_unknown", msg,
			reown+", or make sure the account(s) exist on the destination and pass --definers keep.")
	case len(missing) > 0:
		a.add(Warning, "objects.definer_missing",
			fmt.Sprintf("Views, triggers or routines are owned by account(s) that do not exist on the destination: %s. They would be created, but fail at runtime with \"the user specified as a definer does not exist\".", strings.Join(missing, ", ")),
			reown+" or create the account(s) on the destination and pass --definers keep.")
	}
}

// checkPacketSize catches rows that may exceed the destination's max_allowed_packet (F7).
func checkPacketSize(in Input, a *Assessment) {
	if !NeedsRowMeasurement(in.Source, in.Destination) {
		return
	}
	d := in.Destination
	if r := in.LargestRow; r != nil {
		if r.StatementBytes > d.MaxAllowedPacket {
			a.add(Blocker, "settings.max_allowed_packet",
				fmt.Sprintf("The largest row (in table %s) becomes a statement of about %s in the dump, but the destination accepts at most %s (max_allowed_packet). The restore would fail.",
					r.Table, mibf(r.StatementBytes), mibf(d.MaxAllowedPacket)),
				fmt.Sprintf("On the destination: SET GLOBAL max_allowed_packet = %d; and max_allowed_packet = %dM in my.cnf so it survives a restart. Then plan again.",
					suggestedPacket(r.StatementBytes), suggestedPacket(r.StatementBytes)>>20))
			return
		}
		a.add(Info, "settings.max_allowed_packet_ok",
			fmt.Sprintf("The destination's max_allowed_packet (%s) is smaller than the source's, but the largest row (in table %s, about %s as a statement) fits.",
				mibf(d.MaxAllowedPacket), r.Table, mibf(r.StatementBytes)), "")
		return
	}
	why := ""
	if in.RowMeasureError != "" {
		why = " (Measuring the largest row failed: " + in.RowMeasureError + ".)"
	}
	a.add(Warning, "settings.max_allowed_packet",
		fmt.Sprintf("Destination max_allowed_packet (%s) is smaller than the source's (%s), and %d large BLOB/TEXT/JSON column(s) may hold rows that will not fit.%s The runner checks exactly after the dump, before writing to the destination.",
			mib(d.MaxAllowedPacket), mib(in.Source.MaxAllowedPacket), in.Source.LargeObjectColumns, why),
		fmt.Sprintf("Raise max_allowed_packet on the destination to at least %s (SET GLOBAL max_allowed_packet, and in my.cnf).", mib(in.Source.MaxAllowedPacket)))
}

// NeedsRowMeasurement reports whether the largest source row should be
// measured: only when the destination accepts smaller packets than the
// source and the source has columns that can hold large values (F7).
func NeedsRowMeasurement(src, dst *database.Inventory) bool {
	return src.LargeObjectColumns > 0 && dst.MaxAllowedPacket > 0 && src.MaxAllowedPacket > 0 &&
		dst.MaxAllowedPacket < src.MaxAllowedPacket
}

// suggestedPacket is a comfortable max_allowed_packet for a statement of n
// bytes: the next power-of-two MiB, at least 64 MiB (MySQL 8's default).
func suggestedPacket(n int64) int64 {
	s := int64(64 << 20)
	for s < n {
		s *= 2
	}
	return s
}

func mibf(n int64) string { return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20)) }

// checkHiddenRoutines: routines whose body the source user cannot read would be
// exported as broken statements and lost (F17, found in the lab: MyDumper
// writes "(null);" and MyLoader then crashes, leaving a half-restored schema).
func checkHiddenRoutines(in Input, a *Assessment) {
	if s := in.Source; s.RoutinesInvisible {
		// F23: the server lists no routines to this user, without an error,
		// so they would be silently left behind; verification would then fail.
		sev := Blocker
		if s.PrivilegesIncomplete {
			sev = Warning // a role may grant what we can't see
		}
		a.add(sev, "source.routines_invisible",
			"The source user's privileges don't let it see stored procedures and functions: the server lists none to it, without an error. Any that exist would not be copied, and verification can't check them.",
			fmt.Sprintf("Grant EXECUTE on `%s`.* to this user (reading their code may also need SHOW CREATE ROUTINE / SHOW_ROUTINE), or connect as their owner. Then plan again.", s.Database))
	}
	if len(in.Source.HiddenRoutines) == 0 {
		return
	}
	a.add(Blocker, "source.routines_unreadable",
		fmt.Sprintf("The source user cannot read the definition of: %s. They would be lost or break the restore.", strings.Join(in.Source.HiddenRoutines, ", ")),
		"Connect as the account that owns them (their DEFINER), or grant SHOW CREATE ROUTINE (MariaDB 11.3+, MySQL 8.0.20+) or SELECT on mysql.proc (MariaDB) / SUPER.")
}

// sql_mode values MySQL 8.0 removed. The first group only affected GRANT or
// how SHOW CREATE TABLE is displayed, so dropping them changes no data or
// object behaviour. The second group are whole compatibility modes (on
// MariaDB, ORACLE even changes the routine language), so dropping them could
// silently change how objects work.
var (
	strippableModes   = []string{"NO_AUTO_CREATE_USER", "NO_FIELD_OPTIONS", "NO_KEY_OPTIONS", "NO_TABLE_OPTIONS"}
	incompatibleModes = []string{"DB2", "MAXDB", "MSSQL", "MYSQL323", "MYSQL40", "ORACLE", "POSTGRESQL"}
)

// RemovedModesApply reports whether dst rejects the sql_mode values MySQL 8 removed.
func RemovedModesApply(dst *database.Inventory) bool {
	return dst.Flavor == database.FlavorMySQL && dst.Version.Major >= 8
}

// StripRemovedModes returns mode without the values MySQL 8 removed that are
// safe to drop, and which values it dropped.
func StripRemovedModes(mode string) (cleaned string, dropped []string) {
	var keep []string
	for _, m := range strings.Split(mode, ",") {
		m = strings.TrimSpace(m)
		switch {
		case m == "":
		case slices.Contains(strippableModes, strings.ToUpper(m)):
			dropped = append(dropped, m)
		default:
			keep = append(keep, m)
		}
	}
	return strings.Join(keep, ","), dropped
}

// checkRemovedSQLModes: MySQL 8.0 removed sql_mode values that MariaDB and
// MySQL 5.7 still emit, so dumps carrying them crash MyLoader on MySQL 8
// (F18, found in the lab). Harmless ones are stripped during the migration;
// compatibility modes block.
func checkRemovedSQLModes(in Input, a *Assessment) {
	d := in.Destination
	if !RemovedModesApply(d) {
		return
	}
	modes := strings.Split(strings.ToUpper(in.Source.SQLMode), ",")
	var incompatible []string
	for _, m := range incompatibleModes {
		if slices.Contains(modes, m) {
			incompatible = append(incompatible, m)
		}
	}
	if len(incompatible) > 0 {
		a.add(Blocker, "settings.sql_mode_incompatible",
			fmt.Sprintf("The source sql_mode includes %s, a compatibility mode MySQL %s no longer has. Views, triggers and routines written for it may not work on MySQL 8, and it cannot be dropped safely.", strings.Join(incompatible, ", "), d.Version),
			"Check the source objects work without this mode, remove it from the source's sql_mode, then plan again. Or migrate into MariaDB, which still supports it.")
	}
	if _, dropped := StripRemovedModes(in.Source.SQLMode); len(dropped) > 0 {
		a.add(Info, "settings.sql_mode_removed",
			fmt.Sprintf("The source sql_mode includes %s, which MySQL %s no longer accepts. TugDB leaves it out (the dump never carries it, and triggers and routines get their sql_mode without it); it only affected GRANT statements and how table definitions are displayed, so no data or object behaviour changes.", strings.Join(dropped, ", "), d.Version),
			"Nothing to do. (Hand-written mydumper/mysqldump scripts crash on this.)")
	}
}

func mib(n int64) string { return fmt.Sprintf("%d MiB", n/(1<<20)) }

func chooseStrategy(in Input, a *Assessment) {
	// MyDumper/MyLoader run on the runner server (ADR 0003), which checks them
	// in preflight, so what is installed on this machine does not matter.
	a.Strategy = StrategyLogicalMyDumper
	a.Reasons = append(a.Reasons,
		"Parallel logical copy with MyDumper/MyLoader, run on a server so the data does not pass through your computer.",
		"Logical migration only needs a database connection, so it works on shared hosting and managed databases.",
		"The server needs MyDumper/MyLoader 1.0+ (official releases: https://github.com/mydumper/mydumper/releases); `tug migrate` checks before copying.")

	a.Workers = suggestWorkers(in)
	if in.Source.Binlog.Enabled {
		a.Reasons = append(a.Reasons, "TugDB copies offline: for the real move, stop the application's writes first. It does not keep the copy in sync afterwards.")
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
