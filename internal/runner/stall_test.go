package runner

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	gomysql "github.com/go-sql-driver/mysql"
)

func TestStallWatch(t *testing.T) {
	gone := errors.New("i/o timeout")
	for _, c := range []struct {
		name   string
		grows  bool
		paused bool
		sign   serverSign
		cause  error
		want   string // part of the message, or "" if the tool must live
	}{
		{name: "server gone", sign: signNothing, cause: gone, want: "stopped answering"},
		{name: "connections gone", sign: signIdle, want: "lost its connections"},
		{name: "slow query or lock wait", sign: signQuery},
		{name: "server gone but data still arriving", grows: true, sign: signNothing, cause: gone},
		{name: "paused by the throttle", paused: true, sign: signIdle},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			var size, kills atomic.Int64
			w := &stallWatch{
				after: 60 * time.Millisecond, poll: 5 * time.Millisecond,
				size: func() int64 {
					if c.grows {
						return size.Add(1)
					}
					return 7
				},
				paused: func() bool { return c.paused },
				probe:  func(context.Context) (serverSign, error) { return c.sign, c.cause },
				kill:   func() { kills.Add(1) },
			}
			stop := w.start(context.Background())
			time.Sleep(300 * time.Millisecond)
			stop()
			err := w.err("mydumper", "source")
			if c.want == "" {
				if err != nil || kills.Load() != 0 {
					t.Fatalf("stopped: %v", err)
				}
				return
			}
			if kills.Load() != 1 || err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("%d kills, %v", kills.Load(), err)
			}
		})
	}
}

// An outage shorter than the limit must not stop the tool.
func TestStallWatchShortOutage(t *testing.T) {
	begin := time.Now()
	w := &stallWatch{
		after: 400 * time.Millisecond, poll: 5 * time.Millisecond,
		probe: func(context.Context) (serverSign, error) {
			// Away for 100 ms of every 200.
			if time.Since(begin)/(100*time.Millisecond)%2 == 0 {
				return signNothing, errors.New("away")
			}
			return signQuery, nil
		},
		kill: func() { t.Error("stopped during a short outage") },
	}
	stop := w.start(context.Background())
	time.Sleep(900 * time.Millisecond)
	stop()
}

func TestSignOf(t *testing.T) {
	if signOf(fmt.Errorf("connect: %w", &gomysql.MySQLError{Number: 1040})) != signQuery {
		t.Error("\"too many connections\" is an answer")
	}
	if signOf(context.DeadlineExceeded) != signNothing {
		t.Error("a timeout is no answer")
	}
}
