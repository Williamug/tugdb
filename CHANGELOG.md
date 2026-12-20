# Changelog

What has been built so far, in order, and what the test lab found along the way. Failure numbers (F1–F22) refer to the catalogue in [ADR 0001](docs/decisions/0001-beat-the-script.md).

## Unreleased: exact row-size check (`feat/exact-row-size`)

**Before:** `plan` judged `max_allowed_packet` from server settings alone: "may hold rows that will not fit". The migration then failed halfway through the restore, leaving a partial copy.

**Now:**
- **`plan` measures the largest row** when the destination's limit is smaller than the source's and large columns exist. It counts each value quoted and escaped exactly as the dump will write it. A row that can't fit is a **blocker**, with the table, the sizes and a value to set. A row that fits is a note. The measurement is limited to a minute; if it doesn't finish, the old warning is shown with the reason.
- **The server checks again, exactly,** after the dump and before the restore: MyDumper's recorded `max-statement-size` against the destination's limit. If it doesn't fit, the migration stops with **nothing written to the destination**.

- Lab: `lab.sh sql` passes the password through `MYSQL_PWD`, so the MySQL client no longer warns about it.

**Found in the lab** (SP-08 finding 19): a 6.0 MB file becomes a 10.8 MB statement once escaped, so raw sizes would mislead. MyDumper's `max-statement-size` is the exact threshold: a limit 1 KiB below it failed, 1 KiB above it succeeded.

**Verified:** 4 MB limit → `plan` blocks (10.9 MiB vs 4.0 MiB) and `migrate` refuses. Runner run directly against the 4 MB server → refused after the dump, destination untouched (0 tables). 12 MB limit → measured, "fits", completed, oracle IDENTICAL. After `fix-packet` → no measurement needed, completed, IDENTICAL. MariaDB route unchanged, IDENTICAL. An integration test checks the estimate is never below the real escaped size, for data full of bytes that need escaping.

## MariaDB → MySQL 8 (PR #4)

**Before:** `tug migrate` refused any migration into MySQL 8 whose source `sql_mode` contained values MySQL 8 removed (F18). That covers almost every cPanel/MariaDB → MySQL 8 move.

**Now:**
- MyDumper's session `sql_mode` leaves out the removed values that never affected data (`NO_AUTO_CREATE_USER`, `NO_FIELD_OPTIONS`, `NO_KEY_OPTIONS`, `NO_TABLE_OPTIONS`), so the dump comes out clean. Nothing is rewritten and no extra disk is used. The migration summary says what was left out.
- Compatibility modes MySQL 8 removed (`ORACLE`, `MSSQL`, `DB2`, `POSTGRESQL`, …) are now a **blocker** in `plan`. Dropping them could silently change how routines behave; on MariaDB, `ORACLE` even changes the routine language.
- When MyLoader fails, the runner searches its whole log and explains known causes in plain words, with the fix: too-large rows (F7), a rejected `sql_mode` (F18), missing owners (F6). MyLoader itself often reports only `Lost connection error`.
- MyDumper/MyLoader temporary files go into the migration's run folder instead of the server's `/tmp`. A crashed MyLoader used to leave folders and named pipes there.
- Lab: `lab.sh fix-packet`; `make lab-e2e DST=vps-mysql`; `reset` restores the 4 MB packet trap.
- [Try TugDB yourself](docs/guides/try-it.md) explains running the walkthrough from the Claude Code prompt (`!`, the `lab.sh tug` form, `--yes`) and ends with every command from our guided session, in order, with what each should show.

**Verified:** MariaDB 10.6 → MySQL 8.4 completes, the independent oracle reports IDENTICAL, and the trigger, procedure and function work on MySQL. The MariaDB route is unchanged and still IDENTICAL.

**Found on the way** (SP-08 findings 14–18): the `sql_mode` is in every dump file, not just the metadata; MyLoader ignores a session-variable override; MyDumper records its own session `sql_mode` (the basis of the fix); MyLoader hides the real cause of packet failures; crashed restores leave clutter in `/tmp`.

## Hands-on guide and plan clean-up (PR #3)

