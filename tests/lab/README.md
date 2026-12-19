# TugDB test lab

A cPanel → VPS migration world on your laptop, in Docker. Every password here is fake and only exists inside the lab.

## Quick start

```bash
colima start                 # if Docker isn't running (after a reboot)
make lab-up                  # first run: builds the VPS image, pulls ~2 GB
make lab-seed                # fill both sources with hostile test data
make lab-demo                # narrated walkthrough (PAUSE=1 make lab-demo to step through)
make lab-down                # stop everything and delete lab data
```

## What's inside

```
laptop ──ssh :2222──▶ vps (runner) ──▶ src-cpanel   (accepts acct_user only from the VPS / proxy)
                         │         └─▶ toxiproxy ──▶ src-cpanel   (network faults on demand)
                         ├─▶ src-mysql
                         └─▶ dst-mysql, dst-mariadb
```

| Container | Plays | From your laptop | Users (password) |
|---|---|---|---|
| `src-cpanel` | cPanel shared hosting, MariaDB 10.6, binlog off | `127.0.0.1:13306` | `root` (`root-pass`): the host's admin. `acct_user` (`cpanel-pass`): only from the VPS |
| `src-mysql` | Self-managed MySQL 8.0, binlog + GTID | `127.0.0.1:13307` | `root` (`root-pass`), `migrator` (`migrator-pass`) |
| `dst-mysql` | New VPS on MySQL 8.4, `max_allowed_packet` = 4 MB | `127.0.0.1:13308` | `root` (`root-pass`), `restorer` (`restorer-pass`) |
| `dst-mariadb` | New VPS on MariaDB 11.4 | `127.0.0.1:13309` | `root` (`root-pass`), `restorer` (`restorer-pass`) |
| `vps` | The VPS itself: Ubuntu 24.04, SSH, mydumper 1.0.19, 512 MB staging disk | `ssh -p 2222 deploy@127.0.0.1` (key in `.secrets/`) | `deploy` |
| `toxiproxy` | A flaky network in front of `src-cpanel` | API on `127.0.0.1:8474` | – |

The schemas are `acct_shop` (cPanel) and `shop` (MySQL 8.0). After a migration, the destination schema is `acct_shop`.

## See it with your own eyes

**In a GUI** (TablePlus, DBeaver, Sequel Ace, or the database tool in your IDE):
- Destinations and the MySQL source: connect to `127.0.0.1`, port `13307`/`13308`/`13309`, user `root`, password `root-pass`.
- The cPanel source *as the account user* only works the way it does in real life: through SSH. Use the client's SSH tab with host `127.0.0.1`, port `2222`, user `deploy`, key `tests/lab/.secrets/id_ed25519`, then MySQL host `src-cpanel`, port `3306`, user `acct_user`, password `cpanel-pass`.
- As the hosting admin you can also open `127.0.0.1:13306` with `root` / `root-pass`.

Look at `mojibake`, `json_docs`, `dates_edge` and `attachments` on both sides after a migration.

**TugDB against the lab**, with the lab's own SSH trust and an isolated state folder:

```bash
export TUGDB_CPANEL_PASSWORD=cpanel-pass TUGDB_VPS_MARIADB_PASSWORD=restorer-pass
tests/lab/scripts/lab.sh tug connection list
tests/lab/scripts/lab.sh tug inspect cpanel --tables
tests/lab/scripts/lab.sh tug plan cpanel vps-mariadb
```

(`make lab-demo` registers the `cpanel` and `vps-mariadb` connections.)

## Experiments

```bash
make lab-baseline DST=dst-mariadb EXTRA="--sync-thread-lock-mode=NO_LOCK -G -R -E"   # the "20-line script"
make lab-oracle PORT=13309                                                            # independent comparison
make lab-seed SCALE=50                                                                # ~500 MB of hostile data
make lab-shell                                                                        # look around on the VPS

# Network faults (route the script through the proxy with VIA=toxiproxy):
tests/lab/scripts/lab.sh chaos slow        # 512 KB/s
tests/lab/scripts/lab.sh chaos cut         # drop the connection
tests/lab/scripts/lab.sh chaos restore
make lab-baseline DST=dst-mariadb VIA=toxiproxy EXTRA="--sync-thread-lock-mode=NO_LOCK -G -R -E"
```

## The oracle

`tests/lab/cmd/oracle` decides whether two schemas hold the same data, independently of TugDB (ADR 0004). It hashes every row on both sides, sorts the hashes (so order and collations don't matter, and duplicate rows still count), and compares the lists of views, triggers, routines and foreign keys. Before it was trusted, it passed three self-checks:

1. A schema against itself: identical.
2. The same seed on MariaDB 10.6 and MySQL 8.0: identical (JSON formatting and float printing are normalized).
3. One changed character, one changed byte in a table with no key, and one changed JSON value: all three detected.

Identical data is still not proof of a working migration: see step 7 of `make lab-demo`.

## Resource use

About 3 GB of RAM while running. `make lab-down` frees it; `colima stop` stops Docker entirely.
