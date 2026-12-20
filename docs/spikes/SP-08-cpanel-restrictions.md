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

### Found while building the runner (Phase 2 and after)

| # | Finding | Consequence for TugDB |
|---|---|---|
| 12 | **MyDumper `--rows` splits integer keys by value range.** On sparse ids (gaps of millions) a 179 MB database produced 40,000+ chunk files and ran for over 10 minutes without finishing. | New failure F22. The runner splits by file size (`--chunk-filesize`); the same database takes about 5 seconds. |
| 13 | **A MyDumper stopped mid-run exits cleanly and writes a complete-looking metadata file**, holding 8% of the rows. | Row counts in the dump metadata are compared with exact counts on the source before restoring (F20). |
| 14 | **The `sql_mode` is in every dump file**, not just the metadata: each file starts with `SET SQL_MODE='…'`. Cleaning the metadata alone still crashes MyLoader. | Rewriting the dump would double the disk work. |
| 15 | **MyLoader ignores a `[myloader_session_variables]` override**: it applies the metadata's `sql_mode` regardless. | Fixing it at restore time doesn't work. |
| 16 | **MyDumper writes its own session `sql_mode` into the dump**, so `[mydumper_session_variables] SQL_MODE='…'` in its option file produces a clean dump. | How TugDB fixes F18: no rewriting, no extra disk. |
| 17 | **MyLoader reports a too-large row as `Lost connection error`.** The real cause (`max_allowed_packet`) is only in an earlier WARNING line. | The runner searches the whole log and explains known causes (F7, F18, F6) in plain words. |
| 18 | **A crashed MyLoader leaves temporary folders and named pipes in `/tmp`.** | The tools' temp folder is the migration's run folder; it's removed after success and kept with a failed run. |
| 19 | **Raw sizes mislead: a 6.0 MB blob became a 10.8 MB INSERT** once escaped (`LENGTH(QUOTE())` 11,324,621; MyDumper's `max-statement-size` 11,324,686). **That metadata value is the exact threshold:** a `max_allowed_packet` 1 KiB below it failed, 1 KiB above it succeeded. | `plan` measures quoted and escaped lengths (an upper estimate, 64 KiB margin), and the runner compares `max-statement-size` with the destination before restoring (F7). |

### Found while building checksum verification

| # | Finding | Consequence for TugDB |
|---|---|---|
| 20 | **Rendering a value as text is not the same on every server.** Measured across MariaDB 10.6, MariaDB 11.4 and MySQL 8.4 on the lab data: `CAST(… AS CHAR)` of integers, `DECIMAL(65,30)`, `FLOAT`, `DOUBLE`, dates, `DATETIME(6)`, `TIME` and `YEAR` agrees everywhere (with `time_zone` UTC); `BIT+0` agrees; `MD5` of text in any character set, binary, `ENUM`, `SET` and of MySQL `JSON` text against MariaDB `LONGTEXT` agrees. **`CAST(float AS DECIMAL(65,30))` gives different digits on all three, even between MariaDB versions.** | The checksum renders numbers with `CAST(… AS CHAR)` and everything else as `MD5` of stored bytes. Verified with no false alarms MariaDB → MariaDB, MariaDB → MySQL 8.4 and MySQL 8.0 (`JSON`) → MariaDB 11.4. |
| 21 | **MySQL 8 converts the result of `QUOTE()` of a BLOB to the connection character set** and fails on binary data (`Error 3854`). MariaDB doesn't. Counting the escaped bytes with nested `REPLACE()` works, but `REPLACE` of `X'00'` on 6 MB blobs took over two minutes on MariaDB 10.6. `SET NAMES binary` makes `QUOTE()` work on both, in 0.3 s for 203 × 6 MB rows. | The row measurement runs on its own session with `SET NAMES binary` (fix PR separate from checksums). The integration test now includes bytes that are invalid text, on both engines. |
| 22 | **MyDumper's locks fail for any source user with RELOAD in two cases.** (a) MySQL 8 without BACKUP_ADMIN: the default DDL lock `LOCK INSTANCE FOR BACKUP` is refused. `--sync-thread-lock-mode` and `--no-backup-locks` don't change it; `--skip-ddl-locks` does, and FTWRL then works with RELOAD alone. (b) Any non-InnoDB table, on MySQL **and MariaDB, even as root**: "Non transactional table found … use `--trx-tables=0`"; `--no-trx-tables` works. Lock-free modes (`SAFE_NO_LOCK`, `NO_LOCK`) take neither lock. Measured with MyDumper 1.0.19 on MySQL 8.0 and MariaDB 10.6, all ten user/table/mode combinations. | F24, fixed: the runner adds `--skip-ddl-locks` and `--no-trx-tables` from the source's flavor, privileges and engines. |
| 23 | **Without EXECUTE (or SHOW_ROUTINE), `information_schema.ROUTINES` lists nothing** on MySQL 8: no error, no hint. The lab's MySQL `migrator` user sees 0 of 2 routines. | New F23. `plan` and verification both read the source user's grants: `plan` blocks before copying, verification reports routines as unverifiable. With EXECUTE added, the user sees them but still can't read their code (F17 takes over); with SHOW_ROUTINE the plan is feasible. |
| 24 | **MySQL 8 → MariaDB: `CREATE TABLE … ENCRYPTION='N'`** in MyDumper's schema files; MariaDB 11.4 stops the restore with `Unknown option 'ENCRYPTION'`. | New F25: leave MySQL-only table options out on the way to MariaDB. |
| 25 | **Zero-part dates silently changed** (MySQL 8.0 → 8.4, identical server `sql_mode`): MyDumper's dump `sql_mode` is the source session's without `STRICT_TRANS_TABLES` plus `NO_AUTO_VALUE_ON_ZERO`, so it keeps `NO_ZERO_IN_DATE`. Non-strict `NO_ZERO_IN_DATE` turns `2019-00-15` into `0000-00-00` with a warning; MyLoader only logs "Warnings found during INSERT … (null)". Checksum verification and the oracle both caught it. | New F26: the data must be restored under a `sql_mode` that keeps stored values. |
| 26 | **MyDumper creates every trigger, routine and event under its one session `sql_mode`**, not the one each was created with (MyDumper writes no per-object mode). The lab's objects (empty mode on cPanel) arrived as `NO_AUTO_VALUE_ON_ZERO,ERROR_FOR_DIVISION_BY_ZERO,…` on MariaDB and `STRICT_TRANS_TABLES,…` on MySQL 8.4. An override via `[mydumper_session_variables]` replaces the mode exactly; MyDumper otherwise adds `NO_AUTO_VALUE_ON_ZERO` itself. | New F27. Dump under a fixed value-preserving mode (`NO_AUTO_VALUE_ON_ZERO,NO_ENGINE_SUBSTITUTION,ALLOW_INVALID_DATES`), which kept zero-part, invalid and zero dates byte-identical on all four routes where MyDumper's own mode changed or crashed (also fixes #25). Then recreate objects under their source mode. |
| 27 | **MariaDB reports `ALLOW_INVALID_DATES` of routines as `INVALID_DATES`** in `information_schema.ROUTINES` (the old `mysql.proc` name), while triggers and events show `ALLOW_INVALID_DATES`. Neither MariaDB nor MySQL accepts `INVALID_DATES` in `SET sql_mode`. | Translate it before comparing or setting. |
| 28 | **What MariaDB refuses in a MyDumper dump of MySQL 8.0**, loading each schema file on its own: MariaDB 11.4 only the placeholder table MyDumper creates for a view (`ENGINE=MEMORY ENCRYPTION='N'`); MariaDB 10.6 also `SET collation_connection = utf8mb4_0900_ai_ci` before the view, trigger and routines (`Unknown collation`). MariaDB ignores `/*!80016 DEFAULT ENCRYPTION='N' */` in `CREATE DATABASE`. MariaDB 11.4 lists the 0900 collations in `information_schema.COLLATIONS`. | F25 fixed by rewriting the schema files on MySQL → MariaDB. Tables in 0900 collations into older MariaDB stay blocked in `plan` (F28). |

## Still to test

- A real cPanel host (some allow SSH with a jailed shell; some offer `SHOW CREATE ROUTINE`).
- Behaviour with writes during a `NO_LOCK` dump (measure the inconsistency).
- Interrupting through `toxiproxy` mid-dump and mid-load (SP-05 input).
