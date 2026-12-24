# Test lab guide

The test lab is a cPanel → VPS world in Docker: realistic servers, realistic restrictions and deliberately awkward data, so TugDB can be tested against the conditions it will meet in real life without touching anyone's real database ([ADR 0004](../decisions/0004-testing-strategy.md)).

Every password in the lab is fake and only exists inside it.

For a guided tour, start with the [lab demo](lab-demo.md).

## Commands

| Command | What it does |
|---|---|
| `make lab-up` | Start the lab. First run builds the VPS image and downloads ~2 GB. Creates an SSH key in `tests/lab/.secrets/` (git-ignored). |
| `make lab-seed` | Recreate the test data on both sources. Size ≈ 19 MB + 1.6 MB × `SCALE` (measured): `SCALE=50` ≈ 100 MB, `SCALE=600` ≈ 1 GB. |
| `make lab-demo` | The narrated demo. `PAUSE=1` to step through. |
| `make lab-baseline` | Run the "20-line script" migration on the VPS. Options: `DST=dst-mariadb\|dst-mysql`, `VIA=src-cpanel\|toxiproxy`, `EXTRA="mydumper flags"`. |
| `make lab-connect` | Build `tug` and register the lab connections `cpanel`, `vps-mariadb`, `vps-mysql`. If the registered ones point at another folder (the project was moved), all of them are replaced; run `mysql8-app` again for step 11's. |
| `make lab-reset` | Back to the story's start: cPanel user can't read routine code (F17), destinations emptied. |
| `make lab-e2e` | Registers connections, applies the routine fix, then a real `tug migrate` from cPanel through the runner on the VPS, then the oracle. `DST=vps-mariadb` (default) or `vps-mysql` (also applies `fix-packet`). |
| `make lab-oracle` | Compare the cPanel source with a destination. `PORT=13309` (MariaDB, default) or `13308` (MySQL). |
| `make lab-shell` | SSH into the VPS as `deploy`. |
| `make lab-down` | Stop the lab and delete all its data. |
| `source tests/lab/env.sh` | Make plain `tug` in this terminal use the lab: isolated state folder, lab known_hosts, lab passwords. |
| `tests/lab/scripts/lab.sh tug …` | The same, for one command. |
| `tests/lab/scripts/lab.sh sql <server> ["query"]` | Query a lab database as root, in `acct_shop` (`src-cpanel`, `dst-mariadb`, `dst-mysql`) or `shop` (`src-mysql`); qualify the table (`app8.tags`) for another database. No query opens a client. |
| `tests/lab/scripts/lab.sh fix-routines` | Grant the cPanel user read access to routine code (what `plan` asks the host to do). |
| `tests/lab/scripts/lab.sh busy-source [seconds] [sessions]` | Try-it step 13 (F16): the cPanel source gets busy like a shop at its peak, with `sessions` queries (default 40) running at once for `seconds` (default 30). They run inside its container like the website's own, so TugDB counts them as load. Returns at once. |
| `tests/lab/scripts/lab.sh crash-runner [seconds]` | Try-it step 12 (F12): wait until the newest migration on the VPS is restoring, let it work for a moment (default 0.3 s), then `kill -9` the runner and MyLoader together, like a power cut. Start it on the same line as the migration (`tug migrate … --detach && lab.sh crash-runner`): the lab's migration takes about two seconds. If the migration already finished, it says so and kills nothing. For a larger restore, seed a separate schema (e.g. `go run ./tests/lab/cmd/seed --dsn 'root:root-pass@tcp(127.0.0.1:13306)/' --schema big_shop --scale 60 --big-blobs 0`) and pass a longer delay. |
| `tests/lab/scripts/lab.sh mysql8-app` | Try-it step 11: database `app8` on the MySQL 8.0 source in `utf8mb4_0900_ai_ci` (unique `'a'`/`'a '`, accents, emoji, a `0900_bin` column, foreign key, view, trigger), owned by an ordinary `app_user` (password `app-pass`) who also owns `app8` on the MariaDB 10.6 server; registers `mysql8-app` → `old-mariadb`. Run it again to start the step over. |
| `tests/lab/scripts/lab.sh fix-packet` | Raise `max_allowed_packet` on the MySQL 8.4 destination to 1 GB (what TugDB asks the VPS admin to do for F7). `reset` puts it back to 4 MB. |
| `tests/lab/scripts/lab.sh chaos …` | Network faults: `slow`, `fast`, `cut`, `restore`. |

## Layout

```
laptop ──ssh :2222──▶ vps (runner) ──▶ src-cpanel   (acct_user accepted only from the VPS / proxy)
                         │         └─▶ toxiproxy ──▶ src-cpanel   (network faults on demand)
                         ├─▶ src-mysql
                         └─▶ dst-mysql, dst-mariadb
```

