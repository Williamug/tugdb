package runner

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/williamug/tugdb/internal/database/mysql"
	"github.com/williamug/tugdb/internal/throttle"
)

// Runner executes one job in its run folder.
type Runner struct {
	Dir string
	Log *slog.Logger

	job     Job
	secrets Secrets
	mu      sync.Mutex
	state   State
	// Option files for MyDumper and MyLoader, with the passwords.
	sourceConf, destinationConf string
	saveMu                      sync.Mutex // one state file write at a time, in order

	// Resume continues a failed or interrupted migration in the same run
	// folder (F12); prev is the state the previous attempt left.
	Resume bool
	prev   *State

	// copyBegan is the source server's clock (UTC) before the dump, and dumped
	// the rows it holds per table: what a live source is judged by (live.go).
	copyBegan string
	dumped    map[string]int64

	// load measures the source's load for throttling (F16); nil when
	// throttling is off or the load can't be measured.
	load      *throttle.Monitor
	closeLoad func()
}

// ThrottleTimeout is net_write_timeout for MyDumper's sessions while
// throttling: a frozen MyDumper stops reading, and with the default of 60
// seconds the server aborts its query after a minute's pause (lab).
const ThrottleTimeout = 86400

// A pause of MyDumper ends after MaxFreeze even if the source is still busy,
// and MyDumper then works for at least MinThaw. Its open transaction holds
// metadata locks: an ALTER TABLE on the source waits for them, and every query
// on that table queues behind it, which is itself load.
const (
	MaxFreeze = time.Minute
	MinThaw   = 10 * time.Second
)

// startLoadMonitor opens the connection that measures the source's load.
// Throttling is a protection, not a requirement: if the load can't be
// measured, the migration goes on unthrottled and says so.
func (r *Runner) startLoadMonitor(ctx context.Context) {
	r.closeLoad = func() {}
	if r.job.MaxLoad <= 0 {
		return
	}
	c, err := mysql.Open(ctx, endpointConn("source", r.job.Source), mysql.Secrets{Password: r.secrets.SourcePassword})
	if err == nil {
		c.DB.SetMaxOpenConns(1)
		if r.load, err = throttle.NewMonitor(ctx, c.DB); err != nil {
			c.Close()
		} else {
			r.closeLoad = func() { c.Close() }
		}
	}
	if err != nil {
		r.load = nil
		r.warn(fmt.Sprintf("Throttling is off: the source's load can't be measured (%v).", err))
	}
}

// throttle returns a throttle for one stage's work on the source, or nil.
// While it pauses, state.json says so, for tug status.
func (r *Runner) throttle(stage string) *throttle.Throttle {
	if r.load == nil {
		return nil
	}
	t := &throttle.Throttle{Loader: r.load, Limit: r.job.MaxLoad}
	t.OnChange = func(paused bool, load int) {
		r.mu.Lock()
		if paused {
			r.state.Throttled = fmt.Sprintf("%s paused: the source is busy (%d queries running; limit %d)", stage, load, r.job.MaxLoad)
		} else {
			r.state.Throttled = ""
		}
		r.mu.Unlock()
		if paused {
			r.Log.Info("throttle: paused", "stage", stage, "load", load, "limit", r.job.MaxLoad)
		} else {
			r.Log.Info("throttle: resumed", "stage", stage)
		}
		r.save()
	}
	return t
}

// withPauses appends a stage's throttle summary to its result.
func withPauses(detail string, t *throttle.Throttle) string {
	if s := t.Summary(); s != "" {
		return detail + "; " + s
	}
	return detail
}

