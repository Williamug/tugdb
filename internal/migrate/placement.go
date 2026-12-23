// Package migrate is the controller side of a migration: it decides where the
// runner goes, deploys it, starts it and reads its progress (ADR 0003).
package migrate

import (
	"errors"
	"fmt"
	"net"
	"strings"

	"github.com/williamug/tugdb/internal/connection"
	"github.com/williamug/tugdb/internal/runner"
)

// Placement says which server runs the migration and how it reaches both databases.
type Placement struct {
	// Via is the connection whose SSH settings (and stored passphrase) reach the runner host.
	Via         string
	SSH         *connection.SSH
	Source      runner.Endpoint
	Destination runner.Endpoint
	Reason      string
}

// ErrNoRunnerHost means neither connection goes through a server TugDB can run on.
var ErrNoRunnerHost = errors.New("neither connection uses SSH, so there is no server to run the migration on")

// Place chooses the runner host: the destination's SSH host first, then the
// source's (ADR 0003). Databases are addressed as the runner host sees them.
func Place(src, dst *connection.Connection) (*Placement, error) {
	for _, c := range []*connection.Connection{src, dst} {
		if c.Socket != "" {
			return nil, fmt.Errorf("connection %q uses a local socket, which the runner server cannot reach; register it with --host (and --ssh-host if needed)", c.Name)
		}
	}
	// Without SSH, a loopback address means this computer. The runner works on
	// another one, where it would lead to that server's own database.
	for _, p := range [][2]*connection.Connection{{src, dst}, {dst, src}} {
		if c, other := p[0], p[1]; c.SSH == nil && other.SSH != nil && isLoopback(c.Host) {
			return nil, fmt.Errorf("connection %q is a database on this computer (%s), but the migration runs on %s, where that address means the server itself. Register it with an address that server can reach, or with --ssh-host if the database is on it",
				c.Name, c.Host, other.SSH.Host)
		}
	}
	switch {
	case dst.SSH != nil:
		if src.SSH != nil && !sameHost(src.SSH, dst.SSH) {
			return nil, fmt.Errorf("source and destination tunnel through different servers (%s, %s); running from one and tunnelling to the other is not supported yet. Make the source reachable from %s directly",
				src.SSH.Host, dst.SSH.Host, dst.SSH.Host)
		}
		reason := "the destination server (default): the data does not pass through this computer"
		if src.SSH == nil {
			reason += fmt.Sprintf("; it must be able to reach the source at %s:%d", src.Host, src.Port)
		}
		return &Placement{Via: dst.Name, SSH: dst.SSH, Source: endpoint(src), Destination: endpoint(dst), Reason: reason}, nil
	case src.SSH != nil:
		return &Placement{Via: src.Name, SSH: src.SSH, Source: endpoint(src), Destination: endpoint(dst),
			Reason: fmt.Sprintf("the source server (the destination has no SSH); it must be able to reach the destination at %s:%d", dst.Host, dst.Port)}, nil
	default:
		return nil, fmt.Errorf("%w. Re-add the destination with --ssh-host so TugDB can run there (the data then never passes through this computer)", ErrNoRunnerHost)
	}
}

func isLoopback(host string) bool {
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return strings.EqualFold(host, "localhost") || (ip != nil && ip.IsLoopback())
}

func sameHost(a, b *connection.SSH) bool {
	return a.Host == b.Host && a.Port == b.Port && a.User == b.User
}

// endpoint is the connection as seen from the runner host. For an SSH tunnel
// the host is already resolved on the SSH server, so it is used as-is.
func endpoint(c *connection.Connection) runner.Endpoint {
	return runner.Endpoint{Host: c.Host, Port: c.Port, User: c.Username, Database: c.Database, TLS: string(c.TLS)}
}