All containers share the network `172.30.0.0/24`. Fixed addresses matter, because the cPanel allowlist is based on them: VPS `172.30.0.10`, toxiproxy `172.30.0.20`.

## Servers and credentials

| Container | Plays | From your laptop | Users (password) |
|---|---|---|---|
| `src-cpanel` | cPanel shared hosting: MariaDB 10.6, binlog off | `127.0.0.1:13306` | `root` (`root-pass`): the host's admin. `acct_user` (`cpanel-pass`): the account user, only from the VPS or the proxy. `acct_olddev`: owns the views, triggers and routines. |
| `src-mysql` | Self-managed MySQL 8.0, binlog and GTID on | `127.0.0.1:13307` | `root` (`root-pass`), `migrator` (`migrator-pass`) |
| `dst-mysql` | New VPS on MySQL 8.4, `max_allowed_packet` = 4 MB | `127.0.0.1:13308` | `root` (`root-pass`), `restorer` (`restorer-pass`) |
| `dst-mariadb` | New VPS on MariaDB 11.4 | `127.0.0.1:13309` | `root` (`root-pass`), `restorer` (`restorer-pass`) |
| `vps` | The VPS: Ubuntu 24.04, SSH (keys only), MyDumper 1.0.19, 512 MB staging disk at `/staging` | `ssh -i tests/lab/.secrets/id_ed25519 -p 2222 deploy@127.0.0.1` | `deploy` |
| `toxiproxy` | A flaky network in front of `src-cpanel` | Control API `127.0.0.1:8474` | – |

Schemas: `acct_shop` on the cPanel source, `shop` on the MySQL 8.0 source. Migrations create `acct_shop` on the destination.

### Opening the databases in a GUI

TablePlus, DBeaver, Sequel Ace, or your IDE's database tool:

- **Destinations and the MySQL source:** host `127.0.0.1`, port `13307`, `13308` or `13309`, user `root`, password `root-pass`.
- **The cPanel source as the account user** works only the realistic way, through SSH. In the client's SSH settings use host `127.0.0.1`, port `2222`, user `deploy`, key `tests/lab/.secrets/id_ed25519`. Then use MySQL host `src-cpanel`, port `3306`, user `acct_user`, password `cpanel-pass`.
- **The cPanel source as the hosting admin:** `127.0.0.1:13306`, `root` / `root-pass`.

Tables worth looking at side by side after a migration: `mojibake`, `json_docs`, `dates_edge`, `numbers_edge`, `attachments`.

### Using TugDB against the lab

```bash
export TUGDB_CPANEL_PASSWORD=cpanel-pass TUGDB_VPS_MARIADB_PASSWORD=restorer-pass TUGDB_VPS_MYSQL_PASSWORD=restorer-pass
K=$PWD/tests/lab/.secrets/id_ed25519
L=tests/lab/scripts/lab.sh

$L tug connection add cpanel      --host src-cpanel  --database acct_shop --user acct_user --ssh-host 127.0.0.1 --ssh-port 2222 --ssh-user deploy --ssh-key $K
$L tug connection add vps-mariadb --host dst-mariadb --database acct_shop --user restorer  --ssh-host 127.0.0.1 --ssh-port 2222 --ssh-user deploy --ssh-key $K
$L tug connection add vps-mysql   --host dst-mysql   --database acct_shop --user restorer  --ssh-host 127.0.0.1 --ssh-port 2222 --ssh-user deploy --ssh-key $K

$L tug inspect cpanel --tables
$L tug plan cpanel vps-mariadb
$L tug plan cpanel vps-mysql
```

The lab's TugDB state lives in `tests/lab/.secrets/tug-home`, separate from your own.

## The test data

`tests/lab/cmd/seed` creates the same data every time for a given `--scale` (seeded random numbers), so runs are comparable.

| Table | What makes it awkward |
|---|---|
| `customers` | Emoji (including joined family emoji), Arabic, Chinese, combining characters, quotes, backslashes, newlines, tabs, padded strings; microsecond timestamps; NULLs |
| `orders` | `DECIMAL(65,30)`, `DOUBLE`, `FLOAT`, `ENUM`, `SET`, a stored generated column, a foreign key, a trigger |
| `attachments` | Random binary covering every byte value, NULLs, and 6 MB blobs (bigger than a 4 MB `max_allowed_packet`) |
| `legacy_latin1` | A latin1 table with accented text |
| `mojibake` | Text that was already double-encoded on the source and must arrive unchanged |
| `audit_log` | MyISAM, no key |
| `sessions_nokey` | InnoDB with no key and duplicate rows |
| `json_docs` | Nested JSON with unsorted keys, unicode, a 2⁵³+1 integer, NULLs |
| `dates_edge` | Zero dates, `'2019-00-15'`, invalid dates (`'2024-02-30'`, stored under `ALLOW_INVALID_DATES`), the extremes of every temporal type, DST transitions, negative `TIME` |
| `numbers_edge` | `BIT(8)`, `BIGINT UNSIGNED` max, `TINYINT` min, `-0.0`, the smallest and largest `DOUBLE` |

