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
	// Server products ("mysql", "mariadb"), for cross-flavor adjustments (F25).
	SourceFlavor      string `json:"source_flavor,omitempty"`
	DestinationFlavor string `json:"destination_flavor,omitempty"`
	// CollationMap converts table and column collations the destination
	// lacks (--convert-collations, F28): source collation → destination's.
	CollationMap map[string]string `json:"collation_map,omitempty"`

	Workers  int    `json:"workers"`
	LockMode string `json:"lock_mode"`
	// MaxLoad pauses work on the source while it runs more queries than
	// this, not counting the migration's own (F16); 0 is off.
	MaxLoad int `json:"max_load,omitempty"`
	// SkipDDLLocks and NonTransactional adjust MyDumper's locking (F24).
	SkipDDLLocks     bool   `json:"skip_ddl_locks,omitempty"`
	NonTransactional bool   `json:"non_transactional,omitempty"`
	Definers         string `json:"definers"`
	Overwrite        bool   `json:"overwrite"`
	KeepStaging      bool   `json:"keep_staging"`
	// VerifyLevel is verify.Checksum (default when empty) or verify.Quick.
	VerifyLevel string `json:"verify_level,omitempty"`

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
	// StatusCopied: everything was copied, but the source changed meanwhile,
	// so the copy isn't verified as a whole. Never the end of a real move.
	StatusCopied = "copied"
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
	// SourceChanged are the tables the source modified after the copy began,
	// when that is all that kept the migration from completing.
	SourceChanged []string `json:"source_changed,omitempty"`
	Error         string   `json:"error,omitempty"`
	// Attempt counts runs of this migration: 2 and up are resumes (F12).
	Attempt int `json:"attempt,omitempty"`
	// RestoreStarted is set once any attempt began the restore, and carried
	// over by the next ones: an attempt that fails earlier (say, because the
	// network is still down) must not hide a half-loaded destination.
	RestoreStarted bool `json:"restore_started,omitempty"`
	// Throttled says why work on the source is paused right now (F16), or
	// is empty.
	Throttled string `json:"throttled,omitempty"`
	// PreviousError is why the previous attempt stopped.
	PreviousError string     `json:"previous_error,omitempty"`
	StartedAt     time.Time  `json:"started_at"`
	FinishedAt    *time.Time `json:"finished_at,omitempty"`
	UpdatedAt     time.Time  `json:"updated_at"`
}

// RestoreBegan reports whether this or an earlier attempt started writing to
// the destination.
func (s *State) RestoreBegan() bool {
	if s.RestoreStarted {
		return true
	}
	// Runners up to v1.0.0-rc.2 recorded only the stage.
	st := s.Stage("restore")
	return st != nil && st.Status != "pending" && st.Status != "skipped"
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
	for from, to := range j.CollationMap {
		if !identPattern.MatchString(from) || !identPattern.MatchString(to) {
			errs = append(errs, fmt.Errorf("invalid collation mapping %q → %q", from, to))
		}
	}
	switch j.VerifyLevel {
	case "", "checksum", "quick":
	default:
		errs = append(errs, fmt.Errorf("unknown verification level %q", j.VerifyLevel))
	}
	if j.MaxLoad < 0 {
		errs = append(errs, errors.New("max load must not be negative"))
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
