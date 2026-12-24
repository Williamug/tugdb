package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/williamug/tugdb/internal/app"
	"github.com/williamug/tugdb/internal/connection"
	"github.com/williamug/tugdb/internal/database"
	"github.com/williamug/tugdb/internal/migrate"
	"github.com/williamug/tugdb/internal/planner"
	"github.com/williamug/tugdb/internal/remote"
	"github.com/williamug/tugdb/internal/runner"
	"github.com/williamug/tugdb/internal/secrets"
	"github.com/williamug/tugdb/internal/state/sqlite"
	"github.com/williamug/tugdb/internal/throttle"
	"github.com/williamug/tugdb/internal/verify"
)

func newMigrateCmd(e *env) *cobra.Command {
	var (
		opts        migrate.Options
		yes         bool
		detach      bool
		verifyLevel string
		// convertCollations: collations the destination lacks become their
		// closest equivalent (F28).
		convertCollations bool
		// maxLoad: pause work on the source while it runs more queries
		// than this (F16); "" is the default, "off" disables it.
		maxLoad string
	)
	cmd := &cobra.Command{
		Use:   "migrate <source> <destination>",
		Short: "Copy a database to another server, through a runner on the server",
		Long: `Plan the migration, then copy the source database to the destination.

The work runs on a server, not on this computer: the destination's SSH host
by default, else the source's. TugDB copies itself there, starts a detached
runner, and follows its progress. Ctrl-C only detaches; the migration keeps
going. Reattach with 'tug status <id>' and 'tug logs <id>'.

The migration stops before copying anything if the plan has blockers, and it
asks before writing to the destination.`,
		Example: `  tug migrate cpanel vps
  tug migrate cpanel vps --definers reown --yes
  tug migrate old new --overwrite --detach
  tug migrate shop vps --max-load 50`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			if _, err := throttle.ParseLimit(maxLoad, 0); err != nil {
				return err
			}
			srcName, dstName := args[0], args[1]
			if srcName == dstName {
				return errors.New("source and destination are the same connection")
			}
			if verifyLevel != verify.Checksum && verifyLevel != verify.Quick {
				return fmt.Errorf("--verify must be %s or %s, not %q", verify.Checksum, verify.Quick, verifyLevel)
			}
			srcConn, err := e.store.GetConnection(ctx, srcName)
			if err != nil {
				return err
			}
			dstConn, err := e.store.GetConnection(ctx, dstName)
			if err != nil {
				return err
			}

			// 1. Plan. Blockers stop everything before any data moves.
			fmt.Fprintf(e.errOut, "Planning %s → %s…\n", srcName, dstName)
			src, dst, same, err := e.inspectPair(ctx, srcName, dstName)
			if err != nil {
				return err
			}
			in := e.planInput(ctx, srcName, src, dst)
			in.ConvertCollations, in.SameDatabase = convertCollations, same
			a := planner.Assess(in)
			if !a.Feasible {
				renderAssessment(e.out, srcName, dstName, src, dst, a)
				return exitError{code: 2, msg: fmt.Sprintf("not migrating: the plan has %d blocker(s)", a.Count(planner.Blocker))}
			}
			definers, err := migrate.Gate(a, opts)
			if err != nil {
				return err
			}
			place, err := migrate.Place(srcConn, dstConn)
			if err != nil {
				return err
			}
			locking := migrate.LockMode(src)
			workers := opts.Workers
			if workers == 0 {
				workers = a.Workers
			}
			limit, _ := throttle.ParseLimit(maxLoad, src.ThreadsRunning)

			// 2. Show exactly what will happen, then ask.
			renderMigrationSummary(e.out, srcName, dstName, src, dst, a, place, locking, definers, workers, opts.Overwrite, limit)
			if !yes {
				ok, err := confirm(cmd.InOrStdin(), e.errOut, "Start the migration?")
				if err != nil {
					return err
				}
				if !ok {
					return errors.New("cancelled")
				}
			}

			// 3. Deploy and start the runner.
			srcSec, err := e.loadSecrets(srcConn)
			if err != nil {
				return err
			}
			dstSec, err := e.loadSecrets(dstConn)
			if err != nil {
				return err
			}
			viaConn := dstConn
			if place.Via == srcConn.Name {
				viaConn = srcConn
			}
			viaSec, err := e.loadSecrets(viaConn)
			if err != nil {
				return err
			}
			host, err := remote.Dial(ctx, place.SSH, viaSec.SSHPassphrase)
			if err != nil {
				return fmt.Errorf("connect to runner server: %w", err)
			}
			defer host.Close()
			server := &migrate.Server{Host: host}

			fmt.Fprintf(e.errOut, "Deploying the runner to %s…\n", host.Name)
			goos, goarch, err := server.Arch(ctx)
			if err != nil {
				return err
			}
			local, err := migrate.LocalRunnerBinary(goos, goarch)
			if err != nil {
				return err
			}
			bin, err := server.Deploy(ctx, local)
			if err != nil {
				return err
			}

			now := time.Now().UTC()
			job := &runner.Job{
				ID: migrate.NewID(now), CreatedAt: now, Version: app.Version,
				Source: place.Source, Destination: place.Destination,
				SourceFlavor: string(src.Flavor), DestinationFlavor: string(dst.Flavor),
				CollationMap: collationMap(convertCollations, src, dst),
				Workers:      workers, LockMode: locking.Mode, Definers: definers, MaxLoad: limit,
				SkipDDLLocks: locking.SkipDDLLocks, NonTransactional: locking.NonTransactional,
				Overwrite: opts.Overwrite, KeepStaging: opts.KeepStaging, VerifyLevel: verifyLevel,
				SourceBytes: src.TotalBytes(),
				HasRoutines: src.Procedures+src.Functions+src.Events > 0, HasTriggers: src.Triggers > 0, HasViews: src.Views > 0,
			}
			for _, t := range src.Tables {
				job.SourceTables = append(job.SourceTables, t.Name)
			}
			if err := job.Validate(); err != nil {
				return err
			}

			rec := &sqlite.Migration{ID: job.ID, Source: srcName, Destination: dstName, Strategy: string(a.Strategy),
				Status: runner.StatusRunning, StartedAt: &now,
				Config: sqlite.MigrationConfig{RunnerVia: place.Via, RunnerHost: host.Name, RunnerBin: bin,
					LockMode: locking.Mode, Definers: definers, Overwrite: opts.Overwrite, Workers: workers}}
			if err := e.store.CreateMigration(ctx, rec); err != nil {
				return err
			}
			if _, err := server.Start(ctx, bin, job, runner.Secrets{SourcePassword: srcSec.Password, DestinationPassword: dstSec.Password}); err != nil {
				e.store.UpdateMigrationStatus(ctx, job.ID, runner.StatusFailed, nil)
				return err
			}
			fmt.Fprintf(e.out, "\nMigration %s started on %s.\n", job.ID, host.Name)

			if detach {
				fmt.Fprintf(e.out, "Detached. Follow it with: %s status %s --follow\n", app.Binary, job.ID)
				return nil
			}
			return e.follow(ctx, server, job.ID)
		},
	}
	f := cmd.Flags()
	f.BoolVarP(&yes, "yes", "y", false, "do not ask for confirmation")
	f.BoolVar(&opts.Overwrite, "overwrite", false, "replace tables that already exist on the destination (required when it is not empty)")
	f.StringVar(&opts.Definers, "definers", "", "owners of views, triggers and routines: reown (restore user owns them) or keep (owners must exist on the destination)")
	f.IntVar(&opts.Workers, "workers", 0, "parallel workers (default: from the plan)")
	f.BoolVar(&opts.KeepStaging, "keep-staging", false, "keep the staged dump on the server after a verified migration")
	f.BoolVar(&detach, "detach", false, "start the migration and return without following it")
	f.BoolVar(&convertCollations, "convert-collations", false, "convert collations the destination lacks (MySQL 8's utf8mb4_0900_ai_ci on older MariaDB) to their closest equivalent; tug plan --convert-collations shows what changes")
	f.StringVar(&maxLoad, "max-load", "", "pause work on the source while it runs more than this many queries (not counting the migration's own); off to disable (default: 25, or 20% above the source's load if higher)")
	f.StringVar(&verifyLevel, "verify", verify.Checksum, "verification after the restore: checksum (every row's content) or quick (row counts only, for very large databases)")
	return cmd
}