Objects: a view, a trigger, a procedure and a function, all with `DEFINER = acct_olddev@localhost`.

## The oracle

`tests/lab/cmd/oracle` decides whether two schemas hold the same data. It deliberately **shares no code with TugDB**, so a bug in TugDB's own verification can't hide a bug in TugDB's migration.

How it works:
1. It reads every row of every table on both sides, with the same session settings (UTC time zone).
2. It hashes each row from a canonical encoding of its values: NULL is distinct from an empty string; JSON is compared by meaning (key order and number formatting ignored); floats are compared by value, as the server sends them over the text protocol: a FLOAT to 6 significant digits, the precision a logical copy keeps (F30), and a DOUBLE exactly.
3. It sorts the row hashes, so row order and collations don't matter and duplicate rows still count, then compares one digest per table.
4. It compares the lists of views, triggers, procedures, functions and foreign keys.

It exits 0 for `ORACLE: IDENTICAL` and 1 for `ORACLE: DIFFERENT`.

It was validated before being trusted:
1. A schema against itself: identical.
2. The same seed on MariaDB 10.6 and MySQL 8.0: identical (no false alarms across engines).
3. One changed character, one changed byte in a table with no key, and one changed JSON value: all three detected.

**What it doesn't check:** whether objects *work*. Step 7 of the demo shows a copy with every object in place whose trigger fails because its owner is missing; the oracle doesn't compare owners. TugDB's own verification covers that case: it fails when an owner is missing ([failure F6](../decisions/0001-beat-the-script.md)).

## Experiments

```bash
# The script against each destination
make lab-baseline DST=dst-mariadb EXTRA="--sync-thread-lock-mode=NO_LOCK -G -R -E"
make lab-baseline DST=dst-mysql   EXTRA="--sync-thread-lock-mode=NO_LOCK -G -R -E"

# MyDumper's defaults (fail on cPanel: no RELOAD privilege)
make lab-baseline

# A bigger dataset (≈ 100 MB)
make lab-seed SCALE=50

# A slow or broken network: route the script through the proxy
tests/lab/scripts/lab.sh chaos slow       # 512 KB/s
make lab-baseline VIA=toxiproxy EXTRA="--sync-thread-lock-mode=NO_LOCK -G -R -E"
tests/lab/scripts/lab.sh chaos cut        # drop connections (run this from a second terminal mid-migration)
tests/lab/scripts/lab.sh chaos restore
tests/lab/scripts/lab.sh chaos fast

# Fill the 512 MB staging disk (failure F9). Not yet tried: the dump is
# compressed, so this needs a large SCALE; start around 600 (≈ 1 GB raw).
make lab-seed SCALE=600 && make lab-baseline EXTRA="--sync-thread-lock-mode=NO_LOCK -G -R -E"
```

Write down what you find in a spike document under `docs/spikes/`, and add new failure types to the [failure catalogue](../decisions/0001-beat-the-script.md).

## Files

| Path | Purpose |
|---|---|
| `tests/lab/compose.yml` | The containers and network |
| `tests/lab/vps/` | The VPS image (Dockerfile and SSH entrypoint) |
| `tests/lab/initdb/` | Users and databases each server starts with |
| `tests/lab/toxiproxy.json` | The fault-injection proxy |
| `tests/lab/cmd/seed/` | Test data generator |
| `tests/lab/cmd/oracle/` | Independent comparison |
| `tests/lab/scripts/lab.sh` | Lab commands: each function in it is a command (`lab.sh <command>`), listed above |
| `tests/lab/scripts/demo.sh` | The narrated demo |
| `tests/lab/.secrets/` | SSH key, known_hosts and the lab's TugDB state (git-ignored, recreated by `make lab-up`) |

## Adding a scenario

1. Add the awkward data or object to `tests/lab/cmd/seed/main.go` (keep it deterministic), or the server setting to `compose.yml` / `initdb/`.
2. Run the baseline and the oracle to see what happens.
3. If it's a new way for migrations to fail: add a row to the failure catalogue, add a check to `tug plan` (with a unit test in `internal/planner`), and record the evidence in a spike document.

## Resource use

About 3 GB of RAM while running, and 2–3 GB of disk for images. `make lab-down` frees the memory and data; `colima stop` stops Docker entirely.
