package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/sync/errgroup"

	"github.com/williamug/tugdb/internal/database"
	"github.com/williamug/tugdb/internal/database/mysql"
	"github.com/williamug/tugdb/internal/engines"
	"github.com/williamug/tugdb/internal/planner"
)

func newPlanCmd(e *env) *cobra.Command {
	var convert bool
	cmd := &cobra.Command{
		Use:   "plan <source> <destination>",
		Short: "Assess whether a migration is feasible and recommend a strategy (moves no data)",
		Long: `Inspect both connections, check compatibility, privileges and consistency
risks, and recommend a migration strategy. Nothing is written to either database.

Exit code 2 means the plan has blockers.`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			if args[0] == args[1] {
				return fmt.Errorf("source and destination are the same connection")
			}

			src, dst, same, err := e.inspectPair(ctx, args[0], args[1])
			if err != nil {
				return err
			}

			in := e.planInput(ctx, args[0], src, dst)
			in.ConvertCollations, in.SameDatabase = convert, same
			a := planner.Assess(in)

			if e.json {
				if err := printJSON(e.out, a); err != nil {
					return err
				}
			} else {
				renderAssessment(e.out, args[0], args[1], src, dst, a)
			}
			if !a.Feasible {
				return exitError{code: 2, msg: fmt.Sprintf("migration not feasible: %d blocker(s)", a.Count(planner.Blocker))}
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&convert, "convert-collations", false, "show the plan as if collations the destination lacks were converted to their closest equivalent (see tug migrate --convert-collations)")
	return cmd
}

// rowMeasureTimeout bounds the largest-row measurement, which reads the
// source's large columns once.
const rowMeasureTimeout = 60 * time.Second

// planInput builds the planner input, measuring the largest source row when
// the destination's packet limit is in doubt (F7).
func (e *env) planInput(ctx context.Context, srcName string, src, dst *database.Inventory) planner.Input {
	in := planner.Input{Source: src, Destination: dst, Tools: engines.DetectLocal(ctx)}
	if !planner.NeedsRowMeasurement(src, dst) {
		return in
	}
	tables := make([]string, 0, len(src.LargeObjects))
	for t := range src.LargeObjects {
		tables = append(tables, t)
	}
	sort.Strings(tables)
	fmt.Fprintf(e.errOut, "Measuring the largest rows in %s (the destination accepts smaller packets than the source; up to %s)…\n",
		strings.Join(tables, ", "), rowMeasureTimeout)
	mctx, cancel := context.WithTimeout(ctx, rowMeasureTimeout)
	defer cancel()
	_, conn, err := e.open(mctx, srcName)
	if err == nil {
		defer conn.Close()
		in.LargestRow, err = conn.LargestRow(mctx, src.LargeObjects)
	}
	if err != nil {
		in.LargestRow = nil
		in.RowMeasureError = err.Error()
		if errors.Is(err, context.DeadlineExceeded) {
			in.RowMeasureError = "it took longer than " + rowMeasureTimeout.String()
		}
	}
	return in
}

// inspectPair inspects two connections in parallel, and reports whether they
// lead to the same database.
func (e *env) inspectPair(ctx context.Context, srcName, dstName string) (src, dst *database.Inventory, same bool, err error) {
	var conns [2]*mysql.Conn
	var invs [2]*database.Inventory
	defer func() {
		for _, c := range conns {
			if c != nil {
				c.Close()
			}
		}
	}()
	g, gctx := errgroup.WithContext(ctx)
	for i, name := range []string{srcName, dstName} {
		g.Go(func() error {
			_, conn, err := e.open(gctx, name)
			if err != nil {
				return err
			}
			conns[i] = conn
			if invs[i], err = conn.Inspect(gctx); err != nil {
				return fmt.Errorf("%s: %w", name, err)
			}
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		return nil, nil, false, err
	}
	if same, err = mysql.SameDatabase(ctx, conns[0], conns[1]); err != nil {
		return nil, nil, false, fmt.Errorf("check that source and destination are different databases: %w", err)
	}
	return invs[0], invs[1], same, nil
}

func renderAssessment(w io.Writer, srcName, dstName string, src, dst *database.Inventory, a *planner.Assessment) {
	fmt.Fprintf(w, "Source       %s: %s %s, %s, %d tables\n", srcName, src.Flavor, src.Version, humanBytes(a.SourceBytes), a.SourceTables)
	fmt.Fprintf(w, "Destination  %s: %s %s, database %q %s\n", dstName, dst.Flavor, dst.Version, dst.Database,
		map[bool]string{true: "exists", false: "will be created"}[dst.DatabaseExists])
	fmt.Fprintln(w)

	sections := []struct {
		sev   planner.Severity
		title string
	}{
		{planner.Blocker, "Blockers"},
		{planner.Warning, "Warnings"},
		{planner.Info, "Notes"},
	}
	for _, s := range sections {
		if a.Count(s.sev) == 0 {
			continue
		}
		fmt.Fprintf(w, "%s:\n", s.title)
		for _, f := range a.Findings {
			if f.Severity != s.sev {
				continue
			}
			fmt.Fprintf(w, "  - %s\n", f.Message)
			if f.Hint != "" {
				fmt.Fprintf(w, "    → %s\n", f.Hint)
			}
		}
		fmt.Fprintln(w)
	}

	if a.Strategy != planner.StrategyNone {
		fmt.Fprintf(w, "Recommended strategy: %s (workers: %d)\n", a.Strategy, a.Workers)
		for _, r := range a.Reasons {
			fmt.Fprintf(w, "  - %s\n", r)
		}
		fmt.Fprintln(w)
	}
	if a.Feasible {
		fmt.Fprintln(w, "Assessment: feasible.")
	} else {
		fmt.Fprintf(w, "Assessment: NOT feasible (%d blocker(s)).\n", a.Count(planner.Blocker))
	}
}
