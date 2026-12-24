# Try TugDB yourself

This guide takes about 15 minutes: you move a real database from a pretend cPanel host to a pretend VPS by typing `tug` commands yourself. Everything runs in Docker on your Mac, and nothing touches a real server.

**The story:** you have a shop app on cPanel shared hosting (MariaDB 10.6) and you're moving it to your own VPS (MariaDB 11.4). Years ago a different database user, `acct_olddev`, created some views, a trigger and stored routines. Those details are what break ordinary migrations.

**The pretend world (the "lab"):**

```
 your Mac ──SSH──▶ "VPS" (has MyDumper) ──▶ "cPanel" MariaDB 10.6   (source: cpanel)
   tug                  runner          ──▶ VPS MariaDB 11.4       (destination: vps-mariadb)
                                        ──▶ VPS MySQL 8.4          (destination: vps-mysql)
```

You type commands on your Mac. TugDB copies itself to the VPS and does the work there, so the data never passes through your Mac. Real migrations work the same way.

---

## 0. One-time setup

You need Homebrew and Go. If Docker isn't running yet:

```bash
brew install colima docker docker-compose   # skip if already installed
colima start --cpu 4 --memory 6 --disk 60   # after a reboot: just `colima start`
```

Then, in the TugDB folder:

```bash
cd ~/sites/tugdb
make lab-up        # starts the pretend servers (first time: ~5 min, downloads ~2 GB)
make lab-seed      # fills the cPanel database with awkward test data
make lab-connect   # builds tug and registers three connections: cpanel, vps-mariadb, vps-mysql
make lab-reset     # puts the story at its starting point
```

## 1. Point `tug` at the lab

```bash
source tests/lab/env.sh
```

From now on, **in this terminal window**, `tug` uses the lab's settings and passwords instead of your real ones. If you open a new window, run this line again there.

