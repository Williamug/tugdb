# CLI reference

```
tug [global flags] <command> [arguments] [flags]
```

## Global flags

| Flag | Description |
|---|---|
| `--home <dir>` | State folder. Default: `$TUGDB_HOME`, else the OS config folder (`~/Library/Application Support/tugdb`, `~/.config/tugdb`). |
| `--json` | Print machine-readable JSON instead of text. For `version`, `connection list`, `connection test`, `inspect`, `plan`, `verify`, `status` and `clean`; the other commands ignore it. |
| `-v`, `--verbose` | Debug logging to stderr. Secrets are never logged. |
| `-h`, `--help` | Help for any command. |

## Exit codes

| Code | Meaning |
|---|---|
| 0 | Success |
| 1 | Error |
| 2 | `plan` or `migrate`: the plan has blockers |
| 3 | `migrate` or `resume`: copied, but the source changed during the copy, so it is not complete |

`tug verify` exits 1 when the databases differ.

---

## `tug version`

Prints the version and the commit it was built from, e.g. `TugDB v1.0.0 (commit 1a2b3c4)`. With `--json`: `{"name": "TugDB", "version": "…", "commit": "…"}`. The runner on a server must print exactly the same line as the `tug` that deploys it.

---

## `tug connection add <name>`

Registers a database connection. Tests it first and saves it only if the test succeeds.

`<name>`: letters, digits, `-` and `_`, up to 63 characters.

| Flag | Default | Description |
|---|---|---|
| `--host <host>` | | Database host. With an SSH tunnel, it's resolved on the SSH server. |
| `--port <n>` | `3306` | Database port. |
| `--socket <path>` | | Unix socket path, instead of `--host`. Can't be combined with SSH. |
| `--database <name>` | | Database (schema) name. **Required.** |
| `--user <name>` | | Database user. **Required.** |
| `--tls <mode>` | `preferred` | `disabled`, `preferred` (TLS if the server offers it), `required` (TLS with certificate verification), `skip-verify` (TLS without verification; prints a warning). |
| `--timeout <duration>` | `10s` | Connection timeout, e.g. `30s`. |
| `--ssh-host <host>` | | Connect through an SSH tunnel via this host. |
| `--ssh-port <n>` | `22` | SSH port. |
| `--ssh-user <name>` | | SSH user. Required with `--ssh-host`. |
| `--ssh-key <path>` | | Private key. Without it, `ssh-agent` is used. |
| `--ssh-passphrase` | | Prompt for the SSH key's passphrase and store it. |
| `--password-stdin` | | Read the database password from standard input. |
| `--no-password` | | The user has no password (e.g. socket authentication). |
| `--skip-test` | | Save without testing the connection. |

**Passwords:** read from a hidden prompt (or stdin) and stored in the OS credential store. If `TUGDB_<NAME>_PASSWORD` is set, it's used instead and nothing is stored.

**SSH host keys:** checked against `~/.ssh/known_hosts` (or `$TUGDB_SSH_KNOWN_HOSTS`). Unknown or changed keys are refused.

```bash
tug connection add prod --host db.example.com --database shop --user migrator
tug connection add vps --host 127.0.0.1 --database shop --user root \
    --ssh-host vps.example.com --ssh-user deploy --ssh-key ~/.ssh/id_ed25519
echo "$PW" | tug connection add cpanel --host cpanel.example.com --database acct_shop --user acct_mig --password-stdin
```

## `tug connection list` (alias `ls`)

Lists registered connections: name, type (`tcp`, `socket`, `ssh-tunnel`), address, database, user and TLS mode. With `--json`: an array of connections (no secrets).

## `tug connection test <name>`

Connects and prints the server version and how long it took.

## `tug connection remove <name>` (alias `rm`)

Removes the connection and its stored secrets. The database itself is not touched, and past migrations stay in `tug status`. To look at such a migration on its server again (`tug status <id>`, `tug logs`, `tug resume`), add the connection back under the same name.

| Flag | Description |
|---|---|
| `--force` | Remove it even if a migration that uses it was last seen running. Without it, that is refused: following the migration goes through the connection. `tug status <id>` updates what this computer knows. |

---

## `tug inspect <connection>`

Reads a server's and schema's metadata. It never reads table data.

| Flag | Description |
|---|---|
| `--tables` | List every table with engine, estimated rows, data and index size, and key type. |

Reports: engine and version, database charset and collation, size, table count, views, triggers, procedures, functions, events, foreign keys, storage engines, tables without keys, collations in use, binary log setup, `max_connections`, `read_only`, time zone, and the user's privileges.

