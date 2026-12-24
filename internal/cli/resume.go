package cli

import (
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/williamug/tugdb/internal/app"
	"github.com/williamug/tugdb/internal/migrate"
	"github.com/williamug/tugdb/internal/runner"
)

func newResumeCmd(e *env) *cobra.Command {
	var yes, detach bool
	cmd := &cobra.Command{
		Use:   "resume <migration-id>",
		Short: "Continue a failed or interrupted migration from what it finished",
		Long: `Start a failed or interrupted migration again on its server, keeping
what the previous attempt finished.

- The staged dump is reused if the previous attempt finished and checked it,
  after confirming the source still has the same rows. Otherwise the source
  is copied again.
- Each table on the destination is kept only if it is identical to the
  source: every row, its columns, indexes and foreign keys. Any other table is dropped
  and loaded again whole, together with the views, triggers and routines.
- Verification then runs as at the end of every migration.

Fix the cause first: the message of the failed attempt says what it was.`,
		Example: `  tug resume mig-20261220-201053-2350
  tug resume mig-20261220-201053-2350 --yes --detach`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			m, err := e.store.GetMigration(ctx, args[0])
			if err != nil {
				return err
			}
			server, err := e.runnerServer(ctx, m)
			if err != nil {
				return fmt.Errorf("connect to runner server: %w", err)
			}
			defer server.Host.Close()

			st, err := server.State(ctx, m.ID)
			switch {
			case errors.Is(err, migrate.ErrNoState):
				return fmt.Errorf("%s never started on %s; start a new migration with %s migrate", m.ID, m.Config.RunnerHost, app.Binary)
			case err != nil:
				return err
			case st.Status == runner.StatusCompleted:
				return fmt.Errorf("%s already completed; there is nothing to resume", m.ID)
			case st.Status == runner.StatusCopied:
				return fmt.Errorf("%s ended: everything was copied, but the source changed meanwhile. Stop the application's writes, then start a new migration with %s migrate %s %s --overwrite", m.ID, app.Binary, m.Source, m.Destination)
			case st.Status == runner.StatusRunning:
				return fmt.Errorf("%s is still running; follow it with: %s status %s --follow", m.ID, app.Binary, m.ID)
			}
			left, err := server.Leftovers(ctx, m.ID)
			if err != nil {
				return err
			}
			if len(left) > 0 {
				return fmt.Errorf("the previous attempt's runner stopped, but its tools are still working on the server (pid and name: %s). Wait for them to finish, or stop them (kill <pid>), then resume", strings.Join(left, "; "))
			}

			srcConn, err := e.store.GetConnection(ctx, m.Source)
			if err != nil {
				return err
			}
			dstConn, err := e.store.GetConnection(ctx, m.Destination)
			if err != nil {
				return err
			}
			srcSec, err := e.loadSecrets(srcConn)
			if err != nil {
				return err
			}
			dstSec, err := e.loadSecrets(dstConn)
			if err != nil {
				return err
			}

			renderResumeSummary(e, m.ID, m.Source, m.Destination, m.Config.RunnerHost, st)
			if !yes {
				ok, err := confirm(cmd.InOrStdin(), e.errOut, "Resume the migration?")
				if err != nil {
					return err
				}
				if !ok {
					return errors.New("cancelled")
				}
			}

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
			if _, err := server.Resume(ctx, bin, m.ID, runner.Secrets{SourcePassword: srcSec.Password, DestinationPassword: dstSec.Password}); err != nil {
				return err
			}
			e.store.UpdateMigrationStatus(ctx, m.ID, runner.StatusRunning, nil)
			fmt.Fprintf(e.out, "\nMigration %s resumed on %s.\n", m.ID, m.Config.RunnerHost)
			if detach {
				fmt.Fprintf(e.out, "Detached. Follow it with: %s status %s --follow\n", app.Binary, m.ID)
				return nil
			}
			return e.followAttempt(ctx, server, m.ID, max(st.Attempt, 1)+1)
		},
	}
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "do not ask for confirmation")
	cmd.Flags().BoolVar(&detach, "detach", false, "resume and return without following it")
	return cmd
}

// renderResumeSummary says where the previous attempt stopped and what
// resuming will reuse.
func renderResumeSummary(e *env, id, src, dst, host string, st *runner.State) {
	stopped := ""
	for _, s := range st.Stages {
		if s.Status == "failed" || s.Status == "running" {
			stopped = s.Name
			break
		}
	}
	reason := st.Error
	if reason == "" {
		reason = "interrupted"
	}
	w := e.out
	fmt.Fprintf(w, "Migration    %s: %s → %s\n", id, src, dst)
	fmt.Fprintf(w, "Runs on      %s\n", host)
	if stopped != "" {
		fmt.Fprintf(w, "Stopped in   %s: %s\n", stopped, reason)
	} else {
		fmt.Fprintf(w, "Stopped      %s\n", reason)
	}
	if ex := st.Stage("extract"); ex != nil && ex.Status == "done" && st.StagingBytes == 0 {
		fmt.Fprintf(w, "Dump         deleted from the server; the source is copied again\n")
	} else if ex != nil && ex.Status == "done" {
		fmt.Fprintf(w, "Dump         reused, once the source is confirmed to have the same rows\n")
	} else {
		fmt.Fprintf(w, "Dump         reused if the previous attempt finished and checked it; otherwise copied from the source again\n")
	}
	if r := st.Stage("restore"); r != nil && r.Status != "pending" && r.Status != "skipped" {
		fmt.Fprintf(w, "Destination  tables identical to the source (rows, columns, indexes, foreign keys) are kept; the others are dropped and loaded again\n")
	}
	fmt.Fprintf(w, "\nThe source is only read.\n")
}
