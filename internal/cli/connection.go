package cli

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/williamug/tugdb/internal/app"
	"github.com/williamug/tugdb/internal/connection"
	"github.com/williamug/tugdb/internal/database/mysql"
	"github.com/williamug/tugdb/internal/runner"
	"github.com/williamug/tugdb/internal/secrets"
	"github.com/williamug/tugdb/internal/state/sqlite"
)

func newConnectionCmd(e *env) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "connection",
		Aliases: []string{"conn"},
		Short:   "Register, list, test and remove database connections",
	}
	cmd.AddCommand(newConnAddCmd(e), newConnListCmd(e), newConnTestCmd(e), newConnRemoveCmd(e))
	return cmd
}

func newConnAddCmd(e *env) *cobra.Command {
	var (
		c             connection.Connection
		tls           string
		sshHost       string
		sshUser       string
		sshKey        string
		sshPort       int
		passwordStdin bool
		noPassword    bool
		sshPassphrase bool
		skipTest      bool
	)
	cmd := &cobra.Command{
		Use:   "add <name>",
		Short: "Register a database connection",
		Long: `Register a database connection. The password is read from a hidden prompt
or from stdin (--password-stdin), never from a flag, and is stored in the OS
credential store, not in the state database.

On machines without a credential store, set TUGDB_<NAME>_PASSWORD instead:
it is then used for the test and on every run, and never stored.`,
		Example: `  tug connection add prod --host db.example.com --database shop --user migrator
  tug connection add vps --host 127.0.0.1 --database shop --user root \
      --ssh-host vps.example.com --ssh-user deploy --ssh-key ~/.ssh/id_ed25519
  echo "$PW" | tug connection add cpanel --host cpanel.example.com --database acct_shop --user acct_mig --password-stdin`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			c.Name = args[0]
			c.TLS = connection.TLSMode(tls)
			if sshHost != "" {
				c.SSH = &connection.SSH{Host: sshHost, Port: sshPort, User: sshUser, KeyPath: sshKey}
			}
			if err := c.Validate(); err != nil {
				return err
			}
			if _, err := e.store.GetConnection(ctx, c.Name); err == nil {
				return fmt.Errorf("connection %q already exists; remove it first", c.Name)
			}

			// sec is what gets stored; test is what the connection test uses.
			// A password from the environment is used but never stored: it is
			// supplied again by the environment on every run.
			var sec mysql.Secrets
			var err error
			envName := secrets.EnvName(c.Name, connection.SecretPassword)
			envPW, fromEnv := os.LookupEnv(envName)
			switch {
			case noPassword:
			case fromEnv && !passwordStdin:
				fmt.Fprintf(e.errOut, "Using the password from $%s; it is not stored.\n", envName)
			default:
				if sec.Password, err = readSecret(cmd.InOrStdin(), e.errOut, "Database password for "+c.Username+": ", passwordStdin); err != nil {
					return err
				}
			}
			if sshPassphrase {
				if passwordStdin {
					return errors.New("--ssh-passphrase cannot be combined with --password-stdin")
				}
				if sec.SSHPassphrase, err = readSecret(cmd.InOrStdin(), e.errOut, "SSH key passphrase: ", false); err != nil {
					return err
				}
			}
			if c.TLS == connection.TLSSkipVerify {
				fmt.Fprintln(e.errOut, "Warning: TLS certificate verification is disabled for this connection.")
			}

			if !skipTest {
				fmt.Fprintf(e.errOut, "Testing connection %s...\n", c.Name)
				test := sec
				if fromEnv && test.Password == "" && !noPassword {
					test.Password = envPW
				}
				conn, err := mysql.Open(ctx, &c, test)
				if err != nil {
					return fmt.Errorf("%w\n(use --skip-test to save without testing)", err)
				}
				conn.Close()
			}

			if err := e.saveSecrets(c.Name, sec); err != nil {
				return err
			}
			if err := e.store.CreateConnection(ctx, &c); err != nil {
				e.deleteSecrets(c.Name)
				return err
			}
			fmt.Fprintf(e.out, "Connection %q saved (%s).\n", c.Name, c.Type())
			return nil
		},
	}
	f := cmd.Flags()
	f.StringVar(&c.Host, "host", "", "database host")
	f.IntVar(&c.Port, "port", 3306, "database port")
	f.StringVar(&c.Socket, "socket", "", "unix socket path (instead of host)")
	f.StringVar(&c.Database, "database", "", "database (schema) name")
	f.StringVar(&c.Username, "user", "", "database user")
	f.StringVar(&tls, "tls", string(connection.TLSPreferred), "TLS mode: disabled, preferred, required, skip-verify")
	f.DurationVar(&c.Timeout, "timeout", 10*time.Second, "connection timeout")
	f.StringVar(&sshHost, "ssh-host", "", "SSH host to tunnel through")
	f.IntVar(&sshPort, "ssh-port", 22, "SSH port")
	f.StringVar(&sshUser, "ssh-user", "", "SSH user")
	f.StringVar(&sshKey, "ssh-key", "", "SSH private key path (default: ssh-agent)")
	f.BoolVar(&sshPassphrase, "ssh-passphrase", false, "prompt for the SSH key passphrase")
	f.BoolVar(&passwordStdin, "password-stdin", false, "read the database password from stdin")
	f.BoolVar(&noPassword, "no-password", false, "the user has no password (e.g. socket auth)")
	f.BoolVar(&skipTest, "skip-test", false, "save without testing the connection")
	return cmd
}