With `--json`, the output also includes object owners (`definers`), unreadable routines (`hidden_routines`), `max_allowed_packet` and the large-object column count.

---

## `tug plan <source> <destination>`

Inspects both connections in parallel, checks whether the migration can work, and recommends a strategy. Nothing is written to either database.

Output sections: **Blockers**, **Warnings**, **Notes** (each with a hint), **Recommended strategy**, **Assessment**. Exits with 2 when there are blockers.

| Flag | Description |
|---|---|
| `--convert-collations` | Show the plan as `tug migrate --convert-collations` would see it. |

### Checks

| Code | Severity | Fires when |
|---|---|---|
| `source.missing_database` | blocker | The source database doesn't exist or isn't visible |
| `source.privilege.select` | blocker | The source user lacks SELECT |
| `source.routines_invisible` | blocker | The source user's privileges don't let it see stored routines at all, so the server lists none (F23). A warning when a role may grant it. |
| `source.routines_unreadable` | blocker | The source user can't read some routine definitions |
| `source.privilege.roles` | note | A role may grant privileges this check can't see |
| `source.load` | note | Always, when it can be measured: the queries running on the source now, and the load at which the migration pauses |
| `source.privilege.show_view` / `.trigger` / `.event` | warning | Views, triggers or events exist but can't be exported |
| `compat.collation` | blocker | The destination lacks a collation the source uses. For MySQL 8's `utf8mb4_0900_ai_ci` / `utf8mb4_0900_bin` on older MariaDB, the hint lists the options, including `--convert-collations` and what it changes (F28). |
| `compat.collation_converted` | warning | With `--convert-collations`: which collations will be converted, and what that changes |
| `compat.cross_flavor` | warning | MySQL ↔ MariaDB |
| `compat.downgrade` | warning | The destination is an older version |
| `destination.privileges` | blocker | The destination user lacks privileges the objects need |
| `destination.read_only` | blocker | The destination server is read-only |
| `destination.binlog_routines` | blocker | The destination writes a binary log and doesn't trust function creators, and the destination user lacks SUPER: it can't create the triggers or functions (F31). A warning when a role may grant SUPER. |
| `destination.binlog_unsafe_functions` | blocker | Under the same setting, functions declared with none of DETERMINISTIC, NO SQL or READS SQL DATA, which even an administrator can't create (F31) |
| `destination.create_database` | note | The destination database doesn't exist yet and will be created |
| `destination.not_empty` | warning | The destination database already has tables |
| `objects.definer_missing` | warning | Objects are owned by accounts missing on the destination |
| `objects.definer_denied` | warning | The destination user may not create objects for other owners: only `--definers reown` works |
| `objects.definer_unknown` | warning | Whether the owners exist on the destination, or may be set, can't be checked |
| `destination.same_database` | blocker | Both connections lead to the same database on the same server |
| `settings.max_allowed_packet` | blocker / warning | Blocker when the measured largest row doesn't fit the destination's `max_allowed_packet`; warning when it couldn't be measured |
| `settings.max_allowed_packet_ok` | note | The destination's limit is smaller than the source's, but the measured largest row fits |
| `settings.sql_mode_incompatible` | blocker | The source uses a compatibility `sql_mode` (`ORACLE`, `MSSQL`, …) that MySQL 8 removed |
| `settings.sql_mode_removed` | note | Harmless removed values (`NO_AUTO_CREATE_USER`, …) will be left out |
| `data.float_precision` | warning | FLOAT columns, which a logical copy keeps to 6 significant digits (F30) |
| `consistency.non_transactional` | warning | Non-InnoDB tables exist |
| `chunking.no_key` | warning | Tables without a primary or NOT NULL unique key |
| `consistency.no_reload` | note | No RELOAD privilege: no global read lock |
| `settings.time_zone`, `settings.sql_mode` | note | Server settings differ |
| `cdc.*` | note | Whether the source is set up for live migration, which TugDB doesn't offer |

When privileges may come from an active role, privilege blockers are downgraded to warnings, because roles aren't visible to the check.

### JSON shape

```json
{
  "feasible": false,
  "strategy": "logical-parallel",
  "reasons": ["…"],
  "workers": 4,
  "findings": [
    {"severity": "blocker", "code": "source.routines_unreadable", "message": "…", "hint": "…"}
  ],
  "source_bytes": 21810176,
  "source_tables": 10
}
```

## `tug migrate <source> <destination>`

Plans, asks, then copies the source database to the destination through a runner on a server ([how it works](runner.md)). The source is only read.

