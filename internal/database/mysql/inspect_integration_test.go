//go:build integration

// Run against the servers from docker-compose.yml:
//
//	make dev-db && make test-integration
package mysql

import (
	"context"
	"errors"
	"net"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/williamug/tugdb/internal/connection"
	"github.com/williamug/tugdb/internal/database"
)

func TestInspect(t *testing.T) {
	servers := []struct {
		name   string
		port   string
		flavor database.Flavor
	}{
		{"mysql", envOr("TUGDB_IT_MYSQL_PORT", "33306"), database.FlavorMySQL},
		{"mariadb", envOr("TUGDB_IT_MARIADB_PORT", "33307"), database.FlavorMariaDB},
	}
	for _, s := range servers {
		t.Run(s.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			port, _ := strconv.Atoi(s.port)
			c := &connection.Connection{Name: s.name, Host: "127.0.0.1", Port: port, Database: "it_shop", Username: "root", TLS: connection.TLSDisabled}
			if err := c.Validate(); err != nil {
				t.Fatal(err)
			}
			conn, err := Open(ctx, c, Secrets{Password: envOr("TUGDB_IT_PASSWORD", "secret")})
			var netErr net.Error
			if errors.As(err, &netErr) {
				t.Skipf("server not reachable (start it with make dev-db): %v", err)
			}
			if err != nil {
				t.Fatal(err) // Reachable but failing is a real bug, never a skip.
			}
			defer conn.Close()

			for _, q := range []string{
				"DROP DATABASE IF EXISTS it_shop",
				"CREATE DATABASE it_shop CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci",
				"CREATE TABLE it_shop.users (id INT PRIMARY KEY, email VARCHAR(100) NOT NULL) ENGINE=InnoDB",
				"CREATE TABLE it_shop.orders (id INT PRIMARY KEY, user_id INT, FOREIGN KEY (user_id) REFERENCES it_shop.users(id)) ENGINE=InnoDB",
				"CREATE TABLE it_shop.logs (msg TEXT) ENGINE=MyISAM",
				"CREATE TABLE it_shop.tokens (token CHAR(32) NOT NULL, UNIQUE KEY (token)) ENGINE=InnoDB",
				"CREATE VIEW it_shop.v_users AS SELECT id FROM it_shop.users",
			} {
				if _, err := conn.DB.ExecContext(ctx, q); err != nil {
					t.Fatalf("%s: %v", q, err)
				}
			}
			// F31: a function declared with none of DETERMINISTIC, NO SQL or
			// READS SQL DATA. A server writing a binary log refuses it unless
			// function creators are trusted, so trust them while creating it.
			var trusted string
			if err := conn.DB.QueryRowContext(ctx, "SELECT @@GLOBAL.log_bin_trust_function_creators").Scan(&trusted); err != nil {
				t.Fatal(err)
			}
			for _, q := range []string{
				"SET GLOBAL log_bin_trust_function_creators = 1",
				"CREATE FUNCTION it_shop.f_unsafe() RETURNS INT RETURN 1",
				"CREATE FUNCTION it_shop.f_safe() RETURNS INT DETERMINISTIC RETURN 2",
				"SET GLOBAL log_bin_trust_function_creators = " + trusted,
			} {
				if _, err := conn.DB.ExecContext(ctx, q); err != nil {
					t.Fatalf("%s: %v", q, err)
				}
			}

			inv, err := conn.Inspect(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if inv.Flavor != s.flavor {
				t.Errorf("flavor = %s", inv.Flavor)
			}
			if !inv.DatabaseExists || len(inv.Tables) != 4 || inv.Views != 1 || inv.ForeignKeys != 1 {
				t.Errorf("inventory = exists %v, tables %d, views %d, fks %d", inv.DatabaseExists, len(inv.Tables), inv.Views, inv.ForeignKeys)
			}
			keys := map[string][2]bool{}
			for _, tb := range inv.Tables {
				keys[tb.Name] = [2]bool{tb.HasPrimaryKey, tb.HasUniqueKey}
			}
			if keys["users"] != [2]bool{true, false} || keys["tokens"] != [2]bool{false, true} || keys["logs"] != [2]bool{false, false} {
				t.Errorf("key detection = %v", keys)
			}
			if !inv.HasPrivilege("SELECT") {
				t.Error("root should have SELECT")
			}
			if !inv.HasPrivilege("SUPER") {
				t.Errorf("root should have SUPER; privileges %v", inv.Privileges)
			}
			if inv.Functions != 2 || strings.Join(inv.UnsafeFunctions, ",") != "f_unsafe" {
				t.Errorf("functions = %d, unsafe = %v, want 2 and [f_unsafe]", inv.Functions, inv.UnsafeFunctions)
			}
			if want := trusted == "1"; inv.Binlog.TrustFunctionCreators != want {
				t.Errorf("trust function creators = %v, server says %s", inv.Binlog.TrustFunctionCreators, trusted)
			}

			// Every collation in use must be among those the server supports
			// (MariaDB lists its uca1400 ones without the character set).
			if _, err := conn.DB.ExecContext(ctx, "CREATE TABLE it_shop.default_collation (c VARCHAR(5) CHARACTER SET utf8mb4)"); err != nil {
				t.Fatal(err)
			}
			if inv, err = conn.Inspect(ctx); err != nil {
				t.Fatal(err)
			}
			for _, used := range inv.CollationsUsed {
				if !slices.Contains(inv.CollationsSupported, used) {
					t.Errorf("%s is used but not listed as supported", used)
				}
			}
			if inv.CurrentUser == "" {
				t.Error("current user unknown")
			}

			// A second connection to the same database is recognised; another
			// database on the same server is a different one.
			twin, err := Open(ctx, c, Secrets{Password: envOr("TUGDB_IT_PASSWORD", "secret")})
			if err != nil {
				t.Fatal(err)
			}
			defer twin.Close()
			if same, err := SameDatabase(ctx, conn, twin); err != nil || !same {
				t.Errorf("same database not recognised: %v, %v", same, err)
			}
			if same, err := sameIdentity(ctx, conn, twin); err != nil || !same {
				t.Errorf("same server not recognised by identity: %v, %v", same, err)
			}
			twin.Database = "it_other"
			if same, err := SameDatabase(ctx, conn, twin); err != nil || same {
				t.Errorf("another database taken for the same: %v, %v", same, err)
			}

			// A destination database that does not exist yet must still be inspectable.
			c.Database = "it_does_not_exist"
			conn2, err := Open(ctx, c, Secrets{Password: envOr("TUGDB_IT_PASSWORD", "secret")})
			if err != nil {
				t.Fatal(err)
			}
			defer conn2.Close()
			inv2, err := conn2.Inspect(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if inv2.DatabaseExists || len(inv2.CollationsSupported) == 0 {
				t.Errorf("missing db inventory = %+v", inv2)
			}
		})
	}
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

// TestLargestRow checks the measurement is never below the statement size,
// for the bytes that need escaping (NUL, quotes, backslash, newlines, Ctrl-Z).
func TestLargestRow(t *testing.T) {
	for _, s := range []struct{ name, port string }{
		{"mysql", envOr("TUGDB_IT_MYSQL_PORT", "33306")},
		{"mariadb", envOr("TUGDB_IT_MARIADB_PORT", "33307")},
	} {
		t.Run(s.name, func(t *testing.T) { testLargestRow(t, s.port) })
	}
}

func testLargestRow(t *testing.T, portStr string) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	port, _ := strconv.Atoi(portStr)
	c := &connection.Connection{Name: "it", Host: "127.0.0.1", Port: port, Database: "it_rows", Username: "root", TLS: connection.TLSDisabled, Timeout: 10 * time.Second}
	conn, err := Open(ctx, c, Secrets{Password: envOr("TUGDB_IT_PASSWORD", "secret")})
	var netErr net.Error
	if errors.As(err, &netErr) {
		t.Skipf("server not reachable: %v", err)
	}
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	defer conn.DB.ExecContext(context.Background(), "DROP DATABASE IF EXISTS it_rows")

	// 13 000 bytes, 7 000 needing escapes; \xff\xfe is not valid text, which
	// MySQL 8 refuses to convert (the Error 3854 bug).
	nasty := strings.Repeat("\x00'\"\\\n\r\x1aabc\xff\xfe", 1000)
	for _, q := range []string{
		"DROP DATABASE IF EXISTS it_rows",
		"CREATE DATABASE it_rows",
		"CREATE TABLE it_rows.files (id INT PRIMARY KEY, data LONGBLOB, note MEDIUMTEXT)",
		"CREATE TABLE it_rows.empty (id INT PRIMARY KEY, data LONGBLOB)",
	} {
		if _, err := conn.DB.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if _, err := conn.DB.ExecContext(ctx, "INSERT INTO it_rows.files VALUES (1, ?, NULL), (2, 'small', 'x')", []byte(nasty)); err != nil {
		t.Fatal(err)
	}
	r, err := conn.LargestRow(ctx, map[string][]string{"files": {"data", "note"}, "empty": {"data"}})
	if err != nil {
		t.Fatal(err)
	}
	// mysql_real_escape_string: every one of the 7 special bytes doubles.
	escaped := int64(len(nasty) + 7000 + 2)
	if r.Table != "files" || r.StatementBytes < escaped || r.StatementBytes > escaped+statementSlack+64 {
		t.Errorf("LargestRow = %+v, want table files and about %d + slack", r, escaped)
	}
}