> **Doing this inside Claude Code instead?** Type each command in the Claude Code prompt with a `!` in front. It runs on your Mac, and Claude sees the output and can explain it. Two differences:
> - Each `!` command starts fresh, so `source` doesn't carry over. Write `tests/lab/scripts/lab.sh tug` wherever this guide says `tug`. It applies the lab settings for that one command.
> - A `!` command can't answer the `Start the migration? [y/N]` question, so add `--yes` to `tug migrate`. The summary is still shown first.
>
> For example: `! tests/lab/scripts/lab.sh tug migrate cpanel vps-mariadb --definers reown --yes`. The [full list](#all-the-commands-in-claude-code-form) is at the end.

```bash
tug connection list
```

```
NAME         TYPE        ADDRESS                                DATABASE   USER       TLS
cpanel       ssh-tunnel  src-cpanel:3306 via deploy@127.0.0.1   acct_shop  acct_user  preferred
vps-mariadb  ssh-tunnel  dst-mariadb:3306 via deploy@127.0.0.1  acct_shop  restorer   preferred
vps-mysql    ssh-tunnel  dst-mysql:3306 via deploy@127.0.0.1    acct_shop  restorer   preferred
```

## 2. Ask TugDB whether the move will work

```bash
tug plan cpanel vps-mariadb
```

This only reads; nothing is changed. The important part is at the top:

```
Blockers:
  - The source user cannot read the definition of: function fn_order_total, procedure sp_customer_count.
    They would be lost or break the restore.
    → Connect as the account that owns them (their DEFINER), or grant ... SELECT on mysql.proc (MariaDB) / SUPER.
...
Assessment: NOT feasible (1 blocker(s)).
```

**What this means:** your cPanel user isn't allowed to read the code of two stored routines that `acct_olddev` wrote. An ordinary `mydumper | myloader` script would run, crash near the end, and silently drop those routines. TugDB spots this before anything moves.

The warnings below the blockers are real too. The one about `acct_olddev` comes back in step 4.

## 3. Try to migrate anyway

```bash
tug migrate cpanel vps-mariadb
```

```
Error: not migrating: the plan has 1 blocker(s)
```

TugDB won't start a migration it knows will break.

## 4. Fix the problem, as the hint says

On real hosting you would ask the provider for the permission. In the lab, this command plays the provider:

```bash
tests/lab/scripts/lab.sh fix-routines
```

Try again:

```bash
tug migrate cpanel vps-mariadb
```

```
Error: some views, triggers or routines are owned by accounts that are missing on the destination, or can't be
checked there. Choose: --definers reown (the destination user owns them; recommended) or --definers keep (...)
```

**What this means:** the trigger and routines belong to `acct_olddev`, a user that doesn't exist on the VPS. Copied as they are, the data looks perfect, but every new order fails with "the user specified as a definer does not exist". TugDB makes you choose. `reown` makes the VPS's own user the owner.

## 5. Migrate

```bash
tug migrate cpanel vps-mariadb --definers reown
```

TugDB shows what it's about to do and asks first:

```
Source       cpanel: mariadb 10.6.28, 20.8 MiB, 10 tables
Destination  vps-mariadb: mariadb 11.4.14
Runs on      deploy@127.0.0.1:2222: the destination server (default): the data does not pass through this computer
Snapshot     NOT consistent: no RELOAD privilege and non-InnoDB tables, ... Stop the application's writes first
Objects      views, triggers, routines and events included; owners: re-owned by the destination user
...
Start the migration? [y/N]
```

Type `y` and press Enter:

```
Deploying the runner to deploy@127.0.0.1:2222…
Migration mig-20261220-061146-383b started on deploy@127.0.0.1:2222.

[1/5] preflight ✓  0s  mydumper 1.0.19, myloader 1.0.19
[2/5] extract   ✓  200ms  683.0 KiB staged, 9723 rows, matches source counts
[3/5] restore   ✓  700ms  3 trigger(s)/routine(s)/event(s) given back their source sql_mode
[4/5] verify    ✓  200ms  10 tables, 9723 rows, content identical (checksum), all objects present
[5/5] cleanup   ✓  0s  staged dump deleted

Verification (checksum): passed
  Object lists, owners, exact row counts and a checksum of every row.
Migration mig-20261220-061146-383b completed.
```

What each stage did, on the VPS:

| Stage | What happened |
|---|---|
| preflight | Checked that MyDumper is installed and recent, that both databases are reachable **from the VPS**, and that there's disk space |
| extract | Dumped the cPanel database to the VPS disk, then checked the dump holds exactly as many rows as the source |
| restore | Loaded it into MariaDB 11.4, keeping every value exactly as stored, then gave the trigger and routines back the `sql_mode` they had on cPanel (an ordinary dump changes it, and with it how they behave) |
| verify | Compared both sides: same tables, views, triggers, routines and foreign keys, every owner exists, and **every row has the same content** (each server computed a checksum of its own rows) |
| cleanup | Deleted the temporary dump |

"Completed" means verification passed. If anything differs, TugDB says **FAILED** and shows the difference.

## 6. Check it with your own eyes

```bash
tests/lab/scripts/lab.sh sql dst-mariadb "SELECT COUNT(*) FROM orders"
```

Now use the migrated database the way the shop app would. Inserting an order fires the trigger, the part that breaks after a careless migration:

```bash
tests/lab/scripts/lab.sh sql dst-mariadb "INSERT INTO orders (id,customer_id,total,status) VALUES (1,1,10,'new'); SELECT id, note FROM orders WHERE id=1"
```

```
| id | note               |
|  1 | created by trigger |
```

For a full second opinion, a separate checker program compares every row and object on both sides:

```bash
make lab-oracle
```

The last line should say `ORACLE: IDENTICAL`. (Your test order above is the one exception: delete it, or re-run step 7, and it matches again.)

To browse the data in a GUI (TablePlus, DBeaver, Sequel Ace): host `127.0.0.1`, user `root`, password `root-pass`, port `13306` for cPanel and `13309` for the VPS MariaDB.

## 7. Run it again: TugDB protects existing data

```bash
tug migrate cpanel vps-mariadb --definers reown
```

```
Error: the destination database already has tables: pass --overwrite to replace the tables being migrated (other tables are left alone)
```

You have to say so explicitly:

```bash
tug migrate cpanel vps-mariadb --definers reown --overwrite
```

## 8. Close the laptop halfway: detaching

Real migrations take hours, and the work runs on the server, not your Mac. Press **Ctrl-C** while one is running and only your view stops; the migration carries on. You can also start one in the background:

```bash
tug migrate cpanel vps-mariadb --definers reown --overwrite --yes --detach
```

Then check on it whenever you like:

```bash
tug status                    # all migrations
tug status <id>               # one migration (copy the id from the line above)
tug status <id> --follow      # watch it live until it finishes
tug logs <id>                 # TugDB's log on the server
tug logs <id> --tool extract  # MyDumper's own output
```

The lab data copies in a second. To have time to press Ctrl-C mid-way, make the database about 180 MB first with `make lab-seed SCALE=100`, then run `make lab-reset` and do steps 4 and 5 again.

## 9. Moving to MySQL 8 instead: two more traps

The VPS also runs MySQL 8.4. Moving from MariaDB to MySQL is where hand-written scripts often break. Ask first:

```bash
tug plan cpanel vps-mysql
```

```
Measuring the largest rows in attachments, json_docs (the destination accepts smaller packets than the source; up to 1m0s)…
...
Blockers:
  - The largest row (in table attachments) becomes a statement of about 10.9 MiB in the dump, but the destination
    accepts at most 4.0 MiB (max_allowed_packet). The restore would fail.
    → On the destination: SET GLOBAL max_allowed_packet = 67108864; and max_allowed_packet = 64M in my.cnf ...
...
Notes:
  - The source sql_mode includes NO_AUTO_CREATE_USER, which MySQL 8.4.13 no longer accepts. TugDB leaves it out of the dump ...
```

**Trap 1, which needs you:** this MySQL server accepts statements of at most 4 MB, and the shop stores files in the database. The largest is 6 MB, and written out in a dump (binary data has to be escaped) it becomes a 10.9 MB statement. TugDB noticed that this server's limit is smaller than cPanel's, so it measured the actual largest row before deciding. A hand-written script finds out halfway through the restore, and MyLoader then only says "Lost connection error".

Changing a server setting is the server admin's decision, so TugDB tells you the value instead of doing it. In the lab, this command plays the admin:

```bash
tests/lab/scripts/lab.sh fix-packet
```

**Trap 2, handled for you:** cPanel's `sql_mode` (a list of rules for how strict the server is) includes a value MySQL 8 deleted. An ordinary dump carries it into every file, and MySQL 8 crashes the restore. The note says TugDB leaves it out, which is safe because that value only ever affected creating users. (If the source used a mode that *does* change behaviour, such as `ORACLE`, `plan` blocks instead.)

Now migrate and check:

```bash
tug migrate cpanel vps-mysql --definers reown
make lab-oracle PORT=13308
```

The summary shows `sql_mode NO_AUTO_CREATE_USER left out of triggers' and routines' sql_mode`. The migration completes, and the oracle compares cPanel's MariaDB with the VPS's MySQL: `ORACLE: IDENTICAL`.

If the limit is changed between `plan` and the migration, or the measurement doesn't finish within a minute, the server makes the same check exactly, after the dump and **before writing anything** to the destination.

---

## 10. Damage the copy on purpose: content checks

Row counts only prove the right *number* of rows arrived. Change one character on the VPS copy, a trailing space after a customer's name, the kind of damage a careless conversion causes:

```bash
tests/lab/scripts/lab.sh sql dst-mariadb "UPDATE customers SET name=CONCAT(name,' ') WHERE id=1; SELECT name = 'José Müller' AS looks_equal FROM customers WHERE id=1"
```

```
| looks_equal |
|           1 |
```

Even SQL says it's equal: MariaDB ignores trailing spaces when comparing. The row count is still 1000. Now ask TugDB:

```bash
tug verify cpanel vps-mariadb
```

```
Comparing cpanel → vps-mariadb (checksum)…
TABLE           SOURCE ROWS  DESTINATION ROWS  CONTENT
attachments     203          203               identical
audit_log       2000         2000              identical
customers       1000         1000              different
...
Verification (checksum): FAILED
  table customers: same number of rows, but content differs in id 1–16
```

It found the table and narrowed it to ids 1–16, without copying any data: each server computed checksums of its own rows. This is the same check every `tug migrate` ends with, so a damaged migration is never reported as completed. The independent checker agrees:

```bash
make lab-oracle
```

```
customers       1000    1000    DATA DIFFERS
ORACLE: DIFFERENT
```

Repair it by migrating again, then check:

```bash
tug migrate cpanel vps-mariadb --definers reown --overwrite --yes
tug verify cpanel vps-mariadb
```

`content identical (checksum)` in the migration, and every table `identical`.

`tug verify` works on any two databases, only reads them, and never needs the runner. `--table customers` checks one table; `--level quick` compares only counts. Before release, TugDB was tested with 13 kinds of damage like this (a flipped bit in a 6 MB file, a float's 7th digit, NULL turned into an empty string, a duplicated row in a table without a key…); it caught all of them, as did the oracle.

## 11. An older MariaDB server: converting MySQL 8's collation

A different job: a small app on **MySQL 8.0** has to move to an **older MariaDB server (10.6)**. MySQL 8 stores text in `utf8mb4_0900_ai_ci` by default, a collation MariaDB only learned in 11.4.5. A plain dump and restore stops at the first table with `Unknown collation`.

Set up the app (a database `app8` on MySQL 8.0 owned by `app_user`, the same user on the old MariaDB, and two connections):

```bash
tests/lab/scripts/lab.sh mysql8-app
```

Its `tags` table is built to be awkward: `'a'` and `'a '` are two different rows of one unique key (MySQL 8 counts trailing spaces), with `café`, `Straße`, `Київ`, an emoji, and a `utf8mb4_0900_bin` column. Ask TugDB:

```bash
tug plan mysql8-app old-mariadb
```

```
Blockers:
  - Destination does not support collation(s) used by the source: utf8mb4_0900_ai_ci, utf8mb4_0900_bin.
    → Options: migrate into MariaDB 11.4.5+ or MySQL, which have them; change the collation on the source; or pass --convert-collations to use the closest equivalent (utf8mb4_0900_ai_ci → utf8mb4_unicode_520_nopad_ci, utf8mb4_0900_bin → utf8mb4_nopad_bin). Measured on every character: …
```

Converting changes how text compares and sorts, so TugDB won't decide that for you. The hint says what changes (measured over every character, SP-08 finding 29): nothing for Latin and Greek letters, accents, digits or trailing spaces, and a few listed differences elsewhere. Preview the plan with the conversion:

```bash
tug plan mysql8-app old-mariadb --convert-collations
```

The blocker becomes a warning naming the conversion, and the assessment says `feasible`. Migrate with it:

```bash
tug migrate mysql8-app old-mariadb --convert-collations --yes
```

```
Collations   converted: utf8mb4_0900_ai_ci → utf8mb4_unicode_520_nopad_ci, utf8mb4_0900_bin → utf8mb4_nopad_bin (--convert-collations)
…
[3/5] restore   ✓  …  schema adjusted: ENCRYPTION='N' removed from 1 table definition(s); connection collation … for 1 view(s)/trigger(s)/routine(s); collation utf8mb4_0900_ai_ci → utf8mb4_unicode_520_nopad_ci in 2 table definition(s); collation utf8mb4_0900_bin → utf8mb4_nopad_bin in 1 table definition(s); …
[4/5] verify    ✓  …  2 tables, 10 rows, content identical (checksum), all objects present
```

Only the table definitions changed; every value arrived as it was. Look:

```bash
tests/lab/scripts/lab.sh sql src-cpanel "SELECT id, CONCAT('[', name, ']') AS name, code FROM app8.tags ORDER BY id; SELECT TABLE_NAME, TABLE_COLLATION FROM information_schema.TABLES WHERE TABLE_SCHEMA='app8' AND TABLE_TYPE='BASE TABLE'"
```

`[a]` and `[a ]` are still two rows: TugDB picked a NO PAD collation on purpose. The usual MariaDB choice, `utf8mb4_unicode_520_ci`, ignores trailing spaces, and this restore would have failed on the unique key.

**When converting can't work.** One of the measured differences: MariaDB ignores the Arabic sign ۞ (U+06DE), MySQL doesn't. Add two names that differ only by it:

```bash
tests/lab/scripts/lab.sh sql src-mysql "INSERT INTO app8.tags (id, name) VALUES (8, 'hizb'), (9, CONCAT('hizb', _utf32 0x06DE)); SELECT id, name, HEX(name) FROM app8.tags WHERE id >= 8"
tug migrate mysql8-app old-mariadb --convert-collations --overwrite --yes
```

```
[3/5] restore   ✗
      a unique index treats two values as equal under the converted collation that the source kept apart (--convert-collations, F28): Duplicate entry 'hizb' for key 'name'. Change one of the values on the source, or migrate into a server that has the original collation (see restore.log)
```

The source is untouched and the message says which value and which key. Remove the pair, and it goes through again:

```bash
tests/lab/scripts/lab.sh sql src-mysql "DELETE FROM app8.tags WHERE id IN (8, 9)"
tug migrate mysql8-app old-mariadb --convert-collations --overwrite --yes
```

This step also uses an ordinary database user on the destination, `app_user`, rather than an administrator. Preparing it found F29: MyLoader tries to keep the restore out of the destination's binary log, which ordinary users may not do, and then reports a complete restore as failed. TugDB now writes the restore to the binary log like any other change.

## 12. The server crashes mid-restore: resume

Servers reboot, run out of memory and lose their network. Without TugDB you'd start over from zero; worse, a half-loaded table looks fine at a glance. Start from a clean lab:

```bash
make lab-reset
tests/lab/scripts/lab.sh fix-routines
```

Now start the migration in the background and pull the plug. `crash-runner` waits until the restore has started, then kills the runner and MyLoader at once (`kill -9`), as a power cut would. The lab's migration takes about two seconds, so both must be on **one line**: typed separately, the migration finishes before the crash can start. (`--overwrite` lets you repeat the step.)

```bash
tug migrate cpanel vps-mariadb --definers reown --overwrite --yes --detach && tests/lab/scripts/lab.sh crash-runner
```

```
Migration mig-… started on deploy@127.0.0.1:2222.
Detached. …
runner (pid …) killed
myloader killed
mig-… interrupted in the middle of its restore
```

Note the migration id. If the migration finished first anyway, `crash-runner` says so and kills nothing; run the line again.

Ask TugDB what happened, with the id from before:

```bash
tug status <id>
```

```
[3/5] restore   …
Migration mig-… FAILED: the runner process stopped unexpectedly (server restart or killed)
The destination may hold a partial copy.
The staged dump (683.0 KiB) was kept on the server in $HOME/.tugdb/runs/mig-…. Once you don't need it, delete it with: tug clean mig-…
Fix the cause, then continue from what was finished: tug resume mig-…
```

The restore is stuck at `…` because nobody is left to finish it, and TugDB noticed the process is gone. Resume:

```bash
tug resume <id> --yes
```

```
Stopped in   restore: the runner process stopped unexpectedly …
Dump         reused, once the source is confirmed to have the same rows
Destination  tables identical to the source (rows, columns, indexes, foreign keys) are kept; the others are dropped and loaded again
…
[2/5] extract   ✓  0s  dump from attempt 1 reused (683.0 KiB, 9723 rows), still matches source counts
[3/5] restore   ✓  …  resumed: 8 table(s) complete and kept, 2 reloaded (attachments, orders); …
[4/5] verify    ✓  …  10 tables, 9723 rows, content identical (checksum), all objects present
```

Which tables get reloaded depends on the exact moment of the crash. Two things to notice:

- **The source was not copied again.** The dump from the first attempt was reused, after checking the source still has the same row counts. Had someone written to the source in between, TugDB would have refused the old dump and said so, and the next `tug resume` would copy it afresh.
- **"Every row arrived" isn't enough.** MyLoader adds a table's indexes after its rows, and foreign keys last. In the lab, `orders` often has all 5000 rows but not yet its foreign key when the crash hits. TugDB compares every table's rows, columns, indexes and foreign keys with the source, keeps only the identical ones, and drops and reloads the rest whole. It never trusts a half-written table.

The independent checker agrees:

```bash
make lab-oracle
```

```
foreign keys  identical (1)
indexes       identical (10)
ORACLE: IDENTICAL
```

`tug resume` refuses a migration that completed or is still running, and refuses while a MyDumper or MyLoader from the crashed attempt is still working on the server.

## 13. A busy shop: throttling

Copying a database reads all of it. On a production server at its busiest, that competes with the website. TugDB watches how many queries the source is running and pauses its own work while there are too many.

Start from a clean lab and look at the plan's new line:

```bash
make lab-reset
tests/lab/scripts/lab.sh fix-routines
tug plan cpanel vps-mariadb
```

```
  - The source is running 0 queries right now. By default the migration pauses its work on the source while it runs more than 25 (--max-load).
```

Now make the shop busy (40 queries running at once, for 20 seconds) and start the migration straight away, with a low limit so the pause is certain:

```bash
tests/lab/scripts/lab.sh busy-source 20 && tug migrate cpanel vps-mariadb --definers reown --max-load 10 --yes
```

```
Queries running on the source now: 41
…
Throttle     work on the source pauses while it runs more than 10 queries (now: 40; --max-load)
             except the copy itself: pausing it would block writes to the non-InnoDB tables
…
[2/5] extract   …
      extract paused: the source is busy (40 queries running; limit 10)
      resumed
[2/5] extract   ✓  …  683.0 KiB staged, 9723 rows, matches source counts; paused 1× for 20s while the source was busy (up to 40 queries running; limit 10)
```

Three things to notice:

- **40, not 41.** The server was running 41 queries; one was TugDB's own measurement. MyDumper's and verification's queries are never counted, or the migration would pause itself.
- **The copy itself wasn't paused here,** only TugDB's own row counts on the source, until 3 seconds after the load ended. This shop has a MyISAM table, and a paused copy could keep it locked: the website's writes would hang, which is worse than the load. When every table is InnoDB, MyDumper is frozen too, for a minute at most at a time ([how it decides](../reference/runner.md#throttling)).
- **The default adapts.** Without `--max-load`, the limit is 25, or 20% above the load the plan saw. Here the plan saw 40, so the default would have been 48, and nothing would have paused. A server that's always this busy isn't held up from the first second.

The independent checker:

```bash
make lab-oracle
```

`--max-load off` reads the source at full speed however busy it is; the summary says so.

## 14. Clean up after failed migrations

A failed migration keeps its dump on the server, so that `tug resume` can use it. That dump is a full copy of the data. Step 11's failed attempt left one:

```bash
tug clean
```

```
ID                        STATUS  SIZE     SERVER                 NOTE
mig-20261224-062329-b5c0  failed  4.5 MiB  deploy@127.0.0.1:2222

4.5 MiB in total. Delete with tug clean <id>, or all of it with tug clean --all.
```

That only lists them; you may see more from other attempts. To delete them:

```bash
tug clean --all
```

It asks first. Logs and history stay, and a migration that is still running is never touched.

## Start over or stop

| Command | Does |
|---|---|
| `make lab-reset` | Back to step 2: routines unreadable again, destinations emptied (including step 11's), MySQL packet limit back to 4 MB |
| `make lab-e2e` | Steps 4–6 in one go, with no questions (what we run to check TugDB still works) |
| `make lab-down` | Deletes the pretend servers and their data |
| `colima stop` | Stops Docker and frees the memory |

Next: [Getting started](getting-started.md) is the same flow against your own real servers. [The lab demo](lab-demo.md) is a narrated version that also shows the "20-line script" failing. [How the runner works](../reference/runner.md) covers what happens on the server.

## All the commands, in Claude Code form

The whole walkthrough in order, as we ran it from the Claude Code prompt on 20 December 2026 (step 9 updated for the row-size check, step 10 added with checksum verification, step 11 with collation conversion, step 12 with resume, step 13 with throttling, step 14 with clean-up). All steps were run again on 24 December 2026. In your own terminal, drop the `!` and, after `source tests/lab/env.sh`, shorten `tests/lab/scripts/lab.sh tug` to `tug`.

| Step | Command | What you should see |
|---|---|---|
| start | `! make lab-reset` | Lab back at the start of the story |
| 2 | `! tests/lab/scripts/lab.sh tug plan cpanel vps-mariadb` | A **Blocker** (unreadable routines), `NOT feasible` |
| 3 | `! tests/lab/scripts/lab.sh tug migrate cpanel vps-mariadb` | `not migrating: the plan has 1 blocker(s)` |
| 4 | `! tests/lab/scripts/lab.sh fix-routines` | The "hosting provider" grants the permission |
| 4 | `! tests/lab/scripts/lab.sh tug migrate cpanel vps-mariadb` | Asks you to choose `--definers reown` or `keep` |
| 5 | `! tests/lab/scripts/lab.sh tug migrate cpanel vps-mariadb --definers reown --yes` | Summary, five stages ✓, `completed` |
| 6 | `! tests/lab/scripts/lab.sh sql dst-mariadb "INSERT INTO orders (id,customer_id,total,status) VALUES (1,1,10,'new'); SELECT id, note FROM orders WHERE id=1"` | `created by trigger` |
| 6 | `! make lab-oracle` | `orders 5000 5001 ROW COUNT DIFFERS` (your test order), `ORACLE: DIFFERENT` |
| 7 | `! tests/lab/scripts/lab.sh tug migrate cpanel vps-mariadb --definers reown --yes` | `pass --overwrite …` |
| 7 | `! tests/lab/scripts/lab.sh tug migrate cpanel vps-mariadb --definers reown --overwrite --yes` | `Overwrite YES …` in the summary, `completed` |
| 7 | `! make lab-oracle` | `ORACLE: IDENTICAL` |
| 8 | `! tests/lab/scripts/lab.sh tug migrate cpanel vps-mariadb --definers reown --overwrite --yes --detach` | `Detached. Follow it with: tug status <id> --follow` |
| 8 | `! tests/lab/scripts/lab.sh tug status` | All migrations, as last seen from your Mac |
| 8 | `! tests/lab/scripts/lab.sh tug status <id>` | The server's answer: five stages, `completed` |
| 8 | `! tests/lab/scripts/lab.sh tug logs <id>` | The runner's log from the server |
| 9 | `! tests/lab/scripts/lab.sh tug plan cpanel vps-mysql` | "Measuring the largest rows…", a **Blocker**: 10.9 MiB row vs 4.0 MiB limit; the `sql_mode` note |
| 9 | `! tests/lab/scripts/lab.sh fix-packet` | The "VPS admin" raises `max_allowed_packet` |
| 9 | `! tests/lab/scripts/lab.sh tug migrate cpanel vps-mysql --definers reown --yes` | `sql_mode … left out of triggers' and routines' sql_mode`, `completed` |
| 9 | `! make lab-oracle PORT=13308` | `ORACLE: IDENTICAL` (MariaDB 10.6 → MySQL 8.4) |
| 10 | `! tests/lab/scripts/lab.sh sql dst-mariadb "UPDATE customers SET name=CONCAT(name,' ') WHERE id=1; SELECT name = 'José Müller' AS looks_equal FROM customers WHERE id=1"` | `looks_equal 1`: SQL can't see the damage |
| 10 | `! tests/lab/scripts/lab.sh tug verify cpanel vps-mariadb` | `customers … different`, `content differs in id 1–16`, `FAILED` |
| 10 | `! make lab-oracle` | `customers … DATA DIFFERS`, `ORACLE: DIFFERENT` |
| 10 | `! tests/lab/scripts/lab.sh tug migrate cpanel vps-mariadb --definers reown --overwrite --yes` | `content identical (checksum)`, `completed` |
| 10 | `! tests/lab/scripts/lab.sh tug verify cpanel vps-mariadb` | Every table `identical`, `passed` |
| 11 | `! tests/lab/scripts/lab.sh mysql8-app` | `app8` created on MySQL 8.0; connections `mysql8-app` and `old-mariadb` saved |
| 11 | `! tests/lab/scripts/lab.sh tug plan mysql8-app old-mariadb` | A **Blocker** (`utf8mb4_0900_ai_ci, utf8mb4_0900_bin`) with the options, `NOT feasible` |
| 11 | `! tests/lab/scripts/lab.sh tug plan mysql8-app old-mariadb --convert-collations` | A warning naming the conversion, `feasible` |
| 11 | `! tests/lab/scripts/lab.sh tug migrate mysql8-app old-mariadb --convert-collations --yes` | `Collations converted: …`, `content identical (checksum)`, `completed` |
| 11 | `! tests/lab/scripts/lab.sh sql src-cpanel "SELECT id, CONCAT('[', name, ']') AS name, code FROM app8.tags ORDER BY id; SELECT TABLE_NAME, TABLE_COLLATION FROM information_schema.TABLES WHERE TABLE_SCHEMA='app8' AND TABLE_TYPE='BASE TABLE'"` | `[a]` and `[a ]` still two rows; tables in `utf8mb4_unicode_520_nopad_ci` |
| 11 | `! tests/lab/scripts/lab.sh sql src-mysql "INSERT INTO app8.tags (id, name) VALUES (8, 'hizb'), (9, CONCAT('hizb', _utf32 0x06DE)); SELECT id, name, HEX(name) FROM app8.tags WHERE id >= 8"` | Two names, different bytes |
| 11 | `! tests/lab/scripts/lab.sh tug migrate mysql8-app old-mariadb --convert-collations --overwrite --yes` | `restore ✗`, `a unique index treats two values as equal …: Duplicate entry 'hizb' for key 'name'` |
| 11 | `! tests/lab/scripts/lab.sh sql src-mysql "DELETE FROM app8.tags WHERE id IN (8, 9)"` | The pair removed |
| 11 | `! tests/lab/scripts/lab.sh tug migrate mysql8-app old-mariadb --convert-collations --overwrite --yes` | `completed` |
| 12 | `! make lab-reset` | Lab back at the start |
| 12 | `! tests/lab/scripts/lab.sh fix-routines` | The "hosting provider" grants the permission |
| 12 | `! tests/lab/scripts/lab.sh tug migrate cpanel vps-mariadb --definers reown --overwrite --yes --detach && tests/lab/scripts/lab.sh crash-runner` | `started`, `Detached`, then `runner … killed`, `myloader killed`, `interrupted in the middle of its restore` (on one line: separately, the migration finishes first) |
| 12 | `! tests/lab/scripts/lab.sh tug status <id>` | `restore …`, `the runner process stopped unexpectedly`, `tug resume <id>` |
| 12 | `! tests/lab/scripts/lab.sh tug resume <id> --yes` | `dump from attempt 1 reused`, `resumed: N table(s) complete and kept, M reloaded (…)`, `content identical`, `completed` |
| 12 | `! make lab-oracle` | `foreign keys identical`, `indexes identical (10)`, `ORACLE: IDENTICAL` |
| 13 | `! make lab-reset` | Lab back at the start |
| 13 | `! tests/lab/scripts/lab.sh fix-routines` | The "hosting provider" grants the permission |
| 13 | `! tests/lab/scripts/lab.sh tug plan cpanel vps-mariadb` | `The source is running 0 queries right now … more than 25 (--max-load)` |
| 13 | `! tests/lab/scripts/lab.sh busy-source 20 && tests/lab/scripts/lab.sh tug migrate cpanel vps-mariadb --definers reown --max-load 10 --yes` | `Queries running on the source now: 41`, `extract paused: the source is busy (40 queries running; limit 10)`, `resumed`, `paused 1× for …`, `completed` |
| 13 | `! make lab-oracle` | `ORACLE: IDENTICAL` |
| 14 | `! tests/lab/scripts/lab.sh tug clean` | What failed migrations left on the VPS, at least step 11's |
| 14 | `! tests/lab/scripts/lab.sh tug clean --all --yes` | `mig-…: deleted (…)` for each |
