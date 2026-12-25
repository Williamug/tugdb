# Changelog

What has been built so far, in order, and what the test lab found along the way. Failure numbers (F1–F31) refer to the catalogue in [ADR 0001](docs/decisions/0001-beat-the-script.md).

## Unreleased

### Throttling could lock up the source; finished migrations reported as failed

Found by testing the concerns of a full code review in the lab.

- **A pause could stop the application's writes for good (F16).** MyDumper was frozen while it held a lock on a MyISAM table. The site's updates waited for the lock, counted as load, and kept the pause going. This also happened without RELOAD (typical cPanel), where a stalled read of the table is enough. MyDumper is now frozen only when it can't block writes, and for a minute at most.
- **A killed runner left MyDumper behind,** frozen and holding its locks. It is now killed with the runner.
- **`tug migrate` could say FAILED for a migration that completed,** when the runner finished between reading its state and checking its process (15 of 40 runs over SSH round trips of 40 to 300 ms). The state is now read again first, and a lost connection is reported as that.
- **`state.json` writes are now serialized;** the size watcher, the throttle and the stages could collide.

### A dead network no longer hangs a migration

Found by the 10 GB test. When the network died without a signal while MyDumper was copying, the copy hung: 16 minutes later the migration still said `running`, and it didn't recover when the network came back. MyDumper and MyLoader rely on the system to notice a dead connection, which takes two hours by default.

- **The runner now watches both tools.** After 3 minutes without a sign of life, it stops the tool and the migration fails with the reason, ready for `tug resume`. A slow query, a wait for a lock, a throttle pause and a short outage don't count.
- **A pause can't outlast its connection.** Each measurement of the source's load now has 10 seconds; one stuck on a dead connection could have kept MyDumper frozen.

### A failed resume no longer breaks the next one

Found by the 10 GB test. A migration was interrupted during its restore, and a resume then failed early because the network was still down. The next resume no longer knew that the destination was half loaded: it loaded the whole dump again and stopped with `Table '…' already exists`. That a restore has begun is now carried over from attempt to attempt, and so is the size of the staged dump, which the failure message had stopped mentioning.

### `plan` no longer promises live migration

For a source with binary logging, `plan` said "live sync arrives with CDC support" and "available in a later release". Live migration is built only if people ask for it (ADR 0002). `plan` now says that the copy is offline and that writes must stop for the real move.

### Docs checked against the program

Every page was compared with the code and the commands' help, and the walkthrough was run again from start to end. Added: six missing `plan` checks in the CLI reference, a clean-up step, and "As built" notes where the decision records describe something that was built differently or not at all. Corrected: what a pause does on a source with MyISAM tables, which commands take `--json`, the end of the lab demo, which called a copy with changed dates identical, and text from before resume and verification existed.

### `tug clean` deletes the dumps failed migrations leave

A failed migration keeps its dump on the server for `tug resume`, and nothing ever deleted it: a full copy of the data, for good. `tug clean` lists what past migrations left on their servers; `tug clean <id>` and `tug clean --all` delete it after asking. Logs and history stay, `tug resume` still works, and nothing that is still running is touched.

### `tug connection remove` works after a migration

A connection used by any migration could never be removed, so its password stayed in the keychain, and the guide's clean-up step failed. Migration records now keep the connections' names instead of references to them. History stays in `tug status`; existing state is upgraded on the first run, after which an older `tug` can't record migrations in it. Removal is refused while a migration that uses the connection was last seen running, unless `--force` is given. `make lab-connect` now refreshes the lab's connections.

### A rehearsal works while the site is online

The guide recommends a rehearsal on the live site, but any new row made it fail. A migration whose only differences are tables the source changed after the copy began now ends as **`copied`** (exit code 3), names those tables and verifies the rest. It never counts as `completed`. The evidence is the source's own record of when each table changed; without it, a difference still fails. Changed tables are also no longer searched for differing rows, which took minutes on large ones.

### Safer choices before a migration, and no passwords left behind

- **`plan` said feasible, then the restore failed on object owners (F6).** An ordinary destination user can't create objects for other accounts (ERROR 1227). `plan` now says so, and `migrate` asks for `--definers reown`. Measured: on MariaDB 11.4, SUPER doesn't include that right any more; on 10.6 it does.
- **MariaDB 11.4's default collation was reported as unsupported.** MariaDB lists `utf8mb4_uca1400_ai_ci` without its character set; the full names are now read too.
- **One database under two connection names** could be copied onto itself with `--overwrite`, which replaced the source's tables. `plan` blocks it, and the runner checks again from the server. A `localhost` connection without SSH is refused, because it means another machine there.
- **`--overwrite` failed whenever the destination had a table of its own.** Such tables and objects are left alone, listed, and no longer fail verification or `tug verify`.
- **A killed runner left two files with passwords.** The tools now read them from a file that is already deleted.

## v1.0.0-rc.2 (2026-12-22)

The second release candidate. `plan` now catches failure F31, which writing the real-migration guide uncovered. There's also CI on every pull request, the guide itself, and a clearer install-script message. [Release notes](docs/releases/v1.0.0-rc.2.md).

### `plan` catches triggers and functions a binary-logging destination refuses (F31, PR #27)

Found while writing the real-migration guide. `plan` said feasible, and the restore failed.

**The rule,** measured on MySQL 8.0 and 8.4 and on MariaDB 10.6 and 11.4 with binary logging on and `log_bin_trust_function_creators` off:
- Creating a trigger or a function needs SUPER (ERROR 1419). Procedures, events and views don't.
- A function declared with none of DETERMINISTIC, NO SQL or READS SQL DATA is refused even for root (ERROR 1418).
- The variable set to 1 lifts both.
- MySQL 8 logs by default, so restoring a WordPress or WooCommerce database as an ordinary user hits this.

