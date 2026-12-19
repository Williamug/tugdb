# ADR 0001: TugDB must beat the 20-line script

- **Status:** Accepted
- **Date:** 2026-12-19

## Context

An experienced developer can already migrate a MySQL database with a short script:

```bash
mydumper -h old -u u -p "$PW" -B shop --stream | zstd | ssh vps 'zstd -d | myloader --stream -d /tmp/x'
```

That script is fast and it's free. If TugDB only wraps it, nobody needs TugDB. The script's weakness is everything around the copy: it has no idea whether the migration *will* work, it dies with the SSH session, it can't resume, and when it exits 0 it can't prove the data arrived intact.

So TugDB's value is **preventing failed or silently wrong migrations**. Every feature has to answer: *which failure does this catch that the script doesn't?*

## Decision

1. The value is the failure catalogue below. A failure mode counts as **handled** only when TugDB detects it (before the migration, or during it with a clear message) **and** an automated test proves that.
2. Engineering effort goes to the catalogue first. The dashboard, scheduling and team features wait until v1 has shipped (see ADR 0002).
3. Speed has to be on par with the script, not ahead of it. Nobody switches tools to save 10%. They switch to stop losing a Saturday.

## Failure catalogue

| # | Failure in the wild | What the script does | What TugDB does | Where | Status |
|---|---|---|---|---|---|
| F1 | Destination lacks a collation (MySQL 8 `utf8mb4_0900_ai_ci` → older MariaDB) | Fails mid-import, partial DB | Blocker in `plan` | planner | ✅ Phase 1 |
| F2 | Destination user lacks CREATE VIEW / TRIGGER / CREATE ROUTINE / EVENT / REFERENCES | Fails late, after the data is loaded | Blocker in `plan` | planner | ✅ Phase 1 |
| F3 | Destination already has data | Silently mixes or overwrites | Warning, then explicit confirmation | planner + migrate | ✅ plan / ⏳ migrate |
| F4 | MyISAM tables written during the dump | Inconsistent copy, no warning | Warning, with an explanation | planner | ✅ Phase 1 |
| F5 | Tables without a primary key | Fine, but can't resume | Warning; table copied whole | planner | ✅ Phase 1 |
| F6 | Views, triggers or routines with a `DEFINER` user that doesn't exist on the destination | Objects fail to create, or fail at runtime | Blocker or warning, with a fix (rewrite DEFINER or create the user) | planner | ⏳ add |
| F7 | `max_allowed_packet` on the destination smaller than the largest row or statement | Import fails on big BLOB/TEXT rows | Warning with the required value | planner | ⏳ add |
| F8 | Different `sql_mode` (strict) rejects zero dates or truncated values | Import errors, or rows quietly altered | Warning listing the risky modes | planner | ✅ partial |
| F9 | Not enough disk on the destination | Fails at 80% after hours | Pre-check on the runner (ADR 0003) | runner | ⏳ Phase 2 |
| F10 | Source not reachable *from the destination* (cPanel Remote MySQL allowlist) | Fails right away, cause unclear | `plan` tests connectivity from the runner | runner | ⏳ Phase 2 |
| F11 | SSH session drops (laptop sleeps, Wi-Fi changes) | Whole migration dies | Runner carries on without the laptop; `tug status` reattaches | runner | ⏳ Phase 2 |
| F12 | Process killed or network interrupted mid-load | Start over from zero | Resume: finished tables are kept | state + runner | ⏳ Phase 3 |
| F13 | Import "succeeds" but rows are missing or different | Exit 0, nobody knows | Row counts plus chunk checksums; a migration is never "successful" without them | verify | ⏳ Phase 3 |
| F14 | Character-set damage (latin1 data declared as utf8, double encoding) | Garbled text found weeks later | Checksum mismatch flags it | verify | ⏳ Phase 3 |
| F15 | Time zone differences shift TIMESTAMP values | Silent | Note in `plan`, checked by verification | planner + verify | ✅ note / ⏳ verify |
| F16 | Overloading a production source | Site slows down | Worker caps and throttling | runner | ⏳ Phase 3 |

New failure modes found in testing or in user reports are added here first, then built.

## Consequences

- "Done" for v1 means every row in this table has a test (see `tests/failures/`, to be created in Phase 3).
- Marketing writes itself: "TugDB catches these 16 ways a migration goes wrong."
- Features that catch no failure on this list are out of scope until v1 ships.
