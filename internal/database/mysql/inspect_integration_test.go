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
	"strconv"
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
