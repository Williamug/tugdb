package cli

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/williamug/tugdb/internal/app"
	"github.com/williamug/tugdb/internal/migrate"
	"github.com/williamug/tugdb/internal/runner"
	"github.com/williamug/tugdb/internal/state/sqlite"
)

// leftover is what one migration left on its server.
type leftover struct {
	ID      string `json:"id"`
	Status  string `json:"status"`
	Server  string `json:"server"`
	Bytes   int64  `json:"bytes"`
	Deleted bool   `json:"deleted"`
	// Kept says why it can't be deleted now, or is empty.
	Kept string `json:"kept,omitempty"`

	server *migrate.Server
}

func newCleanCmd(e *env) *cobra.Command {
	var all, yes bool
	cmd := &cobra.Command{
		Use:   "clean [migration-id...]",
		Short: "List or delete the dumps that past migrations left on their servers",
		Long: `A migration that fails keeps its dump on the server, so that it can be resumed.
That dump is a full copy of the data.

Without arguments, clean lists what the migrations started from this computer
left on their servers, and deletes nothing. With migration ids, or --all, it
deletes their dumps and temporary files, after asking.

Logs and history stay. A failed migration can still be resumed afterwards: its
source is then copied again. A migration that is still running is never touched.`,
		Example: `  tug clean
  tug clean mig-20261220-201053-2350
  tug clean --all --yes`,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			if all && len(args) > 0 {
				return errors.New("give migration ids or --all, not both")
			}
			var list []*sqlite.Migration
			if len(args) > 0 {
				for _, id := range args {
					m, err := e.store.GetMigration(ctx, id)
					if err != nil {
						return err
					}
					if !slices.ContainsFunc(list, func(x *sqlite.Migration) bool { return x.ID == m.ID }) {
						list = append(list, m)
					}
				}
			} else {
				var err error
				if list, err = e.store.ListMigrations(ctx); err != nil {
					return err
				}
			}

			found, unreachable, closeAll := e.findLeftovers(ctx, list)
			defer closeAll()
			for _, u := range unreachable {
				fmt.Fprintf(e.errOut, "Not checked: %s\n", u)
			}
			deleting := all || len(args) > 0

			var ready []*leftover
			var total int64
			for _, l := range found {
				if l.Kept == "" {
					ready = append(ready, l)
					total += l.Bytes
				}
			}
			if !e.json {
				renderLeftovers(e, found, len(unreachable) > 0)
			}
			failed := len(unreachable) > 0
			if deleting && len(ready) > 0 {
				if !yes {
					ok, err := confirm(cmd.InOrStdin(), e.errOut, fmt.Sprintf("Delete what %d migration(s) left (%s)?", len(ready), humanBytes(total)))
					if err != nil {
						return err
					}
					if !ok {
						return errors.New("cancelled")
					}
				}
				for _, l := range ready {
					// It may have been resumed while the question was open.
					if e.check(ctx, l); l.Kept != "" {
						failed = true
						fmt.Fprintf(e.errOut, "%s: not deleted, %s\n", l.ID, l.Kept)
						continue
					}
					if err := l.server.Discard(ctx, l.ID); err != nil {
						l.Kept, failed = err.Error(), true
						fmt.Fprintf(e.errOut, "%s: %v\n", l.ID, err)
						continue
					}
					l.Deleted = true
					if !e.json {
						fmt.Fprintf(e.out, "%s: deleted (%s)\n", l.ID, humanBytes(l.Bytes))
					}
				}
			}
			if e.json {
				if err := printJSON(e.out, found); err != nil {
					return err
				}
			} else if !deleting && len(ready) > 0 {
				fmt.Fprintf(e.out, "\n%s in total. Delete with %[2]s clean <id>, or all of it with %[2]s clean --all.\n", humanBytes(total), app.Binary)
			}
			// Asked for by id, but still running: say so in the exit code.
			if len(args) > 0 && len(ready) < len(found) {
				failed = true
			}
			if failed {
				return exitError{code: 1, msg: "not everything was checked or deleted; see above"}
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&all, "all", false, "delete what every ended migration started from this computer left")
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "do not ask for confirmation")
	return cmd
}

// findLeftovers asks each server what the migrations left there. Servers
// that can't be reached are described in unreachable.
func (e *env) findLeftovers(ctx context.Context, list []*sqlite.Migration) (found []*leftover, unreachable []string, closeAll func()) {
	var servers []*migrate.Server
	closeAll = func() {
		for _, s := range servers {
			s.Host.Close()
		}
	}
	found = []*leftover{}
	for _, group := range byServer(list) {
		problem := func(err error) {
			unreachable = append(unreachable, fmt.Sprintf("%d migration(s) on %s: %v", len(group), group[0].Config.RunnerHost, err))
		}
		server, err := e.runnerServer(ctx, group[0])
		if err != nil {
			problem(err)
			continue
		}
		servers = append(servers, server)
		staged, err := server.Staged(ctx)
		if err != nil {
			problem(err)
			continue
		}
		for _, m := range group {
			size, ok := staged[m.ID]
			if !ok {
				continue
			}
			l := &leftover{ID: m.ID, Status: m.Status, Server: m.Config.RunnerHost, Bytes: size, server: server}
			found = append(found, l)
			e.check(ctx, l)
		}
	}
	return found, unreachable, closeAll
}

// check asks the server whether what a migration left can be deleted now.
func (e *env) check(ctx context.Context, l *leftover) {
	st, err := l.server.State(ctx, l.ID)
	if err == nil {
		l.Status = st.Status
		e.store.UpdateMigrationStatus(ctx, l.ID, st.Status, st.FinishedAt)
	}
	var tools []string
	if err == nil || errors.Is(err, migrate.ErrNoState) {
		tools, err = l.server.Leftovers(ctx, l.ID)
	}
	l.Kept = whyKept(l.Status, tools, err)
}

// whyKept says why a migration's dump must not be deleted now, or is empty.
func whyKept(status string, tools []string, err error) string {
	switch {
	case err != nil:
		return "its state is unknown: " + err.Error()
	case status == runner.StatusRunning:
		return "still running"
	case len(tools) > 0:
		return "its tools are still working (pid and name: " + strings.Join(tools, "; ") + ")"
	}
	return ""
}

// byServer groups migrations by the server they ran on and the connection
// that leads there, in order of appearance.
func byServer(list []*sqlite.Migration) [][]*sqlite.Migration {
	var out [][]*sqlite.Migration
	index := map[[2]string]int{}
	for _, m := range list {
		k := [2]string{m.Config.RunnerVia, m.Config.RunnerHost}
		i, ok := index[k]
		if !ok {
			i = len(out)
			index[k] = i
			out = append(out, nil)
		}
		out[i] = append(out[i], m)
	}
	return out
}

func renderLeftovers(e *env, found []*leftover, partial bool) {
	if len(found) == 0 {
		if partial {
			fmt.Fprintln(e.out, "Nothing found where it could be checked.")
			return
		}
		fmt.Fprintln(e.out, "Nothing left on the servers.")
		return
	}
	tw := newTable(e.out)
	fmt.Fprintln(tw, "ID\tSTATUS\tSIZE\tSERVER\tNOTE")
	for _, l := range found {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", l.ID, l.Status, humanBytes(l.Bytes), l.Server, l.Kept)
	}
	tw.Flush()
}