func renderMigrationSummary(w io.Writer, srcName, dstName string, src, dst *database.Inventory, a *planner.Assessment,
	p *migrate.Placement, locking migrate.Locking, definers string, workers int, overwrite bool, maxLoad int) {
	fmt.Fprintln(w)
	fmt.Fprintf(w, "Source       %s: %s %s, %s, %d tables  (%s)\n", srcName, src.Flavor, src.Version, humanBytes(a.SourceBytes), a.SourceTables, p.Source)
	fmt.Fprintf(w, "Destination  %s: %s %s  (%s)\n", dstName, dst.Flavor, dst.Version, p.Destination)
	fmt.Fprintf(w, "Runs on      %s@%s:%d: %s\n", p.SSH.User, p.SSH.Host, p.SSH.Port, p.Reason)
	fmt.Fprintf(w, "Snapshot     %s\n", locking.Explanation)
	fmt.Fprintf(w, "Objects      views, triggers, routines and events included; owners: %s\n", map[string]string{
		runner.DefinersKeep:  "kept as on the source",
		runner.DefinersReown: "re-owned by the destination user",
	}[definers])
	if m := collationMap(true, src, dst); len(m) > 0 && hasConversion(a) {
		var pairs []string
		for from, to := range m {
			pairs = append(pairs, from+" → "+to)
		}
		slices.Sort(pairs)
		fmt.Fprintf(w, "Collations   converted: %s (--convert-collations)\n", strings.Join(pairs, ", "))
	}
	if dropped := removedModes(src, dst); len(dropped) > 0 {
		fmt.Fprintf(w, "sql_mode     %s left out of triggers' and routines' sql_mode (MySQL 8 rejects it; no effect on data)\n", strings.Join(dropped, ", "))
	}
	fmt.Fprintf(w, "Workers      %d\n", workers)
	if maxLoad > 0 {
		fmt.Fprintf(w, "Throttle     work on the source pauses while it runs more than %d queries (now: %d; --max-load)\n", maxLoad, src.ThreadsRunning)
		if locking.Mode == runner.LockNone {
			fmt.Fprintln(w, "             except the copy itself: pausing it would block writes to the non-InnoDB tables")
		}
	} else {
		fmt.Fprintf(w, "Throttle     off (--max-load off): the source is read at full speed however busy it is\n")
	}
	if overwrite {
		fmt.Fprintf(w, "Overwrite    YES: existing tables with the same names in %q are dropped and replaced\n", dst.Database)
	}
	if n := a.Count(planner.Warning); n > 0 {
		fmt.Fprintf(w, "Warnings     %d (run `%s plan %s %s` for details)\n", n, app.Binary, srcName, dstName)
	}
	fmt.Fprintln(w, "\nThe source is only read. A fresh backup of the source is still recommended.")
}

