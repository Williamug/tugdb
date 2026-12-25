<h1>
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/logo-dark.svg">
    <img src="docs/assets/logo.svg" alt="TugDB" width="306">
  </picture>
</h1>

[![CI](https://github.com/Williamug/tugdb/actions/workflows/ci.yml/badge.svg?branch=develop)](https://github.com/Williamug/tugdb/actions/workflows/ci.yml)

Move MySQL and MariaDB databases between servers safely. TugDB tells you before you start what would go wrong, copies the data on a server rather than through your laptop, and proves the copy is identical before calling it done.

> Pronounced "tug D-B". The command is `tug`.
>
> **Status: release candidate v1.0.0-rc.2, for testing before v1.0.0.** Planning, migration and row-by-row verification work and are tested against real MySQL and MariaDB servers in a local lab. An interrupted migration resumes from what it finished, and the migration pauses while the source is busy. Until v1.0.0 is out, install the release candidate with `TUGDB_VERSION=v1.0.0-rc.2` (see [Getting started](docs/guides/getting-started.md#1-install)).

## Why TugDB exists

Anyone can copy a database with `mydumper | ssh | myloader`, and most of the time it works. The trouble is the times it doesn't, because the script gives no warning when:

- the restore will crash halfway, because one row is bigger than the destination accepts;
- your stored procedures were left behind, because the migration user wasn't allowed to see them (the server returns an empty list, not an error);
- dates such as `2019-00-15` were quietly changed to `0000-00-00` on the way;
- triggers were recreated under different SQL rules, so the application behaves differently afterwards;
- every row count matches but some rows' content doesn't.

TugDB is built around a **catalogue of 31 such failures**, each found in research or in the test lab, and each with a check, a fix or a clear explanation ([ADR 0001](docs/decisions/0001-beat-the-script.md)). That catalogue, not the copying, is the product.

## How it works

```text
 tug plan  ──►  tug migrate  ──────────────────────────────────────────►  done
 (reads          │                                                          ▲
 metadata,       └► runner on the destination server:                       │
 writes            preflight → extract → restore → verify → cleanup ────────┘
 nothing)          (MyDumper)  (MyLoader)  (checksum of every row)
```

1. **`tug plan`** inspects both servers (metadata only, never your data) and lists blockers, warnings and notes, each with what to do about it. It then recommends a strategy.
2. **`tug migrate`** runs the plan again, shows a summary and asks before starting. It then starts a runner on the destination's server over SSH. The data goes from server to server; your laptop only follows progress, and can sleep or disconnect without stopping the migration.
3. **Verification** compares the source and the copy: the lists of views, triggers, routines and events, their owners and `sql_mode`, the exact row counts, and a checksum of **every row's content**. The migration only counts as completed if everything matches. If the site was still writing, the tables that changed are named and it ends as `copied` instead: enough for a rehearsal, not for the move. `tug verify` runs the same check on its own at any time.

## What it looks like

A real plan from the lab, moving a cPanel-style MariaDB 10.6 database to a VPS (shortened):

```text
$ tug plan cpanel vps-mariadb
Source       cpanel: mariadb 10.6.28, 20.8 MiB, 10 tables
Destination  vps-mariadb: mariadb 11.4.14, database "acct_shop" will be created

Blockers:
  - The source user cannot read the definition of: function fn_order_total, procedure sp_customer_count. They would be lost or break the restore.
    → Connect as the account that owns them (their DEFINER), or grant SHOW CREATE ROUTINE (MariaDB 11.3+, MySQL 8.0.20+) or SELECT on mysql.proc (MariaDB) / SUPER.

Warnings:
  - Views, triggers or routines are owned by account(s) that do not exist on the destination: acct_olddev@localhost. …
    → When migrating, pass --definers reown (the restore user owns them; recommended) or create the account(s) on the destination and pass --definers keep.
  …

Assessment: NOT feasible (1 blocker(s)).
```

The same migration once the blocker is fixed (on the lab's 9,723-row database):

```text
$ tug migrate cpanel vps-mariadb --definers reown
…
[1/5] preflight ✓  0s  mydumper 1.0.19, myloader 1.0.19
[2/5] extract   ✓  200ms  682.2 KiB staged, 9723 rows, matches source counts
[3/5] restore   ✓  600ms  3 trigger(s)/routine(s)/event(s) given back their source sql_mode
[4/5] verify    ✓  200ms  10 tables, 9723 rows, content identical (checksum), all objects present
[5/5] cleanup   ✓  0s  staged dump deleted

Migration mig-20261220-131743-2c94 completed.
```

## What it catches

A selection; [ADR 0001](docs/decisions/0001-beat-the-script.md) has all 31 with their state.

| Failure | What TugDB does |
|---|---|
| A row or statement larger than the destination's `max_allowed_packet` | `plan` measures the largest row and blocks with exact sizes; the runner re-checks the real dump before restoring |
| Routines the migration user can't see or can't read | `plan` blocks and names the grant to add |
| Views, triggers and routines owned by accounts missing on the destination, or that the destination user may not create for others | `migrate` makes you choose: re-own them, or keep the owners you create yourself |
| Source and destination are the same database under two names | `plan` blocks, and the runner checks again: overwriting would replace the source's own tables |
| Dates and values the source accepted but a strict destination would change | Data is copied under a `sql_mode` that keeps every stored value |
| Triggers and routines losing the `sql_mode` they were created with | Each is recreated under its original mode, then verified |
| No consistent snapshot possible (no RELOAD privilege plus MyISAM tables) | Said plainly in `plan`, in the summary before starting and in the result |
| MySQL 8 → MariaDB schema differences (`ENCRYPTION`, MySQL 8 collations) | The dump's schema is adjusted; tables in MySQL 8's default collation are converted on request (`--convert-collations`), with the differences stated |
| Rows present but different | A checksum of every row on both servers, narrowed to key ranges so the report says where |
| `FLOAT` values rounded to 6 digits by every logical dump | `plan` names the columns before anything is copied; verification compares them at the precision a copy keeps, and `DOUBLE` exactly |
| Copying slows a busy production site down | The runner pauses its work on the source while it runs more than `--max-load` queries (its own not counted), and says so. It never pauses in a way that would block the site's own writes |
| A server crash or kill halfway | `tug resume` keeps every table proven identical (rows, indexes, foreign keys) and reloads only the rest, reusing the dump if the source hasn't changed |
| The dump tool exiting "successfully" with part of the data | Row counts in the dump are checked against the source before restoring |

## Tested routes

Each route below has been migrated end to end in the lab, and both TugDB and an independent checker ([ADR 0004](docs/decisions/0004-testing-strategy.md)) reported it identical:

| From | To |
|---|---|
| MariaDB 10.6 (cPanel-style user, no RELOAD) | MariaDB 11.4, MySQL 8.4 |
| MySQL 8.0 | MySQL 8.4, MariaDB 11.4, MariaDB 10.6 |

**On 63 million rows (about 10 GB),** a lab migration took 11 min 24 s including a checksum of every row, and others survived killed processes and network failures. [The test report](docs/reports/10gb-lab-test.md) has the times, the two bugs it found, and what it doesn't prove.

## Quick start

Requirements:
- **On your computer:** macOS or Linux (on Windows, WSL).
- **On the server that runs the migration** (normally the destination):
  - SSH access with a key;
  - [MyDumper/MyLoader 1.0+](https://github.com/mydumper/mydumper/releases);
  - network access to both databases.

```bash
# Install (checks the download against the release's checksums; no sudo)
curl -fsSL https://raw.githubusercontent.com/Williamug/tugdb/main/scripts/install.sh | sh

# Register the two databases. Passwords are asked for and kept in the OS credential store.
tug connection add old --host old-host.example.com --database shop --user migrator
tug connection add new --host 127.0.0.1 --database shop --user root \
    --ssh-host vps.example.com --ssh-user deploy --ssh-key ~/.ssh/id_ed25519

tug plan old new       # what would go wrong, and what to do about it
tug migrate old new    # copy, then verify every row
tug verify old new     # compare again at any time (reads only)
```

Other ways to install, including from source: [Getting started](docs/guides/getting-started.md#1-install).

For a real site, **[Your first real migration](docs/guides/first-real-migration.md)** walks through everything from installing to the cut-over.

To try it without real servers, **[Try TugDB yourself](docs/guides/try-it.md)** walks you through moving a pretend cPanel database to a pretend VPS, all in Docker on your laptop, in about 15 minutes.

## Commands

| Command | What it does |
|---|---|
| `tug connection add / list / test / remove` | Manage saved connections (direct or through an SSH tunnel) |
| `tug inspect <connection>` | Show a server and database: version, size, tables, objects, settings, privileges |
| `tug plan <source> <destination>` | Check feasibility and recommend a strategy; moves no data |
| `tug migrate <source> <destination>` | Copy the database through a runner on a server, then verify it |
| `tug verify <source> <destination>` | Compare two databases row by row; reads only |
| `tug resume <id>` | Continue a failed or interrupted migration, keeping what it finished |
| `tug status [id]`, `tug logs <id>` | Follow a migration and read its logs from the server |
| `tug clean [id]` | List or delete the dumps that failed migrations left on the server |

Every command, flag and check: [CLI reference](docs/reference/cli.md).

## Security, built in

- **Passwords:** they live in the OS credential store (or an environment variable). They are never written to files on your computer, never accepted as flag values, and never put in process arguments or logs.
- **Data path:** data travels from server to server and never through your computer.
- **On the server:** the runner deletes the passwords it was handed as soon as it has read them, before it copies anything. A failed migration keeps its dump there for `tug resume`; `tug clean` deletes it.
- **SSH host keys:** always verified; unknown or changed keys are refused.
- **Read-only steps:** `inspect`, `plan` and `verify` only read. `migrate` only reads the source, and refuses to overwrite existing tables unless you pass `--overwrite`.

## Not in v1

Live (low-downtime) migration through binary logs, physical backups, a web dashboard and PostgreSQL are deliberately left out until people ask for them ([ADR 0002](docs/decisions/0002-v1-scope.md)). v1 is an offline cutover: stop the application's writes, migrate, switch over.

## Documentation

| | |
|---|---|
| [Try TugDB yourself](docs/guides/try-it.md) | The hands-on cPanel → VPS walkthrough |
| [Getting started](docs/guides/getting-started.md) | Install, connections, plan, migrate, verify |
| [CLI reference](docs/reference/cli.md) | Every command, flag and check |
| [How the runner works](docs/reference/runner.md) | Stages, files on the server, how the checksum works |
| [Troubleshooting](docs/troubleshooting.md) | Common errors and fixes |
| [Test lab guide](docs/guides/test-lab.md) | The local servers, data, independent checker and experiments |
| [Changelog](CHANGELOG.md) | What has been built, and what the lab found |
| [All docs](docs/README.md) | Decisions, research results, roadmap, original spec |

## Development

Requires Go 1.27+, plus Docker (for example Colima) for the integration tests and the lab.

```bash
make build              # bin/tug, static, no cgo
make test               # unit tests
make dev-db             # MySQL 8.4 + MariaDB 11.4 (ports 33306 / 33307)
make test-integration
make lab-e2e            # full migration in the lab, checked by the independent oracle
```

Work happens on branches from `develop`, merged by pull request. See [CONTRIBUTING.md](CONTRIBUTING.md).

## License

Copyright 2026 William Asaba. Licensed under the [Apache License, Version 2.0](LICENSE): free to use, change and redistribute, also commercially, keeping the copyright and [NOTICE](NOTICE).
