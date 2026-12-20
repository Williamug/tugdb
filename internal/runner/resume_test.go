package runner

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestRestoreBegan(t *testing.T) {
	st := func(restore string) *State {
		return &State{Stages: []StageState{{Name: "extract", Status: "done"}, {Name: "restore", Status: restore}}}
	}
	if restoreBegan(nil) {
		t.Error("no previous attempt")
	}
	for status, want := range map[string]bool{"pending": false, "skipped": false, "running": true, "failed": true, "done": true} {
		if got := restoreBegan(st(status)); got != want {
			t.Errorf("restore %s: began = %v, want %v", status, got, want)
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
