package runner

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Real lines from a MyDumper 1.0.19 dump of MySQL 8.0 (SP-08 #24, #28).
const viewStub = "CREATE TABLE IF NOT EXISTS `v`(\n`id` int\n) ENGINE=MEMORY ENCRYPTION='N';\n"
const viewDef = "SET character_set_client = utf8mb4;\nSET collation_connection = utf8mb4_0900_ai_ci;\nCREATE VIEW `v` AS select 1;\nSET collation_connection = @PREV_COLLATION_CONNECTION;\n"
const dataRow = "INSERT INTO `t` VALUES(1,\"ENCRYPTION='N'\");\n"

func TestAdjustSchemaForMariaDB(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{
		"db.v-schema.sql.zst":      viewStub,
		"db.v-schema-view.sql.zst": viewDef,
		"db-schema-triggers.sql":   viewDef,
		"db.t.00000.sql.zst":       dataRow, // data: never touched
	}
	for name, text := range files {
		if err := writeDumpFile(filepath.Join(dir, name), []byte(text)); err != nil {
			t.Fatal(err)
		}
	}
	mariadb106 := func(c string) bool { return c == "utf8mb4_unicode_520_nopad_ci" || c == "utf8mb4_unicode_520_ci" }
	fixes, err := AdjustSchemaForMariaDB(dir, mariadb106)
	if err != nil {
		t.Fatal(err)
	}
	read := func(name string) string {
		b, err := readDumpFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	if got := read("db.v-schema.sql.zst"); strings.Contains(got, "ENCRYPTION") || !strings.Contains(got, "ENGINE=MEMORY;") {
		t.Errorf("view stub not fixed: %q", got)
	}
	for _, f := range []string{"db.v-schema-view.sql.zst", "db-schema-triggers.sql"} {
		got := read(f)
		if !strings.Contains(got, "SET collation_connection = utf8mb4_unicode_520_nopad_ci;") || strings.Contains(got, "0900") {
			t.Errorf("%s: collation not replaced: %q", f, got)
		}
		if !strings.Contains(got, "@PREV_COLLATION_CONNECTION") {
			t.Errorf("%s: restoring the previous collation was changed: %q", f, got)
		}
	}
	if got := read("db.t.00000.sql.zst"); got != dataRow {
		t.Errorf("data file changed: %q", got)
	}
	if fixes.Encryption != 1 || fixes.Objects != 2 || fixes.Collations["utf8mb4_0900_ai_ci"] != "utf8mb4_unicode_520_nopad_ci" {
		t.Errorf("fixes = %+v", fixes)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "*tugdb-tmp")); len(left) > 0 {
		t.Errorf("temporary files left: %v", left)
	}

	// A destination that knows the collation (MariaDB 11.4) keeps it.
	dir2 := t.TempDir()
	os.WriteFile(filepath.Join(dir2, "db-schema-post.sql"), []byte(viewDef), 0o600)
	fixes, err = AdjustSchemaForMariaDB(dir2, func(string) bool { return true })
	if err != nil || fixes.Objects != 0 || read2(t, dir2) != viewDef {
		t.Errorf("supported collation changed: %+v %v", fixes, err)
	}

	// No equivalent: refuse before writing anything to the destination.
	dir3 := t.TempDir()
	os.WriteFile(filepath.Join(dir3, "db-schema-post.sql"), []byte(strings.ReplaceAll(viewDef, "0900_ai_ci", "0900_as_cs")), 0o600)
	if _, err := AdjustSchemaForMariaDB(dir3, mariadb106); err == nil || !strings.Contains(err.Error(), "utf8mb4_0900_as_cs") {
		t.Errorf("unmapped collation: %v", err)
	}
}

func read2(t *testing.T, dir string) string {
	b, err := os.ReadFile(filepath.Join(dir, "db-schema-post.sql"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// ENCRYPTION='Y' is never removed: that would store encrypted data in the clear.
func TestEncryptionYesKept(t *testing.T) {
	dir := t.TempDir()
	in := "CREATE TABLE `s` (`id` int) ENGINE=InnoDB ENCRYPTION='Y';\n"
	os.WriteFile(filepath.Join(dir, "db.s-schema.sql"), []byte(in), 0o600)
	if _, err := AdjustSchemaForMariaDB(dir, func(string) bool { return true }); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "db.s-schema.sql")); string(b) != in {
		t.Errorf("ENCRYPTION='Y' changed: %q", b)
	}
}

// F28: table collations converted only where asked, never in data files.
func TestConvertTableCollations(t *testing.T) {
	dir := t.TempDir()
	table := "CREATE TABLE `c` (\n  `name` varchar(20) COLLATE utf8mb4_0900_ai_ci NOT NULL,\n  UNIQUE KEY `name` (`name`)\n) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;\n"
	create := "CREATE DATABASE `db` /*!40100 DEFAULT CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_ai_ci */;\n"
	data := "INSERT INTO `c` VALUES(\"COLLATE utf8mb4_0900_ai_ci\");\n"
	for name, text := range map[string]string{"db.c-schema.sql.zst": table, "db-schema-create.sql.zst": create, "db.c.00000.sql.zst": data} {
		if err := writeDumpFile(filepath.Join(dir, name), []byte(text)); err != nil {
			t.Fatal(err)
		}
	}
	m := map[string]string{"utf8mb4_0900_ai_ci": "utf8mb4_unicode_520_nopad_ci"}
	fixes, err := AdjustSchema(dir, false, func(string) bool { return true }, m)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"db.c-schema.sql.zst", "db-schema-create.sql.zst"} {
		b, _ := readDumpFile(filepath.Join(dir, name))
		if strings.Contains(string(b), "0900") || !strings.Contains(string(b), "utf8mb4_unicode_520_nopad_ci") {
			t.Errorf("%s not converted: %q", name, b)
		}
	}
	if b, _ := readDumpFile(filepath.Join(dir, "db.c.00000.sql.zst")); string(b) != data {
		t.Errorf("data file changed: %q", b)
	}
	if fixes.Tables["utf8mb4_0900_ai_ci"] != 1 || !strings.Contains(fixes.String(), "utf8mb4_0900_ai_ci → utf8mb4_unicode_520_nopad_ci in 1 table definition(s)") {
		t.Errorf("fixes = %+v (%s)", fixes, fixes.String())
	}
}
