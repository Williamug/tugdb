package runner

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func testJob() *Job {
	return &Job{
		ID:          "mig-test",
		Source:      Endpoint{Host: "src", Port: 3306, User: "u", Database: "shop"},
		Destination: Endpoint{Host: "dst", Port: 3306, User: "r", Database: "shop"},
		Workers:     4, LockMode: LockNone, Definers: DefinersReown, Overwrite: true,
		SourceTables: []string{"orders", "customers"}, HasTriggers: true,
	}
}

func TestParseToolVersion(t *testing.T) {
	for in, want := range map[string][3]int{
		"mydumper v1.0.19-1, built against MySQL 8.4.5": {1, 0, 19},
		"myloader 0.10.1, built against MySQL 5.7":      {0, 10, 1},
	} {
		got, ok := ParseToolVersion(in)
		if !ok || got != want {
			t.Errorf("ParseToolVersion(%q) = %v, %v; want %v", in, got, ok, want)
		}
	}
	if _, ok := ParseToolVersion("command not found"); ok {
		t.Error("parsed a version from garbage")
	}
	if AtLeast([3]int{0, 10, 1}, MinMyDumper) || !AtLeast([3]int{1, 0, 19}, MinMyDumper) {
		t.Error("AtLeast compares wrongly")
	}
}

// Passwords must never reach a command line (spec §23).
func TestArgsCarryNoPassword(t *testing.T) {
	j := testJob()
	all := append(MyDumperArgs(j, "/run/source.cnf", "/run/dump"), MyLoaderArgs(j, "/run/destination.cnf", "/run/dump", false)...)
	for _, a := range all {
		if strings.Contains(strings.ToLower(a), "password") || a == "-p" {
			t.Fatalf("argument %q looks like a password option", a)
		}
	}
	for _, want := range []string{"--triggers", "--routines", "--events", "--chunk-filesize"} {
		if !slices.Contains(all, want) {
			t.Errorf("mydumper args lack %s", want)
		}
	}
	if slices.Contains(all, "--rows") {
		t.Error("--rows explodes on sparse keys; use --chunk-filesize")
	}
	if !slices.Contains(all, "--drop-table=DROP") || !slices.Contains(all, "--skip-definer") {
		t.Errorf("myloader args miss overwrite/reown flags: %v", all)
	}
	j.Overwrite, j.Definers = false, DefinersKeep
	l := MyLoaderArgs(j, "x", "y", false)
	if slices.Contains(l, "--drop-table=DROP") || slices.Contains(l, "--skip-definer") {
		t.Errorf("unexpected flags without overwrite/reown: %v", l)
	}
	if !slices.Contains(l, "--enable-binlog") {
		t.Errorf("the restore must stay in the destination's binary log (F29): %v", l)
	}
	if slices.Contains(l, "--checksum") {
		t.Errorf("MyLoader's checksum skipped on an unchanged dump: %v", l)
	}
	if l := MyLoaderArgs(j, "x", "y", true); !slices.Contains(l, "skip") {
		t.Errorf("checksum not skipped after a schema rewrite: %v", l)
	}
}

func TestDefaultsFile(t *testing.T) {
	got := DefaultsFile("mydumper", Endpoint{Host: "h", Port: 3307, User: "u", TLS: "required"}, `p"a ss#`, nil)
	for _, want := range []string{"[mydumper]\n", "host=h\n", "port=3307\n", "user=u\n", `password="p\"a ss#"` + "\n", "ssl-mode=VERIFY_IDENTITY\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("defaults file lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(DefaultsFile("x", Endpoint{}, "", nil), "password") {
		t.Error("empty password written")
	}
	if strings.Contains(got, "session_variables") {
		t.Error("no sql_mode override asked for, but one was written")
	}
	mode := "NO_AUTO_VALUE_ON_ZERO,NO_ENGINE_SUBSTITUTION"
	if got := DefaultsFile("mydumper", Endpoint{}, "", &mode); !strings.Contains(got, "[mydumper_session_variables]\nSQL_MODE='"+mode+"'\n") {
		t.Errorf("sql_mode override missing:\n%s", got)
	}
	empty := ""
	if got := DefaultsFile("mydumper", Endpoint{}, "", &empty); !strings.Contains(got, "SQL_MODE=''\n") {
		t.Errorf("an empty override must still be written, or the source mode leaks through:\n%s", got)
	}
}

func TestRestoreFailureExplained(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "restore.log")
	os.WriteFile(log, []byte("WARNING: ERROR 1153: Got a packet bigger than 'max_allowed_packet' bytes\nCRITICAL: ERROR 0: Lost connection error.\n"), 0o600)
	err := explainRestoreFailure(CheckToolOutput(133, log), log)
	if err == nil || !strings.Contains(err.Error(), "F7") || !strings.Contains(err.Error(), "SET GLOBAL max_allowed_packet") {
		t.Errorf("packet failure not explained: %v", err)
	}
}