// Run executes the job and returns when it has finished or failed. The state
// file always ends in "completed" or "failed".
func (r *Runner) Run(ctx context.Context) error {
	if err := ReadJSON(filepath.Join(r.Dir, JobFile), &r.job); err != nil {
		return fmt.Errorf("read job: %w", err)
	}
	attempt := 1
	if r.Resume {
		var prev State
		if err := ReadJSON(filepath.Join(r.Dir, StateFile), &prev); err != nil {
			return fmt.Errorf("read the previous attempt's state: %w", err)
		}
		if prev.Status == StatusCompleted || prev.Status == StatusCopied {
			return errors.New("this migration already ended; there is nothing to resume")
		}
		r.prev = &prev
		attempt = max(prev.Attempt, 1) + 1
	}
	host, _ := os.Hostname()
	r.state = State{ID: r.job.ID, Status: StatusRunning, PID: os.Getpid(), Host: host, StartedAt: time.Now().UTC(), Attempt: attempt}
	if r.prev != nil {
		r.state.PreviousError = r.prev.Error
		r.state.RestoreStarted = r.prev.RestoreBegan()
		r.state.StagingBytes = dirSize(filepath.Join(r.Dir, DumpDir))
	}
	for _, s := range Stages {
		r.state.Stages = append(r.state.Stages, StageState{Name: s, Status: "pending"})
	}
	r.save()

	r.removeOldConf()
	err := r.loadSecrets()
	if err == nil {
		err = r.job.Validate()
	}
	if err == nil {
		r.startLoadMonitor(ctx)
		defer r.closeLoad()
		err = r.pipeline(ctx)
	}

	r.mu.Lock()
	now := time.Now().UTC()
	r.state.FinishedAt = &now
	if err != nil {
		r.state.Status, r.state.Error = StatusFailed, err.Error()
	} else if len(r.state.SourceChanged) > 0 {
		r.state.Status = StatusCopied
	} else {
		r.state.Status = StatusCompleted
	}
	r.mu.Unlock()
	r.save()
	return err
}

// loadSecrets reads the passwords and deletes the file at once, so they live
// on disk only for the moments between upload and start.
func (r *Runner) loadSecrets() error {
	path := filepath.Join(r.Dir, SecretsFile)
	err := ReadJSON(path, &r.secrets)
	os.Remove(path)
	if err != nil {
		return fmt.Errorf("read secrets: %w", err)
	}
	return nil
}

func (r *Runner) pipeline(ctx context.Context) error {
	steps := []struct {
		name string
		fn   func(context.Context) (string, error)
	}{
		{"preflight", r.preflight},
		{"extract", r.extract},
		{"restore", r.restore},
		{"verify", r.verify},
		{"cleanup", r.cleanup},
	}
	for _, s := range steps {
		r.begin(s.name)
		detail, err := s.fn(ctx)
		r.end(s.name, detail, err)
		if err != nil {
			r.mu.Lock()
			for _, rest := range Stages {
				if st := r.state.Stage(rest); st.Status == "pending" {
					st.Status = "skipped"
				}
			}
			r.mu.Unlock()
			r.save()
			return fmt.Errorf("%s: %w", s.name, err)
		}
	}
	return nil
}

func (r *Runner) preflight(ctx context.Context) (string, error) {
	var versions []string
	for _, tool := range []string{"mydumper", "myloader"} {
		path, err := exec.LookPath(tool)
		if err != nil {
			return "", fmt.Errorf("%s is not installed on this server; install the official release from https://github.com/mydumper/mydumper/releases", tool)
		}
		out, _ := exec.CommandContext(ctx, path, "--version").CombinedOutput()
		v, ok := ParseToolVersion(string(out))
		if !ok || !AtLeast(v, MinMyDumper) {
			return "", fmt.Errorf("%s %q is too old; TugDB needs %d.%d.%d or newer (distribution packages are often years behind)",
				tool, strings.TrimSpace(string(out)), MinMyDumper[0], MinMyDumper[1], MinMyDumper[2])
		}
		versions = append(versions, fmt.Sprintf("%s %d.%d.%d", tool, v[0], v[1], v[2]))
	}

	if err := CheckReach(ctx, &r.job, r.secrets); err != nil {
		return "", err
	}

	// Free space for the staged dump (F9). The source size is an upper bound:
	// the dump is compressed, but blobs and random data barely compress. A
	// resumed run reusing its dump needs no more.
	_, reuse := r.reusableDump()
	if free, ok := freeSpace(r.Dir); ok && !reuse {
		need := r.job.SourceBytes
		switch {
		case free < need/4:
			return "", fmt.Errorf("only %s free in %s, the source is %s; even well-compressed data will not fit", human(free), r.Dir, human(need))
		case free < need:
			r.warn(fmt.Sprintf("Only %s free for a %s source. Compression usually makes this fit, but watch the disk.", human(free), human(need)))
		}
	}

	dataMode := DataSQLMode
	var sessionVars []string
	if r.job.MaxLoad > 0 {
		sessionVars = append(sessionVars, fmt.Sprintf("net_write_timeout=%d", ThrottleTimeout))
	}
	r.sourceConf = DefaultsFile("mydumper", r.job.Source, r.secrets.SourcePassword, &dataMode, sessionVars...)
	r.destinationConf = DefaultsFile("myloader", r.job.Destination, r.secrets.DestinationPassword, nil)
	if r.job.LockMode == LockNone {
		r.warn("Extraction runs without locks (no RELOAD privilege and non-InnoDB tables): the copy is only consistent if the application has stopped writing.")
	}
	return strings.Join(versions, ", "), nil
}

