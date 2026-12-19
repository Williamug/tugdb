// Package config resolves where the tool keeps its local files.
package config

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/williamug/tugdb/internal/app"
)

// Paths are the local locations the CLI reads and writes.
type Paths struct {
	// Dir holds the state database and any future config files.
	Dir string
}

// StateDB is the SQLite file that holds connections and migration state.
func (p Paths) StateDB() string { return filepath.Join(p.Dir, "state.db") }

// Resolve picks the config folder: an explicit override, then
// $TUGDB_HOME, then the OS user config folder (e.g. ~/.config/tugdb).
// The folder is created with 0700 because state holds infrastructure metadata.
func Resolve(override string) (Paths, error) {
	dir := override
	if dir == "" {
		dir = os.Getenv(app.EnvPrefix + "_HOME")
	}
	if dir == "" {
		base, err := os.UserConfigDir()
		if err != nil {
			return Paths{}, fmt.Errorf("locate user config dir: %w", err)
		}
		dir = filepath.Join(base, app.Name)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return Paths{}, fmt.Errorf("create config dir %s: %w", dir, err)
	}
	return Paths{Dir: dir}, nil
}
