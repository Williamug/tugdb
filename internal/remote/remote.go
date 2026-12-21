// Package remote runs commands and writes files on a server over SSH. The
// controller uses it to deploy and supervise the runner (ADR 0003).
package remote

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"strings"

	"golang.org/x/crypto/ssh"

	"github.com/williamug/tugdb/internal/connection"
)

// Host is an open SSH connection to a server.
type Host struct {
	client *ssh.Client
	Name   string // user@host:port, for messages
}

// Dial opens an SSH connection, verifying the host key like every TugDB SSH connection.
func Dial(ctx context.Context, s *connection.SSH, passphrase string) (*Host, error) {
	c, err := connection.DialSSH(ctx, s, passphrase)
	if err != nil {
		return nil, err
	}
	return &Host{client: c, Name: fmt.Sprintf("%s@%s:%d", s.User, s.Host, s.Port)}, nil
}

// Close closes the connection.
func (h *Host) Close() error { return h.client.Close() }

// Run executes a shell command, with stdin if given, and returns stdout.
// A non-zero exit returns an error that includes stderr.
func (h *Host) Run(ctx context.Context, cmd string, stdin io.Reader) (string, error) {
	sess, err := h.client.NewSession()
	if err != nil {
		return "", fmt.Errorf("ssh session on %s: %w", h.Name, err)
	}
	defer sess.Close()

	var stdout, stderr bytes.Buffer
	sess.Stdout, sess.Stderr, sess.Stdin = &stdout, &stderr, stdin

	done := make(chan error, 1)
	go func() { done <- sess.Run(cmd) }()
	select {
	case err = <-done:
	case <-ctx.Done():
		sess.Signal(ssh.SIGTERM)
		sess.Close()
		return stdout.String(), ctx.Err()
	}
	if err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = strings.TrimSpace(stdout.String())
		}
		return stdout.String(), fmt.Errorf("%s: %w: %s", h.Name, err, msg)
	}
	return stdout.String(), nil
}

// Stream executes a command and copies its stdout to w until it exits or ctx ends.
func (h *Host) Stream(ctx context.Context, cmd string, w io.Writer) error {
	sess, err := h.client.NewSession()
	if err != nil {
		return err
	}
	defer sess.Close()
	sess.Stdout, sess.Stderr = w, w
	done := make(chan error, 1)
	go func() { done <- sess.Run(cmd) }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		sess.Signal(ssh.SIGTERM)
		return nil
	}
}

// WriteFile writes data to path with the given octal mode (e.g. "600"), via a
// temporary file and rename so readers never see a partial file. The data goes
// over the SSH channel's stdin: it never appears in a command line.
func (h *Host) WriteFile(ctx context.Context, path string, data io.Reader, mode string) error {
	tmp := path + ".tmp"
	cmd := fmt.Sprintf("umask 077 && cat > %s && chmod %s %s && mv -f %s %s",
		Quote(tmp), mode, Quote(tmp), Quote(tmp), Quote(path))
	_, err := h.Run(ctx, cmd, data)
	return err
}

// Quote makes s safe as a single POSIX shell word. "~/" and "$HOME/" prefixes
// are kept unquoted so the remote shell expands them.
func Quote(s string) string {
	for _, prefix := range []string{"$HOME/", "~/"} {
		if strings.HasPrefix(s, prefix) {
			return `"$HOME"/` + Quote(strings.TrimPrefix(s, prefix))
		}
	}
	if s == "" {
		return "''"
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