// hasConversion reports whether the plan agreed to convert collations.
func hasConversion(a *planner.Assessment) bool {
	for _, f := range a.Findings {
		if f.Code == "compat.collation_converted" {
			return true
		}
	}
	return false
}

// collationMap is the table collation conversion the runner applies, when
// the user asked for it.
func collationMap(convert bool, src, dst *database.Inventory) map[string]string {
	if !convert {
		return nil
	}
	m, _ := planner.CollationConversions(src, dst)
	if len(m) == 0 {
		return nil
	}
	return m
}

// removedModes lists the source sql_mode values MySQL 8 removed that are
// left out on the way to it (F18).
func removedModes(src, dst *database.Inventory) []string {
	if !planner.RemovedModesApply(dst) {
		return nil
	}
	_, dropped := planner.StripRemovedModes(src.SQLMode)
	return dropped
}

// follow shows the runner's progress until it finishes. Ctrl-C detaches.
func (e *env) follow(ctx context.Context, server *migrate.Server, id string) error {
	return e.followAttempt(ctx, server, id, 0)
}

// followAttempt follows a migration, ignoring the state file until attempt
// minAttempt or later has written it: right after a resume, the file still
// describes the previous attempt.
func (e *env) followAttempt(ctx context.Context, server *migrate.Server, id string, minAttempt int) error {
	began := time.Now()
	fmt.Fprintf(e.errOut, "Following progress (Ctrl-C detaches; the migration keeps running).\n\n")
	shown := map[string]string{}
	var throttled string
	var lastBytes int64
	lastBytesAt := time.Time{}
	for {
		st, err := server.State(ctx, id)
		switch {
		case ctx.Err() != nil:
			fmt.Fprintf(e.out, "\nDetached. %s is still running on the server.\nReattach: %s status %s --follow\n", id, app.Binary, id)
			return nil
		case errors.Is(err, migrate.ErrNoState):
		case err != nil:
			return fmt.Errorf("lost track of %s: %w. It may still be running on the server; check with: %s status %s --follow", id, err, app.Binary, id)
		case max(st.Attempt, 1) < minAttempt:
			// The new attempt hasn't written its state yet.
			if time.Since(began) > time.Minute {
				return fmt.Errorf("the resumed runner has not reported after a minute; see %s logs %s", app.Binary, id)
			}
		default:
			// A pause that ended is shown before the stage it let finish; a
			// new pause after the stage it holds up.
			if throttled != "" && st.Throttled != throttled {
				fmt.Fprintf(e.out, "      resumed\n")
				throttled = ""
			}
			for i, s := range st.Stages {
				if shown[s.Name] == s.Status || s.Status == "pending" {
					continue
				}
				shown[s.Name] = s.Status
				renderStage(e.out, i+1, len(st.Stages), s)
			}
			if st.Throttled != "" && st.Throttled != throttled && st.Status == runner.StatusRunning {
				fmt.Fprintf(e.out, "      %s\n", st.Throttled)
				throttled = st.Throttled
			}
			if st.Stage("extract").Status == "running" && st.StagingBytes != lastBytes && time.Since(lastBytesAt) > 5*time.Second {
				fmt.Fprintf(e.out, "      %s staged so far\n", humanBytes(st.StagingBytes))
				lastBytes, lastBytesAt = st.StagingBytes, time.Now()
			}
			if st.Status != runner.StatusRunning {
				e.store.UpdateMigrationStatus(context.WithoutCancel(ctx), id, st.Status, st.FinishedAt)
				renderResult(e.out, st)
				switch st.Status {
				case runner.StatusFailed:
					return exitError{code: 1, msg: "migration failed"}
				case runner.StatusCopied:
					return exitError{code: 3, msg: "not completed: the source changed during the copy"}
				}
				return nil
			}
		}
		select {
		case <-ctx.Done():
		case <-time.After(time.Second):
		}
	}
}

