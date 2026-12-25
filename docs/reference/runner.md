# How the runner works

`tug migrate` doesn't move data through your computer. It starts a runner on a server and follows it from your computer. This follows [ADR 0003](../decisions/0003-execution-placement.md).

## Placement

1. The destination's SSH host, if it has one. This is the default because the data never leaves the destination's network twice.
2. Otherwise the source's SSH host.
3. Otherwise TugDB refuses.

Databases are addressed as the server sees them: the `--host` of an SSH-tunnelled connection is already resolved on its SSH server. When both connections use SSH, they must use the same server for now.

## Deployment

- `uname -s -m` picks the binary: `tug-linux-amd64` or `tug-linux-arm64`, found next to your `tug` (following a symlink to where `tug` is really installed). On a Linux computer of the server's architecture, `tug` itself is the runner.
- It's uploaded to `~/.tugdb/bin/tug-<sha256 prefix>` and checked with `sha256sum`. An identical binary is reused; a different build gets a new name.
- The runner on the server must print the same `tug version` line (version and commit) as your `tug`, or the migration is refused before it starts: a `tug-linux-*` file left over from another version would otherwise run an older migration engine.
- `~/.tugdb` and everything below it is mode `0700`.

## Run folder

Each migration gets `~/.tugdb/runs/<id>/` (mode `0700`):

