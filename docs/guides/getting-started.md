# Getting started

This guide takes you from nothing to a verified migration between two real databases, and documents every option. For a guided, step-by-step move of a website's database (VPS preparation, cPanel remote access, rehearsal and cut-over), follow [Your first real migration](first-real-migration.md).

## 1. Install

TugDB runs on macOS and Linux (Apple silicon, Intel/AMD, ARM). On Windows, use the Linux version under WSL.

**Install script** (no sudo; installs into `~/.local`):

```bash
curl -fsSL https://raw.githubusercontent.com/Williamug/tugdb/main/scripts/install.sh | sh
tug version
```

It downloads the package for your computer from the GitHub release, checks it against the release's `SHA256SUMS`, and refuses to install on a mismatch. Each version goes into its own folder under `~/.local/share/tugdb`, and `~/.local/bin/tug` links to the current one. Pick a version with `TUGDB_VERSION=v1.0.0`, other folders with `TUGDB_INSTALL_DIR` and `TUGDB_BIN_DIR`.

**By hand:** download `tugdb_<version>_<os>_<arch>.tar.gz` and `SHA256SUMS` from the [releases](https://github.com/Williamug/tugdb/releases), check with `shasum -a 256 -c SHA256SUMS --ignore-missing`, unpack, and put the folder anywhere. Keep its files together: the package holds `tug` and the Linux runner(s) `tug-linux-amd64` / `tug-linux-arm64` that `migrate` copies to your server. A symlink to `tug` from your `PATH` is fine.

**From source** (Go 1.27+):

```bash
git clone https://github.com/Williamug/tugdb.git
cd tugdb
make build          # bin/tug, plus bin/tug-linux-amd64 and -arm64 for the runner
./bin/tug version
```

`tug` and the runner it copies to the server must be the same build: `migrate` checks that the server's runner prints the same `tug version` line, and refuses otherwise.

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

Past migrations stay in `tug status` after a removal. Their logs and leftover dumps on the server are reached through the connection, so [clean up](#cleaning-up-after-failed-migrations) first.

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
- triggers and functions a destination writing a binary log would refuse (no SUPER, or functions not declared DETERMINISTIC, NO SQL or READS SQL DATA);
- a read-only or non-empty destination, or one that is the source itself;
- objects owned by accounts that don't exist on the destination, or that the destination user may not create for others;
- `max_allowed_packet` too small for large rows;
- `sql_mode` values the destination no longer accepts;
- `FLOAT` columns, which every logical copy keeps to 6 significant digits;
- MyISAM tables (no consistent snapshot) and tables without keys (always copied whole);
- shared-hosting limits (no RELOAD privilege) and live-migration readiness;
- how busy the source is right now, and the load at which the migration will pause (`--max-load`).

Each check maps to a row in the [failure catalogue](../decisions/0001-beat-the-script.md).

### Exit codes

| Code | Meaning |
|---|---|
| 0 | Success (for `plan`: feasible) |
| 1 | Error (bad input, connection failed…) |
| 2 | `plan` found blockers |
| 3 | `migrate` or `resume`: copied, but the source changed during the copy |

That makes `plan` usable in scripts and CI: `tug plan prod vps || echo "not ready"`.

### JSON output

Add `--json` to `plan`, `inspect`, `verify`, `status`, `clean` or `connection list` for machine-readable output:

```bash
tug plan prod vps --json | jq '.findings[] | select(.severity == "blocker")'
```

## 5. Migrate

```bash
tug migrate prod vps
```

What happens:

1. **Plan.** The same checks as `tug plan`. Blockers stop everything before any data moves.
2. **Your choices.** Some findings need an explicit decision, and `migrate` refuses until you make it:
   - destination not empty → `--overwrite` (tables with the same names are dropped and replaced; other tables are left alone);
   - views/triggers/routines owned by accounts missing on the destination, or that your destination user can't check → `--definers reown` (the destination user owns them; recommended) or `--definers keep` (create those accounts first).
3. **Summary and confirmation.** Where it runs, whether the snapshot is consistent, what gets overwritten. Answer `y`, or pass `--yes`.
4. **Runner.** TugDB copies itself to the server over SSH (the destination's SSH host by default, else the source's) and starts there, detached. The data flows source → server → destination and never through your computer.
5. **Stages.** preflight (tools, reachability from the server, disk space) → extract (MyDumper) → restore (MyLoader) → verify → cleanup.

```
[1/5] preflight ✓  0s  mydumper 1.0.19, myloader 1.0.19
[2/5] extract   ✓  1.2s  63.9 MiB staged, 970022 rows, matches source counts
[3/5] restore   ✓  2.9s
[4/5] verify    ✓  …  10 tables, 970022 rows, content identical (checksum), all objects present
[5/5] cleanup   ✓  0s  staged dump deleted
```

A migration is **completed** only if verification passes: every table, view, trigger, routine, event and foreign key of the source is there; the same rows with the same content in every table (a checksum of every row, computed on each server); and every object owner present on the destination. `--verify quick` compares row counts instead of content, for very large databases. If the source was still being written to, it's **copied**: the tables that changed are named, and the rest is verified. Otherwise it's **failed**, and the staged dump is kept on the server, so that `tug resume <id>` can continue without copying the source again.

### Detaching and reattaching

Ctrl-C only detaches; the migration keeps running on the server. So does closing the laptop.

```bash
tug status                      # all migrations started from this computer
tug status mig-20261219-201053-2350 --follow
tug logs mig-20261219-201053-2350            # the runner's log
tug logs mig-20261219-201053-2350 --tool extract   # MyDumper's own output
```

`--detach` starts the migration and returns immediately.

### Checking a copy again later

```bash
tug verify cpanel vps
```

Compares the two databases row by row without copying anything, the same check a migration ends with. Both are only read.

### Cleaning up after failed migrations

A failed migration's dump is a full copy of your data, and it stays on the server until you resume the migration or delete it:

```bash
tug clean             # list what past migrations left; deletes nothing
tug clean --all       # delete it, after asking (or give migration ids)
```

Logs and history stay. A migration that is still running is never touched.

### What the server needs

- SSH access with a key, and the host in your `known_hosts`.
- **MyDumper/MyLoader 1.0 or newer** from the [official releases](https://github.com/mydumper/mydumper/releases). Distribution packages are often years old (Ubuntu 24.04 ships 0.10). TugDB never installs software on your server.
- Network access to both databases. For a cPanel source, add the server's IP under *Remote MySQL*.
- Free disk in the home folder for the compressed dump (roughly a third of the database size; TugDB checks).

## Where TugDB keeps its files

| What | Where |
|---|---|
| State (connections, migration records) | `$TUGDB_HOME/state.db`, or the OS config folder: `~/Library/Application Support/tugdb` (macOS), `~/.config/tugdb` (Linux) |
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

- `plan` inspects from your machine (or through the SSH tunnel). The runner re-checks reachability from the server before it moves anything ([ADR 0003](../decisions/0003-execution-placement.md)).
- `plan` doesn't check MyDumper on the server; the runner does, in preflight, before anything is copied.
- Resume works per table: a table that was partly loaded is loaded again whole, not from the chunk where it stopped.
- Into MySQL 8 from a source using a compatibility `sql_mode` (`ORACLE`, `MSSQL`, `DB2`, …): blocked, because dropping it could change how routines behave. Harmless removed values such as `NO_AUTO_CREATE_USER` are handled automatically.
- Both databases must be reachable from one server. Tunnelling from one SSH host to another isn't supported yet.
- The runner needs a Linux server (amd64 or arm64).

Next: watch all of this against realistic servers in the [lab demo](lab-demo.md).
