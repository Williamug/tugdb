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
	all := append(MyDumperArgs(j, "/run/source.cnf", "/run/dump"), MyLoaderArgs(j, "/run/destination.cnf", "/run/dump")...)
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
	l := MyLoaderArgs(j, "x", "y")
	if slices.Contains(l, "--drop-table=DROP") || slices.Contains(l, "--skip-definer") {
		t.Errorf("unexpected flags without overwrite/reown: %v", l)
	}
}

func TestDefaultsFile(t *testing.T) {
	got := DefaultsFile("mydumper", Endpoint{Host: "h", Port: 3307, User: "u", TLS: "required"}, `p"a ss#`)
	for _, want := range []string{"[mydumper]\n", "host=h\n", "port=3307\n", "user=u\n", `password="p\"a ss#"` + "\n", "ssl-mode=VERIFY_IDENTITY\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("defaults file lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(DefaultsFile("x", Endpoint{}, ""), "password") {
		t.Error("empty password written")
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
	if err := CompareDumpRows(got, want); err != nil {
		t.Errorf("equal counts rejected: %v", err)
	}
	// The interrupted lab run: metadata written, far fewer rows than the source.
	err = CompareDumpRows(map[string]int64{"orders": 41682}, map[string]int64{"orders": 500000, "customers": 10})
	if err == nil || !strings.Contains(err.Error(), "41682") || !strings.Contains(err.Error(), "customers: not in dump") {
		t.Errorf("incomplete dump not reported: %v", err)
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
