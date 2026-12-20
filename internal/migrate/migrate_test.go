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

func TestLockMode(t *testing.T) {
	inv := func(privs []string, engines ...string) *database.Inventory {
		i := &database.Inventory{Privileges: privs}
		for _, e := range engines {
			i.Tables = append(i.Tables, database.Table{Engine: e})
		}
		return i
	}
	cases := []struct {
		inv  *database.Inventory
		want string
	}{
		{inv([]string{"SELECT", "RELOAD"}, "MyISAM"), runner.LockAuto},
		{inv([]string{"ALL PRIVILEGES"}, "MyISAM"), runner.LockAuto},
		{inv([]string{"SELECT"}, "InnoDB", "innodb"), runner.LockSafeNoLock},
		{inv([]string{"SELECT"}, "InnoDB", "MyISAM"), runner.LockNone},
	}
	for i, c := range cases {
		if got, _ := LockMode(c.inv); got != c.want {
			t.Errorf("case %d: got %s, want %s", i, got, c.want)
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
