package cli

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"

	"github.com/spf13/cobra"

	"github.com/williamug/tugdb/internal/migrate"
	"github.com/williamug/tugdb/internal/runner"
)

func newStatusCmd(e *env) *cobra.Command {
	var follow bool
	cmd := &cobra.Command{
		Use:   "status [migration-id]",
		Short: "List migrations, or show one migration's progress from its server",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			if len(args) == 0 {
				return e.listMigrations(ctx)
			}
			m, err := e.store.GetMigration(ctx, args[0])
			if err != nil {
				return err
			}
			server, err := e.runnerServer(ctx, m)
			if err != nil {
				return err
			}
			defer server.Host.Close()
			if follow {
				return e.follow(ctx, server, m.ID)
			}
			st, err := server.State(ctx, m.ID)
			if errors.Is(err, migrate.ErrNoState) {
				fmt.Fprintf(e.out, "%s has not reported yet on %s.\n", m.ID, m.Config.RunnerHost)
				return nil
			}
			if err != nil {
				return err
			}
			e.store.UpdateMigrationStatus(ctx, m.ID, st.Status, st.FinishedAt)
			if e.json {
				return printJSON(e.out, st)
			}
			fmt.Fprintf(e.out, "Migration  %s: %s → %s\nRuns on    %s\nStatus     %s\n\n", m.ID, m.Source, m.Destination, m.Config.RunnerHost, st.Status)
			for i, s := range st.Stages {
				if s.Status != "pending" {
					renderStage(e.out, i+1, len(st.Stages), s)
				}
			}
			if st.Status == runner.StatusRunning && st.Throttled != "" {
				fmt.Fprintf(e.out, "      %s\n", st.Throttled)
			}
			if st.Status != runner.StatusRunning {
				renderResult(e.out, st)
			}
			return nil
		},
	}
	cmd.Flags().BoolVarP(&follow, "follow", "f", false, "keep following until the migration finishes")
	return cmd
}

func (e *env) listMigrations(ctx context.Context) error {
	list, err := e.store.ListMigrations(ctx)
	if err != nil {
		return err
	}
	if e.json {
		return printJSON(e.out, list)
	}
	if len(list) == 0 {
		fmt.Fprintln(e.out, "No migrations yet.")
		return nil
	}
	tw := newTable(e.out)
	fmt.Fprintln(tw, "ID\tSOURCE\tDESTINATION\tSTATUS\tSTARTED\tRUNS ON")
	for _, m := range list {
		started := ""
		if m.StartedAt != nil {
			started = m.StartedAt.Local().Format("2006-01-02 15:04")
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", m.ID, m.Source, m.Destination, m.Status, started, m.Config.RunnerHost)
	}
	tw.Flush()
	fmt.Fprintln(e.out, "\n(Status as last seen from this computer; `tug status <id>` asks the server.)")
	return nil
}

func newLogsCmd(e *env) *cobra.Command {
	var (
		follow bool
		tool   string
	)
	cmd := &cobra.Command{
		Use:   "logs <migration-id>",
		Short: "Show a migration's log from its server",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			file := runner.LogFile
			switch tool {
			case "":
			case "extract", "restore":
				file = tool + ".log"
			default:
				return fmt.Errorf("--tool must be extract or restore")
			}
			m, err := e.store.GetMigration(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			server, err := e.runnerServer(cmd.Context(), m)
			if err != nil {
				return err
			}
			defer server.Host.Close()
			return server.Logs(cmd.Context(), m.ID, file, follow, e.out)
		},
	}
	cmd.Flags().BoolVarP(&follow, "follow", "f", false, "keep streaming new log lines")
	cmd.Flags().StringVar(&tool, "tool", "", "show a tool's own output instead: extract (MyDumper) or restore (MyLoader)")
	return cmd
}

// newRunnerCmd is the server side, started by `tug migrate` over SSH.
func newRunnerCmd(e *env) *cobra.Command {
	cmd := &cobra.Command{
		Use:    "runner",
		Short:  "Server-side commands, started by migrate (not for direct use)",
		Hidden: true,
	}
	var (
		dir    string
		resume bool
	)
	run := &cobra.Command{
		Use:         "run",
		Short:       "Run the job in a run folder",
		Annotations: map[string]string{"no-state": "true"},
		Args:        cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			r := &runner.Runner{Dir: dir, Resume: resume, Log: slog.New(slog.NewTextHandler(os.Stdout, nil))}
			return r.Run(cmd.Context())
		},
	}
	run.Flags().StringVar(&dir, "dir", "", "run folder")
	run.MarkFlagRequired("dir")
	run.Flags().BoolVar(&resume, "resume", false, "continue the failed or interrupted migration in this folder")
	cmd.AddCommand(run)
	return cmd
}
