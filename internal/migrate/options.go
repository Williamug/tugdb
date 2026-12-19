package migrate

import (
	"errors"
	"fmt"
	"strings"

	"github.com/williamug/tugdb/internal/database"
	"github.com/williamug/tugdb/internal/planner"
	"github.com/williamug/tugdb/internal/runner"
)

// LockMode picks MyDumper's lock mode from what the source allows (SP-08 #2, #3):
// a global lock needs RELOAD; without it, a consistent snapshot is only
// possible when every table is transactional.
func LockMode(src *database.Inventory) (mode, explanation string) {
	if src.HasPrivilege("RELOAD") {
		return runner.LockAuto, "consistent snapshot (the source user may take a global read lock)"
	}
	for _, t := range src.Tables {
		if !strings.EqualFold(t.Engine, "InnoDB") && t.Engine != "" {
			return runner.LockNone, "NOT consistent: no RELOAD privilege and non-InnoDB tables, so writes during the copy may be missed. Stop the application's writes first"
		}
	}
	return runner.LockSafeNoLock, "consistent snapshot without a global lock (all tables are InnoDB)"
}

// Options are the user's choices for a migration.
type Options struct {
	Overwrite   bool
	Definers    string // "", keep or reown
	Workers     int
	KeepStaging bool
}

// Gate checks the assessment against what this release can do and what the
// user has explicitly agreed to. It returns the definer mode to use.
func Gate(a *planner.Assessment, o Options) (definers string, err error) {
	var errs []error
	has := func(code string) bool {
		for _, f := range a.Findings {
			if f.Code == code {
				return true
			}
		}
		return false
	}

	if has("settings.sql_mode_removed") {
		errs = append(errs, errors.New("the source sql_mode has values MySQL 8 rejects (F18); migrating into MySQL 8 from this source is not supported yet"))
	}
	if has("destination.not_empty") && !o.Overwrite {
		errs = append(errs, errors.New("the destination database already has tables: pass --overwrite to replace the tables being migrated (other tables are left alone)"))
	}

	definers = o.Definers
	switch definers {
	case "", runner.DefinersKeep, runner.DefinersReown:
	default:
		errs = append(errs, fmt.Errorf("--definers must be keep or reown, not %q", definers))
	}
	if has("objects.definer_missing") && definers == "" {
		errs = append(errs, errors.New("some views, triggers or routines are owned by accounts missing on the destination. Choose: --definers reown (the restore user owns them; recommended) or --definers keep (create the accounts on the destination yourself first)"))
	}
	if definers == "" {
		definers = runner.DefinersKeep
	}
	return definers, errors.Join(errs...)
}