func (r *Runner) extract(ctx context.Context) (string, error) {
	th := r.throttle("extract")
	detail, err := r.extractWith(ctx, th)
	return withPauses(detail, th), err
}

func (r *Runner) extractWith(ctx context.Context, th *throttle.Throttle) (string, error) {
	dump := filepath.Join(r.Dir, DumpDir)
	logPath := filepath.Join(r.Dir, "extract.log")
	reused, reuse := r.reusableDump()
	if !reuse {
		for _, p := range []string{dump, filepath.Join(r.Dir, DumpCompleteFile), filepath.Join(r.Dir, SchemaAdjustedFile)} {
			if err := os.RemoveAll(p); err != nil {
				return "", err
			}
		}
		var err error
		if r.copyBegan, err = SourceTime(ctx, &r.job, r.secrets); err != nil {
			return "", err
		}
		stop := r.watchSize(dump)
		var stall *stallWatch
		code, err := r.tool(ctx, "mydumper", MyDumperArgs(&r.job, defaultsFD, dump), r.sourceConf, logPath,
			func(p *os.Process) func() {
				stall = r.watchStall("source", r.job.Source, r.secrets.SourcePassword, p)
				stall.size, stall.paused = func() int64 { return dirSize(dump) }, th.Paused
				unwatch := stall.start(ctx)
				if th == nil {
					return unwatch
				}
				// Freeze MyDumper while the source is busy.
				th.OnPause = func() {
					if err := freeze(p); err != nil {
						r.Log.Warn("throttle: cannot pause mydumper", "err", err)
					}
				}
				th.OnResume = func() { thaw(p) }
				th.MayPause = r.mayFreeze(logPath)
				th.MaxPause, th.MinWork = MaxFreeze, MinThaw
				unthrottle := th.Start(ctx)
				return func() { unwatch(); unthrottle() }
			})
		stop()
		if th != nil {
			th.OnPause, th.OnResume, th.MayPause = nil, nil, nil
			th.MaxPause, th.MinWork = 0, 0
		}
		if err != nil {
			return "", err
		}
		if err := stall.err("mydumper", "source"); err != nil {
			return "", err
		}
		if err := CheckToolOutput(code, logPath); err != nil {
			return "", fmt.Errorf("%w (see extract.log)", err)
		}
	} else {
		r.mu.Lock()
		r.state.StagingBytes = dirSize(dump)
		r.mu.Unlock()
		r.copyBegan = reused.CopyBegan
	}
	if err := CheckDump(&r.job, dump); err != nil {
		return "", err
	}
	dumped, err := DumpRows(dump)
	if err != nil {
		return "", fmt.Errorf("read dump metadata: %w", err)
	}
	r.dumped = dumped
	stopTh := th.Start(ctx)
	source, err := SourceCounts(ctx, &r.job, r.secrets, th.Wait)
	stopTh()
	if err != nil {
		return "", err
	}
	matches := "matches source counts"
	differ, err := CompareDumpRows(dumped, source)
	if err != nil && !reuse {
		live, cerr := r.allChanged(ctx, differ)
		if cerr != nil {
			return "", cerr
		}
		if live {
			if err := CheckDumpFinished(logPath); err != nil {
				return "", err
			}
			matches = "the source changed meanwhile: " + strings.Join(differ, ", ")
			err = nil
		}
	}
	if err != nil {
		if reuse {
			// Discard it, so the next attempt copies the source afresh.
			os.Remove(filepath.Join(r.Dir, DumpCompleteFile))
			return "", fmt.Errorf("%w. The source changed since attempt %d copied it (%s), so that copy was discarded and nothing was written to the destination. If the change was intended, resume again: the source is copied afresh, and destination tables already identical to it are still kept",
				err, reused.Attempt, reused.TakenAt.Format(time.RFC3339))
		}
		if r.job.LockMode == LockNone {
			err = fmt.Errorf("%w. Without locks this also happens when the application writes during the copy: stop writes and run the migration again", err)
		}
		return "", err
	}
	var rows int64
	for _, n := range dumped {
		rows += n
	}
	if !reuse {
		if err := WriteJSON(filepath.Join(r.Dir, DumpCompleteFile), DumpComplete{Attempt: r.state.Attempt, TakenAt: time.Now().UTC(), Rows: rows, CopyBegan: r.copyBegan}); err != nil {
			return "", err
		}
	}
	// The exact packet check (F7): fail here, before anything is written to
	// the destination, rather than halfway through the restore.
	if stmt, ok := DumpMaxStatement(dump); ok {
		packet, err := DestinationPacket(ctx, &r.job, r.secrets)
		if err != nil {
			return "", err
		}
		if stmt > packet {
			return "", fmt.Errorf("the largest statement in the dump is %s but the destination accepts at most %s (max_allowed_packet, F7). Nothing was written to the destination. Raise it (SET GLOBAL max_allowed_packet = %d; and in my.cnf), then run the migration again",
				human(stmt), human(packet), packetFor(stmt))
		}
	}
	if reuse {
		return fmt.Sprintf("dump from attempt %d reused (%s, %d rows), still matches source counts", reused.Attempt, human(dirSize(dump)), rows), nil
	}
	return fmt.Sprintf("%s staged, %d rows, %s", human(dirSize(dump)), rows, matches), nil
}

