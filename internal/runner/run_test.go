package runner

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestFreezeSafe(t *testing.T) {
	const start = "** Message: 14:09:51.113: Using 2 dumper threads\n" +
		"** Message: 14:09:51.124: Thread 2: Schema jobs are done, Starting exporting data for Non-Transactional tables\n" +
		"** Message: 14:09:51.126: Global locks released\n"
	const one = "** Message: 14:09:52.226: Thread 1: Non-Transactional tables are done, Starting exporting data for Transactional tables\n"
	const two = "** Message: 14:09:52.382: Thread 2: Non-Transactional tables are done, Starting exporting data for Transactional tables\n"
	for _, c := range []struct {
		name, mode, log string
		want            bool
	}{
		{"all InnoDB, no locks", LockSafeNoLock, "", true},
		{"no locks, non-InnoDB tables", LockNone, start + one + two, false},
		{"locks just taken", LockAuto, start, false},
		{"one thread still holds its locks", LockAuto, start + one, false},
		{"every thread released", LockAuto, start + one + two, true},
		{"unknown thread count", LockAuto, one + two, false},
		{"empty log", LockAuto, "", false},
	} {
		path := filepath.Join(t.TempDir(), "extract.log")
		if err := os.WriteFile(path, []byte(c.log), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := FreezeSafe(c.mode, path); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
	if FreezeSafe(LockAuto, filepath.Join(t.TempDir(), "missing")) {
		t.Error("safe without a log")
	}
}

// Table names appear in MyDumper's log; only its own CRITICAL lines count.
func TestCriticalTableName(t *testing.T) {
	path := filepath.Join(t.TempDir(), "extract.log")
	os.WriteFile(path, []byte("** Message: 14:09:51.125: shop.CRITICAL has ~5 rows\n"), 0o600)
	if err := CheckToolOutput(0, path); err != nil {
		t.Errorf("a table named CRITICAL fails the dump: %v", err)
	}
	os.WriteFile(path, []byte("** (mydumper:7): CRITICAL **: 13:50:24.826: aborting dump\n"), 0o600)
	if CheckToolOutput(0, path) == nil {
		t.Error("critical error missed")
	}
}

// Stages, the size watcher and the throttle save the state at the same time;
// a reader must always find a complete file.
func TestSaveConcurrently(t *testing.T) {
	r := &Runner{Dir: t.TempDir(), Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	r.state = State{ID: "mig-x", Status: StatusRunning}
	for _, s := range Stages {
		r.state.Stages = append(r.state.Stages, StageState{Name: s, Status: "pending"})
	}
	r.save()
	var writers sync.WaitGroup
	for range 4 {
		writers.Go(func() {
			for range 100 {
				r.begin("extract")
				r.end("extract", "x", nil)
			}
		})
	}
	done := make(chan struct{})
	go func() { writers.Wait(); close(done) }()
	for {
		var st State
		if err := ReadJSON(filepath.Join(r.Dir, StateFile), &st); err != nil {
			t.Fatalf("unreadable state: %v", err)
		}
		select {
		case <-done:
			return
		case <-time.After(100 * time.Microsecond):
		}
	}
}

// The option file with the passwords has no name on the disk, but can be read.
func TestDeletedFile(t *testing.T) {
	dir := t.TempDir()
	f, err := deletedFile(dir, "password=x\n")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if e, _ := os.ReadDir(dir); len(e) != 0 {
		t.Errorf("left on the disk: %v", e)
	}
	b := make([]byte, 20)
	if n, _ := f.ReadAt(b, 0); string(b[:n]) != "password=x\n" {
		t.Errorf("content = %q", b[:n])
	}
}
