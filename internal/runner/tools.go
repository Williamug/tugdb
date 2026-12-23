package runner

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// MinMyDumper is the oldest MyDumper TugDB drives. Older releases use other
// flag names (e.g. --overwrite-tables, renamed --drop-table in 1.0; SP-08 #7).
var MinMyDumper = [3]int{1, 0, 0}

var toolVersionRe = regexp.MustCompile(`v?(\d+)\.(\d+)\.(\d+)`)

// ParseToolVersion reads "mydumper v1.0.19-1, built against …".
func ParseToolVersion(out string) ([3]int, bool) {
	m := toolVersionRe.FindStringSubmatch(out)
	if m == nil {
		return [3]int{}, false
	}
	var v [3]int
	for i := range v {
		v[i], _ = strconv.Atoi(m[i+1])
	}
	return v, true
}

// AtLeast reports whether v >= min.
func AtLeast(v, min [3]int) bool {
	for i := range v {
		if v[i] != min[i] {
			return v[i] > min[i]
		}
	}
	return true
}

// DataSQLMode is the sql_mode MyDumper dumps under. MyDumper writes its
// session sql_mode into every dump file and MyLoader restores under it
// (SP-08 #14-16), so this decides how values are written back. It keeps
// every stored value as it is (F26): no NO_ZERO_DATE / NO_ZERO_IN_DATE /
// strict mode, which turn dates such as 2019-00-15 into 0000-00-00 or
// reject them; ALLOW_INVALID_DATES for dates such as 2024-02-30;
// NO_AUTO_VALUE_ON_ZERO so an id 0 stays 0; NO_ENGINE_SUBSTITUTION so a
// missing storage engine fails instead of being swapped silently. Nothing
// that changes parsing (ANSI_QUOTES, NO_BACKSLASH_ESCAPES) or values
// (PAD_CHAR_TO_FULL_LENGTH, EMPTY_STRING_IS_NULL). It contains no value
// MySQL 8 removed (F18). Triggers and routines get their own sql_mode back
// after the restore (F27, objects.go).
const DataSQLMode = "NO_AUTO_VALUE_ON_ZERO,NO_ENGINE_SUBSTITUTION,ALLOW_INVALID_DATES"

// DefaultsFile renders a MySQL option file for one tool. Credentials go here,
// never on a command line, where they would show in `ps` (spec §23).
// sqlMode, when not nil, becomes the tool's session sql_mode; sessionVars
// are further "name=value" settings for the tool's sessions.
func DefaultsFile(group string, e Endpoint, password string, sqlMode *string, sessionVars ...string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "[%s]\n", group)
	fmt.Fprintf(&b, "host=%s\nport=%d\nuser=%s\n", e.Host, e.Port, e.User)
	if password != "" {
		fmt.Fprintf(&b, "password=%s\n", optionValue(password))
	}
	if mode := sslMode(e.TLS); mode != "" {
		fmt.Fprintf(&b, "ssl-mode=%s\n", mode)
	}
	if sqlMode != nil || len(sessionVars) > 0 {
		fmt.Fprintf(&b, "[%s_session_variables]\n", group)
	}
	if sqlMode != nil {
		fmt.Fprintf(&b, "SQL_MODE='%s'\n", *sqlMode)
	}
	for _, v := range sessionVars {
		fmt.Fprintln(&b, v)
	}
	return b.String()
}

// optionValue quotes a value for a MySQL option file when needed.
func optionValue(v string) string {
	if strings.ContainsAny(v, " #;\"'\\\t") {
		return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(v) + `"`
	}
	return v
}

func sslMode(tls string) string {
	switch tls {
	case "disabled":
		return "DISABLED"
	case "required":
		return "VERIFY_IDENTITY"
	case "skip-verify":
		return "REQUIRED"
	case "preferred":
		return "PREFERRED"
	}
	return ""
}

