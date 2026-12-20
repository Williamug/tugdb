//go:build windows

package runner

import (
	"errors"
	"os"
)

// The runner runs on Linux; these exist so that the CLI builds on Windows.
func freeze(*os.Process) error { return errors.New("not supported on Windows") }
func thaw(*os.Process) error   { return errors.New("not supported on Windows") }