func newConnListCmd(e *env) *cobra.Command {
	return &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List registered connections",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			list, err := e.store.ListConnections(cmd.Context())
			if err != nil {
				return err
			}
			if e.json {
				if list == nil {
					list = []*connection.Connection{}
				}
				return printJSON(e.out, list)
			}
			if len(list) == 0 {
				fmt.Fprintln(e.out, "No connections. Add one with: connection add <name>")
				return nil
			}
			tw := newTable(e.out)
			fmt.Fprintln(tw, "NAME\tTYPE\tADDRESS\tDATABASE\tUSER\tTLS")
			for _, c := range list {
				addr := fmt.Sprintf("%s:%d", c.Host, c.Port)
				if c.Socket != "" {
					addr = c.Socket
				}
				if c.SSH != nil {
					addr += " via " + c.SSH.User + "@" + c.SSH.Host
				}
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", c.Name, c.Type(), addr, c.Database, c.Username, c.TLS)
			}
			return tw.Flush()
		},
	}
}

func newConnTestCmd(e *env) *cobra.Command {
	return &cobra.Command{
		Use:   "test <name>",
		Short: "Test that a connection works and identify the server",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			start := time.Now()
			_, conn, err := e.open(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			defer conn.Close()
			var version string
			if err := conn.DB.QueryRowContext(cmd.Context(), "SELECT VERSION()").Scan(&version); err != nil {
				return err
			}
			elapsed := time.Since(start).Round(time.Millisecond)
			if e.json {
				return printJSON(e.out, map[string]any{"connection": args[0], "ok": true, "version": version, "elapsed_ms": elapsed.Milliseconds()})
			}
			fmt.Fprintf(e.out, "OK  %s  server %s  (%s)\n", args[0], version, elapsed)
			return nil
		},
	}
}

func newConnRemoveCmd(e *env) *cobra.Command {
	var force bool
	cmd := &cobra.Command{
		Use:     "remove <name>",
		Aliases: []string{"rm"},
		Short:   "Remove a registered connection and its stored secrets (the database itself is untouched)",
		Long: `Remove a registered connection and its stored secrets. The database itself is
untouched, and past migrations stay in "tug status".

Refused while a migration that uses the connection is running, as last seen
from this computer: following it goes through that connection.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, name := cmd.Context(), args[0]
			if !force {
				list, err := e.store.ListMigrations(ctx)
				if err != nil {
					return err
				}
				if ids := runningWith(list, name); len(ids) > 0 {
					return fmt.Errorf("connection %q is used by a migration last seen running: %s. Check it with %s status <id>, which also updates what this computer knows. If its server is gone, pass --force",
						name, strings.Join(ids, ", "), app.Binary)
				}
			}
			if err := e.store.DeleteConnection(ctx, name); err != nil {
				return err
			}
			e.deleteSecrets(name)
			fmt.Fprintf(e.out, "Connection %q removed.\n", name)
			return nil
		},
	}
	cmd.Flags().BoolVar(&force, "force", false, "remove it even if a migration that uses it was last seen running")
	return cmd
}

// runningWith lists the migrations last seen running that use a connection.
func runningWith(list []*sqlite.Migration, name string) []string {
	var ids []string
	for _, m := range list {
		if m.Status == runner.StatusRunning && (m.Source == name || m.Destination == name) {
			ids = append(ids, m.ID)
		}
	}
	return ids
}

func (e *env) saveSecrets(name string, sec mysql.Secrets) error {
	if sec.Password != "" {
		if err := e.secrets.Set(secrets.Key(name, connection.SecretPassword), sec.Password); err != nil {
			return err
		}
	}
	if sec.SSHPassphrase != "" {
		if err := e.secrets.Set(secrets.Key(name, connection.SecretSSHPassphrase), sec.SSHPassphrase); err != nil {
			return err
		}
	}
	return nil
}

func (e *env) deleteSecrets(name string) {
	for _, kind := range []string{connection.SecretPassword, connection.SecretSSHPassphrase} {
		if err := e.secrets.Delete(secrets.Key(name, kind)); err != nil {
			e.log.Warn("could not delete secret", "connection", name, "kind", kind, "err", err)
		}
	}
}

// readSecret reads one line from stdin, or prompts without echo on a terminal.
func readSecret(in io.Reader, prompt io.Writer, label string, fromStdin bool) (string, error) {
	if !fromStdin {
		if f, ok := in.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
			fmt.Fprint(prompt, label)
			b, err := term.ReadPassword(int(f.Fd()))
			fmt.Fprintln(prompt)
			return string(b), err
		}
		return "", errors.New("no terminal for a password prompt: use --password-stdin or --no-password")
	}
	line, err := bufio.NewReader(in).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	return strings.TrimRight(line, "\r\n"), nil
}