func renderStage(w io.Writer, n, total int, s runner.StageState) {
	mark := map[string]string{"running": "…", "done": "✓", "failed": "✗", "skipped": "-"}[s.Status]
	line := fmt.Sprintf("[%d/%d] %-9s %s", n, total, s.Name, mark)
	if s.Status == "done" && s.Started != nil && s.Finished != nil {
		line += fmt.Sprintf("  %s", s.Finished.Sub(*s.Started).Round(100*time.Millisecond))
	}
	if s.Detail != "" {
		line += "  " + s.Detail
	}
	fmt.Fprintln(w, line)
	if s.Error != "" {
		fmt.Fprintf(w, "      %s\n", s.Error)
	}
}

func renderResult(w io.Writer, st *runner.State) {
	fmt.Fprintln(w)
	for _, warn := range st.Warnings {
		fmt.Fprintf(w, "Warning: %s\n", warn)
	}
	if v := st.Verify; v != nil {
		renderVerify(w, v)
	}
	switch st.Status {
	case runner.StatusCompleted:
		fmt.Fprintf(w, "\nMigration %s completed.\n", st.ID)
	case runner.StatusCopied:
		fmt.Fprintf(w, "\nMigration %s copied, but the source changed during the copy.\n", st.ID)
		fmt.Fprintf(w, "Not verified, because they changed: %s. Everything else is.\n", strings.Join(st.SourceChanged, ", "))
		fmt.Fprintln(w, "This is fine for a rehearsal. For the real move, stop the application's writes and migrate again with --overwrite.")
	case runner.StatusFailed:
		fmt.Fprintf(w, "\nMigration %s FAILED: %s\n", st.ID, st.Error)
		fmt.Fprintln(w, "The source was not changed.")
		if r := st.Stage("restore"); r != nil && r.Status != "pending" && r.Status != "skipped" {
			fmt.Fprintln(w, "The destination may hold a partial copy.")
		}
		if st.StagingBytes > 0 && st.Stage("cleanup").Status != "done" {
			fmt.Fprintf(w, "The staged dump (%s) was kept on the server in %s. Once you don't need it, delete it with: %s clean %s\n", humanBytes(st.StagingBytes), runner.RunDir(st.ID), app.Binary, st.ID)
		}
		fmt.Fprintf(w, "Logs: %s logs %s  (tool output: --tool extract|restore)\n", app.Binary, st.ID)
		fmt.Fprintf(w, "Fix the cause, then continue from what was finished: %s resume %s\n", app.Binary, st.ID)
	}
}

