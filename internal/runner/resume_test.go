package runner

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestRestoreBegan(t *testing.T) {
	st := func(restore string) *State {
		return &State{Stages: []StageState{{Name: "extract", Status: "done"}, {Name: "restore", Status: restore}}}
	}
	for status, want := range map[string]bool{"pending": false, "skipped": false, "running": true, "failed": true, "done": true} {
		if got := st(status).RestoreBegan(); got != want {
			t.Errorf("restore %s: began = %v, want %v", status, got, want)
		}
	}
}

// A resume that fails before the restore (network still down) must not make
// the next one forget that the destination is half loaded and a dump is staged.
func TestFailedResumeKeepsWhatHappened(t *testing.T) {
	dir := t.TempDir()
	os.Mkdir(filepath.Join(dir, DumpDir), 0o700)
	os.WriteFile(filepath.Join(dir, DumpDir, "a.sql.zst"), []byte("12345"), 0o600)
	WriteJSON(filepath.Join(dir, JobFile), Job{ID: "mig-1"})
	WriteJSON(filepath.Join(dir, StateFile), State{ID: "mig-1", Status: StatusFailed, Stages: []StageState{{Name: "restore", Status: "running"}}})
	for attempt := 2; attempt <= 4; attempt++ {
		// Without a secrets file, the attempt fails before its first stage.
		r := &Runner{Dir: dir, Resume: true, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
		if err := r.Run(context.Background()); err == nil {
			t.Fatal("ran without secrets")
		}
		var st State
		if err := ReadJSON(filepath.Join(dir, StateFile), &st); err != nil {
			t.Fatal(err)
		}
		if st.Attempt != attempt || !st.RestoreBegan() || st.StagingBytes != 5 {
			t.Errorf("attempt %d: restore began %v, %d bytes staged", st.Attempt, st.RestoreBegan(), st.StagingBytes)
		}
	}
}

func TestTablesList(t *testing.T) {
	j := &Job{Source: Endpoint{Database: "shop"}}
	rl := &Reload{Kept: []string{"big", "small"}, Tables: []string{"orders"}}
	if got := TablesList(j, rl, []string{"v_totals"}, nil); !slices.Equal(got, []string{"shop.orders", "shop.v_totals"}) {
		t.Errorf("tables + views: %v", got)
	}
	// Nothing to reload, no views, but a trigger missing: the smallest kept
	// table is reloaded so MyLoader runs the trigger file.
	rl = &Reload{Kept: []string{"big", "small"}, Missing: []string{"trigger t"}}
	if got := TablesList(j, rl, nil, map[string]int64{"big": 100, "small": 3}); !slices.Equal(got, []string{"shop.small"}) {
		t.Errorf("objects only: %v", got)
	}
}

func TestDumpViews(t *testing.T) {
	dir := t.TempDir()
	for _, f := range []string{"shop.v_totals-schema-view.sql.zst", "shop.v_totals-schema.sql.zst", "shop.orders-schema.sql.zst", "other.v-schema-view.sql"} {
		os.WriteFile(filepath.Join(dir, f), nil, 0o600)
	}
	got, err := dumpViews(dir, "shop")
	if err != nil || !slices.Equal(got, []string{"v_totals"}) {
		t.Errorf("dumpViews = %v, %v", got, err)
	}
}

func TestReusableDump(t *testing.T) {
	dir := t.TempDir()
	r := &Runner{Dir: dir}
	if _, ok := r.reusableDump(); ok {
		t.Error("reused without a previous attempt")
	}
	r.prev = &State{}
	if _, ok := r.reusableDump(); ok {
		t.Error("reused without a completion record")
	}
	WriteJSON(filepath.Join(dir, DumpCompleteFile), DumpComplete{Attempt: 1, Rows: 9})
	if _, ok := r.reusableDump(); ok {
		t.Error("reused without the dump folder")
	}
	os.Mkdir(filepath.Join(dir, DumpDir), 0o700)
	if d, ok := r.reusableDump(); !ok || d.Rows != 9 {
		t.Errorf("not reused: %+v %v", d, ok)
	}
}
