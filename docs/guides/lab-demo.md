# The lab demo: a cPanel → VPS migration, step by step

This guide walks through `make lab-demo`: a realistic migration story played out on your laptop. It shows what goes wrong when a database is moved the usual way, what `tug plan` predicts beforehand, and what an independent checker finds afterwards.

It takes about 10 minutes the first time (mostly downloads), then about a minute per run.

## Before you start

You need Docker. On macOS, the free option is Colima:

```bash
brew install colima docker docker-compose
mkdir -p ~/.docker && echo '{ "cliPluginsExtraDirs": ["/opt/homebrew/lib/docker/cli-plugins"] }' > ~/.docker/config.json
colima start --cpu 4 --memory 6 --disk 60
```

(Only create `~/.docker/config.json` this way if you don't have one yet; otherwise add the `cliPluginsExtraDirs` entry to it.)

After a reboot, run `colima start` again.

## Run it

```bash
make lab-up          # start the lab (first run builds the VPS image, ~2 GB download)
make lab-seed        # fill the sources with test data
PAUSE=1 make lab-demo
```

`PAUSE=1` waits for Enter between steps. Leave it out to run straight through. The demo resets the lab at the start, so you can run it as often as you like.

## The story

You run a shop app on **cPanel shared hosting** (MariaDB 10.6) and are moving it to a **VPS** (MariaDB 11.4). The cPanel account has two database users. Years ago one of them, `acct_olddev`, created a view, a trigger, a stored procedure and a function. You migrate as the other one, `acct_user`.

The data is deliberately awkward: emoji and right-to-left names, a latin1 table, text that was already double-encoded, zero dates, huge decimals, binary blobs (some 6 MB), JSON, a MyISAM table and tables without keys.

## Step by step

### 1. Connect straight from your laptop: refused

```
Error: … Access denied for user 'acct_user'@'172.30.0.1'
```

cPanel's "Remote MySQL" only accepts connections from IP addresses the account owner has listed. The VPS is listed, the laptop isn't. That's normal on real shared hosting, and it's why TugDB runs migrations from the server, not from your laptop ([ADR 0003](../decisions/0003-execution-placement.md)).

### 2. Register both ends through the VPS: works

```
Connection "cpanel" saved (ssh-tunnel).
Connection "vps-mariadb" saved (ssh-tunnel).
```

TugDB opens an SSH tunnel to the VPS and connects from there, so cPanel sees the VPS's address. The VPS host key is checked against a known_hosts file, and an unknown key would be refused.

### 3. Inspect the source

A metadata-only overview: MariaDB 10.6, ~20 MB in 10 tables, one MyISAM table, two tables without keys, binlog off, and the privileges `acct_user` actually has (no RELOAD, typical for shared hosting).

### 4. `tug plan`: refuses, and says why

```
Blockers:
  - The source user cannot read the definition of: function fn_order_total, procedure sp_customer_count.
Warnings:
  - … owned by account(s) that do not exist on the destination: acct_olddev@localhost …
```

- **The blocker:** `acct_user` can't read routines that `acct_olddev` owns. The server returns nothing for their code, so any dump would lose them.
- **The owner warning:** even when objects do get copied, they still belong to `acct_olddev`, who doesn't exist on the VPS. They'll fail when used.

This took a few seconds and copied no data.

### 5. The usual way: the 20-line script

A developer who skips the checks runs MyDumper and MyLoader on the VPS. Note what it took to even get started: three non-default options. The defaults fail on cPanel (no RELOAD privilege), and triggers and routines are skipped unless you ask for them.

```
myloader exit code: 133
… Trace/breakpoint trap (core dumped) …
```

MyDumper wrote the literal text `(null);` where the function's code should have been, and MyLoader crashed on it. Then the independent **oracle** compares both databases:

```
orders             5000    5000    identical
…
v_customer_totals  -       yes     MISSING on A
views         DIFFER
procedures    DIFFER: A=[sp_customer_count] B=[]
functions     DIFFER: A=[fn_order_total] B=[]
ORACLE: DIFFERENT
```

Every row arrived, so row counts look perfect. But the view was left behind as a plain table, and the procedure and function are missing.

### 6. Apply the fix `plan` suggested, and plan again

The hosting provider grants `acct_user` permission to read routine definitions (one of the options in plan's hint). `tug plan` now passes. The owner warning is still there.

### 7. The script again: complete, and still broken

```
myloader exit code: 0
dates_edge         7       7       DATA DIFFERS
functions     identical (1)
sql_mode      DIFFER: trigger orders_bi A="" B="ERROR_FOR_DIVISION_BY_ZERO,…"
ORACLE: DIFFERENT
$ INSERT INTO orders (…) VALUES (…)
ERROR 1449 (HY000): The user specified as a definer ('acct_olddev'@'localhost') does not exist
```

MyLoader reports success, every row count matches and every object is there. A script user would call it done. Three things are wrong:

- **The app can't take new orders:** the trigger on `orders` belongs to an account that doesn't exist on the VPS. `tug plan` warned about exactly this in step 4.
- **Dates changed silently:** `2024-02-30`, which the source had stored, became `0000-00-00` (F26).
- **The trigger and routines run under other SQL rules** than on cPanel (F27).

`tug migrate` prevents the last two on its own, and asks you to decide about the first.

## What it shows

1. The usual approach needs insider knowledge just to run on shared hosting, and still fails in ways that are easy to miss.
2. `tug plan` predicted the missing routines and the broken trigger before any data moved. `tug migrate` handles the dates and `sql_mode`.
3. **Matching rows aren't the same as a working migration.** So `tug migrate` makes you choose who owns such objects, and its verification checks that every owner exists on the destination and that each object kept its `sql_mode`, not just that rows match.

## Explore on your own

- **Look at the data in a GUI.** Connection details for every server are in the [test lab guide](test-lab.md#servers-and-credentials).
- **Try the MySQL destination:** `make lab-baseline DST=dst-mysql EXTRA="--sync-thread-lock-mode=NO_LOCK -G -R -E"`. The script fails differently: MariaDB's `sql_mode` crashes MyLoader on MySQL 8. TugDB handles that one; see step 9 of [Try TugDB yourself](try-it.md).
- **Break the network** while the script runs: see [Experiments](test-lab.md#experiments).

## Reset and clean up

| Command | Effect |
|---|---|
| `make lab-demo` | Resets the demo's starting point automatically |
| `make lab-seed` | Recreates the source data |
| `make lab-down` | Stops the lab and deletes all its data |
| `colima stop` | Stops Docker (frees its memory) |

Problems? See [Troubleshooting](../troubleshooting.md).
