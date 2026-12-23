//go:build !linux

package runner

import "os/exec"

// The runner runs on Linux; this exists so that the CLI builds elsewhere.
func dieWithParent(*exec.Cmd) {}
