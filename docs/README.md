# TugDB documentation

TugDB (pronounced "tug D-B"; the command is `tug`) moves MySQL and MariaDB databases between servers. It inspects both sides, says up front what will go wrong, copies the data on a server, and verifies every row.

**Status:** every v1 feature is built (planning, migration through a runner on the server, row-by-row verification, resume and throttling, for MySQL and MariaDB) and in release candidates, waiting for tests on real hosting.

## Start here

| If you want to… | Read |
|---|---|
| **Try it yourself on your laptop (start here)** | [Try TugDB yourself](guides/try-it.md) |
| **Move a real site's database, step by step** | [Your first real migration](guides/first-real-migration.md) |
| Install TugDB and look up every option | [Getting started](guides/getting-started.md) |
| See it working, step by step, on your laptop | [The lab demo](guides/lab-demo.md) |
| Look up a command or flag | [CLI reference](reference/cli.md) |
| Understand what runs on the server | [How the runner works](reference/runner.md) |
| Fix a problem | [Troubleshooting](troubleshooting.md) |
| See how it holds up on 63 million rows, with crashes and network cuts | [The 10 GB test report](reports/10gb-lab-test.md) |

## Building TugDB

| If you want to… | Read |
|---|---|
| Make a change and open a pull request | [Contributing](../CONTRIBUTING.md) |
| Run and extend the test lab | [Test lab guide](guides/test-lab.md) |
| Build and publish a release | [Releasing](guides/releasing.md) |
| See what has been built so far, step by step | [Changelog](../CHANGELOG.md) |
| Understand why things are the way they are | [Decision records](#decisions) |
| Read the original product spec | [Product spec](tugdb.md) |

## Decisions

Decision records override the original spec where they differ. Where the program ended up different from a decision, the record has an "As built" note.

| ADR | Decision |
|---|---|
| [0001](decisions/0001-beat-the-script.md) | TugDB must beat a 20-line script. The **failure catalogue** (F1–F31) defines its value. |
| [0002](decisions/0002-v1-scope.md) | v1 is Phases 0–3. Live migration, physical backups, the dashboard and PostgreSQL wait until users ask. |
| [0003](decisions/0003-execution-placement.md) | Migrations run in a detached **runner** on a server (the destination by default), never through the laptop unless asked. |
| [0004](decisions/0004-testing-strategy.md) | Correctness is judged by an **independent oracle**, on hostile data, in a local lab. |

## Research results

| Spike | Result |
|---|---|
| [SP-08](spikes/SP-08-cpanel-restrictions.md) | What works on cPanel-style shared hosting and with MyDumper/MyLoader: 35 findings; every problem found is now handled by `plan` or the runner. |

## Roadmap at a glance

| Phase | What | State |
|---|---|---|
| 0 | Research spikes (SP-01 … SP-10) | SP-08 first pass done |
| 1 | CLI foundation: connections, inspect, plan | ✅ Done |
| 2 | Logical migration through the runner | ✅ Done |
| 3 | Resume, checksum verification, throttling | ✅ Done |
| 4+ | Performance, live migration, dashboard, PostgreSQL | Only if users ask (ADR 0002) |
