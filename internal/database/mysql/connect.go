// Package mysql is the adapter for MySQL and MariaDB. One adapter serves both:
// they share a wire protocol and information_schema, and the differences that
// matter (versions, collations, GTIDs) are recorded as Inventory.Flavor and
// handled by the planner.
package mysql

import (
	"context"
	"database/sql"
	"fmt"
	"net"
	"strconv"
	"sync/atomic"

	gomysql "github.com/go-sql-driver/mysql"
	"golang.org/x/crypto/ssh"

	"github.com/williamug/tugdb/internal/connection"
)

// Secrets carries the credentials for one connection. Never logged.
type Secrets struct {
	Password      string
	SSHPassphrase string
}

// Conn is an open session to a MySQL/MariaDB server.
type Conn struct {
	DB       *sql.DB
	Database string
	ssh      *ssh.Client
}

// Close closes the pool and any SSH tunnel.
func (c *Conn) Close() error {
	err := c.DB.Close()
	if c.ssh != nil {
		c.ssh.Close()
	}
	return err
}

var tunnelSeq atomic.Int64

// Open connects to the server described by conn. It connects without selecting
// the schema, so a destination whose database does not exist yet can still be inspected.
func Open(ctx context.Context, conn *connection.Connection, sec Secrets) (*Conn, error) {
	cfg := gomysql.NewConfig()
	cfg.User = conn.Username
	cfg.Passwd = sec.Password
	cfg.Timeout = conn.Timeout
	cfg.ReadTimeout = 0
	cfg.ParseTime = true
	// Charset must go through Apply: entries in cfg.Params are sent as server
	// variables, and "charset" is not one (Error 1193).
	if err := cfg.Apply(gomysql.Charset("utf8mb4", "")); err != nil {
		return nil, err
	}

	switch conn.TLS {
	case connection.TLSDisabled:
		cfg.TLSConfig = "false"
	case connection.TLSRequired:
		cfg.TLSConfig = "true"
	case connection.TLSSkipVerify:
		cfg.TLSConfig = "skip-verify"
	default:
		cfg.TLSConfig = "preferred"
	}

	out := &Conn{Database: conn.Database}

	switch {
	case conn.Socket != "":
		cfg.Net, cfg.Addr = "unix", conn.Socket
	case conn.SSH != nil:
		client, err := connection.DialSSH(ctx, conn.SSH, sec.SSHPassphrase)
		if err != nil {
			return nil, err
		}
		out.ssh = client
		// Each tunnel gets its own driver network name so concurrent connections don't share a dialer.
		netName := "ssh-tunnel-" + strconv.FormatInt(tunnelSeq.Add(1), 10)
		gomysql.RegisterDialContext(netName, func(ctx context.Context, addr string) (net.Conn, error) {
			return client.DialContext(ctx, "tcp", addr)
		})
		cfg.Net = netName
		cfg.Addr = net.JoinHostPort(conn.Host, strconv.Itoa(conn.Port))
	default:
		cfg.Net = "tcp"
		cfg.Addr = net.JoinHostPort(conn.Host, strconv.Itoa(conn.Port))
	}

	connector, err := gomysql.NewConnector(cfg)
	if err != nil {
		out.closeSSH()
		return nil, fmt.Errorf("build connector: %w", err)
	}
	db := sql.OpenDB(connector)
	db.SetMaxOpenConns(2)

	pingCtx, cancel := context.WithTimeout(ctx, conn.Timeout)
	defer cancel()
	if err := db.PingContext(pingCtx); err != nil {
		db.Close()
		out.closeSSH()
		return nil, fmt.Errorf("connect to %s: %w", cfg.Addr, err)
	}
	out.DB = db
	return out, nil
}

func (c *Conn) closeSSH() {
	if c.ssh != nil {
		c.ssh.Close()
	}
}
