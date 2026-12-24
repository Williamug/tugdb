package migrate

import (
	"errors"
	"fmt"
	"strings"

	"github.com/williamug/tugdb/internal/database"
	"github.com/williamug/tugdb/internal/planner"
	"github.com/williamug/tugdb/internal/runner"
)

// Locking is how MyDumper takes its snapshot of the source.
type Locking struct {
	Mode string // runner.LockAuto, LockSafeNoLock or LockNone
	// SkipDDLLocks: MySQL 8 without BACKUP_ADMIN can't take MyDumper's
	// default DDL lock (LOCK INSTANCE FOR BACKUP), F24.
	SkipDDLLocks bool
	// NonTransactional: with a lock and non-InnoDB tables, MyDumper refuses
	// to start unless told (--no-trx-tables); it then keeps the lock until
	// those tables are copied, F24.
	NonTransactional bool
	Explanation      string
}

// LockMode picks MyDumper's locking from what the source allows (SP-08 #2,
// #3, #22): a global lock needs RELOAD; without it, a consistent snapshot is
// only possible when every table is transactional.
func LockMode(src *database.Inventory) Locking {
	var nonInnoDB int
	for _, t := range src.Tables {
		if !strings.EqualFold(t.Engine, "InnoDB") && t.Engine != "" {
			nonInnoDB++
		}
	}
	if src.HasPrivilege("RELOAD") {
		l := Locking{Mode: runner.LockAuto, Explanation: "consistent snapshot (the source user may take a global read lock)"}
		if nonInnoDB > 0 {
			l.NonTransactional = true
			l.Explanation = fmt.Sprintf("consistent snapshot (the %d non-InnoDB table(s) are locked until they are copied: writes to them wait meanwhile)", nonInnoDB)
		}
		if src.Flavor == database.FlavorMySQL && !src.HasPrivilege("BACKUP_ADMIN") {
			l.SkipDDLLocks = true
			l.Explanation += "; schema changes during the copy are not blocked (no BACKUP_ADMIN privilege)"
		}
		return l
	}
	if nonInnoDB > 0 {
		return Locking{Mode: runner.LockNone, Explanation: "NOT consistent: no RELOAD privilege and non-InnoDB tables, so writes during the copy may be missed. Stop the application's writes first"}
	}
	return Locking{Mode: runner.LockSafeNoLock, Explanation: "consistent snapshot without a global lock (all tables are InnoDB)"}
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

	if has("destination.not_empty") && !o.Overwrite {
		errs = append(errs, errors.New("the destination database already has tables: pass --overwrite to replace the tables being migrated (other tables are left alone)"))
	}

	definers = o.Definers
	switch definers {
	case "", runner.DefinersKeep, runner.DefinersReown:
	default:
		errs = append(errs, fmt.Errorf("--definers must be keep or reown, not %q", definers))
	}
	switch {
	case has("objects.definer_denied") && definers != runner.DefinersReown:
		errs = append(errs, errors.New("some views, triggers or routines are owned by other accounts, and the destination user may not create objects for them: pass --definers reown (the destination user owns them)"))
	case (has("objects.definer_missing") || has("objects.definer_unknown")) && definers == "":
		errs = append(errs, errors.New("some views, triggers or routines are owned by accounts that are missing on the destination, or can't be checked there. Choose: --definers reown (the destination user owns them; recommended) or --definers keep (create the accounts on the destination yourself first)"))
	}
	if definers == "" {
		definers = runner.DefinersKeep
	}
	return definers, errors.Join(errs...)
}