// mayFreeze returns the check made before freezing MyDumper: a frozen
// MyDumper keeps its table locks, and the application's writes then wait for
// as long as it is frozen (lab: a site's updates stopped completely).
func (r *Runner) mayFreeze(logPath string) func() bool {
	safe, logged := false, false
	return func() bool {
		if !safe {
			safe = FreezeSafe(r.job.LockMode, logPath)
		}
		if !safe && !logged {
			logged = true
			r.Log.Info("throttle: the source is busy, but mydumper is not paused while it may hold table locks", "lock_mode", r.job.LockMode)
		}
		return safe
	}
}

func (r *Runner) restore(ctx context.Context) (string, error) {
	var notes []string
	adjusted := false
	// A previous attempt may have adjusted the schema files already; their
	// changes are recorded so this attempt reports them and still knows the
	// files differ from what MyDumper wrote.
	if b, err := os.ReadFile(filepath.Join(r.Dir, SchemaAdjustedFile)); err == nil && len(b) > 0 {
		adjusted = true
		notes = append(notes, "schema adjusted: "+string(b))
	}
	mariadb := r.job.SourceFlavor == "mysql" && r.job.DestinationFlavor == "mariadb"
	if mariadb || len(r.job.CollationMap) > 0 {
		supported, err := DestinationCollations(ctx, &r.job, r.secrets)
		if err != nil {
			return "", err
		}
		fixes, err := AdjustSchema(filepath.Join(r.Dir, DumpDir), mariadb, func(c string) bool { return supported[strings.ToLower(c)] }, r.job.CollationMap)
		if err != nil {
			return "", fmt.Errorf("adjust the schema for MariaDB: %w. Nothing has been written to the destination yet", err)
		}
		if s := fixes.String(); s != "" {
			adjusted = true
			r.Log.Info("schema adjusted", "changes", s)
			notes = append(notes, "schema adjusted: "+s)
			if err := os.WriteFile(filepath.Join(r.Dir, SchemaAdjustedFile), []byte(s), 0o600); err != nil {
				return "", err
			}
		}
	}
	if r.prev != nil && r.prev.RestoreBegan() {
		return r.resumeRestore(ctx, notes)
	}
	r.mu.Lock()
	r.state.RestoreStarted = true
	r.mu.Unlock()
	r.save()
	if err := r.runMyLoader(ctx, MyLoaderArgs(&r.job, defaultsFD, filepath.Join(r.Dir, DumpDir), adjusted)); err != nil {
		return "", err
	}
	return r.finishRestore(ctx, notes)
}

