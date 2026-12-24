package runner

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/williamug/tugdb/internal/database/mysql"
	"github.com/williamug/tugdb/internal/verify"
)

// Resuming a migration (F12). A resumed run reuses what the previous attempt
// finished, and never trusts what it may have left half done:
//
//   - The dump is reused only if the previous extract passed every check
//     (DumpCompleteFile). Its row counts are compared with the source again,
//     so a source that changed since is caught before anything is written.
//   - Each table on the destination is kept only if it is identical to the
//     source: checksum of every row, columns, indexes and foreign keys (MyLoader
//     adds indexes after a table's rows and foreign keys last). Any other table is
//     dropped and reloaded whole, with the views; MyLoader then re-runs the
//     database's trigger and routine files, which drop and recreate them.
//   - Verification runs at the end as on every migration.

// Files the runner keeps in the run folder between attempts.
const (
	// DumpCompleteFile records that the staged dump passed every check.
	DumpCompleteFile = "dump-complete.json"
	// SchemaAdjustedFile records the changes made to the dump's schema files,
	// which an attempt that reuses the dump doesn't see again.
	SchemaAdjustedFile = "schema-adjusted.txt"
)

// DumpComplete describes a staged dump that passed its checks.
type DumpComplete struct {
	Attempt int       `json:"attempt"`
	TakenAt time.Time `json:"taken_at"`
	Rows    int64     `json:"rows"`
	// CopyBegan is the source server's clock (UTC) just before the dump.
	CopyBegan string `json:"copy_began,omitempty"`
}

// reusableDump returns the previous attempt's dump record, if this run
// resumes and the dump passed its checks.
func (r *Runner) reusableDump() (*DumpComplete, bool) {
	if r.prev == nil {
		return nil, false
	}
	var d DumpComplete
	if err := ReadJSON(filepath.Join(r.Dir, DumpCompleteFile), &d); err != nil {
		return nil, false
	}
	if _, err := os.Stat(filepath.Join(r.Dir, DumpDir)); err != nil {
		return nil, false
	}
	return &d, true
}

// restoreBegan reports whether the previous attempt started writing to the
// destination.
func restoreBegan(prev *State) bool {
	if prev == nil {
		return false
	}
	st := prev.Stage("restore")
	return st != nil && st.Status != "pending" && st.Status != "skipped"
}

// Reload decides what a resumed restore must load again.
type Reload struct {
	Kept     []string // tables identical to the source: rows, columns, indexes, foreign keys
	Tables   []string // tables to drop and load again
	Missing  []string // views, triggers, routines and events missing on the destination
	Database bool     // the destination database exists
}

// PlanReload compares the destination with the source table by table.
//
// wait is called before each table is compared (the throttle, F16).
func PlanReload(ctx context.Context, j *Job, sec Secrets, wait func(context.Context) error) (*Reload, error) {
	src, err := mysql.Open(ctx, endpointConn("source", j.Source), mysql.Secrets{Password: sec.SourcePassword})
	if err != nil {
		return nil, fmt.Errorf("connect to source: %w", err)
	}
	defer src.Close()
	dst, err := mysql.Open(ctx, endpointConn("destination", j.Destination), mysql.Secrets{Password: sec.DestinationPassword})
	if err != nil {
		return nil, fmt.Errorf("connect to destination: %w", err)
	}
	defer dst.Close()

	rl := &Reload{}
	var n int
	if err := dst.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM information_schema.SCHEMATA WHERE SCHEMA_NAME = ?", j.Destination.Database).Scan(&n); err != nil {
		return nil, err
	}
	if rl.Database = n > 0; !rl.Database {
		rl.Tables = slices.Clone(j.SourceTables)
		return rl, nil
	}
	res, err := verify.Compare(ctx,
		verify.Side{DB: src.DB, Database: j.Source.Database},
		verify.Side{DB: dst.DB, Database: j.Destination.Database},
		verify.Options{Level: verify.Checksum, Workers: j.Workers, Tables: j.SourceTables, Wait: wait})
	if err != nil {
		return nil, fmt.Errorf("compare the destination with the source: %w", err)
	}
	for _, t := range res.Tables {
		if t.Match {
			rl.Kept = append(rl.Kept, t.Name)
		} else {
			rl.Tables = append(rl.Tables, t.Name)
		}
	}
	for _, o := range res.Objects {
		// Foreign keys belong to tables (a table missing one isn't kept), and
		// a differing sql_mode is repaired after every restore (F27).
		if !slices.Contains([]string{"views", "triggers", "procedures", "functions", "events"}, o.Kind) {
			continue
		}
		for _, name := range o.Source {
			if !slices.Contains(o.Destination, name) {
				rl.Missing = append(rl.Missing, strings.TrimSuffix(o.Kind, "s")+" "+name)
			}
		}
	}
	return rl, nil
}