| Flag | Description |
|---|---|
| `-y`, `--yes` | Don't ask for confirmation (required without a terminal). |
| `--overwrite` | Replace tables that already exist on the destination. Required when it isn't empty. Other tables and objects are left alone, and verification lists them without failing. |
| `--definers reown\|keep` | Owners of views, triggers and routines. `reown`: the destination user owns them. `keep`: as on the source (those accounts must exist). Required when the plan reports `objects.definer_missing`, `objects.definer_unknown` or `objects.definer_denied` (then only `reown`). |
| `--workers <n>` | Parallel threads for MyDumper and MyLoader. Default: from the plan. |
| `--keep-staging` | Keep the staged dump on the server after a verified migration. (A failed migration always keeps it.) Delete it later with `tug clean`. |
| `--detach` | Start and return without following progress. |
| `--convert-collations` | Convert table and column collations the destination lacks to their closest equivalent: MySQL 8's `utf8mb4_0900_ai_ci` → `utf8mb4_unicode_520_nopad_ci` and `utf8mb4_0900_bin` → `utf8mb4_nopad_bin` on MariaDB before 11.4.5 (F28). Only the schema changes; data is copied as is and verified. Run `tug plan --convert-collations` first to see what changes. Other collations without an equivalent stay blocked. |
| `--verify checksum\|quick` | Verification after the restore. `checksum` (default): object lists, owners, row counts and the content of every row. `quick`: object lists, owners and exact row counts only, for very large databases. |
| `--max-load <n>\|off` | Pause work on the source while it runs more than `n` queries at once, not counting the migration's own (F16). Default: 25, or 20% above the source's load when the plan ran, if that is higher. `off`: read the source at full speed however busy it is. The copy itself isn't paused while that would block the application's writes, and never for longer than a minute at a time. [How it works](runner.md#throttling). |

Where it runs: the destination's SSH host; else the source's; else it refuses. When both connections use SSH they must use the same host.

Refuses before copying when: the plan has blockers (exit 2); the destination isn't empty and `--overwrite` is missing; owners are missing or can't be checked and `--definers` isn't given; both connections lead to the same database; or one of them is a loopback address on your computer while the migration runs on a server.

Data is copied under a `sql_mode` that keeps every stored value, and triggers, routines and events get their source `sql_mode` back after the restore. Into MySQL 8, values it removed but that never affected anything (`NO_AUTO_CREATE_USER`, `NO_FIELD_OPTIONS`, `NO_KEY_OPTIONS`, `NO_TABLE_OPTIONS`) are left out of those; the summary says so.

Snapshot consistency is decided from the source privileges: with RELOAD, a consistent snapshot; without it and all tables InnoDB, a consistent snapshot without a global lock; otherwise no locks, with a warning that the copy is consistent only if writes have stopped. With RELOAD and non-InnoDB tables, those tables are locked until they are copied, so the application's writes to them wait meanwhile. On MySQL without BACKUP_ADMIN, schema changes during the copy aren't blocked. The summary's `Snapshot` line says which applies.

While the source is busier than `--max-load`, the progress shows it, and the stage's result says how long it waited:

```
[2/5] extract   …
      extract paused: the source is busy (40 queries running; limit 10)
      resumed
[2/5] extract   ✓  8.2s  683.0 KiB staged, 9723 rows, matches source counts; paused 1× for 8s while the source was busy (up to 40 queries running; limit 10)
```

Exit codes: 0 completed and verified; 1 failed (or refused); 2 plan blockers; 3 copied, but the source changed during the copy. Ctrl-C while following detaches and exits 0; the migration continues.

**When the source is still in use,** the copy can't be compared with tables that changed after it began. The migration then ends as `copied`, never `completed`: every other table is verified, and the changed ones are named. That's enough for a rehearsal. For the real move, stop the application's writes and migrate again with `--overwrite`. [How it decides](runner.md#a-source-that-is-still-in-use).

When a migration fails, the message ends with `tug resume <id>`.

---

## `tug resume <migration-id>`

Starts a failed or interrupted migration again on its server, keeping what the previous attempt finished (F12):

- **Dump:** reused if the previous attempt finished and checked it, after confirming the source still has the same row counts. If the source changed, that dump is discarded and nothing is written; the next `tug resume` copies the source afresh.
- **Destination:** each table is kept only if it is identical to the source: every row (checksum), its columns, indexes and foreign keys. Every other table, and every view, is dropped and loaded again whole; triggers, routines and events are recreated, then given back their source `sql_mode`. A half-loaded table is never trusted.
- **Then** verification runs as at the end of every migration.

It shows where the previous attempt stopped and asks before starting. Refused when the migration completed, ended as `copied`, or is still running, and while a MyDumper or MyLoader of the previous attempt is still working on the server (it names their pids). Fix the cause first: the failed attempt's message says what it was.

| Flag | Description |
|---|---|
| `-y`, `--yes` | Don't ask for confirmation. |
| `--detach` | Resume and return without following progress. |

```
[2/5] extract   ✓  0s  dump from attempt 1 reused (683.0 KiB, 9723 rows), still matches source counts
[3/5] restore   ✓  500ms  resumed: 8 table(s) complete and kept, 2 reloaded (attachments, orders); …
[4/5] verify    ✓  200ms  10 tables, 9723 rows, content identical (checksum), all objects present
```

The migration keeps its `--max-load`; resume's comparison with the source and its row counts wait while the source is busy, too.

Exit codes as for `tug migrate`.

---

## `tug clean [migration-id...]`

Lists or deletes what past migrations left on their servers. A migration that fails keeps its dump there, so that `tug resume` can reuse it; that dump is a full copy of the data.

```bash
tug clean                             # list; deletes nothing
tug clean mig-20261220-201053-2350    # delete what this migration left
tug clean --all                       # delete what every ended migration left
```

| Flag | Description |
|---|---|
| `--all` | Every ended migration started from this computer. |
| `-y`, `--yes` | Don't ask for confirmation. |

- **Deleted:** the dump, the tools' temporary files, and password files that a killed runner of v1.0.0-rc.2 or earlier left.
- **Kept:** logs, state and history. `tug resume` still works; it copies the source again.
- **Never touched:** a migration that is still running, whose tools are still working, or whose state can't be read.

It covers the migrations in this computer's `tug status`, on servers whose connection is still registered. With `--json`: an array of what was found, with `bytes`, `deleted` and, if it can't be deleted, `kept`.

Exit codes: 0 done; 1 a server couldn't be checked, or something asked for wasn't deleted.

---

## `tug verify <source> <destination>`

Checks that the destination database matches the source, row by row. Both are only read. `tug migrate` does this automatically; use `tug verify` to check a copy again later, or one made some other way. [How the checksum works](runner.md#how-the-checksum-works).

| Flag | Default | Description |
|---|---|---|
| `--level checksum\|quick` | `checksum` | `quick` skips the content and compares row counts and objects. Both levels compare each table's columns, indexes and foreign keys. |
| `--table <name>` | all | Compare only this table (repeatable). Objects are still compared. |
| `--workers <n>` | `4` | Tables compared in parallel. |
| `--max-load <n>\|off` | 25, or 20% above the source's load | Before each table, wait while the source runs more than `n` queries, not counting this comparison's own (F16). |

```
TABLE           SOURCE ROWS  DESTINATION ROWS  CONTENT
customers       1000         1000              different
orders          5000         5000              identical
...
Verification (checksum): FAILED
  table customers: same number of rows, but content differs in id 993–1008
```

It runs from your computer, through each connection's SSH tunnel when it has one. Each server computes its own checksums, so only small results cross the network. If the source is still being written to, differences are expected. Tables and objects that exist only on the destination are listed, and don't count as a difference.

Exit codes: 0 identical; 1 different (or an error). With `--json`, prints the full result.

---

## `tug status [migration-id]`

Without an id: lists migrations started from this computer, with the status last seen. With an id: connects to the server and shows the stages and result.

| Flag | Description |
|---|---|
| `-f`, `--follow` | Keep following until the migration finishes (Ctrl-C detaches). |

While the migration is paused because the source is busy, a line says so (`extract paused: the source is busy (40 queries running; limit 10)`).

With `--json` and an id, prints the runner's state file.

---

## `tug logs <migration-id>`

Prints the runner's log from the server.

| Flag | Description |
|---|---|
| `-f`, `--follow` | Keep streaming. |
| `--tool extract\|restore` | Show MyDumper's or MyLoader's own output instead. |

---

## Environment variables

| Variable | Purpose |
|---|---|
| `TUGDB_HOME` | State folder |
| `TUGDB_<NAME>_PASSWORD` | Database password for connection `<NAME>` (capitals; `-` becomes `_`) |
| `TUGDB_<NAME>_SSH_PASSPHRASE` | SSH key passphrase for connection `<NAME>` |
| `TUGDB_SSH_KNOWN_HOSTS` | Alternative `known_hosts` file |
| `TUGDB_SSH_KNOWN_HOSTS` | Alternative `known_hosts` file |