// runMyLoader runs MyLoader and explains a failure.
func (r *Runner) runMyLoader(ctx context.Context, args []string) error {
	logPath := filepath.Join(r.Dir, "restore.log")
	var stall *stallWatch
	code, err := r.tool(ctx, "myloader", args, r.destinationConf, logPath, func(p *os.Process) func() {
		stall = r.watchStall("destination", r.job.Destination, r.secrets.DestinationPassword, p)
		return stall.start(ctx)
	})
	if err != nil {
		return err
	}
	if err := stall.err("myloader", "destination"); err != nil {
		return err
	}
	// MyLoader must exit 0: unlike MyDumper it has no known harmless non-zero exit.
	failure := CheckToolOutput(code, logPath)
	if failure == nil && code != 0 {
		failure = fmt.Errorf("myloader exited with code %d", code)
	}
	if failure != nil {
		if line, _ := firstMatch(logPath, "Duplicate entry"); line != "" && len(r.job.CollationMap) > 0 {
			line = line[strings.Index(line, "Duplicate entry"):]
			return fmt.Errorf("a unique index treats two values as equal under the converted collation that the source kept apart (--convert-collations, F28): %s. Change one of the values on the source, or migrate into a server that has the original collation (see restore.log)", strings.TrimSpace(line))
		}
		return explainRestoreFailure(failure, logPath)
	}
	return nil
}

// finishRestore gives triggers, routines and events back their source
// sql_mode (F27) and joins the stage's notes.
func (r *Runner) finishRestore(ctx context.Context, notes []string) (string, error) {
	n, err := RestoreObjectModes(ctx, &r.job, r.secrets)
	if err != nil {
		return "", err
	}
	if n > 0 {
		notes = append(notes, fmt.Sprintf("%d trigger(s)/routine(s)/event(s) given back their source sql_mode", n))
	}
	return strings.Join(notes, "; "), nil
}

// explainRestoreFailure turns MyLoader errors with a known cause into a
// plain explanation and a fix. MyLoader often reports only the last symptom
// (e.g. "Lost connection"), so the whole log is searched.
func explainRestoreFailure(err error, logPath string) error {
	known := []struct{ needle, explanation string }{
		{"max_allowed_packet", "a row or statement is larger than the destination's max_allowed_packet (F7). Raise it on the destination (SET GLOBAL max_allowed_packet = 1073741824; and in my.cnf), then run the migration again with --overwrite"},
		{"can't be set to the value of", "the destination rejected a sql_mode value from the source (F18)"},
		{"definer does not exist", "an object's owner does not exist on the destination (F6); run again with --definers reown"},
		{"Unknown option 'ENCRYPTION'", "a table is encrypted on MySQL (ENCRYPTION='Y'), which MariaDB writes differently (ENCRYPTED=YES, with a key management plugin) (F25). Decrypt it on the source (ALTER TABLE … ENCRYPTION='N') or set up encryption on the destination and create the table there first"},
		{"Unknown collation", "the destination doesn't know a collation the dump uses (F25); TugDB replaces MySQL's utf8mb4_0900_ai_ci for views, triggers and routines, but tables need a collation the destination has. Run tug plan for details"},
	}
	for _, k := range known {
		if line, _ := firstMatch(logPath, k.needle); line != "" {
			return fmt.Errorf("%s (see restore.log): %w", k.explanation, err)
		}
	}
	return fmt.Errorf("%w (see restore.log)", err)
}

