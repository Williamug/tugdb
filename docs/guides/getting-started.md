# Getting started

This guide takes you from nothing to a migration assessment of two real databases. TugDB doesn't move data yet (that's Phase 2), but `tug plan` already tells you what would go wrong.

## 1. Install

Requirements: Go 1.27+, macOS or Linux.

```bash
git clone git@github.com:Williamug/tugdb.git
cd tugdb
make build          # creates bin/tug (a single static binary, no cgo)
./bin/tug version
```

Put `bin/tug` somewhere on your `PATH` if you like, e.g. `cp bin/tug /usr/local/bin/`.

## 2. Register the two databases

A **connection** is a named database endpoint. You need one for the source (where the data is now) and one for the destination (where it's going).

### Directly over TCP

```bash
tug connection add prod --host db.example.com --database shop --user migrator
```

TugDB asks for the password at a hidden prompt, **tests the connection**, and saves it only if the test works.

### Through an SSH tunnel

Use this when the database only accepts local connections, or (on cPanel) only allowlisted IPs, such as your VPS:

```bash
tug connection add vps --host 127.0.0.1 --database shop --user root \
    --ssh-host vps.example.com --ssh-user deploy --ssh-key ~/.ssh/id_ed25519
```

- `--host` is resolved **on the SSH server**, so `127.0.0.1` means "the database on the VPS itself", and a container or internal hostname works too.
- Without `--ssh-key`, TugDB uses your `ssh-agent`.
- If the key has a passphrase, add `--ssh-passphrase` and you'll be prompted for it.
- The server's host key must already be in `~/.ssh/known_hosts`. Connect once with plain `ssh` to add it. TugDB never accepts an unknown host key.

### Through a Unix socket

```bash
tug connection add local --socket /var/run/mysqld/mysqld.sock --database shop --user root
```

### Where passwords go

- Passwords are stored in your **operating system's credential store** (macOS Keychain, Windows Credential Manager, Secret Service on Linux), never in TugDB's state file.
- TugDB never accepts a password as a flag value, because flags are visible in `ps` and your shell history.
- On a server without a credential store, set an environment variable instead. It's used on every run and never stored:

  ```bash
  export TUGDB_PROD_PASSWORD='…'        # for a connection named "prod"
  export TUGDB_PROD_SSH_PASSPHRASE='…'  # if its SSH key has a passphrase
  ```

  The variable name is `TUGDB_` + the connection name in capitals (`-` becomes `_`) + `_PASSWORD`.
- For scripts, `--password-stdin` reads the password from standard input.

### Check and manage connections

```bash
tug connection list           # everything registered
tug connection test prod      # connect again and show the server version
tug connection remove prod    # forget it (the database itself is untouched)
```

## 3. Inspect a database

```bash
tug inspect prod
tug inspect prod --tables     # include every table
```

`inspect` reads **metadata only**: server version, size, tables, storage engines, keys, views, triggers, routines, collations, binary log setup, privileges and object owners. It never reads your table data.

## 4. Plan the migration

```bash
tug plan prod vps
```

TugDB inspects both sides at once and prints:

| Section | Meaning |
|---|---|
| **Blockers** | The migration would fail or lose something. Fix these first. |
| **Warnings** | It can go ahead, but you should understand the risk. Each one comes with a hint (→). |
| **Notes** | Useful context, such as whether live migration would be possible later. |
| **Recommended strategy** | How TugDB would migrate, and why. |
| **Assessment** | `feasible` or `NOT feasible`. |

What `plan` checks today:

- the source database exists, and the source user can read everything (including routine bodies);
- MySQL ↔ MariaDB moves and version downgrades;
- collations the destination doesn't support;
- privileges the destination user needs for the objects being moved;
- a read-only or non-empty destination;
- objects owned by accounts that don't exist on the destination;
- `max_allowed_packet` too small for large rows;
- `sql_mode` values the destination no longer accepts;
- MyISAM tables (no consistent snapshot) and tables without keys (no resumable chunks);
- shared-hosting limits (no RELOAD privilege) and live-migration readiness.

Each check maps to a row in the [failure catalogue](../decisions/0001-beat-the-script.md).

### Exit codes

| Code | Meaning |
|---|---|
| 0 | Success (for `plan`: feasible) |
| 1 | Error (bad input, connection failed…) |
| 2 | `plan` found blockers |

That makes `plan` usable in scripts and CI: `tug plan prod vps || echo "not ready"`.

### JSON output

Add `--json` to any command for machine-readable output:

```bash
tug plan prod vps --json | jq '.findings[] | select(.severity == "blocker")'
```

## Where TugDB keeps its files

| What | Where |
|---|---|
| State (connections, later migration progress) | `$TUGDB_HOME/state.db`, or the OS config folder: `~/Library/Application Support/tugdb` (macOS), `~/.config/tugdb` (Linux) |
| Secrets | The OS credential store, under the service name `tugdb` |

The state folder is created with permissions `0700` and the database with `0600`. Use `--home <dir>` or `TUGDB_HOME` to keep separate setups apart.

## Environment variables

| Variable | Purpose |
|---|---|
| `TUGDB_HOME` | State folder |
| `TUGDB_<NAME>_PASSWORD` | Database password for connection `<NAME>`, used instead of the credential store |
| `TUGDB_<NAME>_SSH_PASSPHRASE` | SSH key passphrase for connection `<NAME>` |
| `TUGDB_SSH_KNOWN_HOSTS` | Alternative `known_hosts` file (the test lab uses this) |

## Current limitations

- `plan` runs from your machine. From Phase 2 it will inspect the source **from the runner server**, because cPanel's IP allowlist means your laptop reaching the source proves nothing ([ADR 0003](../decisions/0003-execution-placement.md)).
- MyDumper is detected on your machine only, so `plan` warns if it's missing here. It's needed on the runner, usually the destination server.
- No data is moved yet.

Next: watch all of this against realistic servers in the [lab demo](lab-demo.md).
