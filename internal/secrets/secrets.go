// Package secrets keeps credentials out of the state database and config files.
//
// Secrets live in the OS credential store (macOS Keychain, Windows Credential
// Manager, Secret Service on Linux). On headless machines with no credential
// store, an environment variable can supply the secret instead.
package secrets

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/zalando/go-keyring"

	"github.com/williamug/tugdb/internal/app"
)

// ErrNotFound means no secret exists for the key.
var ErrNotFound = errors.New("secret not found")

// Store reads and writes secrets by key.
type Store interface {
	Get(key string) (string, error)
	Set(key, value string) error
	Delete(key string) error
}

// Key builds the key for one secret of one connection, e.g. "conn/prod/password".
func Key(connection, kind string) string {
	return "conn/" + connection + "/" + kind
}

// EnvName is the environment variable that overrides a secret, e.g.
// TUGDB_PROD_PASSWORD for connection "prod" and kind "password".
func EnvName(connection, kind string) string {
	clean := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' {
			return r - 32
		}
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			return r
		}
		return '_'
	}, connection+"_"+kind)
	return app.EnvPrefix + "_" + clean
}

// Keyring is the OS credential store, with environment variable override.
type Keyring struct{}

// Get returns the env override if set, otherwise the keyring entry.
func (Keyring) Get(key string) (string, error) {
	if v, ok := envOverride(key); ok {
		return v, nil
	}
	v, err := keyring.Get(app.Name, key)
	if errors.Is(err, keyring.ErrNotFound) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("read credential store: %w", err)
	}
	return v, nil
}

// Set writes to the keyring.
func (Keyring) Set(key, value string) error {
	if err := keyring.Set(app.Name, key, value); err != nil {
		return fmt.Errorf("write credential store (set %s instead on headless machines): %w", envForKey(key), err)
	}
	return nil
}

// Delete removes a keyring entry; a missing entry is not an error.
func (Keyring) Delete(key string) error {
	err := keyring.Delete(app.Name, key)
	if err != nil && !errors.Is(err, keyring.ErrNotFound) {
		return fmt.Errorf("delete from credential store: %w", err)
	}
	return nil
}

func envForKey(key string) string {
	parts := strings.Split(key, "/")
	if len(parts) != 3 {
		return ""
	}
	return EnvName(parts[1], parts[2])
}

func envOverride(key string) (string, bool) {
	name := envForKey(key)
	if name == "" {
		return "", false
	}
	return os.LookupEnv(name)
}

// Memory is an in-memory Store for tests.
type Memory map[string]string

func (m Memory) Get(key string) (string, error) {
	v, ok := m[key]
	if !ok {
		return "", ErrNotFound
	}
	return v, nil
}

func (m Memory) Set(key, value string) error { m[key] = value; return nil }

func (m Memory) Delete(key string) error { delete(m, key); return nil }