// renderVerify prints a verification result.
func renderVerify(w io.Writer, v *verify.Result) {
	fmt.Fprintf(w, "Verification (%s): ", v.Level)
	if v.Passed {
		fmt.Fprintln(w, "passed")
	} else if _, only := v.OnlySourceChanged(); only {
		fmt.Fprintln(w, "not possible for every table")
	} else {
		fmt.Fprintln(w, "FAILED")
	}
	for _, o := range v.Objects {
		if p := o.Problem(); p != "" {
			fmt.Fprintf(w, "  %s\n", p)
		}
	}
	for _, t := range v.Tables {
		if !t.Match {
			fmt.Fprintf(w, "  %s\n", t.Problem())
		}
	}
	if len(v.MissingDefiners) > 0 {
		fmt.Fprintf(w, "  owners missing on destination: %s\n", strings.Join(v.MissingDefiners, ", "))
	}
	if x := v.Extras(); x != "" {
		fmt.Fprintf(w, "  Only on the destination, left alone: %s\n", x)
	}
	fmt.Fprintf(w, "  %s\n", v.Note)
}

// confirm asks a yes/no question on the terminal; the default is no.
func confirm(in io.Reader, out io.Writer, question string) (bool, error) {
	if f, ok := in.(*os.File); !ok || !term.IsTerminal(int(f.Fd())) {
		return false, errors.New("no terminal to confirm on: pass --yes to proceed without asking")
	}
	fmt.Fprintf(out, "%s [y/N] ", question)
	line, err := bufio.NewReader(in).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return false, err
	}
	answer := strings.ToLower(strings.TrimSpace(line))
	return answer == "y" || answer == "yes", nil
}

// runnerServer reconnects to the server a recorded migration runs on.
func (e *env) runnerServer(ctx context.Context, m *sqlite.Migration) (*migrate.Server, error) {
	via, err := e.store.GetConnection(ctx, m.Config.RunnerVia)
	if errors.Is(err, sqlite.ErrNotFound) {
		return nil, fmt.Errorf("%s ran on %s, reached through connection %q, which has been removed. Add it again under the same name to reach that server", m.ID, m.Config.RunnerHost, m.Config.RunnerVia)
	}
	if err != nil {
		return nil, fmt.Errorf("runner connection: %w", err)
	}
	if via.SSH == nil {
		return nil, fmt.Errorf("connection %q no longer has SSH settings", via.Name)
	}
	pp, err := e.secrets.Get(secrets.Key(via.Name, connection.SecretSSHPassphrase))
	if err != nil && !errors.Is(err, secrets.ErrNotFound) {
		return nil, err
	}
	host, err := remote.Dial(ctx, via.SSH, pp)
	if err != nil {
		return nil, err
	}
	return &migrate.Server{Host: host}, nil
}
