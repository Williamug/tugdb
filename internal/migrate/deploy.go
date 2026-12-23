package migrate

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/williamug/tugdb/internal/app"
	"github.com/williamug/tugdb/internal/remote"
	"github.com/williamug/tugdb/internal/runner"
)

// NewID returns a migration id such as mig-20261219-153012-a1b2.
func NewID(now time.Time) string {
	b := make([]byte, 2)
	rand.Read(b)
	return fmt.Sprintf("mig-%s-%s", now.UTC().Format("20060102-150405"), hex.EncodeToString(b))
}

// Server is a runner host.
type Server struct {
	Host *remote.Host
}

// Arch returns the server's OS and architecture in Go terms.
func (s *Server) Arch(ctx context.Context) (goos, goarch string, err error) {
	out, err := s.Host.Run(ctx, "uname -s -m", nil)
	if err != nil {
		return "", "", err
	}
	f := strings.Fields(out)
	if len(f) != 2 {
		return "", "", fmt.Errorf("unexpected uname output %q", out)
	}
	goos = strings.ToLower(f[0])
	switch f[1] {
	case "x86_64", "amd64":
		goarch = "amd64"
	case "aarch64", "arm64":
		goarch = "arm64"
	default:
		return "", "", fmt.Errorf("unsupported server architecture %s", f[1])
	}
	if goos != "linux" {
		return "", "", fmt.Errorf("the runner needs a Linux server, this one runs %s", f[0])
	}
	return goos, goarch, nil
}

// LocalRunnerBinary finds a tug binary built for the server: this executable if
// it matches, else tug-<os>-<arch> next to it. Release packages ship both
// Linux runners next to tug; `make build` builds them. Symlinks are followed,
// so a tug linked into the PATH (an install script, Homebrew) finds the
// runners where it is really installed.
func LocalRunnerBinary(goos, goarch string) (string, error) {
	self, err := os.Executable()
	if err != nil {
		return "", err
	}
	return runnerNear(self, runtime.GOOS+"/"+runtime.GOARCH, goos, goarch)
}

// runnerNear finds the runner for goos/goarch next to the tug at self, whose
// own platform is here.
func runnerNear(self, here, goos, goarch string) (string, error) {
	if real, err := filepath.EvalSymlinks(self); err == nil {
		self = real
	}
	if here == goos+"/"+goarch {
		return self, nil
	}
	p := filepath.Join(filepath.Dir(self), fmt.Sprintf("tug-%s-%s", goos, goarch))
	if _, err := os.Stat(p); err != nil {
		return "", fmt.Errorf("no runner binary for %s/%s servers: expected %s, which every TugDB package installs next to tug. Reinstall TugDB, or run `make build` in a source checkout", goos, goarch, p)
	}
	return p, nil
}

// Deploy uploads the runner binary unless an identical one is already there,
// and returns its remote path. The name carries the content hash, so a
// different build never reuses an old binary.
func (s *Server) Deploy(ctx context.Context, localPath string) (string, error) {
	data, err := os.ReadFile(localPath)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	hash := hex.EncodeToString(sum[:])
	remotePath := "$HOME/.tugdb/bin/tug-" + hash[:16]

	if _, err := s.Host.Run(ctx, "test -x "+remote.Quote(remotePath), nil); err == nil {
		return remotePath, s.checkVersion(ctx, remotePath)
	}
	if _, err := s.Host.Run(ctx, `mkdir -p "$HOME/.tugdb/bin" "$HOME/.tugdb/runs" && chmod 700 "$HOME/.tugdb" "$HOME/.tugdb/bin" "$HOME/.tugdb/runs"`, nil); err != nil {
		return "", err
	}
	if err := s.Host.WriteFile(ctx, remotePath, bytes.NewReader(data), "700"); err != nil {
		return "", fmt.Errorf("upload runner: %w", err)
	}
	out, err := s.Host.Run(ctx, "sha256sum "+remote.Quote(remotePath), nil)
	if err != nil {
		return "", err
	}
	if got := strings.Fields(out); len(got) == 0 || got[0] != hash {
		s.Host.Run(ctx, "rm -f "+remote.Quote(remotePath), nil)
		return "", errors.New("uploaded runner binary is corrupt (checksum mismatch)")
	}
	return remotePath, s.checkVersion(ctx, remotePath)
}

// checkVersion makes sure the runner is the same build as this tug: a
// tug-linux-* file left from another version would otherwise run an older
// migration engine without anyone noticing.
func (s *Server) checkVersion(ctx context.Context, remotePath string) error {
	out, err := s.Host.Run(ctx, remote.Quote(remotePath)+" version", nil)
	if err != nil {
		return fmt.Errorf("run the runner on the server: %w", err)
	}
	if got := strings.TrimSpace(out); got != app.VersionLine() {
		return fmt.Errorf("the runner binary next to tug is %q, but this tug is %q. Reinstall TugDB so that both come from the same package", got, app.VersionLine())
	}
	return nil
}

