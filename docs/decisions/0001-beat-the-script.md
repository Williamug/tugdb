# ADR 0001: TugDB must beat the 20-line script

- **Status:** Accepted
- **Date:** 2026-12-19

## Context

An experienced developer can already migrate a MySQL database with a short script:

```bash
mydumper -h old -u u -p "$PW" -B shop --stream | zstd | ssh vps 'zstd -d | myloader --stream -d /tmp/x'
```

That script is fast and it's free. If TugDB only wraps it, nobody needs TugDB. The script's weakness is everything around the copy: it has no idea whether the migration *will* work, it dies with the SSH session, it can't resume, and when it exits 0 it can't prove the data arrived intact.

So TugDB's value is **preventing failed or silently wrong migrations**. Every feature has to answer: *which failure does this catch that the script doesn't?*

## Decision

1. The value is the failure catalogue below. A failure mode counts as **handled** only when TugDB detects it (before the migration, or during it with a clear message) **and** an automated test proves that.
2. Engineering effort goes to the catalogue first. The dashboard, scheduling and team features wait until v1 has shipped (see ADR 0002).
3. Speed has to be on par with the script, not ahead of it. Nobody switches tools to save 10%. They switch to stop losing a Saturday.

## Failure catalogue

| # | Failure in the wild | What the script does | What TugDB does | Where | Status |
|---|---|---|---|---|---|
| F1 | Destination lacks a collation (MySQL 8 `utf8mb4_0900_ai_ci` → older MariaDB) | Fails mid-import, partial DB | Blocker in `plan` | planner | ✅ Phase 1 |
| F2 | Destination user lacks CREATE VIEW / TRIGGER / CREATE ROUTINE / EVENT / REFERENCES | Fails late, after the data is loaded | Blocker in `plan` | planner | ✅ Phase 1 |
| F3 | Destination already has data | Silently mixes or overwrites | Warning, then explicit confirmation | planner + migrate | ✅ `migrate` refuses without `--overwrite` |
| F4 | MyISAM tables written during the dump | Inconsistent copy, no warning | Warning, with an explanation | planner | ✅ Phase 1 |
| F5 | Tables without a primary key | Fine, but can't resume | Warning; table copied whole | planner | ✅ Phase 1 |
| F6 | Views, triggers or routines with a `DEFINER` user that doesn't exist on the destination | Restore looks perfect; inserts through triggers fail at runtime (seen in the lab) | Warning in `plan`, with a fix (create the user, or re-own the objects) | planner | ✅ `migrate` requires `--definers keep\|reown`; verification checks every owner exists |
| F7 | `max_allowed_packet` on the destination smaller than the largest row or statement | Import fails on big BLOB/TEXT rows | The largest row is measured (escaped as in the dump) when the destination's limit is smaller; blocker with the value to set | planner + runner | ✅ plan blocks with exact sizes; the runner re-checks the dump's real largest statement before restoring; a restore that still hits it is explained in plain words |
| F8 | Different `sql_mode` (strict) rejects zero dates or truncated values | Import errors, or rows quietly altered | Warning listing the risky modes | planner | ✅ partial |
| F9 | Not enough disk on the destination | Fails at 80% after hours | Pre-check on the runner (ADR 0003) | runner | ✅ preflight (fails below 25% of source size, warns below 100%) |
| F10 | Source not reachable *from the destination* (cPanel Remote MySQL allowlist) | Fails right away, cause unclear | The runner tests connectivity from the server before anything runs | runner | ✅ preflight, with the cPanel Remote MySQL hint |
| F11 | SSH session drops (laptop sleeps, Wi-Fi changes) | Whole migration dies | Runner carries on without the laptop; `tug status` reattaches | runner | ✅ tested in the lab (Ctrl-C mid-run) |
| F12 | Process killed or network interrupted mid-load | Start over from zero, or worse, trust a half-loaded table | `tug resume`: a dump that passed its checks is reused once the source is confirmed unchanged; destination tables identical to the source (rows, columns, indexes, foreign keys) are kept, the others reloaded whole; verification at the end | state + runner | ✅ crashes during extract and restore, before the database existed, a changed source, a leftover MyLoader, MySQL 8 → MariaDB with a renamed database (lab) |
| F13 | Import "succeeds" but rows are missing or different | Exit 0, nobody knows | Row counts plus chunk checksums; a migration is never "successful" without them | verify | ✅ checksum of every row on both servers, narrowed to key ranges; a migration completes only if it matches. FLOAT and DOUBLE rendered in one notation, since MySQL prints small values in e-notation where MariaDB doesn't (a false alarm between them until F30's change) |
| F14 | Character-set damage (latin1 data declared as utf8, double encoding) | Garbled text found weeks later | Checksum mismatch flags it | verify | ✅ text and binary are hashed as stored bytes, never converted (lab: a trailing space and a mojibake row are caught) |
| F15 | Time zone differences shift TIMESTAMP values | Silent | Note in `plan`, checked by verification | planner + verify | ✅ note; checksums read TIMESTAMP in UTC on both sides, so a shifted value is caught |
| F16 | Overloading a production source | Site slows down | Worker caps and throttling: the runner measures the source's load (running queries, minus the migration's own) every second and freezes MyDumper, and holds back its own queries, while it is above `--max-load` | runner | ✅ lab: paused under simulated load and resumed, including a 77-second freeze mid-dump of 3.9 million rows (past the server's 60-second write timeout) as the cPanel user and as an ordinary MySQL 8 user; never paused by its own 8 workers |
| F17 | Routines owned by another account are unreadable to the migration user | MyDumper writes `(null);`, MyLoader crashes, view left as a table, routines lost (lab, SP-08) | **Blocker** in `plan`, with the grant or account to use | planner | ✅ plan |
| F18 | Source `sql_mode` has values MySQL 8 removed (e.g. `NO_AUTO_CREATE_USER` from MariaDB) | MyLoader fails and crashes (lab, SP-08) | Harmless removed values (`NO_AUTO_CREATE_USER`, `NO_*_OPTIONS`) are left out of the dump; compatibility modes (`ORACLE`, `MSSQL`, …) block in `plan` | planner + runner | ✅ MariaDB 10.6 → MySQL 8.4 verified IDENTICAL in the lab |
| F19 | Dump tool skips triggers, routines and events by default | Silently missing objects | Always exported; verification compares object lists | runner + verify | ✅ |
| F20 | Dump tool exit codes are unreliable (exit 1 on warnings with a complete dump, 0 isn't proof either) | Script stops on a good dump, or trusts a bad one | Success judged from outputs plus verification, never exit codes alone | runner + verify | ✅ CRITICAL lines, dump metadata row counts vs source, quick verify (lab: a stopped MyDumper exited cleanly with 8% of the rows) |
| F21 | No RELOAD privilege plus MyISAM tables: no consistent snapshot is possible | Inconsistent copy with no warning | Plain statement in `plan`; recommend offline cutover | planner | ✅ plan, `migrate` summary and result; lock mode chosen per source |
| F22 | Integer primary keys with large gaps (hashed or Snowflake-style ids) | MyDumper's `--rows` splits by key range into tens of thousands of empty chunks; a 179 MB database ran for 10+ minutes and never finished (lab) | Chunk by file size (`--chunk-filesize`), not rows | runner | ✅ |
| F23 | The migration user can't see stored routines (no EXECUTE, SHOW_ROUTINE or SHOW CREATE ROUTINE): `information_schema` simply lists none | Routines silently left behind; a verifier comparing lists sees "none = none" | `plan` blocks before copying, with the grant to add; verification says it can't check them and fails | planner + verify | ✅ |
| F24 | Source user with RELOAD: on MySQL 8 without BACKUP_ADMIN, or with any non-InnoDB table (MySQL or MariaDB, even as root) | MyDumper stops before dumping: `LOCK INSTANCE FOR BACKUP` refused, or "Non transactional table found" | Lock options chosen from the source's flavor, privileges and engines (`--skip-ddl-locks`, `--no-trx-tables`); the summary says what the snapshot guarantees | runner | ✅ MySQL 8.0 and MariaDB 10.6 sources tested in the lab |
| F25 | MySQL 8 → MariaDB: the dump carries MySQL-only text: `ENCRYPTION='N'` (on MyDumper's placeholder table for each view) and, before views, triggers and routines, `SET collation_connection = utf8mb4_0900_ai_ci`, which MariaDB before 11.4.5 doesn't know | Restore fails (`Unknown option 'ENCRYPTION'`, `Unknown collation`) | On MySQL → MariaDB the runner rewrites the small schema files: `ENCRYPTION='N'` (MariaDB's default anyway) removed; a missing 0900 connection collation replaced by the closest the destination has. `ENCRYPTION='Y'` is never dropped | runner | ✅ MySQL 8.0 → MariaDB 11.4 and 10.6, IDENTICAL, objects work |
| F28 | MySQL 8 tables in `utf8mb4_0900_ai_ci` (MySQL 8's default) into MariaDB before 11.4.5, which lacks it | Restore fails on the first table | `plan` blocks (`compat.collation`) and explains the options. With `--convert-collations` (opt-in), tables and columns are converted to `utf8mb4_unicode_520_nopad_ci` / `utf8mb4_nopad_bin`, the closest NO PAD equivalents, measured on every BMP character (SP-08 finding 29); `plan` lists what that changes. A value the converted unique index can no longer tell apart stops the restore with an explanation | planner + runner | ✅ |
| F29 | Restoring as an ordinary destination user (no SUPER / BINLOG ADMIN), as on shared hosting or a managed database | MyLoader can't turn off the binary log for its session (`SET SQL_LOG_BIN = 0`, ERROR 1227), warns and exits 1 for a complete restore; a script that trusts the exit code reports failure, one that ignores it misses real errors | The restore is written to the destination's binary log like any other change (`--enable-binlog`), so no privilege is needed and replicas and point-in-time recovery of the destination get the data | runner | ✅ MySQL 8.0 → MariaDB 10.6 as `app_user` in the lab |
| F30 | FLOAT columns: the server prints a FLOAT rounded to 6 significant digits, and a logical dump (MyDumper, mysqldump) carries only that text | Every FLOAT with more digits silently changes in its last bits (0.14430007 becomes 0.1443); a checksum of the printed values can't see it | `plan` warns and names every FLOAT column, suggesting DOUBLE where the digits matter; verification compares FLOAT at the 6 digits a copy keeps, and DOUBLE exactly | planner + verify | ✅ found when an exact comparison flagged 4,788 of 5,000 migrated values in the lab |
| F26 | Dates the source stored (`2019-00-15`, or `2024-02-30` under `ALLOW_INVALID_DATES`) are restored under the dump tool's `sql_mode` | **Silently changed to `0000-00-00`**: same row count, the restore only logs "Warnings found during INSERT". Lab: MySQL 8.0 → 8.4 and MariaDB 10.6 → 11.4 | Dump and restore under a fixed `sql_mode` that keeps every stored value; checksum verification confirms it | runner + verify | ✅ every route in the lab |
| F27 | Triggers, routines and events lose the `sql_mode` they were created with: the dump tool recreates them all under its own session mode | **Behaviour changes silently**, e.g. a trigger now under `STRICT_TRANS_TABLES` rejects inserts the original accepted. Happened on every lab migration | Recreate each object whose mode differs under the source's mode after the restore; both verifiers compare object modes | runner + verify | ✅ |
| F31 | A destination writing a binary log (MySQL 8's default) with `log_bin_trust_function_creators` off: only SUPER may create triggers and functions, and a function declared with none of DETERMINISTIC, NO SQL or READS SQL DATA is refused even for an administrator | Restore fails on the first trigger or function: ERROR 1419 (no SUPER) or ERROR 1418 (undeclared function) | `plan` blocks (`destination.binlog_routines`, `destination.binlog_unsafe_functions`): it names the triggers and functions, and the fix: `SET GLOBAL log_bin_trust_function_creators = 1` (plus the config line; on a managed database, its parameter group), a restore user with SUPER, or declaring the functions. A warning instead when roles may grant SUPER. The rule was measured on MySQL 8.0 and 8.4 and MariaDB 10.6 and 11.4 (SP-08 findings 34, 35) | planner | ✅ Phase 3 |

New failure modes found in testing or in user reports are added here first, then built.

## Consequences

- "Done" for v1 means every row in this table has a test (see `tests/failures/`, to be created in Phase 3).
- Marketing writes itself: "TugDB catches these 30 ways a migration goes wrong." (F17–F21 were found by the lab on its first day, F22 by the first runner test, F23–F24 while testing checksums against a MySQL 8 source, F25–F26 by the first complete MySQL 8 source migration, F27 while fixing F26, F28 while fixing F25, F29 while preparing the hands-on step for F28: the lab had only ever restored as an administrator, F30 while fixing a false alarm between MySQL and MariaDB: comparing FLOATs bit for bit showed that every migration had rounded them.)
- Features that catch no failure on this list are out of scope until v1 ships.
