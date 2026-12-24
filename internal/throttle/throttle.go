// Package throttle pauses a migration's work while the source server is busy
// (F16), so that copying a production database doesn't slow the site down.
//
// Load is the number of queries running on the server (Threads_running)
// minus the migration's own: a dump or a checksum query is running too, and
// counting it would keep the migration paused by itself.
package throttle

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"sync"
	"time"
)

// DefaultLimit is the limit when the source isn't already busier: the same
// starting point as pt-online-schema-change's --max-load.
const DefaultLimit = 25

// Limit is the default limit for a source currently running `now` queries:
// DefaultLimit, or 20% above `now` if that is higher, so that an already busy
// server doesn't pause the migration from the first second.
func Limit(now int) int {
	return max(DefaultLimit, (now*12+9)/10)
}

// ParseLimit reads a --max-load value: a number of running queries, "off",
// or "" for the default.
func ParseLimit(s string, now int) (int, error) {
	switch s {
	case "":
		return Limit(now), nil
	case "off", "0":
		return 0, nil
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 {
		return 0, fmt.Errorf("--max-load must be a number of running queries (e.g. 25) or off, not %q", s)
	}
	return n, nil
}

// Loader measures a server's load.
type Loader interface {
	Load(ctx context.Context) (int, error)
}

// Monitor measures the load of a MySQL or MariaDB server.
type Monitor struct {
	db   *sql.DB
	self string // host the migration's connections come from, as the server sees it
}

// NewMonitor learns which host this process connects from: every connection
// the migration opens (MyDumper's, verification's) comes from it.
func NewMonitor(ctx context.Context, db *sql.DB) (*Monitor, error) {
	m := &Monitor{db: db}
	err := db.QueryRowContext(ctx,
		"SELECT SUBSTRING_INDEX(HOST, ':', 1) FROM information_schema.PROCESSLIST WHERE ID = CONNECTION_ID()").Scan(&m.self)
	if err != nil {
		return nil, fmt.Errorf("find this connection's host: %w", err)
	}
	return m, nil
}

// Load is Threads_running minus the running connections from this host. A
// user without the PROCESS privilege (shared hosting) sees only its own
// connections in the process list, which are the ones to subtract.
func (m *Monitor) Load(ctx context.Context) (int, error) {
	c, err := m.db.Conn(ctx)
	if err != nil {
		return 0, err
	}
	defer c.Close()
	var name string
	var running, ours int
	if err := c.QueryRowContext(ctx, "SHOW GLOBAL STATUS LIKE 'Threads_running'").Scan(&name, &running); err != nil {
		return 0, err
	}
	if err := c.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM information_schema.PROCESSLIST
		WHERE COMMAND <> 'Sleep' AND SUBSTRING_INDEX(HOST, ':', 1) = ?`, m.self).Scan(&ours); err != nil {
		return 0, err
	}
	return max(running-ours, 0), nil
}

// Throttle watches the load and pauses work while it is above Limit.
type Throttle struct {
	Loader Loader
	Limit  int
	// Poll is how often the load is measured (default 1s); Calm is how many
	// measurements in a row must be at or below the limit before work
	// resumes (default 3), so that one quiet second doesn't restart it.
	Poll time.Duration
	Calm int
	// Timeout limits one measurement (default 10s). Without it, a dead
	// connection would hold the measurement, and with it a pause, for as long
	// as the system waits for the other end.
	Timeout time.Duration
	// OnPause and OnResume are called when work should stop and start again
	// (e.g. to freeze and continue a process); OnChange reports the pause
	// for display: paused with the load, or resumed.
	OnPause, OnResume func()
	OnChange          func(paused bool, load int)
	// MayPause, if set, is asked before each pause; while it says no, work
	// goes on however busy the source is. Pausing work that holds locks
	// would make the load worse: the queries it blocks count as load, so the
	// pause would never end.
	MayPause func() bool
	// MaxPause, if set, ends a pause after this long even if the source is
	// still busy, and lets work run for at least MinWork before the next.
	MaxPause, MinWork time.Duration

	mu      sync.Mutex
	paused  bool
	resumed chan struct{}
	since   time.Time
	pauses  int
	total   time.Duration
	peak    int
	lastErr error
}

// Start measures the load until the returned stop is called. Stop resumes
// work if it is paused. With Limit 0 the throttle does nothing. A throttle
// can be started again after stopping; Summary adds up all its pauses.
func (t *Throttle) Start(ctx context.Context) (stop func()) {
	if t == nil || t.Limit <= 0 || t.Loader == nil {
		return func() {}
	}
	if t.Poll == 0 {
		t.Poll = time.Second
	}
	if t.Calm == 0 {
		t.Calm = 3
	}
	if t.Timeout == 0 {
		t.Timeout = 10 * time.Second
	}
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		calm := 0
		var workUntil time.Time
		tick := time.NewTicker(t.Poll)
		defer tick.Stop()
		for {
			mctx, release := context.WithTimeout(ctx, t.Timeout)
			load, err := t.Loader.Load(mctx)
			release()
			t.mu.Lock()
			if err != nil {
				// Never pause on a failed measurement.
				t.lastErr, load = err, 0
			} else {
				t.peak = max(t.peak, load)
			}
			paused := t.paused
			t.mu.Unlock()
			switch {
			case !paused && load > t.Limit:
				if time.Now().Before(workUntil) || (t.MayPause != nil && !t.MayPause()) {
					break
				}
				t.pause(load)
				calm = 0
			case paused && t.MaxPause > 0 && time.Since(t.since) >= t.MaxPause:
				t.resume(load)
				workUntil = time.Now().Add(t.MinWork)
			case paused && load <= t.Limit:
				if calm++; calm >= t.Calm {
					t.resume(load)
				}
			case paused:
				calm = 0
			}
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
		}
	}()
	var once sync.Once
	return func() {
		once.Do(func() {
			cancel()
			<-done
			t.mu.Lock()
			paused := t.paused
			t.mu.Unlock()
			if paused {
				t.resume(-1)
			}
		})
	}
}

func (t *Throttle) pause(load int) {
	t.mu.Lock()
	t.paused, t.since, t.resumed = true, time.Now(), make(chan struct{})
	t.pauses++
	t.mu.Unlock()
	if t.OnPause != nil {
		t.OnPause()
	}
	if t.OnChange != nil {
		t.OnChange(true, load)
	}
}

func (t *Throttle) resume(load int) {
	if t.OnResume != nil {
		t.OnResume()
	}
	t.mu.Lock()
	t.paused = false
	t.total += time.Since(t.since)
	close(t.resumed)
	t.mu.Unlock()
	if t.OnChange != nil {
		t.OnChange(false, load)
	}
}

// Paused reports whether work is held back right now.
func (t *Throttle) Paused() bool {
	if t == nil {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.paused
}

// Wait returns once work may go on: at once unless paused.
func (t *Throttle) Wait(ctx context.Context) error {
	if t == nil {
		return nil
	}
	t.mu.Lock()
	paused, ch := t.paused, t.resumed
	t.mu.Unlock()
	if !paused {
		return nil
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-ch:
		return nil
	}
}

// Summary describes the pauses for a stage's result, or "" if there were
// none.
func (t *Throttle) Summary() string {
	if t == nil {
		return ""
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.pauses == 0 {
		return ""
	}
	return fmt.Sprintf("paused %d× for %s while the source was busy (up to %d queries running; limit %d)",
		t.pauses, t.total.Round(time.Second), t.peak, t.Limit)
}

// Err is the last failed load measurement, if any: the throttle then lets
// work go on.
func (t *Throttle) Err() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.lastErr
}
