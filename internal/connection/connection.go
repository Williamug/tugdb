// Package connection defines a registered database endpoint (source or destination).
//
// A Connection holds only non-secret fields. Passwords and SSH key passphrases
// live in the secrets store, keyed by the connection name.
package connection

import (
	"errors"
	"fmt"
	"regexp"
	"time"
)

// TLSMode controls TLS for the database connection.
type TLSMode string

const (
	TLSDisabled   TLSMode = "disabled"
	TLSPreferred  TLSMode = "preferred"
	TLSRequired   TLSMode = "required"    // TLS with certificate verification.
	TLSSkipVerify TLSMode = "skip-verify" // TLS without certificate verification; warned about.
)

// Secret kinds stored per connection.
const (
	SecretPassword      = "password"
	SecretSSHPassphrase = "ssh_passphrase"
)

// SSH describes an SSH jump to reach the database through a tunnel.
type SSH struct {
	Host    string `json:"host"`
	Port    int    `json:"port"`
	User    string `json:"user"`
	KeyPath string `json:"key_path,omitempty"` // Empty means use ssh-agent.
}

// Connection is a registered database endpoint.
type Connection struct {
	ID       int64         `json:"id"`
	Name     string        `json:"name"`
	Host     string        `json:"host"`
	Port     int           `json:"port"`
	Socket   string        `json:"socket,omitempty"`
	Database string        `json:"database"`
	Username string        `json:"username"`
	TLS      TLSMode       `json:"tls"`
	Timeout  time.Duration `json:"timeout"`
	SSH      *SSH          `json:"ssh,omitempty"`

	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Type summarises how the connection reaches the database.
func (c Connection) Type() string {
	switch {
	case c.SSH != nil:
		return "ssh-tunnel"
	case c.Socket != "":
		return "socket"
	default:
		return "tcp"
	}
}

var nameRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,62}$`)

// Validate checks the fields and fills defaults.
func (c *Connection) Validate() error {
	var errs []error
	if !nameRe.MatchString(c.Name) {
		errs = append(errs, fmt.Errorf("name %q: use letters, digits, '-' or '_' (max 63)", c.Name))
	}
	if c.Socket == "" && c.Host == "" {
		errs = append(errs, errors.New("host or socket is required"))
	}
	if c.Socket != "" && c.SSH != nil {
		errs = append(errs, errors.New("socket and SSH tunnel cannot be combined"))
	}
	if c.Database == "" {
		errs = append(errs, errors.New("database is required"))
	}
	if c.Username == "" {
		errs = append(errs, errors.New("username is required"))
	}
	if c.Port == 0 {
		c.Port = 3306
	}
	if c.Port < 1 || c.Port > 65535 {
		errs = append(errs, fmt.Errorf("port %d out of range", c.Port))
	}
	if c.TLS == "" {
		c.TLS = TLSPreferred
	}
	switch c.TLS {
	case TLSDisabled, TLSPreferred, TLSRequired, TLSSkipVerify:
	default:
		errs = append(errs, fmt.Errorf("tls %q: use disabled, preferred, required or skip-verify", c.TLS))
	}
	if c.Timeout == 0 {
		c.Timeout = 10 * time.Second
	}
	if c.SSH != nil {
		if c.SSH.Host == "" || c.SSH.User == "" {
			errs = append(errs, errors.New("ssh host and ssh user are required for a tunnel"))
		}
		if c.SSH.Port == 0 {
			c.SSH.Port = 22
		}
	}
	return errors.Join(errs...)
}
