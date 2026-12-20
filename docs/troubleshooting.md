# Troubleshooting

## TugDB

| Message | Cause | Fix |
|---|---|---|
| `Access denied for user 'x'@'1.2.3.4'` | Wrong password, or the server doesn't accept that user from your address. On cPanel, "Remote MySQL" allowlists IPs. | Check the password. On cPanel, connect through your VPS with `--ssh-host` (the VPS must be on the allowlist), or add your IP in cPanel → Remote MySQL. |
| `ssh: handshake failed: knownhosts: key is unknown` | The server isn't in `known_hosts`. | Connect once with `ssh user@host` and accept the key after checking its fingerprint. |
| `knownhosts: key mismatch` | The server's key changed since it was recorded, which can mean a reinstalled server or an attack. | Confirm with the server owner, then remove the old line with `ssh-keygen -R host` (for a non-standard port: `ssh-keygen -R '[host]:port'`). |
| `ssh key is encrypted` | The key has a passphrase. | Re-add the connection with `--ssh-passphrase`, or load the key into `ssh-agent` and leave out `--ssh-key`. |
| `no ssh key path given and SSH_AUTH_SOCK is not set` | No key and no agent. | Pass `--ssh-key`, or start `ssh-agent` and `ssh-add` your key. |
| `no terminal for a password prompt` | Running from a script. | Use `--password-stdin`, `--no-password`, or `TUGDB_<NAME>_PASSWORD`. |
| `write credential store …` | No keychain on this machine (common on headless Linux). | Set `TUGDB_<NAME>_PASSWORD` instead. |
| `connection "x" already exists` | A connection with that name exists. | `tug connection remove x`, then add it again. |
| `connection "x" is used by recorded migrations` | Migration history refers to it, so it can't be removed. | Keep it, or add the changed settings under a new name. |
| `plan` exits with code 2 | The plan found blockers. | Read the Blockers section; each one has a fix (→). |
| `the destination database already has tables: pass --overwrite` | The destination isn't empty. | Check it's the right database, then add `--overwrite`. |
| `… owned by accounts missing on the destination. Choose: --definers …` | Views, triggers or routines belong to a user that doesn't exist there. | `--definers reown` in almost every case. |
| `neither connection uses SSH` | The runner needs a server to run on. | Re-add the destination with `--ssh-host`. |
| `no runner binary for linux/amd64` | `tug-linux-amd64` isn't next to `tug`. | `make build`, and keep the files together. |
| `mydumper is not installed on this server` / `is too old` | The server lacks MyDumper 1.0+. | Install the official release `.deb`/`.rpm` from github.com/mydumper/mydumper/releases. |
| `the source database … is not reachable from this server` | The server can't connect, though your computer may. | On cPanel: *Remote MySQL* → add the server's IP. Otherwise check firewalls and the user's allowed host. |
| `the dump is incomplete or the source changed during the copy` | MyDumper stopped early, or rows were written during a lock-free copy. | See `tug logs <id> --tool extract`. Without RELOAD, stop the application's writes and run again. |
| `verification failed: …` | The restore doesn't match the source. | The message lists the difference; `tug logs <id> --tool restore` shows MyLoader's errors. Fix, then rerun with `--overwrite`. |
| `same number of rows, but content differs in id …` | Rows have the same count but not the same values. Most often: the application wrote to the source during a copy without locks. Otherwise a conversion went wrong on the way. | If the copy ran without locks, stop the application's writes and migrate again with `--overwrite`. Then `tug verify` compares again without copying. Compare the named rows on both sides to see the difference. |
| `The source user's privileges don't let it see stored procedures and functions` (plan) | No EXECUTE, SHOW_ROUTINE / SHOW CREATE ROUTINE or global SELECT: the server lists no routines to this user, without an error (F23). | Grant EXECUTE on the database. If `plan` then says it can't read their definitions, also grant SHOW_ROUTINE (MySQL 8.0.20+) or SHOW CREATE ROUTINE (MariaDB 11.3+), or connect as their owner. |
| `procedures: the source user can't see stored routines` | The source user has no EXECUTE (or SHOW_ROUTINE / SHOW CREATE ROUTINE), so the server lists no routines to it, and none were copied (F23). | Grant EXECUTE on the database to that user, or use one that has it, and migrate again. |
| `column(s) missing on the destination` | The table's structure differs, so its content isn't compared. | The destination's table isn't the one TugDB created: rerun with `--overwrite`, or check what changed it. |
| `Couldn't acquire LOCK INSTANCE FOR BACKUP … BACKUP_ADMIN` or `Non transactional table found` (extract) | An older TugDB: MyDumper's lock options didn't match the source (F24). | Update TugDB; it now chooses them from the source's privileges and tables. |
| `a table is encrypted on MySQL (ENCRYPTION='Y')` (restore, MySQL → MariaDB) | MariaDB writes table encryption differently (`ENCRYPTED=YES`, with a key management plugin). TugDB removes only `ENCRYPTION='N'` (F25); it never drops encryption silently. | Decrypt the table on the source, or set up encryption on the destination and create the table there first. |
| `the destination doesn't know a collation the dump uses` / `doesn't support collation … and has no equivalent` | MySQL 8 collations that older MariaDB lacks. Views, triggers and routines in `utf8mb4_0900_ai_ci` are adjusted automatically (F25); tables only with `--convert-collations` (F28); other 0900 collations not at all. | Migrate into MariaDB 11.4.5+ or MySQL; change the collation on the source; or, for `utf8mb4_0900_ai_ci` / `utf8mb4_0900_bin`, pass `--convert-collations` after reading what `tug plan --convert-collations` says it changes. |
| `myloader exited with code 1`, and `restore.log` shows `SET SESSION SQL_LOG_BIN = 0 - ERROR 1227` | A TugDB before F29 restoring as an ordinary user: MyLoader couldn't turn off the binary log and exited 1, though the data loaded. | Update TugDB; it now writes the restore to the binary log, which needs no privilege. |
| `View checksum mismatch` / `Schema create checksum mismatch` in `restore.log` | A TugDB before this fix, on a MySQL → MariaDB route: TugDB had adjusted the schema, and MyLoader compared it with MyDumper's checksums of the original. | Update TugDB; it skips MyLoader's schema checksum when it changed the schema, and verifies the result itself. |
| `N FLOAT column(s) will be copied to 6 significant digits` (plan warning) | A FLOAT is printed rounded to 6 digits, and every logical dump carries only that text (F30). | Nothing to do if 6 digits are enough (they are for most measurements, ratios and coordinates in a FLOAT). If the extra digits matter, change the column to `DOUBLE` on the source first: `ALTER TABLE t MODIFY c DOUBLE` keeps every FLOAT's value exactly. |
| Verification differences in a `FLOAT` or `DOUBLE` column between MySQL and MariaDB, with the oracle or a manual check finding the values equal | A TugDB before F30's change compared the printed text, and MySQL prints small values in e-notation where MariaDB doesn't. | Update TugDB, then `tug verify` again. |
| `the runner process stopped unexpectedly (server restart or killed)` | The server rebooted, ran out of memory, or the runner was killed. | `tug resume <id>`: finished tables are kept, the dump is reused if it was complete. |
| `the previous attempt's runner stopped, but its tools are still working on the server` (resume) | MyDumper or MyLoader carried on after the runner died. | Wait for them to finish (then resume, which keeps what they loaded), or stop them with `kill <pid>` on the server and resume. |
| `The source changed since attempt N copied it, so that copy was discarded` (resume) | Rows were written to the source after the first attempt copied it, so its dump is stale. Nothing was written to the destination. | Stop the application's writes, then `tug resume <id>` again: it copies the source afresh and still keeps destination tables already identical to it. |
| `the resumed runner has not reported after a minute` | The runner on the server failed before writing its state. | `tug logs <id>` shows why. |
| `table …: indexes missing on the destination` / `foreign keys missing on the destination` (verify) | The table has every row but not its full structure: typically a restore interrupted after the rows, before MyLoader added its indexes or foreign keys. | `tug resume <id>` reloads such tables. |
| `a unique index treats two values as equal under the converted collation` | With `--convert-collations`, two values the source kept apart compare equal under the new collation. Measured, this happens only for values that differ by U+06DE or U+108D, which MariaDB ignores. | Change one of the values on the source, or migrate into MariaDB 11.4.5+ or MySQL. |
| `sql_mode of triggers/routines/events differ` | The copy was made by an older TugDB or another tool, which recreated them under the dump's `sql_mode` (F27). They may behave differently. | Migrate again with `--overwrite`. |
| `give trigger … its source sql_mode …: …` (restore) | Recreating an object under its source `sql_mode` was refused, e.g. a MariaDB-only mode on MySQL. The object was put back as MyLoader created it. | Read the error; check the object works under the destination's modes, or migrate into the same server type. |
| `The largest row (in table …) becomes a statement of about … MiB` (blocker) or `the largest statement in the dump is …` | The destination's `max_allowed_packet` is too small for your largest row. TugDB measured it; nothing has been written to the destination. | Run the `SET GLOBAL max_allowed_packet = …` the message gives, on the destination, and add it to `my.cnf`. Then plan again. |
| `Measuring the largest rows …` takes long | It reads the large columns once, only when the destination's limit is smaller than the source's. It stops after a minute. | Raise the destination's `max_allowed_packet` to at least the source's and no measurement is needed. Otherwise the server still checks exactly after the dump. |
| `a row or statement is larger than the destination's max_allowed_packet (F7)` | The destination refuses packets as big as your largest row. `plan` warns about this beforehand. | On the destination: `SET GLOBAL max_allowed_packet = 1073741824;` and set it in `my.cnf` so it survives a restart. Then run again with `--overwrite`. |
| `The source sql_mode includes ORACLE …` (blocker) | A compatibility mode MySQL 8 no longer has. | Check the objects work without it, remove it from the source's `sql_mode`, or migrate into MariaDB. |
| `the runner process stopped unexpectedly` | The server rebooted or the process was killed. | Run the migration again with `--overwrite` (resume arrives in Phase 3). |

## Test lab

| Problem | Fix |
|---|---|
| `Cannot connect to the Docker daemon` | `colima start` (needed after every reboot). |
| `docker: 'compose' is not a docker command` | Add `"cliPluginsExtraDirs": ["/opt/homebrew/lib/docker/cli-plugins"]` to `~/.docker/config.json`. |
| `port is already allocated` | Something else uses 13306–13309, 2222 or 8474. Stop it, or run `make lab-down` if it's an old lab. |
| A container stays unhealthy | `docker compose -f tests/lab/compose.yml logs <name>`. Low memory is the usual cause: give Colima more (`colima stop && colima start --memory 6`). |
| `Unknown database 'acct_shop'` from the oracle | Nothing has been migrated to that destination yet. Run `make lab-baseline` first. |
| SSH to the VPS fails after `make lab-down && make lab-up` | The VPS got a new host key; `make lab-up` records it again. Run `make lab-up` once more if it was interrupted. |
| The demo shows different results | It resets itself at the start; if a previous run was interrupted, run it again. `make lab-down && make lab-up && make lab-seed` gives a completely fresh lab. |
