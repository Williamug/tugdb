// Package cli wires the Cobra command tree. Commands stay thin: they parse
// input, call the domain packages, and render output.
package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/williamug/tugdb/internal/app"
	"github.com/williamug/tugdb/internal/config"
	"github.com/williamug/tugdb/internal/connection"
	"github.com/williamug/tugdb/internal/database/mysql"
	"github.com/williamug/tugdb/internal/secrets"
	"github.com/williamug/tugdb/internal/state/sqlite"
)

// env is the shared runtime for commands, built once in PersistentPreRunE.
type env struct {
	home    string
	json    bool
	verbose bool

	store   *sqlite.Store
	secrets secrets.Store
	log     *slog.Logger
	out     io.Writer
	errOut  io.Writer
}

// Execute runs the CLI and returns the process exit code.
func Execute() int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	e := &env{secrets: secrets.Keyring{}, out: os.Stdout, errOut: os.Stderr}
	root := newRoot(e)
	err := root.ExecuteContext(ctx)
	if e.store != nil {
		e.store.Close()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		var ec exitCoder
		if errors.As(err, &ec) {
			return ec.ExitCode()
		}
		return 1
	}
	return 0
}

// exitCoder lets a command choose a non-1 exit code (e.g. 2 for "plan has blockers").
type exitCoder interface{ ExitCode() int }

type exitError struct {
	code int
	msg  string
}

func (e exitError) Error() string { return e.msg }
func (e exitError) ExitCode() int { return e.code }

func newRoot(e *env) *cobra.Command {
	root := &cobra.Command{
		Use:           app.Binary,
		Short:         "Move MySQL and MariaDB databases between servers, safely.",
		Long:          app.Product + " inspects, plans, migrates and verifies MySQL/MariaDB databases across hosting environments.",
		SilenceUsage:  true,
		SilenceErrors: true,
		PersistentPreRunE: func(cmd *cobra.Command, _ []string) error {
			level := slog.LevelWarn
			if e.verbose {
				level = slog.LevelDebug
			}
			e.log = slog.New(slog.NewTextHandler(e.errOut, &slog.HandlerOptions{Level: level}))
			if cmd.Annotations["no-state"] == "true" {
				return nil
			}
			paths, err := config.Resolve(e.home)
			if err != nil {
				return err
			}
			e.log.Debug("state", "path", paths.StateDB())
			e.store, err = sqlite.Open(cmd.Context(), paths.StateDB())
			return err
		},
	}
	root.PersistentFlags().StringVar(&e.home, "home", "", "config and state folder (default: $"+app.EnvPrefix+"_HOME or the OS config folder)")
	root.PersistentFlags().BoolVar(&e.json, "json", false, "print machine-readable JSON")
	root.PersistentFlags().BoolVarP(&e.verbose, "verbose", "v", false, "verbose logging to stderr")

	root.AddCommand(
		newVersionCmd(e),
		newConnectionCmd(e),
		newInspectCmd(e),
		newPlanCmd(e),
		newMigrateCmd(e),
		newResumeCmd(e),
		newVerifyCmd(e),
		newStatusCmd(e),
		newLogsCmd(e),
		newCleanCmd(e),
		newRunnerCmd(e),
	)
	return root
}

// open connects to a registered connection, loading its secrets.
func (e *env) open(ctx context.Context, name string) (*connection.Connection, *mysql.Conn, error) {
	c, err := e.store.GetConnection(ctx, name)
	if err != nil {
		return nil, nil, err
	}
	sec, err := e.loadSecrets(c)
	if err != nil {
		return nil, nil, err
	}
	e.log.Debug("connecting", "connection", c.Name, "type", c.Type())
	conn, err := mysql.Open(ctx, c, sec)
	if err != nil {
		return nil, nil, fmt.Errorf("%s: %w", c.Name, err)
	}
	return c, conn, nil
}

func (e *env) loadSecrets(c *connection.Connection) (mysql.Secrets, error) {
	var sec mysql.Secrets
	pw, err := e.secrets.Get(secrets.Key(c.Name, connection.SecretPassword))
	switch {
	case err == nil:
		sec.Password = pw
	case errors.Is(err, secrets.ErrNotFound):
		// Passwordless users (e.g. socket auth) are valid.
	default:
		return sec, err
	}
	if c.SSH != nil {
		pp, err := e.secrets.Get(secrets.Key(c.Name, connection.SecretSSHPassphrase))
		if err != nil && !errors.Is(err, secrets.ErrNotFound) {
			return sec, err
		}
		sec.SSHPassphrase = pp
	}
	return sec, nil
}

func newVersionCmd(e *env) *cobra.Command {
	return &cobra.Command{
		Use:         "version",
		Short:       "Print the version",
		Annotations: map[string]string{"no-state": "true"},
		Args:        cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if e.json {
				return printJSON(e.out, map[string]string{"name": app.Product, "version": app.Version, "commit": app.Commit})
			}
			fmt.Fprintln(e.out, app.VersionLine())
			return nil
		},
	}
}