func TestCheckToolOutput(t *testing.T) {
	dir := t.TempDir()
	write := func(s string) string {
		p := filepath.Join(dir, "log")
		os.WriteFile(p, []byte(s), 0o600)
		return p
	}
	if err := CheckToolOutput(1, write("** WARNING **: Couldn't get master position\n")); err != nil {
		t.Errorf("exit 1 with warnings only should pass: %v", err)
	}
	if err := CheckToolOutput(0, write("** (myloader): CRITICAL **: Error restoring\n")); err == nil {
		t.Error("CRITICAL line with exit 0 should fail")
	}
	if err := CheckToolOutput(2, write("")); err == nil {
		t.Error("exit 2 should fail")
	}
}

func TestCheckDump(t *testing.T) {
	j := testJob()
	dir := t.TempDir()
	touch := func(n string) { os.WriteFile(filepath.Join(dir, n), nil, 0o600) }
	if err := CheckDump(j, dir); err == nil || !strings.Contains(err.Error(), "metadata") {
		t.Fatalf("want missing-metadata error, got %v", err)
	}
	touch("metadata")
	touch("shop.orders-schema.sql.zst")
	if err := CheckDump(j, dir); err == nil || !strings.Contains(err.Error(), "customers") {
		t.Fatalf("want missing customers, got %v", err)
	}
	touch("shop.customers-schema.sql.zst")
	if err := CheckDump(j, dir); err == nil {
		t.Fatal("triggers expected but absent: want error")
	}
	touch("shop.orders-schema-triggers.sql.zst")
	if err := CheckDump(j, dir); err != nil {
		t.Fatalf("complete dump rejected: %v", err)
	}
}

func TestDumpRows(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "metadata"), []byte("# Started dump at: x\n[config]\nquote-character = BACKTICK\n[myloader_session_variables]\nSQL_MODE='X'\n"+
		"[`shop`.`orders`]\nreal_table_name=orders\nrows = 500000\n[`shop`.`odd.name`]\nrows = 3\n[`shop`.`customers`]\nrows = 0\n# Finished dump at: y\n"), 0o600)
	got, err := DumpRows(dir)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]int64{"orders": 500000, "odd.name": 3, "customers": 0}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %d, want %d (all: %v)", k, got[k], v, got)
		}
	}
	if _, err := CompareDumpRows(got, want); err != nil {
		t.Errorf("equal counts rejected: %v", err)
	}
	// The interrupted lab run: metadata written, far fewer rows than the source.
	_, err = CompareDumpRows(map[string]int64{"orders": 41682}, map[string]int64{"orders": 500000, "customers": 10})
	if err == nil || !strings.Contains(err.Error(), "41682") || !strings.Contains(err.Error(), "customers: not in dump") {
		t.Errorf("incomplete dump not reported: %v", err)
	}
}

func TestDumpMaxStatement(t *testing.T) {
	dir := t.TempDir()
	if _, ok := DumpMaxStatement(dir); ok {
		t.Error("no metadata, yet a size was read")
	}
	os.WriteFile(filepath.Join(dir, "metadata"), []byte("[config]\nquote-character = BACKTICK\n# Finished dump at: x\nmax-statement-size = 11324686\nnum-sequences = 0\n"), 0o600)
	if n, ok := DumpMaxStatement(dir); !ok || n != 11324686 {
		t.Errorf("DumpMaxStatement = %d, %v; want 11324686 (from the lab dump)", n, ok)
	}
	if got := packetFor(11324686); got != 64<<20 {
		t.Errorf("packetFor = %d", got)
	}
}