| File | Contents | Lifetime |
|---|---|---|
| `job.json` | What to do: endpoints (no passwords), lock mode, definer mode, overwrite, workers, throttle limit (`max_load`), source table list | Kept |
| `secrets.json` | The two database passwords | Deleted by the runner as soon as it has read them |
| `state.json` | Status, stages, warnings, verification result; written atomically | Kept |
| `runner.log` | The runner's log (never contains passwords) | Kept |
| `extract.log`, `restore.log` | MyDumper's and MyLoader's own output | Kept |
| `tmp/` | Temporary files of MyDumper/MyLoader (instead of the server's `/tmp`) | Deleted after a verified migration; kept after a failure until `tug clean` |
| `dump/` | The staged, compressed dump | Deleted after a verified migration unless `--keep-staging`; kept after a failure until `tug clean` |
| `dump-complete.json` | Written when the dump passed every check (attempt, time, rows): only such a dump is reused by `tug resume` | Kept; removed when the dump is discarded |
| `schema-adjusted.txt` | The changes made to the dump's schema files (MySQL → MariaDB, `--convert-collations`), so a resumed attempt reports them and knows the files differ from MyDumper's | Kept |

Passwords never appear on a command line (`ps` shows every user's arguments) and never in a log.

The runner is started with `setsid nohup … &`, so it survives the SSH session closing. `tug status` reads `state.json`, and if it says "running" but the process is gone, reports it as failed.

**Passwords are never left on the server.** `secrets.json` is deleted as soon as the runner has read it. MyDumper and MyLoader read theirs from an option file that is deleted before anything is written to it, and passed to them open (`/proc/self/fd/3`): the system frees it when they end, even if everything is killed.

## Throttling

A migration reads the whole source, which can slow a busy production site down (F16). The runner watches the source and pauses its work there while the source is busier than `--max-load`.

**The load** is `Threads_running` (queries running at that moment) minus the running connections that come from the runner's own host: MyDumper's and verification's queries are running too, and counting them would make the migration pause itself. The runner measures it every second over one connection of its own. Any user may read `Threads_running`. A user without the PROCESS privilege (shared hosting) sees only its own connections in the process list, which are exactly the ones to subtract. If the load can't be measured, the migration goes on unthrottled and adds a warning.

**The limit** defaults to 25 running queries, or 20% above the source's load when the plan ran if that is higher, so an already busy server doesn't stop the migration from the first second. `--max-load off` disables it.

| Stage | While the source is busy |
|---|---|
| extract | MyDumper is frozen (`SIGSTOP`), when that is safe (below), and continued (`SIGCONT`) after 3 seconds in a row at or under the limit, or after a minute. Its sessions get `net_write_timeout=86400`: a frozen client stops reading, and with the default of 60 seconds the server aborts its query after a minute (lab: `Lost connection to MySQL server during query`, exit 1). The exact row counts on the source wait before each table. |
| restore (resume only) | The comparison of each destination table with the source waits before each table. The restore itself writes to the destination and isn't throttled. |
| verify | Waits before each table. A table already being checksummed finishes. |

`state.json` has `throttled` while paused, which `tug status` shows, and each stage's result says how often and how long it paused.

**When MyDumper is not frozen.** A frozen MyDumper keeps its locks. If the application's writes wait for one of them, they count as load, the load never drops, and the pause never ends (lab: 40 connections updating a MyISAM table stopped completely until MyDumper was killed). So:

| Lock mode | MyDumper may be frozen |
|---|---|
| `SAFE_NO_LOCK` (every table InnoDB) | Any time |
| `AUTO` (RELOAD privilege) | Once its log says that every thread is done with the non-transactional tables, which it copies first |
| `NO_LOCK` (non-InnoDB tables, no RELOAD) | Never: even a plain read of a MyISAM table blocks its writers while it is stalled. The runner's own queries still wait. Use fewer `--workers` to go easier on the source |

**A pause of MyDumper lasts a minute at most;** then it works for at least 10 seconds. Its open transaction holds metadata locks, so an `ALTER TABLE` on the source would wait for it, with every query on that table queued behind.

**If the runner is killed, MyDumper is killed with it** (`PR_SET_PDEATHSIG`), frozen or not, which releases its locks.

**Not used: MyDumper's `--throttle`.** It only lengthens the sleep between its queries, by microseconds, and a dump streams each table through few long queries: under three times the limit, extraction took 0.7 s instead of 0.5 s, and its log never mentioned it.

**Pausing has a cost.** A consistent snapshot stays open while paused, so on a busy InnoDB source the undo history grows until the copy finishes. On a source that stays busier than the limit, the copy works about 10 seconds in every 70, and verification stays paused; `tug status` says so, and a higher `--max-load` lets it go on.

## When the network dies

MyDumper and MyLoader rely on the system's TCP keepalive to notice that the other end is gone, which takes two hours by default on Linux. Lab: with the source taken off the network, a copy hung for 16 minutes without an error, and didn't recover when the network returned. So the runner looks for signs of life every 15 seconds:

| Sign | Meaning |
|---|---|
| The dump grows (extract) | The tool works |
| The database shows a query running from the runner's host | The tool works, or waits for a lock or a slow query |
| MyDumper is frozen by the throttle | The runner itself holds it back |

After 3 minutes without any of them, the runner stops the tool, and the stage fails saying whether the database stopped answering or the tool lost its connections. `tug resume` continues from there. An outage shorter than that is left to TCP: in the lab, a copy carried on by itself after 60 seconds without a network. The runner's own queries, such as verification's checksums, notice a dead connection by themselves (lab: 2 min 20 s).

## Resuming

An attempt that fails early, for example because the network is still down, changes nothing for the next one: `state.json` carries over that a restore had begun (`restore_started`) and how large the staged dump is.

`tug resume <id>` uploads the passwords again and starts the runner with `--resume` in the same run folder. `state.json` then counts the attempt (`attempt`) and keeps why the previous one stopped (`previous_error`). Every stage runs again, but:

| Stage | On resume |
|---|---|
| preflight | As usual; the disk check is skipped when the dump is reused. |
| extract | With `dump-complete.json` present, MyDumper doesn't run. The dump's row counts are compared with the source again: if they differ, the dump is discarded and the stage fails before anything is written. |
| restore | If the previous attempt started restoring, each destination table is compared with the source (checksum of every row, columns, indexes, foreign keys). MyLoader gets only the tables that differ plus every view (`--tables-list`, `--drop-table=DROP`, `--checksum skip`), and re-runs the database's trigger and routine files, which drop and recreate each object. With nothing to reload and nothing missing, MyLoader doesn't run. Then objects get their source `sql_mode` back, as on every restore. |
| verify, cleanup | As usual. |

Why a whole table and not the chunk: MyLoader's own `--resume` replays whole files from a list, and a file that was half loaded would be loaded twice. A table is the smallest unit TugDB can prove complete with a checksum. MyLoader adds a table's secondary indexes after its rows and foreign keys last, so a table with every row can still be incomplete: that's why indexes and foreign keys are part of the comparison.

When only the runner is killed, MyLoader carries on alone until it has loaded the dump. (MyDumper is killed with the runner; before v1.0.0-rc.3 it wasn't.) `tug resume` lists processes named `mydumper*` / `myloader*` (MyLoader renames itself `myloader_loader`) whose arguments name the run folder, and refuses while any are alive; `tug clean` leaves such a migration alone.

## Stages and success rules

| Stage | What | Fails when |
|---|---|---|
| preflight | MyDumper/MyLoader present and ≥ 1.0; both databases reachable **from the server**; not the same database; free disk | Tools missing or too old; a database unreachable; both connections lead to one database; free space under 25% of the source size (warns under 100%) |
| extract | MyDumper: data chunked by file size, zstd, triggers + routines + events. Its session `sql_mode` is fixed (see restore), so the dump never carries values MySQL 8 removed (F18). Lock options follow the source (F24): `--skip-ddl-locks` on MySQL without BACKUP_ADMIN, `--no-trx-tables` with non-InnoDB tables under a lock. | A `CRITICAL` line; exit code other than 0/1; no metadata file; a table's schema file missing; triggers/routines expected but absent; **row counts in the dump metadata differ from exact counts on the source** ([unless the source changed](#a-source-that-is-still-in-use)); the dump's largest statement (`max-statement-size`) is bigger than the destination's `max_allowed_packet`, in which case nothing has been written to the destination yet |
| restore | MyLoader into the destination database, `--drop-table` with `--overwrite`, `--skip-definer` with `--definers reown`. Data is dumped and restored under a fixed `sql_mode` that keeps every stored value (F26). Then each trigger, routine and event whose `sql_mode` differs from the source's is recreated under the source's (F27). MySQL → MariaDB: before MyLoader, the dump's schema files (never data files) are adjusted: `ENCRYPTION='N'` removed, and MySQL's `utf8mb4_0900_ai_ci` connection collation of views, triggers and routines replaced by `utf8mb4_unicode_520_nopad_ci` if the destination lacks it (F25). With `--convert-collations`, table and column collations are converted the same way (F28). When the schema was adjusted, MyLoader's own comparison with MyDumper's schema checksums is skipped (`--checksum skip`): the definitions differ on purpose, and TugDB's verification checks the result. The restore is written to the destination's binary log (`--enable-binlog`), so an ordinary destination user can run it and replicas get the data (F29). The stage output lists what changed. | A `CRITICAL` line or any non-zero exit. Known causes (too-large rows, rejected `sql_mode`, missing owners, a duplicate key after a collation conversion) are explained in plain words. An object that can't be recreated under its source mode is put back and the stage fails. |
| verify | Lists of tables, views, triggers, procedures, functions, events, foreign keys; every DEFINER exists on the destination; per table, its columns, indexes and foreign keys, the row count and a **checksum of every row** (see below). With `--verify quick`, exact `COUNT(*)` instead of checksums. Tables are compared in parallel (`--workers`). | Any difference ([unless the source changed](#a-source-that-is-still-in-use)); or routines the source user can't see (F23). Tables and objects only the destination has are listed, not a failure |
| cleanup | Delete `dump/` and `tmp/`, unless `--keep-staging`. Also after a migration that ends as `copied`. Skipped after a failure: see [`tug clean`](cli.md#tug-clean-migration-id). | — |

Exit codes alone are never trusted (F20). In the lab, a MyDumper stopped mid-run exited cleanly and wrote a metadata file, with 8% of the rows. The row-count comparison is what caught it.

## A source that is still in use

If the application writes during the migration, the source has moved on by the time the copy is compared. That says nothing about the copy, so such tables don't fail the migration, but it can't end as `completed` either: its status is `copied`, and `state.json` lists the tables in `source_changed`.

A difference is put down to the source only when all of this holds:

- the source server says the table was modified after the copy began (`UPDATE_TIME`, compared with the server's own clock). If the server doesn't know, the difference is a failure;
- if row counts differ after the dump, MyDumper's log says that it finished and wasn't stopped (F20);
- the destination holds exactly as many rows of that table as the dump;
- everything else matches: all objects, owners, indexes and foreign keys, and every table that didn't change.

Without a consistent snapshot (`NO_LOCK`), tables that changed may also have been copied at different moments.

## How the checksum works

Each server hashes its own rows, so the data isn't copied again for checking. Only a count and two sums per table cross the network.

1. **Each column is rendered the same way on MariaDB and MySQL** (measured in the lab across MariaDB 10.6, 11.4 and MySQL 8.0, 8.4):

   | Column type | Rendered as |
   |---|---|
   | integers, `DECIMAL`, dates, times, `YEAR` | `CAST(c AS CHAR)` |
   | `FLOAT`, `DOUBLE` | `CAST(c AS CHAR)` with any e-notation written out in full. Both servers print the same digits, but MySQL switches to e-notation for small values sooner: `3.15781e-6` on MySQL is `0.00000315781` on MariaDB. Not `DECIMAL`: `CAST(float AS DECIMAL)` differs between servers. Not a binary decomposition: MariaDB's `LOG2(2^29)` is `29.000000000000004`. |
   | `BIT` | its number |
   | MySQL `JSON` | `MD5` of its text (the same text a dump writes, and that MariaDB stores as `LONGTEXT`) |
   | text, binary, `ENUM`, `SET`, spatial | `MD5` of the stored bytes. Never converted, so a character-set change shows as a difference (F14). |
   | NULL | `~`, which no rendering above can produce |

2. **A row's hash** is the `MD5` of its columns joined by `#`, in the source's column order.
3. **A table's checksum** is the row count plus two sums of 60-bit slices of the row hashes. Sums don't depend on row order, so no sorting and no key is needed. Unlike XOR, a duplicated row isn't cancelled out.
4. **The session time zone is UTC** on both sides, so `TIMESTAMP` values compare as stored (F15).
5. **When a table differs** and has a single integer primary key, it is split into 64 key ranges, each checksummed on both sides. The result names up to five differing ranges (`id 1–16`).

Columns that exist on only one side are reported as such, without a content comparison.

**Precision of approximate numbers.** A `DOUBLE`'s text is exact: it reads back to the stored value (in the lab, every DOUBLE of 27,156 test rows, including every power of two and its neighbours). A `FLOAT` is printed rounded to **6 significant digits** on both servers, and that text is all a logical dump carries, so a copy keeps a FLOAT to 6 digits and the bits beyond them change: in the lab, 4,788 of the 5,000 `orders.ratio` values. Verification therefore compares FLOAT at those 6 digits, and `plan` warns about every FLOAT column (F30). A change within the 6 digits, or of the sign, is caught; one beyond them is not.

Besides rows, verification compares each trigger's, routine's and event's `sql_mode` (F27), ignoring order and the values MySQL 8 removed without effect.

The checksum can't tell *which* side is right, only that they differ. If the copy ran without locks (no RELOAD and MyISAM tables), writes by the application during the copy are the most likely cause, and the failure message says so.

The lab checks this verifier against an independent one ([ADR 0004](../decisions/0004-testing-strategy.md)); they agreed on all 13 deliberate corruptions and on every clean copy.
