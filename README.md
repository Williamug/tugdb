# TugDB

Move MySQL and MariaDB databases between servers — inspect, plan, migrate and verify — from one CLI.

> Pronounced "tug D-B". The command is `tug`.
>
> Status: **Phase 1 (CLI foundation)**. TugDB can register connections, inspect servers and produce a migration assessment. It does not move data yet.
> Full spec: [docs/dbshift.md](docs/dbshift.md) (written under the earlier working name DBShift).

## Build

Requires Go 1.27+. No cgo; the result is a single static binary.

```bash
make build          # → bin/tug
make test           # unit tests
make dev-db         # MySQL 8.4 + MariaDB 11.4 in Docker (ports 33306 / 33307)
make test-integration
```

## Test lab: see it in practice

A full cPanel → VPS world in Docker (fake cPanel host, SSH-only VPS with mydumper, MySQL and MariaDB destinations, network fault injection, hostile test data, and an independent correctness oracle):

```bash
make lab-up && make lab-seed && make lab-demo
```

See [tests/lab/README.md](tests/lab/README.md). The first findings are in [docs/spikes/SP-08-cpanel-restrictions.md](docs/spikes/SP-08-cpanel-restrictions.md).

## Use

```bash
# Register connections. Passwords are prompted (hidden) and stored in the OS keychain.
tug connection add source --host old-host.example.com --database shop --user migrator
tug connection add dest --host 127.0.0.1 --database shop --user root \
    --ssh-host vps.example.com --ssh-user deploy --ssh-key ~/.ssh/id_ed25519

tug connection list
tug connection test source

tug inspect source --tables
tug plan source dest          # exit code 2 when there are blockers
tug plan source dest --json
```

On headless machines without a keychain, supply secrets as environment variables:
`TUGDB_<CONNECTION>_PASSWORD`, `TUGDB_<CONNECTION>_SSH_PASSPHRASE`.

Local state lives in `$TUGDB_HOME` or the OS config folder (`~/Library/Application Support/tugdb`, `~/.config/tugdb`), as `state.db` (mode 0600).

## Layout

```
cmd/tug/                entry point (binary: tug)
internal/app/           product name, binary name, version
internal/cli/           Cobra commands: thin, parse → call → render
internal/config/        local paths
internal/connection/    connection model, validation, SSH tunnel
internal/secrets/       OS keychain + env override; never in SQLite
internal/database/      engine-neutral Inventory types
internal/database/mysql MySQL + MariaDB adapter (connect, inspect)
internal/engines/       detection of mydumper, mysqldump, xtrabackup…
internal/planner/       pure assessment rules → findings + strategy
internal/state/sqlite/  state DB (pure-Go SQLite) + embedded schema migrations
```

## Security rules already enforced

- Passwords are never accepted as flag values (they would show in `ps` and shell history).
- SSH host keys are verified against `~/.ssh/known_hosts`; unknown hosts are rejected.
- `skip-verify` TLS prints a warning.
- Inspection reads metadata only (information_schema, server variables), never table data.

## Decisions

Product and architecture decisions live in [docs/decisions/](docs/decisions/) and override the original spec where they differ:

- [0001: Beat the 20-line script](docs/decisions/0001-beat-the-script.md): the failure catalogue that defines TugDB's value.
- [0002: v1 scope is Phases 0–3](docs/decisions/0002-v1-scope.md): CDC, physical backups, dashboard and PostgreSQL wait until people ask.
- [0003: Where the migration runs](docs/decisions/0003-execution-placement.md): a detached runner on a server, the destination by default.
- [0004: Testing strategy](docs/decisions/0004-testing-strategy.md): independent correctness oracle, hostile data, failure tests, local lab.