func (r *Runner) verify(ctx context.Context) (string, error) {
	th := r.throttle("verify")
	stop := th.Start(ctx)
	detail, err := r.verifyWith(ctx, th)
	stop()
	return withPauses(detail, th), err
}

func (r *Runner) verifyWith(ctx context.Context, th *throttle.Throttle) (string, error) {
	v, err := RunVerify(ctx, &r.job, r.secrets, th.Wait, r.sourceChanged)
	if err != nil {
		return "", err
	}
	r.mu.Lock()
	r.state.Verify = v
	r.mu.Unlock()
	if changed, only := v.OnlySourceChanged(); only {
		if err := checkChangedTables(v, r.dumped); err != nil {
			return "", err
		}
		r.mu.Lock()
		r.state.SourceChanged = changed
		r.mu.Unlock()
		how := "identical (checksum)"
		if v.Level == "quick" {
			how = "with the same number of rows (quick: content not compared)"
		}
		return fmt.Sprintf("%d of %d tables %s, all objects present; changed on the source since the copy began, so not verified: %s",
			len(v.Tables)-len(changed), len(v.Tables), how, strings.Join(changed, ", ")), nil
	}
	if !v.Passed {
		msg := "verification failed: " + v.Describe()
		if r.job.LockMode == LockNone {
			msg += ". The copy ran without locks: if the application was writing during the migration, that alone explains differences; stop writes and run again"
		}
		return "", errors.New(msg)
	}
	var rows int64
	for _, t := range v.Tables {
		rows += t.DestRows
	}
	extras := ""
	if x := v.Extras(); x != "" {
		extras = "; only on the destination, left alone: " + x
	}
	if v.Level == "quick" {
		return fmt.Sprintf("%d tables, %d rows, all objects present (quick: content not compared)%s", len(v.Tables), rows, extras), nil
	}
	return fmt.Sprintf("%d tables, %d rows, content identical (checksum), all objects present%s", len(v.Tables), rows, extras), nil
}

func (r *Runner) cleanup(context.Context) (string, error) {
	if r.job.KeepStaging {
		return "staged dump kept (--keep-staging)", nil
	}
	if err := os.RemoveAll(filepath.Join(r.Dir, DumpDir)); err != nil {
		return "", err
	}
	os.RemoveAll(filepath.Join(r.Dir, "tmp"))
	return "staged dump deleted", nil
}

// defaultsFD is how a tool opens the option file it inherits (tool): the
// first extra file of a process is descriptor 3.
const defaultsFD = "/proc/self/fd/3"

// deletedFile returns an open file holding content, already deleted from the
// disk. The system frees it when the last process using it ends, so passwords
// aren't left behind even if the runner is killed.
func deletedFile(dir, content string) (*os.File, error) {
	f, err := os.CreateTemp(dir, ".conf-*") // mode 0600
	if err != nil {
		return nil, err
	}
	// Delete before writing: the password never has a name on the disk.
	if err := os.Remove(f.Name()); err != nil {
		f.Close()
		return nil, err
	}
	if _, err := f.WriteString(content); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

// tool runs an external program with its output in logPath and returns its
// exit code. The program reads conf, its option file, from defaultsFD. onStart, if set, is called with the started process and returns
// a function called when it has ended.
func (r *Runner) tool(ctx context.Context, name string, args []string, conf, logPath string, onStart func(*os.Process) func()) (int, error) {
	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	r.Log.Info("running", "tool", name, "args", strings.Join(args, " "))
	// Keep the tools' temporary files (MyLoader leaves empty folders behind
	// when it crashes) inside the run folder instead of the server's /tmp.
	tmp := filepath.Join(r.Dir, "tmp")
	if err := os.MkdirAll(tmp, 0o700); err != nil {
		return 0, err
	}
	cmd := exec.CommandContext(ctx, name, args...)
	if name == "mydumper" {
		// If the runner is killed, MyDumper must not stay behind, least of all
		// frozen with its locks held. The kernel ties this to the thread that
		// started it, so keep that thread until MyDumper has ended.
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		dieWithParent(cmd)
	}
	cf, err := deletedFile(r.Dir, conf)
	if err != nil {
		return 0, fmt.Errorf("write the option file for %s: %w", name, err)
	}
	defer cf.Close()
	cmd.ExtraFiles = []*os.File{cf}
	cmd.Env = append(os.Environ(), "TMPDIR="+tmp)
	cmd.Stdout, cmd.Stderr = f, f
	if err := cmd.Start(); err != nil {
		return 0, fmt.Errorf("start %s: %w", name, err)
	}
	ended := func() {}
	if onStart != nil {
		ended = onStart(cmd.Process)
	}
	err = cmd.Wait()
	ended()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return exit.ExitCode(), nil
	}
	if err != nil {
		return 0, fmt.Errorf("start %s: %w", name, err)
	}
	return 0, nil
}