// MyDumperArgs builds the extraction command. Triggers, routines and events
// are always included: MyDumper skips them by default (F19).
func MyDumperArgs(j *Job, defaultsFile, outDir string) []string {
	args := []string{
		"--defaults-file", defaultsFile,
		"--database", j.Source.Database,
		"--outputdir", outDir,
		"--threads", strconv.Itoa(j.Workers),
		// Split data files by size, not --rows: --rows splits integer keys by
		// value range, which explodes into millions of empty chunks on sparse
		// keys (e.g. Snowflake or hashed ids) and never finishes (F22).
		"--chunk-filesize", "64",
		"--compress", "ZSTD",
		"--triggers", "--routines", "--events",
		"--sync-thread-lock-mode", j.LockMode,
		// 3 logs when each thread is done with the locked tables (FreezeSafe).
		"--verbose", "3",
	}
	// F24, SP-08 #22: on MySQL 8 the default DDL lock needs BACKUP_ADMIN;
	// with a lock, non-InnoDB tables must be declared or MyDumper refuses.
	if j.SkipDDLLocks {
		args = append(args, "--skip-ddl-locks")
	}
	if j.NonTransactional {
		args = append(args, "--no-trx-tables")
	}
	return args
}

// MyLoaderArgs builds the restore command.
//
// schemaAdjusted: TugDB rewrote the dump's schema files (MySQL → MariaDB,
// --convert-collations), so MyLoader's comparison with the checksums MyDumper
// took on the source fails by design and is skipped; TugDB's own
// verification checks the result instead.
func MyLoaderArgs(j *Job, defaultsFile, dumpDir string, schemaAdjusted bool) []string {
	args := []string{
		"--defaults-file", defaultsFile,
		"--directory", dumpDir,
		"--database", j.Destination.Database,
		"--threads", strconv.Itoa(j.Workers),
		"--verbose", "2",
		// Write the restore to the destination's binary log like any other
		// change: its replicas and point-in-time recovery depend on it. By
		// default MyLoader turns logging off, which needs SUPER or BINLOG
		// ADMIN; an ordinary user gets a warning and exit code 1 for a
		// complete restore (F29).
		"--enable-binlog",
	}
	if j.Overwrite {
		args = append(args, "--drop-table=DROP")
	}
	if j.Definers == DefinersReown {
		args = append(args, "--skip-definer")
	}
	if schemaAdjusted {
		args = append(args, "--checksum", "skip")
	}
	return args
}

var dumperThreadsRe = regexp.MustCompile(`Using (\d+) dumper threads`)

// nonTrxDone is what each MyDumper thread logs once it has copied its share of
// the non-transactional tables and released its locks on them.
const nonTrxDone = "Non-Transactional tables are done"

// FreezeSafe reports whether MyDumper can be frozen without holding up the
// application's writes.
//
//   - SAFE_NO_LOCK: always; every table is InnoDB and no lock is taken.
//   - NO_LOCK: never. There are non-InnoDB tables, MyDumper copies them in no
//     particular order, and even a plain read of one blocks its writers.
//   - AUTO: once MyDumper's log says every thread is done with the
//     non-transactional tables. If it never does, never.
func FreezeSafe(lockMode, logPath string) bool {
	switch lockMode {
	case LockSafeNoLock:
		return true
	case LockAuto:
	default:
		return false
	}
	f, err := os.Open(logPath)
	if err != nil {
		return false
	}
	defer f.Close()
	threads, done := 0, 0
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := sc.Text()
		if m := dumperThreadsRe.FindStringSubmatch(line); m != nil {
			threads, _ = strconv.Atoi(m[1])
		} else if strings.Contains(line, nonTrxDone) {
			done++
		}
	}
	return sc.Err() == nil && threads > 0 && done >= threads
}

// CheckToolOutput decides whether a MyDumper/MyLoader run succeeded. Exit codes
// alone are not trusted (F20): MyDumper exits 1 on harmless warnings with a
// complete dump, so a CRITICAL line is what marks a real failure.
func CheckToolOutput(exitCode int, logPath string) error {
	critical, err := firstMatch(logPath, "CRITICAL **")
	if err != nil {
		return err
	}
	if critical != "" {
		return fmt.Errorf("tool reported a critical error: %s", critical)
	}
	if exitCode != 0 && exitCode != 1 {
		return fmt.Errorf("tool exited with code %d", exitCode)
	}
	return nil
}

