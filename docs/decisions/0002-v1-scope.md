# ADR 0002: v1 scope is Phases 0–3; the rest waits until people ask

- **Status:** Accepted
- **Date:** 2026-12-19
- **Amends:** spec §9 (scope) and §26 (phases)

> **As built (2026-12-24):** there is no native fallback: MyDumper/MyLoader 1.0+ is required on the server. A failed step isn't retried on its own; `tug resume` continues it.

## Context

The spec plans seven phases: research, CLI, logical engine, reliability, performance, CDC/live migration, dashboard and PostgreSQL. Each later phase is a product in itself. Live migration through binary logs needs correct transaction ordering, DDL handling and lag control, and its failure modes are worse than those of an offline copy. Physical backups only work where both servers are fully controlled. PostgreSQL doubles the adapter, verification and test surface.

A solo developer or small team that tries to build all of it ships none of it.

## Decision

**v1 = Phases 0–3**: research spikes, CLI foundation, logical migration engine, reliability and verification, for MySQL and MariaDB, with an offline cutover (spec §24, Approach A).

| Capability | v1 | Later, if people ask | Promotion signal |
|---|---|---|---|
| Connections, inspect, plan | ✅ | | |
| Logical migration (MyDumper; native fallback) | ✅ | | |
| Runner on a server, not the laptop (ADR 0003) | ✅ | | |
| Resume, retries | ✅ | | |
| Verification: structure, counts, checksums | ✅ | | |
| Reports (terminal + JSON) | ✅ | | |
| Basic throttling / worker caps | ✅ | | |
| Performance tuning (Phase 4) | Only what benchmarks show is needed | Remainder | Users hit real speed limits |
| Live migration / CDC (Phase 5) | ❌ | ⏸ | Repeated requests for "less than X minutes downtime" on large DBs |
| Physical backups (XtraBackup, MariaDB Backup) | ❌ | ⏸ | Users with 200 GB+ DBs on servers they fully control |
| Web dashboard (Phase 6) | ❌ | ⏸ | Teams asking for shared history; paying customers |
| PostgreSQL (Phase 7) | ❌ | ⏸ | Sustained demand after v1 adoption |
| Cross-engine migration | ❌ | ⏸ | Treat as a separate product |

Phase 4 is folded in where it's cheap: sensible defaults for workers and chunk sizes, and measurement. A dedicated optimisation phase only happens if benchmarks or users show a real problem.

## What stays in the design, even though it isn't built

To avoid painting ourselves into a corner, v1 keeps these seams without implementing them:

- `plan` already reports binlog/GTID readiness (cheap, and it tells us how many users could use CDC).
- The engine adapter interface allows a physical-backup engine later.
- The state schema records strategy and stages generically.
- The `--json` output is stable, so a future dashboard can consume it.

## Consequences

- The README and spec point to this ADR as the scope authority.
- Requests for deferred features are logged (GitHub issues labelled `deferred:<area>`) to measure the promotion signals.
- v1 is done when the spec §43 MVP checklist passes **and** every row of the ADR 0001 failure catalogue has a test.
