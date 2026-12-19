# TugDB

Move MySQL and MariaDB databases between servers safely: inspect, plan, migrate and verify, from one CLI.

> Pronounced "tug D-B". The command is `tug`.
>
> **Status: Phase 1.** TugDB registers connections, inspects servers and tells you up front what would go wrong with a migration. It does not move data yet.

```bash
make build
./bin/tug connection add old --host old-host.example.com --database shop --user migrator
./bin/tug connection add new --host 127.0.0.1 --database shop --user root \
    --ssh-host vps.example.com --ssh-user deploy --ssh-key ~/.ssh/id_ed25519
./bin/tug plan old new
```

## Why

Anyone can copy a database with `mydumper | ssh | myloader`. What that script can't do is tell you beforehand that the restore will crash, notice that your stored procedures were silently dropped, or catch that every row arrived but the app can't take orders anymore. TugDB is built around a catalogue of those failures ([ADR 0001](docs/decisions/0001-beat-the-script.md)).

## See it in practice

A full cPanel → VPS world runs in Docker on your laptop:

```bash
make lab-up && make lab-seed && PAUSE=1 make lab-demo
make lab-e2e        # a real migration through the runner, checked by an independent oracle
```

Walkthrough: [docs/guides/lab-demo.md](docs/guides/lab-demo.md).

## Security, built in

- Passwords live in the OS credential store, never in files, and are never accepted as flag values.
- SSH host keys are always verified; unknown or changed keys are refused.
- `inspect` and `plan` read metadata only, never your table data, and never write.

## Documentation

| | |
|---|---|
| [Getting started](docs/guides/getting-started.md) | Install, connections, `inspect`, `plan` |
| [Lab demo](docs/guides/lab-demo.md) | The guided cPanel → VPS story |
| [CLI reference](docs/reference/cli.md) | Every command, flag and check |
| [Test lab guide](docs/guides/test-lab.md) | Servers, credentials, data, oracle, experiments |
| [Troubleshooting](docs/troubleshooting.md) | Common errors and fixes |
| [Contributing](CONTRIBUTING.md) | Branches, pull requests, engineering rules |
| [All docs](docs/README.md) | Decisions, research results, roadmap, original spec |

## Development

Requires Go 1.27+, plus Docker (e.g. Colima) for integration tests and the lab.

```bash
make build              # bin/tug, static, no cgo
make test               # unit tests
make dev-db             # MySQL 8.4 + MariaDB 11.4 (ports 33306 / 33307)
make test-integration
```

Work happens on branches from `develop`, merged by pull request. See [CONTRIBUTING.md](CONTRIBUTING.md).
