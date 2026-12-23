package runner

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/williamug/tugdb/internal/verify"
)

func TestCheckDumpFinished(t *testing.T) {
	const end = "** Message: 14:48:57.813: Finished dump at: 2026-12-23 14:48:57\n"
	for _, c := range []struct {
		name, log string
		ok        bool
	}{
		{"finished", "** Message: 14:48:53.116: Thread 1: Shutting down\n" + end, true},
		{"stopped, yet it says finished", "** Message: 14:48:56.990: Shutting down gracefully\n** Message: 14:48:57.719: Thread 1: Job has been cancelled\n" + end, false},
		{"killed", "** Message: 14:48:53.116: Thread 1: `shop`.`hits` [ 12% ] | Tables: 1/2\n", false},
		{"empty", "", false},
	} {
		p := filepath.Join(t.TempDir(), "extract.log")
		os.WriteFile(p, []byte(c.log), 0o600)
		if err := CheckDumpFinished(p); (err == nil) != c.ok {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}

func TestCompareDumpRowsNamesTables(t *testing.T) {
	src := map[string]int64{"a": 5, "b": 7, "c": 1}
	if d, err := CompareDumpRows(map[string]int64{"a": 4, "b": 9, "c": 1}, src); err == nil || !slices.Equal(d, []string{"a", "b"}) {
		t.Errorf("differ = %v, %v", d, err)
	}
	// A table the dump lacks can't be explained by a busy source.
	if d, err := CompareDumpRows(map[string]int64{"a": 4, "b": 7}, src); err == nil || d != nil {
		t.Errorf("missing table: differ = %v, %v", d, err)
	}
}

func TestCheckChangedTables(t *testing.T) {
	v := &Verify{Tables: []verify.TableCheck{{Name: "hits", SourceRows: 9, DestRows: 5, SourceChanged: true}, {Name: "users", Match: true}}}
	if err := checkChangedTables(v, map[string]int64{"hits": 5}); err != nil {
		t.Error(err)
	}
	if checkChangedTables(v, map[string]int64{"hits": 6}) == nil || checkChangedTables(v, nil) == nil {
		t.Error("a restore with other rows than the dump accepted")
	}
}
