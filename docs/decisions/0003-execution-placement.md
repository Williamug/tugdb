# ADR 0003: Where the migration runs: a "runner" on a server, the destination by default

- **Status:** Accepted (2026-12-19). Spikes SP-08, SP-03 and SP-05 validate the details before Phase 2 code starts; if a spike contradicts this ADR, a new ADR supersedes it.
- **Date:** 2026-12-19
- **Resolves:** the open question in spec §12 (agent "optional") and §26 Phase 2 ("direct transfer")

> **As built (2026-12-24):** the decision stands: a detached runner on the destination's server, else the source's. [How the runner works](../reference/runner.md) describes it. Not built:
> - `--runner` (a relay host, or `local`). Without SSH on either side, TugDB refuses.
> - `--stream`. The dump is always staged on disk.
> - The fallback to `mysqldump`, and install commands per distribution. Preflight points to MyDumper's releases.
> - Planning from the runner. `plan` reads each database through its connection's SSH tunnel, and preflight checks again from the server.
>
> Different: the runner starts with `setsid nohup`, keeps its state in `state.json` rather than SQLite, deletes the passwords as soon as it has read them rather than at the end, and resumes by table.

## Context

The spec promises that data does not pass through the developer's computer (§5, §26 Phase 0 exit criteria). That means MyDumper/MyLoader must run **on a server**, not on the laptop where `tug` is typed. The spec doesn't say which server, how the process gets there, or what happens when the laptop disconnects.

The usual environments:

| Source | Destination | Shell access |
|---|---|---|
| cPanel shared hosting | VPS | Destination only (cPanel shells are jailed or missing) |
| VPS | VPS | Both |
| Managed DB (RDS, DigitalOcean, PlanetScale-like) | VPS | Destination only |
| VPS | Managed DB | Source only |
| Managed DB | Managed DB | Neither |

**The destination is almost always the server the user controls best**: it's the new server they're moving to.

## Options considered

| Option | Data path | Pros | Cons |
|---|---|---|---|
| A. Run on the laptop | source → laptop → destination | Zero setup | Breaks the core promise; laptop bandwidth and sleep kill it; doesn't fix F11 |
| B. Bash-style pipe over SSH from the laptop | source → runner, laptop holds the SSH session | Simple | Dies when the SSH session drops (F11); no resume |
| **C. Runner process on a server, started over SSH, detached from the laptop** | source → **runner** → destination | Keeps the promise; survives disconnects; same binary; no daemon to install | Needs SSH on some server; needs MyDumper on the runner |
| D. Always-on agent (daemon) on servers | same as C | Good for a hosted platform later | Install, upgrade and security burden; overkill for v1 |

## Decision

**Option C: a runner.**

1. **One binary, two roles.** `tug` on the laptop is the *controller*. The same static binary, invoked as `tug runner …`, is the *runner*. The controller copies itself to the runner host over SSH/SFTP (into `~/.tugdb/bin/`, checksum-verified, matching version), so there's no separate agent to install.
2. **Runner placement, chosen by `plan` and explained:**
   1. The **destination** host, if it has SSH (default; covers cPanel→VPS, managed→VPS, VPS→VPS).
   2. Otherwise the **source** host, if it has SSH (covers VPS→managed).
   3. Otherwise a **user-named relay host** (`--runner deploy@relay.example.com`): any Linux box with SSH that can reach both databases, ideally close to them (covers managed→managed).
   4. Otherwise the **laptop**, only with an explicit `--runner local` and a warning that data will flow through this machine.
3. **Detached execution.** The runner starts under `systemd-run --user` when available, falling back to `nohup`/`setsid`, and keeps its own SQLite state and log in `~/.tugdb/runs/<migration-id>/` on the runner host. The laptop can close; `tug status <id>` and `tug logs <id> -f` reattach over SSH and read the runner's state. (Fixes F11.)
4. **Data path when the runner is on the destination (the default):**
   - Extraction: MyDumper on the runner connects *remotely* to the source database (TLS, or through an SSH tunnel to the source when the source has SSH).
   - Staging: chunk files are written zstd-compressed to the runner's disk, after a free-space pre-check (F9).
   - Restore: MyLoader on the runner loads into the destination over localhost or socket.
   - The only copy is compressed and on the destination server. That's one intermediate copy, not three (source dump, laptop download, destination upload).
5. **Staged by default, streaming opt-in.** Staging to disk is what makes resume and per-chunk checksums possible (F12, F13). `--stream` (MyDumper `--stream` piped into MyLoader `--stream`) is offered when disk space is short, with a clear warning that resume falls back to the table level or a restart.
6. **Inspection runs from the runner too.** In Phase 2, `plan` connects to the source *from the runner host*, because the laptop being able to reach the source proves nothing (cPanel Remote MySQL allowlists by IP). (Fixes F10.) Phase 1 `plan` stays laptop-side and says so.
7. **MyDumper on the runner.** The runner detects `mydumper`/`myloader`. If they're missing, `tug` prints the exact install command for the runner's OS (apt/yum repos or the official release packages). In v1 TugDB never installs software on a server itself (see the resolved questions). TugDB does not bundle MyDumper (GPLv3, and separate distribution keeps licensing simple). If MyDumper can't be installed, fall back to `mysqldump`/`mariadb-dump`, with a warning.

## Resume granularity (depends on SP-05)

- **v1 baseline: table level.** Tables recorded as fully loaded and verified are skipped on resume. A table interrupted mid-load is truncated and reloaded from its staged files. This is always correct and never duplicates rows (spec §18 idempotency).
- **Target: chunk level.** If SP-05 shows MyDumper's chunk files have recoverable, deterministic row ranges (from `--rows` chunking and its metadata), a failed chunk's range is deleted on the destination and only that chunk is reloaded. Otherwise TugDB generates its own primary-key ranges and calls MyDumper per range (`--where`). Decided after the spike, not now.
- Staged files are never deleted until verification passes, so even a resume after a runner reboot doesn't re-extract from the source.

## Security

- SSH host keys are verified against `known_hosts` (already enforced in Phase 1).
- Database passwords reach the runner through a `0600` defaults file in the run folder, deleted at the end. They are never passed as process arguments (spec §23).
- The run folder is `0700`. Staged data is deleted after successful verification, subject to `--keep-staging`.
- The runner binary's checksum is verified after upload.

## Consequences

- Phase 2 must build: SSH exec/SFTP in the controller, a `tug runner` subcommand, runner state, and reattach. That's more than "integrate MyDumper", but it's the feature the script can't match.
- Requirement for v1 users: SSH to at least one machine that can reach both databases, or an explicit `--runner local`.
- Spike changes: **SP-08 (cPanel restrictions) runs first**, then SP-03 (stream versus staged throughput), then SP-05 (chunk-level resume feasibility).
- A future always-on agent (option D) for a hosted dashboard can reuse the `tug runner` code.

## Resolved questions

1. **Is "SSH access to at least one machine that can reach both databases" an acceptable v1 requirement?**
   **Yes.** The main v1 audience is moving *to* a VPS or dedicated server, which always comes with SSH. Managed→managed users can rent a small relay VM for the hour, which `plan` explains. The only alternative, routing data through the laptop, contradicts the product promise, so it stays an explicit, warned opt-in (`--runner local`).

2. **Should TugDB install MyDumper on servers itself (`--install-tools`)?**
   **Not in v1. It prints the exact command instead.** Installing packages needs root or sudo, changes a production server, differs across distributions, and is the kind of side effect a migration tool should never cause silently. Printing a copy-paste command for the detected OS gives the same convenience with none of the risk. Auto-install can be reconsidered once there is real data on which distributions users run.