// Start writes the job and secrets to the run folder and starts the runner
// detached from the SSH session, so it keeps going if this computer disconnects.
func (s *Server) Start(ctx context.Context, bin string, job *runner.Job, sec runner.Secrets) (pid int, err error) {
	dir := runner.RunDir(job.ID)
	if _, err := s.Host.Run(ctx, "mkdir -m 700 "+remote.Quote(dir), nil); err != nil {
		return 0, err
	}
	for name, v := range map[string]any{runner.JobFile: job, runner.SecretsFile: sec} {
		b, err := json.Marshal(v)
		if err != nil {
			return 0, err
		}
		if err := s.Host.WriteFile(ctx, dir+"/"+name, bytes.NewReader(b), "600"); err != nil {
			return 0, fmt.Errorf("write %s: %w", name, err)
		}
	}
	// "&" must apply to the runner alone: backgrounding "cd && runner" would run
	// a subshell that keeps the SSH session (and this call) open until it ends.
	cmd := fmt.Sprintf("cd %s || exit 1; setsid nohup %s runner run --dir %s >> %s 2>&1 < /dev/null & echo $!",
		remote.Quote(dir), remote.Quote(bin), remote.Quote(dir), runner.LogFile)
	out, err := s.Host.Run(ctx, cmd, nil)
	if err != nil {
		return 0, fmt.Errorf("start runner: %w", err)
	}
	return strconv.Atoi(strings.TrimSpace(out))
}

// Leftovers lists MyDumper or MyLoader processes still working in a
// migration's run folder: after the runner itself was killed, they can carry
// on alone, and a resumed attempt must not run alongside them.
func (s *Server) Leftovers(ctx context.Context, id string) ([]string, error) {
	dir := runner.RunDir(id)
	// ps lists every process; awk keeps the dump tools whose arguments name
	// this run folder ($HOME is expanded by the remote shell). MyLoader renames
	// its process (myloader_loader), hence the prefix match.
	cmd := fmt.Sprintf(`d=%s; ps -eo pid=,comm=,args= | awk -v d="$d" '$2 ~ /^(mydumper|myloader)/ && index($0, d) {print $1" "$2}'`, remote.Quote(dir))
	out, err := s.Host.Run(ctx, cmd, nil)
	if err != nil {
		return nil, err
	}
	var procs []string
	for _, l := range strings.Split(strings.TrimSpace(out), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			procs = append(procs, l)
		}
	}
	return procs, nil
}

// Resume writes fresh secrets (the runner deletes them once read) and starts
// the runner again in the migration's run folder, which keeps the job, the
// staged dump and the previous attempt's state (F12).
func (s *Server) Resume(ctx context.Context, bin, id string, sec runner.Secrets) (pid int, err error) {
	dir := runner.RunDir(id)
	b, err := json.Marshal(sec)
	if err != nil {
		return 0, err
	}
	if err := s.Host.WriteFile(ctx, dir+"/"+runner.SecretsFile, bytes.NewReader(b), "600"); err != nil {
		return 0, fmt.Errorf("write %s: %w", runner.SecretsFile, err)
	}
	cmd := fmt.Sprintf("cd %s || exit 1; setsid nohup %s runner run --resume --dir %s >> %s 2>&1 < /dev/null & echo $!",
		remote.Quote(dir), remote.Quote(bin), remote.Quote(dir), runner.LogFile)
	out, err := s.Host.Run(ctx, cmd, nil)
	if err != nil {
		return 0, fmt.Errorf("start runner: %w", err)
	}
	return strconv.Atoi(strings.TrimSpace(out))
}

// ErrNoState means the runner has not written its state yet.
var ErrNoState = errors.New("runner has not reported yet")

// State reads the runner's state file. A runner that says "running" but whose
// process is gone is reported as failed. If the server can't be asked, that is
// an error, not a failed migration.
func (s *Server) State(ctx context.Context, id string) (*runner.State, error) {
	return readState(id, func(cmd string) (string, error) { return s.Host.Run(ctx, cmd, nil) })
}

func readState(id string, run func(cmd string) (string, error)) (*runner.State, error) {
	read := func() (*runner.State, error) {
		out, err := run("cat " + remote.Quote(runner.RunDir(id)+"/"+runner.StateFile) + " 2>/dev/null || true")
		if err != nil {
			return nil, err
		}
		if strings.TrimSpace(out) == "" {
			return nil, ErrNoState
		}
		var st runner.State
		if err := json.Unmarshal([]byte(out), &st); err != nil {
			return nil, fmt.Errorf("read runner state: %w", err)
		}
		return &st, nil
	}
	st, err := read()
	if err != nil || st.Status != runner.StatusRunning || st.PID <= 0 {
		return st, err
	}
	pid := st.PID
	out, err := run(fmt.Sprintf("if kill -0 %d 2>/dev/null; then echo alive; else echo gone; fi", pid))
	if err != nil {
		return nil, err
	}
	switch strings.TrimSpace(out) {
	case "alive":
		return st, nil
	case "gone":
	default:
		return nil, fmt.Errorf("check the runner process: unexpected answer %q", out)
	}
	// It may have finished between the two commands. Whatever it wrote before
	// it ended is final, so read again before calling it dead.
	if st, err = read(); err != nil {
		return nil, err
	}
	if st.Status == runner.StatusRunning && st.PID == pid {
		st.Status = runner.StatusFailed
		st.Error = "the runner process stopped unexpectedly (server restart or killed); see `tug logs " + id + "`"
	}
	return st, nil
}

// Logs copies a log file from the run folder to w; with follow it keeps streaming.
func (s *Server) Logs(ctx context.Context, id, file string, follow bool, w io.Writer) error {
	path := remote.Quote(runner.RunDir(id) + "/" + file)
	if follow {
		return s.Host.Stream(ctx, "tail -n +1 -F "+path, w)
	}
	out, err := s.Host.Run(ctx, "cat "+path, nil)
	if err != nil {
		return err
	}
	_, err = io.WriteString(w, out)
	return err
}