**Now:**
- `inspect` reads `log_bin_trust_function_creators`, and lists the source's functions without one of those characteristics.
- `plan` blocks on either case, naming the triggers and functions and the fixes: the variable (and its config line, or a managed database's parameter group), a user with SUPER, or declaring the functions.
- When roles may grant SUPER, the first case is a warning instead.

**Tested:**

| Test | Result |
|---|---|
| Unit tests | 8 cases, firing and not firing |
| Integration test, MySQL 8.4 and MariaDB 11.4 | Reads the variable, finds the undeclared function, sees root's SUPER |
| Lab: the guide's ordinary user into MySQL 8.4 | Blocked; completes and verifies after the fix |
| Lab: an undeclared function, root restorer | Blocked; completes after the fix |
| MariaDB destination (log off) | No finding |
| e2e into both destinations | IDENTICAL |

**Docs:**
- ADR 0001 F31 ✅ (all 31 handled again), SP-08 findings 34 and 35;
- the guide: `plan` catches it from rc.2;
- two troubleshooting rows, the getting-started check list.

### Continuous integration (PR #26)

GitHub Actions now checks every pull request, and every push to `develop` and `main`:
- **On Ubuntu and macOS:** `gofmt`, `go vet` and the unit tests with `-race`.
- **Builds:** every release platform, plus Windows.
- **The integration tests compile** (they still run locally, against Docker).
- **ShellCheck** on the scripts.
- **The release script end to end,** with a throwaway version and its checksums verified, and the install script installing that build.

Actions are pinned to commit hashes. The lab tests still run locally before each pull request: they need Docker databases and an SSH host. See CONTRIBUTING.

ShellCheck found one real bug in `scripts/release.sh`. With `pipefail`, `tar --version | grep -q bsdtar` could fail when `grep` stopped reading early, and the script would then pick GNU tar's options on a Mac. It now matches the text without a pipe. Two intentional cases in `lab.sh` are marked.

### Guide: your first real migration (PR #25)

[Your first real migration](docs/guides/first-real-migration.md): everything a new user needs to move a real site's database, written to be followed on real servers.
- A checklist of what to gather.
- Installing `tug`.
- Preparing the VPS: the SSH host key, MyDumper 1.0+, and a restore user (`127.0.0.1`, because TugDB connects over TCP).
- cPanel *Remote MySQL* for the VPS's IP, with a check from the VPS.
- Registering both databases through the VPS, reading `plan`.
- A rehearsal while the site stays online, then the cut-over.
- What to do when something fails, cleaning up, and a record sheet for testing the release candidate.

It says plainly that it has been run in the lab but not yet on real hosting.

**New failure F31 (open), found while writing it.** Restoring triggers and functions as an ordinary user into MySQL 8, where binary logging is on by default, fails with ERROR 1419, yet `plan` says feasible.
- Lab: MariaDB 10.6 → MySQL 8.4 as a user with ALL on its database only.
- With `log_bin_trust_function_creators = 1`, the same migration completed and verified.
- The guide gives that workaround and the alternative, a user with global rights.
- Recorded as ADR 0001 F31 ⏳ (catalogue now 31: 30 handled, 1 open) and SP-08 finding 34. A `plan` check is the planned fix.

Also: the docs index links the guide and counts SP-08's 34 findings (it said 18); `main`'s release merge commits are merged back into `develop`.

### Install script: clear message when there is no final release (PR #23)

Without `TUGDB_VERSION`, the script installs the latest final release. While only release candidates exist, GitHub's "latest" link leads to the releases page, and the script stopped with "not a version: releases" (found testing v1.0.0-rc.1 from GitHub). It now says there is no final release yet, and shows how to install a release candidate with `TUGDB_VERSION`. A failed lookup now says that GitHub couldn't be reached.

## v1.0.0-rc.1 (2026-12-21)

The first release candidate: everything in v1 (phases 0–3), packaged for macOS and Linux. [Release notes](docs/releases/v1.0.0-rc.1.md).

The entries below are in this release, newest first.

### License (PR #20)

TugDB is licensed under the Apache License 2.0: `LICENSE` holds the official text, unchanged, and `NOTICE` the copyright (William Asaba). Both are in every release package, and the Homebrew formula declares `Apache-2.0`. README and CONTRIBUTING say so; contributions come under the same license.

### Release packaging (PR #19)

Preparing v1.0.0: how `tug` gets onto people's computers, with its runners.

- **`make release VERSION=vX.Y.Z`** (`scripts/release.sh`) builds packages for macOS and Linux (amd64, arm64), plus `SHA256SUMS` and a Homebrew formula.
  - Each package holds `tug` and the Linux runner(s) `migrate` copies to servers.
  - All binaries carry the same version and commit. The archives are plain: no macOS metadata, owned by root.
  - It refuses uncommitted changes and malformed versions, and publishes nothing.
- **`scripts/install.sh`** downloads the package for the computer, checks it against `SHA256SUMS`, installs each version in its own folder under `~/.local/share/tugdb`, and links `~/.local/bin/tug`. It needs no sudo.
- **`tug version`** prints the commit too: `TugDB v1.0.0 (commit 1a2b3c4)`.
- **The runner must be the same build as `tug`.** After uploading, `migrate` and `resume` compare the server's `tug version` line with their own and refuse a mismatch. A `tug-linux-*` file left from another version would otherwise run an older migration engine unnoticed.
- **`tug` follows symlinks to find its runners,** so a `tug` linked into the PATH by the install script or Homebrew works.
- **Docs:**
  - install section (script, by hand, from source);
  - [Releasing](docs/guides/releasing.md), the v1.0.0 release notes;
  - reference and troubleshooting updates (runner mismatch, unsigned macOS binaries, checksum failure);
  - the docs index status.
- **Windows** isn't packaged: the CLI builds but has never been tested there; WSL runs the Linux package.

**Verified:**

| Test | Result |
|---|---|
| Test release `v0.0.0-test` | Four packages with the right files; archives clean and root-owned |
| Install script on macOS (Apple silicon) | Installed; `tug` linked into the bin folder |
| Install script on the lab VPS (Linux, ARM64) | Installed |
| A package with one byte changed | Refused; nothing installed |
| Lab migration with the installed `tug`, called through its symlink | Found its runner; the ARM64 VPS printed the same version line; completed and verified |
| The runner swapped for another build's | Refused before anything started |
| Homebrew formula | Valid Ruby. Installing through Homebrew needs a tap, so it is tested when one exists |

### Throttling (PR #18)

**Before:** a migration read the source as fast as it could, however busy the production site was (F16).

**Now:** the runner watches the source and pauses its work there while the source runs more queries than `--max-load`.
- **Load** is `Threads_running` minus the running connections from the runner's own host, so MyDumper's and verification's queries never count. It is measured every second. Any user may read it, including the cPanel user and an ordinary MySQL 8 user; a user without PROCESS sees exactly its own connections in the process list.
- **Extract:** MyDumper is frozen (`SIGSTOP`) and continued (`SIGCONT`) after 3 calm seconds. Its sessions get `net_write_timeout=86400`: a frozen client stops reading, and the server's default of 60 seconds would abort its query.
- **Source row counts, resume's table comparison and verification** wait before each table. `tug verify` has the same `--max-load`.
- **Limit:** 25 running queries, or 20% above the source's load when the plan ran if that is higher, so a server that is always busy isn't held up from the first second. `--max-load off` disables it.
- **Visible:** `plan` reports the source's load and the limit; the summary before starting has a `Throttle` line; progress and `tug status` show a pause as it happens; each stage's result says how often and how long it paused.
- **If the load can't be measured,** the migration runs unthrottled and adds a warning.

**Not used: MyDumper's own `--throttle`.** It lengthens the sleep between queries by microseconds. Under three times its limit, extraction took 0.7 s instead of 0.5 s, and its log never mentioned it.

**New lab helper and guide step:** `lab.sh busy-source [seconds] [sessions]` makes the cPanel source busy. Try-it step 13 walks through a throttled migration; its commands are in the guide's table.

**Verified in the lab:**

| Case | Result |
|---|---|
| Story migration as the cPanel user, 40 queries running for 15 s, `--max-load 10` | Paused for the load ("40 queries running": 41 minus TugDB's own measurement), resumed, completed; oracle IDENTICAL |
| 3,880,020 rows, 75 s of load starting mid-dump | MyDumper frozen (state `T`) with 30 of 256 MiB written, for 77 s (the server's `net_write_timeout` is 60); continued with no errors; row counts, verification and oracle IDENTICAL |
| 582,020 rows, load arriving during verification | Verification paused 1 min 16 s, then passed |
| `tug verify` on a MySQL 8.0 source as the ordinary `migrator` user, 20 s of load | Paused 20 s ("31 queries running"), resumed |
| Crash, then `tug resume` under load | The reused dump's source counts waited 13 s; completed; oracle IDENTICAL |
| `--max-load off` under load | Summary says off; no pause |
| 8 workers, `--max-load 2`, no outside load | Never paused: the migration's own queries aren't counted |
| `make lab-e2e` into MariaDB 11.4 and MySQL 8.4 (default limit, no load) | No pauses; completed; oracle IDENTICAL |

### FLOAT and DOUBLE in verification, and FLOAT precision (PR #17)

**The false alarm.** MySQL and MariaDB print the same FLOAT or DOUBLE with the same digits, but MySQL switches to e-notation for small values sooner: `3.15781e-6` on MySQL is `0.00000315781` on MariaDB. The checksum hashed that text, so a correct MySQL ↔ MariaDB copy of such values failed verification. It was found while testing resume (PR #15), where the oracle said IDENTICAL.

**The fix.** Verification writes every e-notation value out in full (`0.00000315781`, `1000000000000000`), so both servers give one text. Values without an e pass through unchanged.

**What comparing exactly revealed: F30, FLOAT precision.**
- Both servers print a FLOAT rounded to 6 significant digits, and that text is all MyDumper (or `mysqldump`) carries.
- So a migration keeps a FLOAT to 6 digits, and the bits beyond them change. In the lab, 4,788 of the 5,000 `orders.ratio` values. TugDB's checksum and the oracle compared the printed values, so both had called those copies identical.
- MyDumper has no option to keep FLOAT precision.
- **Now:** `plan` warns and names every FLOAT column, suggesting DOUBLE where the digits matter. Verification compares FLOAT at the 6 digits a copy keeps, and DOUBLE exactly; the oracle documents the same. Inspection reports `float_columns`.

**Approaches measured and rejected:**
- **A binary decomposition (mantissa and exponent).** Exact, but MariaDB's `LOG2` isn't exact at powers of two (`LOG2(2^29)` = `29.000000000000004`, 219 powers floored differently from MySQL). Correcting that made verification 2–3 times slower.
- **Widening FLOAT to DOUBLE** (`CAST(f AS DOUBLE)`, `f+0E0`). MySQL prints 117 such values with a digit too few.
- **Rewriting every value into one notation.** 2.7 s per column per 300,000 rows.

**Verified in the lab** (MariaDB 10.6, 11.4, MySQL 8.0, 8.4):

| Test | Result |
|---|---|
| 20,032 random FLOAT/DOUBLE values (1e-300 … 1e300), plus 7,124 edge values (every power of two in the DOUBLE and FLOAT ranges, with its neighbours), on all four servers | One text per value on every server; every DOUBLE reads back to its stored value |
| `tug verify` of those tables, all four MySQL/MariaDB pairs | Before: every MySQL ↔ MariaDB pair FAILED. Now: all pass |
| Real changes on the destination: a DOUBLE one bit up, signs flipped, set to zero, ×10, a FLOAT changed in its 5th digit | All caught |
| A FLOAT changed beyond its 6th digit | Passes, by design (F30) |
| MySQL 8.0 → MariaDB 11.4 migration, 582,020 rows (the original report) | Before: FAILED on `orders`. Now: passes; oracle IDENTICAL; verification 5 s instead of 8 s |
| `make lab-e2e` into MariaDB 11.4 and MySQL 8.4 | Completed; oracle IDENTICAL |
| `tug plan cpanel vps-mariadb` | Warns: `1 FLOAT column(s) will be copied to 6 significant digits …: orders.ratio` |
| Integration tests against the lab's MySQL 8.0 and MariaDB 11.4 | Pass |

### Try-it step 12 on one line (PR #16)

Found in the guided session: typed as two commands, the lab's two-second migration finished before `lab.sh crash-runner` started, which then waited a minute and reported "did not reach its restore".
- **Guide:** step 12 now starts the migration and the crash on one line (`tug migrate … --overwrite --detach && lab.sh crash-runner`), and its command table matches.
- **Helper:** `crash-runner` stops at once when the newest migration has already finished, and prints the one-line form.

**Verified:** against a finished migration, it answered in 0.1 s with the advice. The one-line form crashed a running migration, and `tug resume` completed it (`orders` reloaded); oracle IDENTICAL. Lab reset.

### Resume (PR #15)

**Before:** a migration that failed or was interrupted (server reboot, out-of-memory kill, network loss) could only be started again from zero, with `--overwrite` (F12).

**Now: `tug resume <id>`** continues it on its server, in the same run folder.
- **The dump is reused** if the previous attempt finished and checked it, so the source isn't read again. Its row counts are compared with the source first. If the source changed, the old dump is discarded and nothing is written; the next resume copies the source afresh.
- **Destination tables are kept only if proven identical** to the source: every row (checksum), its columns, indexes and foreign keys. The others, and every view, are dropped and loaded again whole (MyLoader `--tables-list`). Triggers, routines and events are recreated and given back their source `sql_mode`. A half-loaded table is never trusted.
- **Verification** runs at the end as usual.
- **Refusals:** a completed migration, one still running, and one whose MyDumper or MyLoader is still working on the server after the runner died. MyLoader renames its process `myloader_loader`, which the check matches.
- **Failure messages** now end with `tug resume <id>`. `follow` waits for the resumed attempt's own state, so it never shows the previous attempt's result as the new one's.

**Verification now compares each table's indexes and foreign keys** (and the independent oracle compares indexes). MyLoader adds secondary indexes after a table's rows and foreign keys last. An interrupted restore can therefore leave a table with every row but without them, and verification used to pass such a copy.

**New lab helper and guide step:** `lab.sh crash-runner` kills the runner and MyLoader with `kill -9` once the restore has started, like a power cut. Try-it step 12 walks through crash, status, resume and the oracle; its commands are in the guide's table.

**Verified in the lab:**

| Case | Result |
|---|---|
| Crash mid-restore, 582,020 rows into MariaDB 11.4 | 8 tables kept, 2 reloaded; IDENTICAL (oracle too) |
| Crash during extract | Half-written dump not reused, source copied again; IDENTICAL |
| Crash before the destination database existed | Everything loaded; IDENTICAL |
| Source changed between attempts | The old dump refused and discarded; the next resume copied afresh; IDENTICAL |
| Runner killed, MyLoader still loading | Resume refused, naming the process; once MyLoader had finished alone, nothing was reloaded; IDENTICAL |
| Completed migration | Refused |
| MySQL 8.0 → MariaDB into a renamed database, crash mid-restore | Dump reused, 1 table reloaded; oracle IDENTICAL |
| The guide's step 12 with the story database | `orders` had all 5000 rows but not yet its foreign key; it was reloaded; IDENTICAL |
| `make lab-e2e` into MariaDB 11.4 and MySQL 8.4, and step 11's MySQL 8.0 → MariaDB 10.6 | No false alarms from the new index and foreign key comparison |

In the MySQL 8.0 → MariaDB run, TugDB's verification flagged one `float` printed differently by the two servers, while the oracle said IDENTICAL. That false alarm in the checksum predates this change and is fixed in its own change.

### Hands-on step 11, and restoring as an ordinary user (PR #14)

**Try-it step 11: converting MySQL 8's collation.** A new lab helper, `lab.sh mysql8-app`, sets up:
- an app database on MySQL 8.0 in `utf8mb4_0900_ai_ci`, with `'a'` and `'a '` in one unique key, accents, an emoji, a `0900_bin` column, a view and a trigger;
- an ordinary `app_user` who owns it, and the same user on the MariaDB 10.6 server;
- the connections `mysql8-app` and `old-mariadb`.

The step walks through the blocker, the preview with `--convert-collations`, the migration, the copy, and a collision that stops the restore. `make lab-reset` empties the step's destination. `lab.sh sql` now also reaches the MySQL 8.0 source and shows 4-byte characters such as emoji.

**Two restore bugs found while preparing it.** The lab had only ever restored as an administrator.
- **F29, an ordinary destination user:** MyLoader turns off the binary log for its session, which needs SUPER or BINLOG ADMIN. It warned and exited 1, so TugDB reported a complete restore as failed. The restore now goes into the destination's binary log like any other change (`--enable-binlog`). No privilege is needed, and the destination's replicas and point-in-time recovery get the data.
- **MyLoader's schema checksums after TugDB's adjustments:** on MySQL → MariaDB, MyLoader compared the restored view and database definitions with MyDumper's checksums of the originals, which TugDB had changed on purpose. With a pre-existing destination database and root, PR #12's test didn't hit it. When TugDB changed the schema it now passes `--checksum skip`, and its own verification checks the result.
- **Also fixed:** the restore line counted converted tables once for all collations (`0900_bin … in 2 table definition(s)` for one table), and listed changes in random order.

**Verified in the lab, every command of step 11 as written:**
- MySQL 8.0 → MariaDB 10.6 as `app_user`, with `--convert-collations`: completed, IDENTICAL; the U+06DE pair stopped the restore with the explanation.
- MySQL 8.0 → MariaDB 11.4 with the schema adjusted but nothing converted: completed, IDENTICAL.
- `make lab-e2e` into MariaDB 11.4 and MySQL 8.4 (binary log on): IDENTICAL.

### Converting MySQL 8 collations for older MariaDB (PR #12)

**Before:** a MySQL 8 database in `utf8mb4_0900_ai_ci` (MySQL 8's default) could not go into MariaDB before 11.4.5, which lacks that collation. `plan` blocked, with only "convert the tables yourself" as advice (F28).

**Now:**
- **`plan` explains the options:** a destination that has the collation (MariaDB 11.4.5+ or MySQL), changing the collation on the source, or `--convert-collations`. It also says exactly what converting changes.
- **New opt-in flag `--convert-collations`** (on `plan` and `migrate`). Tables and columns are converted on the destination: `utf8mb4_0900_ai_ci` → `utf8mb4_unicode_520_nopad_ci`, and `utf8mb4_0900_bin` → `utf8mb4_nopad_bin`.
  - Only the schema files of the dump are rewritten. Data is copied unchanged and verified as usual.
  - `migrate` prints the conversion in its summary before asking to start.
- **A clear failure for collisions:** if two values the source kept apart become equal in a unique index, the restore stops with `a unique index treats two values as equal under the converted collation…`, naming the value and key.
- **Other 0900 collations** (case-sensitive, language-specific) stay blocked: there is no faithful equivalent.

**How the collation was chosen:** I compared the collation weight of all 63,454 BMP characters on MySQL 8.0 and MariaDB (SP-08 finding 29).
- Only `utf8mb4_unicode_520_nopad_ci` makes almost nothing collide: 2 characters (U+06DE and U+108D, which MariaDB ignores). MariaDB 11's `uca1400_nopad_ai_ci` merges 159 and `unicode_nopad_ci` 43.
- Every pair of ASCII and Latin-1/Extended characters compares the same, and accented Latin and Greek letters sort the same.
- Differences: Ukrainian І/Ї become distinct, `` ` `` and `^` sort differently, and about 2,300 rarer characters, mostly added to Unicode after 5.2, become distinct.
- The usual `utf8mb4_unicode_520_ci` was ruled out: it is PAD SPACE, so `'a'` and `'a '` would collide where MySQL keeps them apart.

**Change to F25 (PR #10):** the connection collation of views, triggers and routines now uses the same mapping: `utf8mb4_unicode_520_nopad_ci`, not `utf8mb4_uca1400_ai_ci` / `utf8mb4_unicode_520_ci`. Language-specific `utf8mb4_*_0900_ai_ci` connection collations, which were mapped to a root collation before, now stop the migration instead, because there is no faithful equivalent.

**Verified in the lab:** a scratch MySQL 8.0 database in `utf8mb4_0900_ai_ci` with `'a'` and `'a '` in one unique key, accents, ß, Cyrillic, emoji, a `utf8mb4_0900_bin` column, a foreign key, a view and a trigger, migrated into MariaDB 10.6.
- Without the flag: the blocker with the options, and `migrate` refuses.
- With it: completed. Checksums and the oracle both reported IDENTICAL. `'a'` and `'a '` are still distinct rows, and the view and trigger work.
- A pair differing only by U+06DE: the restore stopped with the explanation.
- Into MariaDB 11.4.14, which has the 0900 collations: the flag changes nothing.
- The standard end-to-end runs into MariaDB 11.4 and MySQL 8.4: IDENTICAL.

### `plan` catches routines the source user can't see (PR #11)

**Before:** a source user without EXECUTE, SHOW_ROUTINE / SHOW CREATE ROUTINE or global SELECT sees no stored routines; the server returns an empty list, not an error (F23). `plan` therefore reported nothing to copy and said feasible. The migration copied everything else, then failed verification at the very end ("can't check routines").

**Now:** inspection reads the user's grants (`SHOW GRANTS`, which needs no privilege). `plan` reports a **blocker**, `source.routines_invisible`, with the grant to add, so the migration stops before anything is copied. If a role might grant the privilege, it's a warning instead, as for the other privilege checks. Verification and `plan` now share one grant reader (`internal/database/grants.go`).

**Verified in the lab** with the MySQL 8.0 source's `migrator` user, changing one grant at a time:
1. As the lab has it: the new blocker; `migrate` refuses.
2. With EXECUTE added: the user sees the routines but can't read their code, so the existing F17 blocker takes over.
3. With SHOW_ROUTINE added: feasible.

The cPanel user is unaffected (feasible). With SHOW_ROUTINE, the full least-privilege migration **MySQL 8.0 → MariaDB 10.6** completed. It used every fix from this week (F24 locks, F25 schema, F26 values, F27 object modes), and checksums and the oracle both reported IDENTICAL. Afterwards the grant was revoked.

### MySQL 8 → MariaDB (PR #10)

**Before:** every MySQL 8 → MariaDB migration failed in the restore (F25). Measured by loading each schema file of a MySQL 8.0 dump on its own (SP-08 finding 28):
- **Both MariaDB 11.4 and 10.6** refuse `ENCRYPTION='N'`, which MyDumper writes on the placeholder table it creates for each view.
- **MariaDB 10.6** also refuses `SET collation_connection = utf8mb4_0900_ai_ci`. That line comes before each view, trigger and routine, recording the MySQL 8 connection collation it was created with.

**Now:** on MySQL → MariaDB, the runner rewrites the dump's small schema files before MyLoader runs. Data files are never touched.
- `ENCRYPTION='N'` is removed. It means "not encrypted", MariaDB's default. `ENCRYPTION='Y'` is never dropped; the restore then fails with an explanation instead of silently storing encrypted data in the clear.
- If the destination lacks MySQL's `utf8mb4_0900_*_ai_ci`, the connection collation of views, triggers and routines becomes the closest one it has (`utf8mb4_uca1400_ai_ci`, else `utf8mb4_unicode_520_ci`). It's the collation literals in an object's body compare under; table data is unaffected. Other 0900 collations with no equivalent stop the migration before anything is written.
- The restore stage lists the changes, for example: `MySQL → MariaDB: ENCRYPTION='N' removed from 1 table definition(s); connection collation utf8mb4_0900_ai_ci → utf8mb4_unicode_520_ci for 4 view(s)/trigger(s)/routine(s)`.
- If MyLoader still refuses an `ENCRYPTION` option or a collation, the error is explained in plain words.
- New direct dependency: `github.com/klauspost/compress` (zstd, pure Go), already in TugDB's module graph at the same version. The runner reads and writes the compressed schema files itself, so the server needs no `zstd` tool.

**Verified in the lab:**
- **MySQL 8.0 → MariaDB 11.4 and → MariaDB 10.6:** both completed, checksums verified, oracle IDENTICAL, `JSON` → `LONGTEXT` included. On both copies the view returns its rows, the trigger fires, and the function and procedure run.
- **cPanel story** into MariaDB 11.4 and MySQL 8.4: unchanged, IDENTICAL.
- **Unit tests:** compressed and plain files, data files untouched, a supported collation kept, `ENCRYPTION='Y'` kept, a collation with no equivalent refused.

**Found** (new F28): real MySQL 8 databases usually store tables in `utf8mb4_0900_ai_ci`, which MariaDB before 11.4.5 lacks. `plan` blocks this already (`compat.collation`). Converting would change sort order and which values a unique index treats as equal, so it waits for a decision.

### Values and objects kept exactly (PR #9)

**Before:** two kinds of silent change got past a "successful" restore.
- **F26, data:** MyDumper writes its session `sql_mode` into the dump, and MyLoader restores under it. With `NO_ZERO_IN_DATE` and no strict mode, `2019-00-15` became `0000-00-00`. Under any mode without `ALLOW_INVALID_DATES`, `2024-02-30` did too. Lab: MySQL 8.0 → 8.4 lost 4 of 6 dates in a test table; MariaDB 10.6 → 11.4 lost the invalid date. MyLoader logged only `Warnings found during INSERT … (null)`.
- **F27, objects:** MyDumper recreates every trigger, routine and event under that same session mode, not the one it was created with. The lab's objects had an empty `sql_mode` on cPanel, but `STRICT_TRANS_TABLES,…` on the MySQL 8.4 copy, where the trigger now rejects inserts the original accepted. This happened on **every** migration, and no verifier checked it.

**Now:**
- **Data:** MyDumper dumps, and so MyLoader restores, under one fixed mode, `NO_AUTO_VALUE_ON_ZERO,NO_ENGINE_SUBSTITUTION,ALLOW_INVALID_DATES`:
  - no zero-date rules or strict mode, which change or reject stored dates;
  - `ALLOW_INVALID_DATES`, so dates like `2024-02-30` stay as they are;
  - id 0 stays 0;
  - a missing storage engine fails instead of being swapped;
  - nothing that changes parsing or values, and no value MySQL 8 removed (this replaces PR #4's per-source cleaning; F18 stays covered).
- **Objects:** after MyLoader, the runner recreates each trigger, routine and event whose `sql_mode` differs from the source's, under the source's mode (without the values MySQL 8 removed, on MySQL 8). It uses the object's own definition from the destination, with its character set and time zone. If the new definition is refused, the object is put back. The restore stage reports `3 trigger(s)/routine(s)/event(s) given back their source sql_mode`.
- **Verification:** TugDB and the oracle (separately written) both compare each object's `sql_mode`. Both now flag copies made by earlier versions.
- **Lab data:** `dates_edge` has a row 7 with `2024-02-30` and `2023-02-29 12:00:00`, so every lab migration checks F26. The lab database has 9723 rows.

**Found in the lab** (SP-08 findings 26–27):
- An override replaces MyDumper's session `sql_mode` exactly; MyDumper otherwise adds `NO_AUTO_VALUE_ON_ZERO` itself.
- MariaDB reports `ALLOW_INVALID_DATES` of *routines* as `INVALID_DATES`, the old `mysql.proc` name, which neither server accepts in `SET`. TugDB and the oracle translate it.

**Verified in the lab:**
- **Hostile table** (zero-part, invalid and zero dates, a zero-date default, id 0 in an auto-increment column), from MySQL 8.0 and MariaDB 10.6 into MySQL 8.4 and MariaDB 11.4: MyDumper's own mode changed or crashed on all four routes; with the fix, all four were byte-identical.
- **cPanel story** into MariaDB 11.4 and MySQL 8.4: completed, 3 objects given back their mode, oracle IDENTICAL including `sql_mode identical (3 objects)`; the trigger still fires on both.
- **The MySQL 8.0 → 8.4 migration that exposed F26:** completed, IDENTICAL.
- **MariaDB objects created under `NO_AUTO_CREATE_USER,STRICT_ALL_TABLES,ALLOW_INVALID_DATES`** (procedure, event, trigger) → MySQL 8.4: all three became `STRICT_ALL_TABLES,ALLOW_INVALID_DATES`, IDENTICAL.
- **Copies made by the previous version:** both verifiers flag their object modes.
- **Unit tests:** for the data mode, mode normalization and the alias.

### MySQL 8 and RELOAD sources (PR #8)

**Before:** two kinds of source couldn't be dumped at all (F24). MyDumper stopped before copying anything:
- a MySQL 8 user with RELOAD but not BACKUP_ADMIN: `LOCK INSTANCE FOR BACKUP` was refused;
- any source whose user has RELOAD and that has a non-InnoDB (e.g. MyISAM) table, **MariaDB included, even as root**: "Non transactional table found on a consistent backup attempt".

The lab's cPanel user has no RELOAD, so the lab never took this path until a MySQL 8 source was added to the tests.

**Now:** the lock options are chosen from the source's flavor, privileges and engines:
- `--skip-ddl-locks` for MySQL without BACKUP_ADMIN. The snapshot is still consistent; only schema changes (`ALTER TABLE`) during the copy aren't blocked.
- `--no-trx-tables` when there are non-InnoDB tables. MyDumper then keeps the global read lock until those tables are copied.

The migration summary says which applies, for example: `consistent snapshot (global read lock, held until the 1 non-InnoDB table(s) are copied: writes wait meanwhile); schema changes during the copy are not blocked (no BACKUP_ADMIN privilege)`.

**Measured first** (SP-08 finding 22), MyDumper 1.0.19 against MySQL 8.0 and MariaDB 10.6 with users of each kind and each lock mode. `--sync-thread-lock-mode` and `--no-backup-locks` don't avoid the DDL lock; `--skip-ddl-locks` does. Lock-free modes (`SAFE_NO_LOCK`, `NO_LOCK`) never take it.

**Verified in the lab:**
- **MySQL 8.0 source** (`migrator`: RELOAD, no BACKUP_ADMIN, a MyISAM table) → MySQL 8.4: extract and restore now succeed.
- **MariaDB 10.6 as root** (RELOAD and MyISAM) → MariaDB 11.4: completed, checksum verified, oracle IDENTICAL. It failed before.
- **cPanel story** on both destinations: unchanged, IDENTICAL.
- **Unit tests:** cover all ten combinations.

**Found by this first complete MySQL 8 source migration:**
- **F26: silent data change.** The checksum verification caught it, and the oracle agreed. MySQL 8.0 → 8.4 restored `2019-00-15` and `2019-11-00 10:00:00` as `0000-00-00`. MyDumper's dump `sql_mode` has `NO_ZERO_IN_DATE` without strict mode, so MySQL converts the value with only a warning, and MyLoader logs just "Warnings found during INSERT … (null)". A script would report success. TugDB fails the migration. The fix comes next (SP-08 finding 25).
- **F25:** MySQL 8 → MariaDB fails on `ENCRYPTION='N'` in `CREATE TABLE` (SP-08 finding 24).
- The routines the lab's MySQL user can't see were reported as unverifiable, as designed (F23).

### Row measurement on MySQL 8 sources (PR #7)

`plan`'s largest-row measurement failed against MySQL 8 sources with binary data (Error 3854). It now runs with `SET NAMES binary` (SP-08 finding 21).

### Checksum verification (PR #6)

**Before:** verification compared object lists and exact row counts. A row whose content changed in transit, with the count unchanged, passed (F13, F14).

**Now:**
- **Every migration compares the content of every row** after the restore. Each server hashes its own rows and only the sums travel, so large tables are not copied anywhere. Order doesn't matter, so tables without a key work, and duplicate rows are counted, not cancelled out. `[4/5] verify` now says `content identical (checksum)`.
- **Differences are narrowed down:** for a table with a single integer key, TugDB names the key ranges that differ (`content differs in id 1–16`).
- **`tug verify <source> <destination>`:** the same check on its own, read-only, for any two databases (a copy made earlier, or some other way). `--table` limits it, `--level quick` skips content. Exit code 1 when they differ.
- **`tug migrate --verify quick`** skips the content comparison for very large databases (counts and objects only, as before).
- **Writes during a lock-free copy:** when verification fails on a migration that ran without locks, the message says that application writes alone explain differences.
- **Routines the source user can't see** are reported as "can't be checked" instead of matching an empty list (new F23).
- Verification lives in its own package (`internal/verify`), used by the runner and the new command.

**How rows are rendered**, chosen by measuring MariaDB 10.6, MariaDB 11.4 and MySQL 8.4 side by side (SP-08 finding 20): numbers, dates and times as `CAST(… AS CHAR)`; text, binary, ENUM, SET and spatial values as `MD5` of their stored bytes (so a character-set change is caught, never converted away); MySQL `JSON` as MD5 of its text; NULL as `~`. The session time zone is UTC on both sides.

**Found in the lab:**
- `CAST(float AS DECIMAL(65,30))` gives different digits on MariaDB 10.6, 11.4 and MySQL 8.4, even between MariaDB versions; `CAST(float AS CHAR)` agrees (SP-08 finding 20).
- PR #5's row measurement failed against a MySQL 8 source with binary data (`Error 3854: Cannot convert string … from binary to utf8mb4`): MySQL 8 converts `QUOTE()` of a BLOB to the connection character set. Fixed separately (`fix/rowsize-binary`) (SP-08 finding 21).
- A MySQL 8 source user with RELOAD but not BACKUP_ADMIN can't be dumped: MyDumper's DDL lock is refused, and a MyISAM table then needs `--no-trx-tables` (new F24; SP-08 finding 22; the next fix).
- The lab's MySQL migration user can't see routines at all (F23; SP-08 finding 23).

**Verified in the lab:**
- No false alarms: cPanel MariaDB 10.6 → MariaDB 11.4 and → MySQL 8.4, migrated and checked by the runner, all 10 tables `identical`, oracle IDENTICAL. MySQL 8.0 (real `JSON` columns) → MariaDB 11.4 (`LONGTEXT`): all 10 tables identical.
- 13 deliberate corruptions of the destination, one at a time; **TugDB and the oracle both caught every one**: one extra character; a trailing space (equal under `PAD SPACE` collations); NULL → empty string; a double's 7th significant digit; the last digit of a `DECIMAL(65,30)`; a TIMESTAMP moved one second; one bit flipped in a 6 MB blob; two rows swapping a value (column totals unchanged); a row in a keyless table replaced by a duplicate of another (count unchanged); a date set to NULL; one BIT flipped; one JSON value; a deleted row.
- A source row changed after the dump, during a lock-free migration: the runner failed verification with `content differs in id 1–16` and the no-locks explanation.
- `--verify quick`, `--verify bogus` (refused before deploying), `tug verify --table`, `--level quick`, an unknown table. Unit tests for grant parsing, rendering, ordering and messages.

### Exact row-size check (PR #5)

**Before:** `plan` judged `max_allowed_packet` from server settings alone: "may hold rows that will not fit". The migration then failed halfway through the restore, leaving a partial copy.

**Now:**
- **`plan` measures the largest row** when the destination's limit is smaller than the source's and large columns exist. It counts each value quoted and escaped exactly as the dump will write it. A row that can't fit is a **blocker**, with the table, the sizes and a value to set. A row that fits is a note. The measurement is limited to a minute; if it doesn't finish, the old warning is shown with the reason.
- **The server checks again, exactly,** after the dump and before the restore: MyDumper's recorded `max-statement-size` against the destination's limit. If it doesn't fit, the migration stops with **nothing written to the destination**.

- Lab: `lab.sh sql` passes the password through `MYSQL_PWD`, so the MySQL client no longer warns about it.

**Found in the lab** (SP-08 finding 19): a 6.0 MB file becomes a 10.8 MB statement once escaped, so raw sizes would mislead. MyDumper's `max-statement-size` is the exact threshold: a limit 1 KiB below it failed, 1 KiB above it succeeded.

**Verified:** 4 MB limit → `plan` blocks (10.9 MiB vs 4.0 MiB) and `migrate` refuses. Runner run directly against the 4 MB server → refused after the dump, destination untouched (0 tables). 12 MB limit → measured, "fits", completed, oracle IDENTICAL. After `fix-packet` → no measurement needed, completed, IDENTICAL. MariaDB route unchanged, IDENTICAL. An integration test checks the estimate is never below the real escaped size, for data full of bytes that need escaping.

### MariaDB → MySQL 8 (PR #4)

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

### Hands-on guide and plan clean-up (PR #3)

Following the docs on a fresh lab, as a newcomer would, showed they weren't enough to try TugDB by hand.

- **[Try TugDB yourself](docs/guides/try-it.md):** a 15-minute walkthrough with real output, linked first from the README.
- `source tests/lab/env.sh` makes plain `tug` use the lab. New helpers: `make lab-connect`, `make lab-reset`, `lab.sh fix-routines`, `lab.sh sql`. `make lab-e2e` now works on a fresh lab.
- `plan` no longer checks your own computer for MyDumper (the runner checks the server). Its hints name the real `migrate` flags, and it no longer describes Phase 2 as future work.

### Phase 2: migrations through a runner on the server (PR #2)

`tug migrate`, `tug status` and `tug logs`. See [How the runner works](docs/reference/runner.md).

- **Plan first:** blockers stop the migration. Findings that need a decision require an explicit flag: `--overwrite` for a non-empty destination (F3), `--definers reown|keep` for missing owners (F6).
- **Runs on the server, not the laptop (ADR 0003).** TugDB copies itself over SSH (checked by SHA-256) and starts detached. Ctrl-C only detaches; `tug status <id> --follow` reattaches (F11).
- **Stages:** preflight (tools ≥ 1.0, both databases reachable *from the server* (F10), disk space (F9)) → extract → restore → quick verify → cleanup.
- **Success is never taken on trust (F20):** `CRITICAL` lines, dump row counts against exact source counts, then verification of object lists, exact row counts and that every owner exists.
- **Passwords** never appear on a command line or in a log. On the server they exist only briefly, in files only the deploy user can read.
- Lock mode chosen from the source's privileges, with a plain warning when the copy can't be consistent (F21).

**Found by the lab:** MyDumper's `--rows` never finished on sparse integer keys (new failure **F22**; now chunked by file size, 10+ minutes → 5 seconds); a stopped MyDumper exited cleanly with 8% of the rows; a backgrounding mistake kept the SSH session open.

**Verified:** about 970,000 rows (179 MB) migrated in about 5 seconds, oracle IDENTICAL; detach and reattach tested mid-migration.

### Documentation (PR #1)

Guides for getting started, the lab demo and the test lab; CLI reference; troubleshooting; contributor workflow (`CONTRIBUTING.md`).

### Test lab and first cPanel findings

A cPanel → VPS world in Docker (`tests/lab/`): a MariaDB 10.6 "cPanel" source with shared-hosting restrictions, a MySQL 8.0 source, a VPS with SSH and MyDumper, MariaDB 11.4 and MySQL 8.4 destinations, and a fault-injecting proxy. It comes with a generator for hostile test data and an independent checker (the oracle) that compares every row and object.

**Found on day one** ([SP-08](docs/spikes/SP-08-cpanel-restrictions.md), findings 1–11), which became failures F17–F21:
- routines owned by another account can't be read, and the dump silently writes `(null);` (F17);
- MariaDB's `sql_mode` crashes MyLoader on MySQL 8 (F18);
- triggers and routines are skipped by default (F19);
- MyDumper's exit codes are unreliable (F20);
- no consistent snapshot is possible without RELOAD when MyISAM tables exist (F21).

### Decisions

- [ADR 0001](docs/decisions/0001-beat-the-script.md): compete with the 20-line `mydumper | myloader` script by catching its failures (the failure catalogue).
- [ADR 0002](docs/decisions/0002-v1-scope.md): v1 is Phases 0–3; live migration, the dashboard and PostgreSQL wait for demand.
- [ADR 0003](docs/decisions/0003-execution-placement.md): the work runs on a server (the destination by default), never through the laptop.
- [ADR 0004](docs/decisions/0004-testing-strategy.md): testing with an independent oracle, hostile data and a local lab.

### Phase 1: CLI foundation

- `tug connection add|list|test|remove`: direct, SSH tunnel or socket. Passwords live in the OS credential store; SSH host keys are always verified.
- `tug inspect`: reads server, schema, objects, privileges and owners, metadata only.
- `tug plan`: compatibility, privilege and consistency checks with a fix for every problem. Exit code 2 when there are blockers.
- Local state in SQLite (pure Go, no cgo).
