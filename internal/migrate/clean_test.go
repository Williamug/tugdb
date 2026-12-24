package migrate

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestParseStaged(t *testing.T) {
	got, err := parseStaged("mig-1-a 136192\nmig-2-b 0\n")
	if err != nil || len(got) != 2 || got["mig-1-a"] != 136192*1024 {
		t.Fatalf("%v, %v", got, err)
	}
	if got, err := parseStaged("\n"); err != nil || len(got) != 0 {
		t.Errorf("nothing left: %v, %v", got, err)
	}
	for _, bad := range []string{"mig-1", "mig-1 x", "sh: du: not found"} {
		if _, err := parseStaged(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

// The id ends up in rm -rf on a server.
func TestDiscardRefusesOtherIDs(t *testing.T) {
	for _, bad := range []string{"", ".", "..", "/", "*", "mig-", "mig-../..", "mig-1/../..", "mig-1 x", "mig-1;ls", "runs", "$HOME"} {
		if cmd, err := discardCommand(bad); err == nil {
			t.Errorf("%q gives %q", bad, cmd)
		}
	}
	if _, err := discardCommand("mig-20261223-134335-a6cd"); err != nil {
		t.Error(err)
	}
}

// Runs the command on a run folder: dump and temporary files go, the rest
// and the neighbours stay.
func TestDiscardCommand(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the command runs on Linux servers (sed -i)")
	}
	home := t.TempDir()
	write := func(p, content string) {
		p = filepath.Join(home, ".tugdb/runs", p)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{"dump/a.sql.zst", "tmp/x", "dump-complete.json", "source.cnf", "job.json", "runner.log"} {
		write("mig-1-a/"+f, "x")
		write("mig-2-b/"+f, "x")
	}
	write("mig-1-a/state.json", "{\n  \"status\": \"failed\",\n  \"staging_bytes\": 12345,\n  \"pid\": 7\n}")
	cmd, err := discardCommand("mig-1-a")
	if err != nil {
		t.Fatal(err)
	}
	// A second run, with nothing left, must work too.
	for range 2 {
		sh := exec.Command("sh", "-c", cmd)
		sh.Env = append(os.Environ(), "HOME="+home)
		if out, err := sh.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	var names []string
	entries, _ := os.ReadDir(filepath.Join(home, ".tugdb/runs/mig-1-a"))
	for _, x := range entries {
		names = append(names, x.Name())
	}
	if got := strings.Join(names, " "); got != "job.json runner.log state.json" {
		t.Errorf("left: %s", got)
	}
	b, _ := os.ReadFile(filepath.Join(home, ".tugdb/runs/mig-1-a/state.json"))
	if !strings.Contains(string(b), `"staging_bytes": 0,`) || !strings.Contains(string(b), `"pid": 7`) {
		t.Errorf("state: %s", b)
	}
	if _, err := os.Stat(filepath.Join(home, ".tugdb/runs/mig-2-b/dump/a.sql.zst")); err != nil {
		t.Errorf("another migration's dump: %v", err)
	}
}