func TestJobValidate(t *testing.T) {
	if err := testJob().Validate(); err != nil {
		t.Fatalf("valid job rejected: %v", err)
	}
	j := testJob()
	j.LockMode, j.Definers, j.Workers, j.Source.Host = "LOCK_ALL", "steal", 0, ""
	err := j.Validate()
	for _, want := range []string{"lock mode", "definer mode", "workers", "source endpoint"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("Validate error lacks %q: %v", want, err)
		}
	}
}

func TestMyDumperLockFlags(t *testing.T) {
	j := testJob()
	a := MyDumperArgs(j, "x", "y")
	if slices.Contains(a, "--skip-ddl-locks") || slices.Contains(a, "--no-trx-tables") {
		t.Fatalf("lock flags without being asked: %v", a)
	}
	j.SkipDDLLocks, j.NonTransactional = true, true
	a = MyDumperArgs(j, "x", "y")
	if !slices.Contains(a, "--skip-ddl-locks") || !slices.Contains(a, "--no-trx-tables") {
		t.Fatalf("lock flags missing: %v", a)
	}
}

// The dump's sql_mode decides how every value is written back (F26).
func TestDataSQLModeKeepsValues(t *testing.T) {
	if !sqlModePattern.MatchString(DataSQLMode) {
		t.Fatalf("DataSQLMode %q is not a plain mode list", DataSQLMode)
	}
	modes := strings.Split(DataSQLMode, ",")
	for _, must := range []string{"NO_AUTO_VALUE_ON_ZERO", "ALLOW_INVALID_DATES", "NO_ENGINE_SUBSTITUTION"} {
		if !slices.Contains(modes, must) {
			t.Errorf("DataSQLMode lacks %s", must)
		}
	}
	for _, never := range []string{"NO_ZERO_DATE", "NO_ZERO_IN_DATE", "STRICT_TRANS_TABLES", "STRICT_ALL_TABLES", "TRADITIONAL",
		"ANSI_QUOTES", "NO_BACKSLASH_ESCAPES", "PAD_CHAR_TO_FULL_LENGTH", "EMPTY_STRING_IS_NULL", "NO_AUTO_CREATE_USER", "ORACLE"} {
		if slices.Contains(modes, never) {
			t.Errorf("DataSQLMode must not contain %s", never)
		}
	}
	f := DefaultsFile("mydumper", testJob().Source, "pw", &[]string{DataSQLMode}[0])
	if !strings.Contains(f, "[mydumper_session_variables]\nSQL_MODE='"+DataSQLMode+"'") {
		t.Errorf("defaults file lacks the session sql_mode:\n%s", f)
	}
}

func TestTargetMode(t *testing.T) {
	if got := targetMode("NO_AUTO_CREATE_USER,STRICT_TRANS_TABLES", true); got != "STRICT_TRANS_TABLES" {
		t.Errorf("MySQL 8: got %q", got)
	}
	if got := targetMode("NO_AUTO_CREATE_USER,STRICT_TRANS_TABLES", false); got != "NO_AUTO_CREATE_USER,STRICT_TRANS_TABLES" {
		t.Errorf("MariaDB: got %q", got)
	}
	if got := targetMode("NO_AUTO_VALUE_ON_ZERO,INVALID_DATES", false); got != "NO_AUTO_VALUE_ON_ZERO,ALLOW_INVALID_DATES" {
		t.Errorf("MariaDB routine alias: got %q", got)
	}
	if got := targetMode("", true); got != "" {
		t.Errorf("empty: got %q", got)
	}
}

func TestDefaultsFileSessionVariables(t *testing.T) {
	mode := DataSQLMode
	got := DefaultsFile("mydumper", Endpoint{}, "", &mode, "net_write_timeout=86400")
	if !strings.Contains(got, "[mydumper_session_variables]\nSQL_MODE='"+mode+"'\nnet_write_timeout=86400\n") {
		t.Errorf("session variables: %q", got)
	}
	if got := DefaultsFile("myloader", Endpoint{}, "", nil, "a=1"); !strings.Contains(got, "[myloader_session_variables]\na=1\n") {
		t.Errorf("session variables without sql_mode: %q", got)
	}
}
