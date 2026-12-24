package throttle

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// script returns the loads in order, then repeats the last one.
type script struct {
	mu    sync.Mutex
	loads []int
	err   error
}

func (s *script) Load(context.Context) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return 0, s.err
	}
	l := s.loads[0]
	if len(s.loads) > 1 {
		s.loads = s.loads[1:]
	}
	return l, nil
}

func TestLimit(t *testing.T) {
	for now, want := range map[int]int{0: 25, 3: 25, 20: 25, 21: 26, 30: 36, 100: 120} {
		if got := Limit(now); got != want {
			t.Errorf("Limit(%d) = %d, want %d", now, got, want)
		}
	}
	for in, want := range map[string]int{"": 25, "off": 0, "0": 0, "40": 40} {
		if got, err := ParseLimit(in, 3); err != nil || got != want {
			t.Errorf("ParseLimit(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
	for _, bad := range []string{"-1", "lots", "Threads_running=25"} {
		if _, err := ParseLimit(bad, 0); err == nil {
			t.Errorf("ParseLimit(%q) accepted", bad)
		}
	}
}

func TestPausesAndResumes(t *testing.T) {
	// quiet, busy for 3 polls, one quiet poll (too short), busy, then quiet.
	s := &script{loads: []int{2, 30, 31, 40, 5, 33, 4, 4, 4, 4}}
	var mu sync.Mutex
	var events []string
	th := &Throttle{Loader: s, Limit: 25, Poll: 5 * time.Millisecond, Calm: 3,
		OnPause:  func() { mu.Lock(); events = append(events, "stop"); mu.Unlock() },
		OnResume: func() { mu.Lock(); events = append(events, "cont"); mu.Unlock() },
	}
	stop := th.Start(context.Background())
	time.Sleep(15 * time.Millisecond) // inside the busy period
	waited := make(chan struct{})
	go func() { th.Wait(context.Background()); close(waited) }()
	select {
	case <-waited:
		t.Fatal("Wait returned while the source was busy")
	case <-time.After(10 * time.Millisecond):
	}
	select {
	case <-waited:
	case <-time.After(time.Second):
		t.Fatal("Wait did not return after the source calmed down")
	}
	stop()
	mu.Lock()
	defer mu.Unlock()
	if strings.Join(events, ",") != "stop,cont" {
		t.Errorf("one pause expected (a single quiet poll must not resume), got %v", events)
	}
	if s := th.Summary(); !strings.Contains(s, "paused 1×") || !strings.Contains(s, "up to 40 queries") || !strings.Contains(s, "limit 25") {
		t.Errorf("summary: %q", s)
	}
}

func TestStopResumesAPausedProcess(t *testing.T) {
	var resumed bool
	th := &Throttle{Loader: &script{loads: []int{99}}, Limit: 25, Poll: time.Millisecond,
		OnPause: func() {}, OnResume: func() { resumed = true }}
	stop := th.Start(context.Background())
	time.Sleep(10 * time.Millisecond)
	stop()
	stop() // twice is harmless
	if !resumed {
		t.Error("stopping while paused must resume, or a frozen tool stays frozen")
	}
}

func TestNeverPausesOnErrorsOrWhenOff(t *testing.T) {
	th := &Throttle{Loader: &script{err: errors.New("denied")}, Limit: 25, Poll: time.Millisecond,
		OnPause: func() { t.Error("paused on a failed measurement") }}
	stop := th.Start(context.Background())
	time.Sleep(10 * time.Millisecond)
	stop()
	if th.Err() == nil || th.Summary() != "" {
		t.Errorf("err %v, summary %q", th.Err(), th.Summary())
	}
	off := &Throttle{Loader: &script{loads: []int{99}}, Limit: 0, OnPause: func() { t.Error("paused while off") }}
	off.Start(context.Background())()
	var none *Throttle
	if none.Wait(context.Background()) != nil || none.Summary() != "" {
		t.Error("a nil throttle must not block")
	}
}

// Work that may not be paused (it holds locks) goes on however busy the
// source is, and is paused once it may be.
func TestMayPause(t *testing.T) {
	var may atomic.Bool
	paused := make(chan struct{}, 1)
	th := &Throttle{Loader: &script{loads: []int{90}}, Limit: 25, Poll: 2 * time.Millisecond,
		MayPause: may.Load, OnPause: func() { paused <- struct{}{} }}
	stop := th.Start(context.Background())
	defer stop()
	select {
	case <-paused:
		t.Fatal("paused although it may not")
	case <-time.After(30 * time.Millisecond):
	}
	may.Store(true)
	select {
	case <-paused:
	case <-time.After(time.Second):
		t.Fatal("not paused once it may be")
	}
}

// A pause ends after MaxPause on a source that stays busy, and work then
// runs for MinWork before the next one.
func TestMaxPause(t *testing.T) {
	type event struct {
		paused bool
		at     time.Time
	}
	events := make(chan event, 100)
	th := &Throttle{Loader: &script{loads: []int{90}}, Limit: 25, Poll: 2 * time.Millisecond,
		MaxPause: 30 * time.Millisecond, MinWork: 40 * time.Millisecond,
		OnChange: func(p bool, _ int) { events <- event{p, time.Now()} }}
	stop := th.Start(context.Background())
	defer stop()
	var got [3]event
	for i := range got {
		select {
		case got[i] = <-events:
		case <-time.After(2 * time.Second):
			t.Fatalf("only %d of 3 changes", i)
		}
	}
	if !got[0].paused || got[1].paused || !got[2].paused {
		t.Fatalf("want pause, resume, pause; got %v", got)
	}
	// The events are stamped a little after the decisions, hence the margin.
	if d := got[2].at.Sub(got[1].at); d < 30*time.Millisecond {
		t.Errorf("paused again after %s, want at least MinWork", d)
	}
}

// hangingLoader reports a busy server once, then never answers.
type hangingLoader struct{ asked atomic.Int64 }

func (h *hangingLoader) Load(ctx context.Context) (int, error) {
	if h.asked.Add(1) == 1 {
		return 100, nil
	}
	<-ctx.Done()
	return 0, ctx.Err()
}

// A connection that dies during a pause must not make the pause endless.
func TestPauseEndsWhenTheServerStopsAnswering(t *testing.T) {
	var resumed atomic.Bool
	th := &Throttle{Loader: &hangingLoader{}, Limit: 10, Poll: time.Millisecond, Timeout: 10 * time.Millisecond,
		OnResume: func() { resumed.Store(true) }}
	stop := th.Start(context.Background())
	defer stop()
	for range 200 {
		if resumed.Load() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("still paused")
}
