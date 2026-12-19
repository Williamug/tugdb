# SP-08: What works on cPanel-style shared hosting (first results)

- **Date:** 2026-12-19
- **Environment:** TugDB lab (`tests/lab`): MariaDB 10.6 configured like a cPanel account (schema-only grants, no RELOAD/SUPER/BINLOG MONITOR, Remote MySQL allowlist, binlog off); MyDumper/MyLoader 1.0.19-1 (official release) on an Ubuntu 24.04 "VPS".
- **Status:** First pass. Still to test on at least one real cPanel host before closing.

## Findings

| # | Finding | Consequence for TugDB |
|---|---|---|
| 1 | **Remote MySQL allowlists by IP.** The laptop is refused; the VPS is accepted. | Confirms ADR 0003: run from the destination; inspect from the runner. SSH tunnelling via the VPS works for Phase 1 `plan`. |
| 2 | **MyDumper's default lock mode fails** without RELOAD (`BACKUP STAGE START` denied). | The runner must pick the lock mode from the inspected privileges. |
| 3 | **`SAFE_NO_LOCK` refuses any MyISAM table**, even with `--trx-tables=0`. | With no RELOAD *and* MyISAM tables, the only mode is `NO_LOCK`, which is **not consistent**. TugDB must say so plainly and recommend stopping writes (offline cutover). |
| 4 | **MyDumper exits 1 on warnings** (e.g. "couldn't get master position" without BINLOG MONITOR) even when the dump is complete. | Exit codes alone can't be trusted. TugDB must judge success from the output files and its own checks. |
| 5 | **Triggers, routines and events are skipped by default** (`-G -R -E` needed). | A hand-written script silently loses them. TugDB always passes them (new failure F19). |
| 6 | **Routines owned by another account user are unreadable** (`ROUTINE_DEFINITION` is NULL). MyDumper writes `(null);` into the dump instead of failing; MyLoader then **crashes (core dump)** and leaves a view as a placeholder table. | New blocker in `plan` (F17). Detectable up front from `information_schema`. |
| 7 | **`--overwrite-tables` was renamed `--drop-table`** in MyDumper 1.0. | TugDB needs a tool-version compatibility layer and a pinned minimum version. |
| 8 | **MariaDB → MySQL 8: `NO_AUTO_CREATE_USER` in the dump's `SET SQL_MODE`** makes MyLoader fail and crash. | New warning in `plan` (F18); the runner must strip removed modes. |
| 9 | **Ubuntu 24.04's `apt install mydumper` is version 0.10.1 (2019).** | Install guidance must point to official releases (fixed in `plan`). |
| 10 | **Objects whose DEFINER is missing restore fine, then fail at runtime** ("definer does not exist"), including plain INSERTs through a trigger. The data is byte-identical. | Verification must go beyond data: check every DEFINER exists, or re-own objects (F6). |
| 11 | All hostile data types (emoji, latin1, double-encoded text, zero dates, `DECIMAL(65,30)`, BIT, unsigned max, 6 MB blobs, JSON, rows without keys) arrived **byte-identical** MariaDB → MariaDB once the run succeeded. | MyDumper's data path is trustworthy; the risks are in setup, objects and error handling, which is exactly TugDB's layer (ADR 0001). |

## Still to test

- A real cPanel host (some allow SSH with a jailed shell; some offer `SHOW CREATE ROUTINE`).
- Behaviour with writes during a `NO_LOCK` dump (measure the inconsistency).
- Interrupting through `toxiproxy` mid-dump and mid-load (SP-05 input).
- The 4 MB `max_allowed_packet` destination with the 6 MB blobs (blocked so far by finding 8 on the MySQL path).