// CheckDump verifies the dump folder against what the source should contain.
func CheckDump(j *Job, dir string) error {
	if _, err := os.Stat(filepath.Join(dir, "metadata")); err != nil {
		return errors.New("dump has no metadata file: the extraction did not finish")
	}
	var missing []string
	for _, t := range j.SourceTables {
		pattern := filepath.Join(dir, j.Source.Database+"."+t+"-schema.sql*")
		if m, _ := filepath.Glob(pattern); len(m) == 0 {
			missing = append(missing, t)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("dump is missing table(s): %s", strings.Join(missing, ", "))
	}
	if j.HasRoutines || j.HasTriggers {
		var found []string
		for _, kind := range []string{"-schema-post.sql*", "-schema-triggers.sql*"} {
			m, _ := filepath.Glob(filepath.Join(dir, "*"+kind))
			found = append(found, m...)
		}
		if len(found) == 0 {
			return errors.New("source has routines or triggers but the dump contains none")
		}
	}
	return nil
}

// DumpRows reads the row count MyDumper recorded for each table in the
// metadata file ("[`db`.`table`]" sections with "rows = N").
func DumpRows(dir string) (map[string]int64, error) {
	f, err := os.Open(filepath.Join(dir, "metadata"))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	rows := map[string]int64{}
	section := regexp.MustCompile("^\\[`[^`]+`\\.`(.+)`\\]$")
	table := ""
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if m := section.FindStringSubmatch(line); m != nil {
			table = m[1]
			continue
		}
		if strings.HasPrefix(line, "[") {
			table = ""
			continue
		}
		if k, v, ok := strings.Cut(line, "="); ok && table != "" && strings.TrimSpace(k) == "rows" {
			n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
			if err != nil {
				return nil, fmt.Errorf("metadata: bad row count for %s: %q", table, v)
			}
			rows[table] = n
		}
	}
	return rows, sc.Err()
}

// DumpMaxStatement reads the size of the largest statement MyDumper wrote
// ("max-statement-size = N" in the metadata file). Measured in the lab, a
// destination accepts the dump exactly when its max_allowed_packet is at
// least this (F7).
func DumpMaxStatement(dir string) (int64, bool) {
	line, err := firstMatch(filepath.Join(dir, "metadata"), "max-statement-size")
	if err != nil || line == "" {
		return 0, false
	}
	_, v, ok := strings.Cut(line, "=")
	if !ok {
		return 0, false
	}
	n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
	return n, err == nil
}

// CompareDumpRows checks that the dump holds exactly the source's rows. A
// stopped MyDumper still writes metadata and exits cleanly, so this is the
// evidence that the dump is complete (F20). differ lists the tables with
// another number of rows, if that is all that is wrong.
func CompareDumpRows(dump, source map[string]int64) (differ []string, err error) {
	var bad []string
	missing := false
	for t, want := range source {
		got, ok := dump[t]
		switch {
		case !ok:
			missing = true
			bad = append(bad, fmt.Sprintf("%s: not in dump metadata", t))
		case got != want:
			differ = append(differ, t)
			bad = append(bad, fmt.Sprintf("%s: %d rows in dump, %d on source", t, got, want))
		}
	}
	if len(bad) == 0 {
		return nil, nil
	}
	if missing {
		differ = nil
	}
	slices.Sort(differ)
	slices.Sort(bad)
	return differ, fmt.Errorf("the dump is incomplete or the source changed during the copy: %s", strings.Join(bad, "; "))
}

// firstMatch returns the first line of a text file containing needle.
func firstMatch(path, needle string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for sc.Scan() {
		if line := sc.Text(); strings.Contains(line, needle) {
			return strings.TrimSpace(line), nil
		}
	}
	return "", sc.Err()
}
