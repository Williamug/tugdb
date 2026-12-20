// Package runner is the part of TugDB that runs on a server, next to the
// databases, and performs a migration without the laptop (ADR 0003).
//
// The controller writes a run folder on the server:
//
//	~/.tugdb/runs/<id>/job.json      what to do (no secrets)
//	~/.tugdb/runs/<id>/secrets.json  passwords; read and deleted by the runner at start
//	~/.tugdb/runs/<id>/state.json    progress, written by the runner, read by the controller
//	~/.tugdb/runs/<id>/runner.log    the runner's log
//	~/.tugdb/runs/<id>/dump/         staged MyDumper output (deleted after a verified migration)
package runner

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"time"
)

// Endpoint is a database as reached from the runner host.
type Endpoint struct {
	Host     string `json:"host"`
	Port     int    `json:"port"`
	User     string `json:"user"`
	Database string `json:"database"`
	TLS      string `json:"tls"` // disabled | preferred | required | skip-verify
}

func (e Endpoint) String() string {
	return fmt.Sprintf("%s@%s:%d/%s", e.User, e.Host, e.Port, e.Database)
}

// Lock modes passed to MyDumper's --sync-thread-lock-mode.
const (
	LockAuto       = "AUTO"         // MyDumper chooses; needs RELOAD (global read lock / backup stage).
	LockSafeNoLock = "SAFE_NO_LOCK" // Consistent for InnoDB-only schemas without RELOAD.
	LockNone       = "NO_LOCK"      // Not consistent: only safe if writes are stopped.
)

// Definer handling for views, triggers and routines.
const (
	DefinersKeep  = "keep"  // Restore as-is (owners must exist on the destination).
	DefinersReown = "reown" // Drop DEFINER clauses so the restore user owns the objects.
)

// Job is everything the runner needs, except secrets.
type Job struct {
	ID        string    `json:"id"`
	CreatedAt time.Time `json:"created_at"`
	Version   string    `json:"version"`

	Source      Endpoint `json:"source"`
	Destination Endpoint `json:"destination"`

	Workers  int    `json:"workers"`
	LockMode string `json:"lock_mode"`
	// SkipDDLLocks and NonTransactional adjust MyDumper's locking (F24).
	SkipDDLLocks     bool   `json:"skip_ddl_locks,omitempty"`
	NonTransactional bool   `json:"non_transactional,omitempty"`
	Definers         string `json:"definers"`
	Overwrite        bool   `json:"overwrite"`
	KeepStaging      bool   `json:"keep_staging"`
	// VerifyLevel is verify.Checksum (default when empty) or verify.Quick.
	VerifyLevel string `json:"verify_level,omitempty"`
	// DumpSQLMode, when not nil, is the sql_mode MyDumper's session uses
	// instead of the source's (possibly empty), so the dump does not carry
	// values the destination rejects (F18). MyDumper writes its session
	// sql_mode into every dump file.
	DumpSQLMode *string `json:"dump_sql_mode,omitempty"`

	// What the controller saw on the source, to check the dump against (F20).
	SourceBytes  int64    `json:"source_bytes"`
	SourceTables []string `json:"source_tables"`
	HasRoutines  bool     `json:"has_routines"`
	HasTriggers  bool     `json:"has_triggers"`
	HasViews     bool     `json:"has_views"`
}

// Secrets are written separately with mode 0600 and deleted by the runner on start.
type Secrets struct {
	SourcePassword      string `json:"source_password"`
	DestinationPassword string `json:"destination_password"`
}

// Status of a migration as a whole.
const (
	StatusRunning   = "running"
	StatusCompleted = "completed"
	StatusFailed    = "failed"
)

// Stage names, in order.
var Stages = []string{"preflight", "extract", "restore", "verify", "cleanup"}

// StageState is the progress of one stage.
type StageState struct {
	Name     string     `json:"name"`
	Status   string     `json:"status"` // pending | running | done | failed | skipped
	Started  *time.Time `json:"started,omitempty"`
	Finished *time.Time `json:"finished,omitempty"`
	Detail   string     `json:"detail,omitempty"`
	Error    string     `json:"error,omitempty"`
}

// State is written by the runner after every change and read by the controller.
type State struct {
	ID           string       `json:"id"`
	Status       string       `json:"status"`
	PID          int          `json:"pid"`
	Host         string       `json:"host"`
	Stages       []StageState `json:"stages"`
	StagingBytes int64        `json:"staging_bytes"`
	Warnings     []string     `json:"warnings,omitempty"`
	Verify       *Verify      `json:"verify,omitempty"`
	Error        string       `json:"error,omitempty"`
	StartedAt    time.Time    `json:"started_at"`
	FinishedAt   *time.Time   `json:"finished_at,omitempty"`
	UpdatedAt    time.Time    `json:"updated_at"`
}

// Stage returns the named stage.
func (s *State) Stage(name string) *StageState {
	for i := range s.Stages {
		if s.Stages[i].Name == name {
			return &s.Stages[i]
		}
	}
	return nil
}

// Files in the run folder.
const (
	JobFile     = "job.json"
	SecretsFile = "secrets.json"
	StateFile   = "state.json"
	LogFile     = "runner.log"
	DumpDir     = "dump"
)

// ReadJSON reads a JSON file into v.
func ReadJSON(path string, v any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

// WriteJSON writes v atomically with mode 0600.
func WriteJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Validate checks a job before it is run.
func (j *Job) Validate() error {
	var errs []error
	if j.ID == "" {
		errs = append(errs, errors.New("job id is empty"))
	}
	for name, e := range map[string]Endpoint{"source": j.Source, "destination": j.Destination} {
		if e.Host == "" || e.Port == 0 || e.User == "" || e.Database == "" {
			errs = append(errs, fmt.Errorf("%s endpoint incomplete: %s", name, e))
		}
	}
	switch j.LockMode {
	case LockAuto, LockSafeNoLock, LockNone:
	default:
		errs = append(errs, fmt.Errorf("unknown lock mode %q", j.LockMode))
	}
	switch j.Definers {
	case DefinersKeep, DefinersReown:
	default:
		errs = append(errs, fmt.Errorf("unknown definer mode %q", j.Definers))
	}
	if j.DumpSQLMode != nil && !sqlModePattern.MatchString(*j.DumpSQLMode) {
		errs = append(errs, fmt.Errorf("invalid dump sql_mode %q", *j.DumpSQLMode))
	}
	switch j.VerifyLevel {
	case "", "checksum", "quick":
	default:
		errs = append(errs, fmt.Errorf("unknown verification level %q", j.VerifyLevel))
	}
	if j.Workers < 1 {
		errs = append(errs, errors.New("workers must be at least 1"))
	}
	return errors.Join(errs...)
}

// sqlModePattern accepts a comma-separated list of mode names, nothing that
// could break out of the option file.
var sqlModePattern = regexp.MustCompile(`^[A-Za-z0-9_]*(,[A-Za-z0-9_]+)*$`)

// RunDir is the run folder for a migration, relative to the runner user's home.
func RunDir(id string) string { return filepath.Join("$HOME/.tugdb/runs", id) }
