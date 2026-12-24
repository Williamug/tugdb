package migrate

import (
	"errors"
	"strings"
	"testing"

	"github.com/williamug/tugdb/internal/connection"
	"github.com/williamug/tugdb/internal/database"
	"github.com/williamug/tugdb/internal/planner"
	"github.com/williamug/tugdb/internal/runner"
)

func conn(name string, ssh *connection.SSH) *connection.Connection {
	return &connection.Connection{Name: name, Host: name + "-db", Port: 3306, Username: "u", Database: "shop", SSH: ssh}
}

func TestPlace(t *testing.T) {
	a := &connection.SSH{Host: "a.example", Port: 22, User: "deploy"}
	b := &connection.SSH{Host: "b.example", Port: 22, User: "deploy"}

	p, err := Place(conn("src", nil), conn("dst", a))
	if err != nil || p.Via != "dst" || p.Source.Host != "src-db" {
		t.Fatalf("destination SSH should win: %+v %v", p, err)
	}
	p, err = Place(conn("src", a), conn("dst", &connection.SSH{Host: "a.example", Port: 22, User: "deploy"}))
	if err != nil || p.Via != "dst" {
		t.Fatalf("same SSH host on both: %+v %v", p, err)
	}
	p, err = Place(conn("src", a), conn("dst", nil))
	if err != nil || p.Via != "src" {
		t.Fatalf("fall back to source SSH: %+v %v", p, err)
	}
	if _, err := Place(conn("src", a), conn("dst", b)); err == nil || !strings.Contains(err.Error(), "different servers") {
		t.Errorf("two SSH hosts: %v", err)
	}
	if _, err := Place(conn("src", nil), conn("dst", nil)); !errors.Is(err, ErrNoRunnerHost) {
		t.Errorf("no SSH: %v", err)
	}
	s := conn("src", nil)
	s.Socket = "/tmp/mysql.sock"
	if _, err := Place(s, conn("dst", a)); err == nil || !strings.Contains(err.Error(), "socket") {
		t.Errorf("socket: %v", err)
	}
}

// A loopback address without SSH is this computer; on the runner's server it
// would lead to another database.
func TestPlaceLoopback(t *testing.T) {
	ssh := &connection.SSH{Host: "a.example", Port: 22, User: "deploy"}
	for _, h := range []string{"127.0.0.1", "localhost", "::1", "127.0.1.1"} {
		local := conn("local", nil)
		local.Host = h
		if _, err := Place(local, conn("dst", ssh)); err == nil || !strings.Contains(err.Error(), "this computer") {
			t.Errorf("source on %s: %v", h, err)
		}
		if _, err := Place(conn("src", ssh), local); err == nil || !strings.Contains(err.Error(), "this computer") {
			t.Errorf("destination on %s: %v", h, err)
		}
		local.SSH = ssh
		if _, err := Place(local, conn("dst", ssh)); err != nil {
			t.Errorf("%s through SSH is the server itself: %v", h, err)
		}
	}
}

func TestLockMode(t *testing.T) {
	inv := func(flavor database.Flavor, privs []string, engines ...string) *database.Inventory {
		i := &database.Inventory{Privileges: privs}
		i.Flavor = flavor
		for _, e := range engines {
			i.Tables = append(i.Tables, database.Table{Engine: e})
		}
		return i
	}
	my, maria := database.FlavorMySQL, database.FlavorMariaDB
	cases := []struct {
		inv            *database.Inventory
		mode           string
		skipDDL, noTrx bool
	}{
		// The lab's cPanel user: no RELOAD, a MyISAM table.
		{inv(maria, []string{"SELECT"}, "InnoDB", "MyISAM"), runner.LockNone, false, false},
		{inv(maria, []string{"SELECT"}, "InnoDB", "innodb"), runner.LockSafeNoLock, false, false},
		// SP-08 #22: MariaDB with RELOAD (even root) and MyISAM needs --no-trx-tables.
		{inv(maria, []string{"ALL PRIVILEGES"}, "MyISAM"), runner.LockAuto, false, true},
		{inv(maria, []string{"SELECT", "RELOAD"}, "InnoDB"), runner.LockAuto, false, false},
		// The lab's MySQL user: RELOAD, no BACKUP_ADMIN, a MyISAM table.
		{inv(my, []string{"SELECT", "RELOAD"}, "InnoDB", "MyISAM"), runner.LockAuto, true, true},
		{inv(my, []string{"SELECT", "RELOAD"}, "InnoDB"), runner.LockAuto, true, false},
		{inv(my, []string{"SELECT", "RELOAD", "BACKUP_ADMIN"}, "InnoDB", "MyISAM"), runner.LockAuto, false, true},
		{inv(my, []string{"ALL PRIVILEGES"}, "InnoDB"), runner.LockAuto, false, false},
		// Without a lock MyDumper takes no DDL lock either.
		{inv(my, []string{"SELECT"}, "InnoDB"), runner.LockSafeNoLock, false, false},
		{inv(my, []string{"SELECT"}, "MyISAM"), runner.LockNone, false, false},
	}
	for i, c := range cases {
		got := LockMode(c.inv)
		if got.Mode != c.mode || got.SkipDDLLocks != c.skipDDL || got.NonTransactional != c.noTrx {
			t.Errorf("case %d: got %+v, want %s skipDDL=%v noTrx=%v", i, got, c.mode, c.skipDDL, c.noTrx)
		}
		if got.Explanation == "" {
			t.Errorf("case %d: no explanation", i)
		}
	}
}

func TestGate(t *testing.T) {
	a := func(codes ...string) *planner.Assessment {
		x := &planner.Assessment{Feasible: true}
		for _, c := range codes {
			x.Findings = append(x.Findings, planner.Finding{Code: c})
		}
		return x
	}
	if d, err := Gate(a(), Options{}); err != nil || d != runner.DefinersKeep {
		t.Errorf("clean plan: %q %v", d, err)
	}
	if _, err := Gate(a("destination.not_empty"), Options{}); err == nil || !strings.Contains(err.Error(), "--overwrite") {
		t.Errorf("non-empty destination needs --overwrite: %v", err)
	}
	if _, err := Gate(a("objects.definer_missing"), Options{}); err == nil || !strings.Contains(err.Error(), "--definers") {
		t.Errorf("missing definers need a choice: %v", err)
	}
	if _, err := Gate(a("objects.definer_unknown"), Options{}); err == nil {
		t.Error("unknown owners need a choice")
	}
	if d, err := Gate(a("objects.definer_unknown"), Options{Definers: "keep"}); err != nil || d != runner.DefinersKeep {
		t.Errorf("keep after checking the accounts: %q %v", d, err)
	}
	for _, choice := range []string{"", "keep"} {
		if _, err := Gate(a("objects.definer_denied"), Options{Definers: choice}); err == nil || !strings.Contains(err.Error(), "reown") {
			t.Errorf("--definers %q can't work without the privilege: %v", choice, err)
		}
	}
	if d, err := Gate(a("objects.definer_missing", "destination.not_empty"), Options{Definers: "reown", Overwrite: true}); err != nil || d != runner.DefinersReown {
		t.Errorf("explicit choices: %q %v", d, err)
	}
	if _, err := Gate(a("settings.sql_mode_removed"), Options{Overwrite: true, Definers: "reown"}); err != nil {
		t.Errorf("removed sql_modes are stripped now, not refused: %v", err)
	}
	if _, err := Gate(a(), Options{Definers: "steal"}); err == nil {
		t.Error("bad --definers value accepted")
	}
}
