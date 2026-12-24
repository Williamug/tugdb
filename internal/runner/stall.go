package runner

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	gomysql "github.com/go-sql-driver/mysql"

	"github.com/williamug/tugdb/internal/database/mysql"
)

// MyDumper and MyLoader wait forever on a connection whose other end is gone
// without a word (a dead link, a firewall that forgot it): their sockets use
// the system's keepalive, two hours by default (lab: a copy sat at the same
// size, "running", until the network came back). The runner's own connections
// notice within minutes. So the runner watches the tools.
const (
	// StallAfter is how long a tool may show no sign of life before it is
	// stopped. Shorter outages are left to TCP, which carries on by itself.
	StallAfter = 3 * time.Minute
	stallPoll  = 15 * time.Second
	stallProbe = 10 * time.Second
)

// serverSign is what a server says about a tool's connections.
type serverSign int

const (
	signQuery   serverSign = iota // a query of ours is running, or it can't be told
	signIdle                      // the server answers, and no query of ours is running
	signNothing                   // the server doesn't answer
)

// stallWatch stops a tool whose connections are dead.
type stallWatch struct {
	after, poll time.Duration
	// size, if set, grows while the tool works; paused, if set, says that the
	// runner itself holds the tool back.
	size   func() int64
	paused func() bool
	probe  func(ctx context.Context) (serverSign, error)
	kill   func()

	mu    sync.Mutex
	sign  serverSign
	cause error
	hit   bool
}

// start watches until stop is called. The tool is stopped only after `after`
// without any sign of life: no growth, and at every look either no answer
// from the server or none of our queries running on it. A slow query, a
// wait for a lock or a pause is a sign of life.
func (w *stallWatch) start(ctx context.Context) (stop func()) {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		alive := time.Now()
		var last int64 = -1
		tick := time.NewTicker(w.poll)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
			if w.paused != nil && w.paused() {
				alive = time.Now()
				continue
			}
			if w.size != nil {
				if n := w.size(); n != last {
					last, alive = n, time.Now()
					continue
				}
			}
			sign, err := w.probe(ctx)
			if ctx.Err() != nil {
				return
			}
			if sign == signQuery {
				alive = time.Now()
				continue
			}
			if time.Since(alive) >= w.after {
				w.mu.Lock()
				w.hit, w.sign, w.cause = true, sign, err
				w.mu.Unlock()
				w.kill()
				return
			}
		}
	}()
	return func() {
		cancel()
		<-done
	}
}

// err explains why the tool was stopped, or is nil if it wasn't.
func (w *stallWatch) err(tool, side string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	switch {
	case !w.hit:
		return nil
	case w.sign == signNothing:
		return fmt.Errorf("the %s database stopped answering, and %s made no progress for %s, so it was stopped (%v). Check the network between this server and the %s", side, tool, w.after, w.cause, side)
	default:
		return fmt.Errorf("%s lost its connections to the %s database: it made no progress for %s and none of its queries was running there, so it was stopped. The network between this server and the %s was probably interrupted", tool, side, w.after, side)
	}
}

// probeServer looks at a server over a new connection. Only our own queries
// count: those of connections from this host, as the server sees it.
func probeServer(ctx context.Context, name string, e Endpoint, password string) (serverSign, error) {
	ctx, cancel := context.WithTimeout(ctx, stallProbe)
	defer cancel()
	c, err := mysql.Open(ctx, endpointConn(name, e), mysql.Secrets{Password: password})
	if err != nil {
		return signOf(err), err
	}
	defer c.Close()
	var n int
	// Any user sees its own connections in the process list.
	err = c.DB.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM information_schema.PROCESSLIST p
		JOIN (SELECT SUBSTRING_INDEX(HOST, ':', 1) AS h FROM information_schema.PROCESSLIST WHERE ID = CONNECTION_ID()) me
		WHERE p.COMMAND <> 'Sleep' AND p.ID <> CONNECTION_ID() AND SUBSTRING_INDEX(p.HOST, ':', 1) = me.h`).Scan(&n)
	switch {
	case err != nil:
		return signOf(err), err
	case n > 0:
		return signQuery, nil
	}
	return signIdle, nil
}

// signOf: an error the server sent (too many connections, say) is an answer,
// but doesn't tell whether our queries run.
func signOf(err error) serverSign {
	var my *gomysql.MySQLError
	if errors.As(err, &my) {
		return signQuery
	}
	return signNothing
}
