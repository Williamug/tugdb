//go:build !windows

package runner

import (
	"os"
	"syscall"
)

// freeze and thaw stop and continue a tool's process while the source is
// busy (F16). A frozen client stops reading; its queries wait on the server
// (net_write_timeout is raised for MyDumper's sessions so they don't time
// out) and resume where they were.
func freeze(p *os.Process) error { return p.Signal(syscall.SIGSTOP) }
func thaw(p *os.Process) error   { return p.Signal(syscall.SIGCONT) }