// watchStall prepares the watch over a tool that works on one database.
func (r *Runner) watchStall(side string, e Endpoint, password string, p *os.Process) *stallWatch {
	return &stallWatch{
		after: StallAfter, poll: stallPoll,
		probe: func(ctx context.Context) (serverSign, error) { return probeServer(ctx, side, e, password) },
		kill: func() {
			r.Log.Error("no sign of life: stopping the tool", "side", side)
			p.Kill()
		},
	}
}

// watchSize records the staged dump size while extraction runs.
func (r *Runner) watchSize(dir string) (stop func()) {
	done := make(chan struct{})
	go func() {
		t := time.NewTicker(2 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-t.C:
				r.mu.Lock()
				r.state.StagingBytes = dirSize(dir)
				r.mu.Unlock()
				r.save()
			}
		}
	}()
	return func() {
		close(done)
		r.mu.Lock()
		r.state.StagingBytes = dirSize(dir)
		r.mu.Unlock()
	}
}

func (r *Runner) begin(name string) {
	r.mu.Lock()
	now := time.Now().UTC()
	st := r.state.Stage(name)
	st.Status, st.Started = "running", &now
	r.mu.Unlock()
	r.Log.Info("stage started", "stage", name)
	r.save()
}

func (r *Runner) end(name, detail string, err error) {
	r.mu.Lock()
	now := time.Now().UTC()
	st := r.state.Stage(name)
	st.Finished, st.Detail = &now, detail
	if err != nil {
		st.Status, st.Error = "failed", err.Error()
	} else {
		st.Status = "done"
	}
	r.mu.Unlock()
	if err != nil {
		r.Log.Error("stage failed", "stage", name, "err", err)
	} else {
		r.Log.Info("stage done", "stage", name, "detail", detail)
	}
	r.save()
}

func (r *Runner) warn(msg string) {
	r.mu.Lock()
	r.state.Warnings = append(r.state.Warnings, msg)
	r.mu.Unlock()
	r.Log.Warn(msg)
	r.save()
}

// save writes the state file. Several goroutines call it (stages, the size
// watcher, the throttle).
func (r *Runner) save() {
	r.saveMu.Lock()
	defer r.saveMu.Unlock()
	r.mu.Lock()
	r.state.UpdatedAt = time.Now().UTC()
	snapshot := r.state
	snapshot.Stages = slices.Clone(r.state.Stages)
	snapshot.Warnings = slices.Clone(r.state.Warnings)
	r.mu.Unlock()
	if err := WriteJSON(filepath.Join(r.Dir, StateFile), snapshot); err != nil {
		r.Log.Error("write state", "err", err)
	}
}

// removeOldConf deletes the option files with passwords that TugDB up to
// v1.0.0-rc.2 left in the run folder when its runner was killed.
func (r *Runner) removeOldConf() {
	os.Remove(filepath.Join(r.Dir, "source.cnf"))
	os.Remove(filepath.Join(r.Dir, "destination.cnf"))
}

func packetFor(n int64) int64 {
	s := int64(64 << 20)
	for s < n {
		s *= 2
	}
	return s
}

func dirSize(dir string) int64 {
	var n int64
	filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if info, err := d.Info(); err == nil {
				n += info.Size()
			}
		}
		return nil
	})
	return n
}

func human(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}
