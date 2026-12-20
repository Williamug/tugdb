package cli

import (
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/williamug/tugdb/internal/throttle"
	"github.com/williamug/tugdb/internal/verify"
)

func newVerifyCmd(e *env) *cobra.Command {
	var (
		level   string
		workers int
		tables  []string
		maxLoad string
	)
	cmd := &cobra.Command{
		Use:   "verify <source> <destination>",
		Short: "Check that a destination database matches its source, row by row (reads only)",
		Long: `Compare a destination database with its source: tables, views, triggers,
routines, events, foreign keys, owners, exact row counts and, by default, a
checksum of every row's content.

Each server computes its own checksums; only the results travel, so large
tables are not copied to this computer. Tables with a numeric primary key
that differ are narrowed down to key ranges.

tug migrate runs this automatically after every migration. Use it to check a
copy again later, or a copy made some other way. Both databases are only read.
If the source is still being written to, differences are expected.

Exit code 1 means the databases differ.`,
		Example: `  tug verify cpanel vps
  tug verify cpanel vps --table orders --table customers
  tug verify old new --level quick`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			if args[0] == args[1] {
				return errors.New("source and destination are the same connection")
			}
			if level != verify.Checksum && level != verify.Quick {
				return fmt.Errorf("--level must be %s or %s, not %q", verify.Checksum, verify.Quick, level)
			}
			if _, err := throttle.ParseLimit(maxLoad, 0); err != nil {
				return err
			}
			_, src, err := e.open(ctx, args[0])
			if err != nil {
				return err
			}
			defer src.Close()
			_, dst, err := e.open(ctx, args[1])
			if err != nil {
				return err
			}
			defer dst.Close()

			// Throttle on the source's load (F16): each table waits while the
			// source runs more queries than the limit, not counting ours.
			var th *throttle.Throttle
			if mon, err := throttle.NewMonitor(ctx, src.DB); err != nil {
				fmt.Fprintf(e.errOut, "Throttling is off: the source's load can't be measured (%v).\n", err)
			} else if now, err := mon.Load(ctx); err != nil {
				fmt.Fprintf(e.errOut, "Throttling is off: the source's load can't be measured (%v).\n", err)
			} else if limit, _ := throttle.ParseLimit(maxLoad, now); limit > 0 {
				th = &throttle.Throttle{Loader: mon, Limit: limit, OnChange: func(paused bool, load int) {
					if paused {
						fmt.Fprintf(e.errOut, "Paused: the source is busy (%d queries running; limit %d).\n", load, limit)
					} else {
						fmt.Fprintln(e.errOut, "Resumed: the source is quieter.")
					}
				}}
			}
			stop := th.Start(ctx)
			fmt.Fprintf(e.errOut, "Comparing %s → %s (%s)…\n", args[0], args[1], level)
			r, err := verify.Compare(ctx,
				verify.Side{DB: src.DB, Database: src.Database},
				verify.Side{DB: dst.DB, Database: dst.Database},
				verify.Options{Level: level, Workers: workers, Tables: tables, Wait: th.Wait})
			stop()
			if s := th.Summary(); s != "" {
				fmt.Fprintf(e.errOut, "Verification %s.\n", s)
			}
			if err != nil {
				return err
			}
			if e.json {
				if err := printJSON(e.out, r); err != nil {
					return err
				}
			} else {
				tw := newTable(e.out)
				fmt.Fprintln(tw, "TABLE\tSOURCE ROWS\tDESTINATION ROWS\tCONTENT")
				for _, t := range r.Tables {
					content := t.Content
					switch {
					case !t.Destination:
						content = "missing on destination"
					case t.SourceRows != t.DestRows:
						content = "row counts differ"
					case t.Columns != "":
						content = "columns differ"
					case content == "":
						content = "not compared (quick)"
					}
					fmt.Fprintf(tw, "%s\t%d\t%d\t%s\n", t.Name, t.SourceRows, t.DestRows, content)
				}
				tw.Flush()
				fmt.Fprintln(e.out)
				renderVerify(e.out, r)
			}
			if !r.Passed {
				return exitError{code: 1, msg: "the databases differ"}
			}
			return nil
		},
	}
	f := cmd.Flags()
	f.StringVar(&level, "level", verify.Checksum, "checksum (every row's content) or quick (row counts and objects)")
	f.IntVar(&workers, "workers", 4, "tables compared in parallel")
	f.StringArrayVar(&tables, "table", nil, "compare only this table (repeatable)")
	f.StringVar(&maxLoad, "max-load", "", "wait before each table while the source runs more than this many queries (not counting ours); off to disable (default: 25, or 20% above the source's load if higher)")
	return cmd
}