Following the docs on a fresh lab, as a newcomer would, showed they weren't enough to try TugDB by hand.

- **[Try TugDB yourself](docs/guides/try-it.md):** a 15-minute walkthrough with real output, linked first from the README.
- `source tests/lab/env.sh` makes plain `tug` use the lab. New helpers: `make lab-connect`, `make lab-reset`, `lab.sh fix-routines`, `lab.sh sql`. `make lab-e2e` now works on a fresh lab.
- `plan` no longer checks your own computer for MyDumper (the runner checks the server). Its hints name the real `migrate` flags, and it no longer describes Phase 2 as future work.

## Phase 2: migrations through a runner on the server (PR #2)

`tug migrate`, `tug status` and `tug logs`. See [How the runner works](docs/reference/runner.md).

- **Plan first:** blockers stop the migration. Findings that need a decision require an explicit flag: `--overwrite` for a non-empty destination (F3), `--definers reown|keep` for missing owners (F6).
- **Runs on the server, not the laptop (ADR 0003).** TugDB copies itself over SSH (checked by SHA-256) and starts detached. Ctrl-C only detaches; `tug status <id> --follow` reattaches (F11).
- **Stages:** preflight (tools ≥ 1.0, both databases reachable *from the server* (F10), disk space (F9)) → extract → restore → quick verify → cleanup.
- **Success is never taken on trust (F20):** `CRITICAL` lines, dump row counts against exact source counts, then verification of object lists, exact row counts and that every owner exists.
- **Passwords** never appear on a command line or in a log. On the server they exist only briefly, in files only the deploy user can read.
- Lock mode chosen from the source's privileges, with a plain warning when the copy can't be consistent (F21).

**Found by the lab:** MyDumper's `--rows` never finished on sparse integer keys (new failure **F22**; now chunked by file size, 10+ minutes → 5 seconds); a stopped MyDumper exited cleanly with 8% of the rows; a backgrounding mistake kept the SSH session open.

**Verified:** about 970,000 rows (179 MB) migrated in about 5 seconds, oracle IDENTICAL; detach and reattach tested mid-migration.

## Documentation (PR #1)

Guides for getting started, the lab demo and the test lab; CLI reference; troubleshooting; contributor workflow (`CONTRIBUTING.md`).

## Test lab and first cPanel findings

A cPanel → VPS world in Docker (`tests/lab/`): a MariaDB 10.6 "cPanel" source with shared-hosting restrictions, a MySQL 8.0 source, a VPS with SSH and MyDumper, MariaDB 11.4 and MySQL 8.4 destinations, and a fault-injecting proxy. It comes with a generator for hostile test data and an independent checker (the oracle) that compares every row and object.

**Found on day one** ([SP-08](docs/spikes/SP-08-cpanel-restrictions.md), findings 1–11), which became failures F17–F21:
- routines owned by another account can't be read, and the dump silently writes `(null);` (F17);
- MariaDB's `sql_mode` crashes MyLoader on MySQL 8 (F18);
- triggers and routines are skipped by default (F19);
- MyDumper's exit codes are unreliable (F20);
- no consistent snapshot is possible without RELOAD when MyISAM tables exist (F21).

## Decisions

- [ADR 0001](docs/decisions/0001-beat-the-script.md): compete with the 20-line `mydumper | myloader` script by catching its failures (the failure catalogue).
- [ADR 0002](docs/decisions/0002-v1-scope.md): v1 is Phases 0–3; live migration, the dashboard and PostgreSQL wait for demand.
- [ADR 0003](docs/decisions/0003-execution-placement.md): the work runs on a server (the destination by default), never through the laptop.
- [ADR 0004](docs/decisions/0004-testing-strategy.md): testing with an independent oracle, hostile data and a local lab.

## Phase 1: CLI foundation

- `tug connection add|list|test|remove`: direct, SSH tunnel or socket. Passwords live in the OS credential store; SSH host keys are always verified.
- `tug inspect`: reads server, schema, objects, privileges and owners, metadata only.
- `tug plan`: compatibility, privilege and consistency checks with a fix for every problem. Exit code 2 when there are blockers.
- Local state in SQLite (pure Go, no cgo).
