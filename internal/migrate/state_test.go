package migrate

import (
	"errors"
	"strings"
	"testing"

	"github.com/williamug/tugdb/internal/runner"
)

func TestReadState(t *testing.T) {
	const (
		running  = `{"id":"m","status":"running","pid":42}`
		done     = `{"id":"m","status":"completed","pid":42}`
		newRun   = `{"id":"m","status":"running","pid":43}`
		alive    = "alive\n"
		gone     = "gone\n"
		sshError = "!"
	)
	for _, c := range []struct {
		name    string
		answers []string // to each remote command, in order
		status  string   // "" = an error is expected
	}{
		{"finished", []string{done}, runner.StatusCompleted},
		{"running", []string{running, alive}, runner.StatusRunning},
		{"finished between the two commands", []string{running, gone, done}, runner.StatusCompleted},
		{"killed", []string{running, gone, running}, runner.StatusFailed},
		{"resumed meanwhile", []string{running, gone, newRun}, runner.StatusRunning},
		{"connection lost before the process check", []string{running, sshError}, ""},
		{"connection lost before the second read", []string{running, gone, sshError}, ""},
		{"no answer to the process check", []string{running, ""}, ""},
	} {
		n := 0
		st, err := readState("m", func(string) (string, error) {
			if n >= len(c.answers) {
				t.Fatalf("%s: unexpected command %d", c.name, n+1)
			}
			a := c.answers[n]
			n++
			if a == sshError {
				return "", errors.New("connection lost")
			}
			return a, nil
		})
		switch {
		case c.status == "" && err == nil:
			t.Errorf("%s: reported as %s, want an error", c.name, st.Status)
		case c.status != "" && (err != nil || st.Status != c.status):
			t.Errorf("%s: %+v, %v; want %s", c.name, st, err, c.status)
		case n != len(c.answers):
			t.Errorf("%s: %d commands, want %d", c.name, n, len(c.answers))
		}
	}
	if _, err := readState("m", func(cmd string) (string, error) {
		if !strings.Contains(cmd, runner.StateFile) {
			t.Errorf("unexpected command %q", cmd)
		}
		return "", nil
	}); !errors.Is(err, ErrNoState) {
		t.Errorf("empty state: %v", err)
	}
}
