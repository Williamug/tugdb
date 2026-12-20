# How the runner works

`tug migrate` doesn't move data through your computer. It starts a runner on a server and follows it from your computer. This follows [ADR 0003](../decisions/0003-execution-placement.md).

## Placement

1. The destination's SSH host, if it has one. This is the default because the data never leaves the destination's network twice.
2. Otherwise the source's SSH host.
3. Otherwise TugDB refuses.

Databases are addressed as the server sees them: the `--host` of an SSH-tunnelled connection is already resolved on its SSH server. When both connections use SSH, they must use the same server for now.

## Deployment

- `uname -s -m` picks the binary: `tug-linux-amd64` or `tug-linux-arm64`, found next to your `tug`.
- It's uploaded to `~/.tugdb/bin/tug-<sha256 prefix>` and checked with `sha256sum`. An identical binary is reused; a different build gets a new name.
- `~/.tugdb` and everything below it is mode `0700`.

## Run folder

Each migration gets `~/.tugdb/runs/<id>/` (mode `0700`):

| File | Contents | Lifetime |
|---|---|---|
| `job.json` | What to do: endpoints (no passwords), lock mode, definer mode, overwrite, workers, source table list | Kept |
| `secrets.json` | The two database passwords | Deleted by the runner as soon as it has read them |
| `source.cnf`, `destination.cnf` | MySQL option files for MyDumper/MyLoader, mode `0600` | Deleted when the run ends, even on failure |
| `state.json` | Status, stages, warnings, verification result; written atomically | Kept |
| `runner.log` | The runner's log (never contains passwords) | Kept |
| `extract.log`, `restore.log` | MyDumper's and MyLoader's own output | Kept |
| `tmp/` | Temporary files of MyDumper/MyLoader (instead of the server's `/tmp`) | Deleted after a verified migration; kept after a failure |
| `dump/` | The staged, compressed dump | Deleted after a verified migration unless `--keep-staging`; kept after a failure |

Passwords never appear on a command line (`ps` shows every user's arguments) and never in a log.

The runner is started with `setsid nohup … &`, so it survives the SSH session closing. `tug status` reads `state.json`, and if it says "running" but the process is gone, reports it as failed.

## Stages and success rules

| Stage | What | Fails when |
|---|---|---|
| preflight | MyDumper/MyLoader present and ≥ 1.0; both databases reachable **from the server**; free disk | Tools missing or too old; a database unreachable; free space under 25% of the source size (warns under 100%) |
| extract | MyDumper: data chunked by file size, zstd, triggers + routines + events. Into MySQL 8, its session `sql_mode` leaves out values MySQL 8 removed, so the dump never carries them (F18). | A `CRITICAL` line; exit code other than 0/1; no metadata file; a table's schema file missing; triggers/routines expected but absent; **row counts in the dump metadata differ from exact counts on the source**; the dump's largest statement (`max-statement-size`) is bigger than the destination's `max_allowed_packet`, in which case nothing has been written to the destination yet |
| restore | MyLoader into the destination database, `--drop-table` with `--overwrite`, `--skip-definer` with `--definers reown` | A `CRITICAL` line or any non-zero exit. Known causes (too-large rows, rejected `sql_mode`, missing owners) are explained in plain words. |
| verify | Quick verification: lists of tables, views, triggers, procedures, functions, events, foreign keys; exact `COUNT(*)` per table; every DEFINER exists on the destination | Any difference |
| cleanup | Delete `dump/` | — |

Exit codes alone are never trusted (F20). In the lab, a MyDumper stopped mid-run exited cleanly and wrote a metadata file, with 8% of the rows. The row-count comparison is what caught it.

Quick verification doesn't compare content. Checksums come in Phase 3.