// TablesList builds MyLoader's --tables-list for a resumed restore: the
// tables to reload and every view of the dump, named as in the dump (the
// source database). With nothing to reload but an object missing, the
// smallest kept table is reloaded so that MyLoader runs the database's
// trigger and routine files.
func TablesList(j *Job, rl *Reload, views []string, rows map[string]int64) []string {
	tables := slices.Clone(rl.Tables)
	if len(tables) == 0 && len(views) == 0 && len(rl.Missing) > 0 && len(rl.Kept) > 0 {
		smallest := rl.Kept[0]
		for _, t := range rl.Kept {
			if rows[t] < rows[smallest] {
				smallest = t
			}
		}
		tables = []string{smallest}
	}
	var out []string
	for _, t := range append(tables, views...) {
		out = append(out, j.Source.Database+"."+t)
	}
	return out
}

// dumpViews lists the views in a dump folder.
func dumpViews(dir, db string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range entries {
		name := e.Name()
		i := strings.Index(name, "-schema-view.sql")
		if i < 0 || !strings.HasPrefix(name, db+".") {
			continue
		}
		out = append(out, name[len(db)+1:i])
	}
	slices.Sort(out)
	return out, nil
}

// resumeRestore runs the restore of a resumed migration: only what the
// previous attempt didn't finish is loaded again.
func (r *Runner) resumeRestore(ctx context.Context, notes []string) (string, error) {
	th := r.throttle("restore")
	stop := th.Start(ctx)
	rl, err := PlanReload(ctx, &r.job, r.secrets, th.Wait)
	stop()
	if s := th.Summary(); s != "" {
		notes = append(notes, "comparing with the source "+s)
	}
	if err != nil {
		return "", err
	}
	r.Log.Info("resume: compared the destination", "kept", len(rl.Kept), "reload", rl.Tables, "missing objects", rl.Missing)
	dump := filepath.Join(r.Dir, DumpDir)
	if len(rl.Tables) == 0 && len(rl.Missing) == 0 {
		notes = append(notes, fmt.Sprintf("resumed: all %d table(s) and objects were already complete; nothing reloaded", len(rl.Kept)))
	} else {
		views, err := dumpViews(dump, r.job.Source.Database)
		if err != nil {
			return "", err
		}
		rows, _ := DumpRows(dump)
		// What the previous attempt wrote is replaced, and MyLoader's own
		// schema checksums are skipped: a partial load can't match them.
		args := MyLoaderArgs(&r.job, defaultsFD, dump, true)
		if !slices.Contains(args, "--drop-table=DROP") {
			args = append(args, "--drop-table=DROP")
		}
		if rl.Database {
			args = append(args, "--tables-list", strings.Join(TablesList(&r.job, rl, views, rows), ","))
		}
		if err := r.runMyLoader(ctx, args); err != nil {
			return "", err
		}
		switch {
		case !rl.Database:
			notes = append(notes, "resumed: the destination database was not created yet; everything loaded")
		case len(rl.Tables) == 0:
			notes = append(notes, fmt.Sprintf("resumed: all %d table(s) were complete and kept; views, triggers and routines restored again", len(rl.Kept)))
		default:
			notes = append(notes, fmt.Sprintf("resumed: %d table(s) complete and kept, %d reloaded (%s)", len(rl.Kept), len(rl.Tables), strings.Join(rl.Tables, ", ")))
		}
	}
	return r.finishRestore(ctx, notes)
}
