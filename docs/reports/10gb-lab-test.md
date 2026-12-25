# We moved a 10 GB database and broke it on purpose

**TugDB test report, 24 December 2026.** Lab test of the version that will become v1.0.0-rc.3.

TugDB is an open-source command-line tool that moves MySQL and MariaDB databases between servers. Its promise is that it only says "completed" when the copy has been proven identical, and that a migration that breaks halfway can be continued.

We tested that promise on 63 million rows. While the data was moving, we killed the program, cut the network, and made the network go silent. This report covers what we did, how long it took, what failed, and what we changed.

## The result

| | |
|---|---|
| Data | About 10.3 GB, 63,050,023 rows, 10 tables |
| Route | MariaDB 10.6 (set up like cPanel shared hosting) → MariaDB 11.4 |
| Time without interruptions | **11 min 24 s**, including a checksum of every row on both sides |
| Interrupted migrations | 2, over 15 attempts; both ended as `completed`. A third was used only for the firewall test and then deleted. |
| Rows lost, added or changed | **0**, confirmed by a separate checking program ([one footnote on `FLOAT`](#limits)) |
| Bugs found in TugDB | 2, both fixed and tested again |

**What this doesn't prove:** everything ran in containers on one laptop, with generated data. TugDB hasn't yet been tested on real hosting. [Limits](#limits) says what that means for you.

## The problem

A small script can copy a database, and usually it works. The trouble is what happens when it doesn't:

- The connection drops at 80%, and you start again with the site still offline.
- The import ends without an error, but some rows are missing or different.
- Stored procedures are left behind, because the user you connected with wasn't allowed to see them.

TugDB is built around a [catalogue of 31 such failures](../decisions/0001-beat-the-script.md). For each, it has a check, a fix or a clear explanation. This test is about one group of them: **what happens when a large migration is interrupted.**

## How TugDB works

```mermaid
flowchart LR
  L["Your computer<br/>tug"] -- "SSH: start and follow" --> R["Runner<br/>on the new server"]
  S[("Source<br/>database")] -- "copy" --> R
  R -- "load" --> D[("Destination<br/>database")]
```

You type commands on your computer, and the work happens on the server, so your computer can sleep or disconnect. The *runner* is the part of TugDB that works on the server. It goes through five stages:

| Stage | What happens |
|---|---|
| 1. Preflight | Checks the tools, the disk space, and that the server can reach both databases |
| 2. Extract | Copies the source into compressed files on the server, then checks their row counts against the source |
| 3. Restore | Loads those files into the destination |
| 4. Verify | Compares structure, objects, and a checksum of every row on both sides |
| 5. Cleanup | Deletes the files |

If a stage fails, the migration stops and says why. `tug resume` continues it: finished files are reused, and tables that already match the source are kept.

## The test setup

| Part | What we used |
|---|---|
| Computer | Apple M1 laptop, 8 cores, 16 GB memory, macOS |
| Virtual machine | Colima with Docker: 4 CPUs, 6 GB memory, 60 GB disk, Linux on ARM |
| Source | MariaDB 10.6.28, with a user limited like one on shared hosting |
| Destination | MariaDB 11.4.14 |
| Server for the runner | Ubuntu 24.04, reached over SSH |
| Copy and load | MyDumper and MyLoader 1.0.19, four threads |
| Network failures | Toxiproxy 2.12, Docker networking, and Linux firewall rules |
| TugDB | Written in Go; it runs and checks MyDumper and MyLoader |

Both databases ran with their default 128 MB of cache, far less than a database this size would normally get.

### The data

The data is generated, and it's made to be awkward: emoji and Arabic text, invalid dates such as `0000-00-00`, text stored in the wrong encoding, 6 MB files inside rows, and tables without a primary key.

| Table | Rows | What makes it interesting |
|---|---|---|
| `orders` | 32,500,000 | 30-digit decimals, a calculated column, a foreign key |
| `audit_log` | 13,000,000 | An old table type (MyISAM) that can't be copied from a consistent snapshot |
| `customers` | 6,500,000 | Names in many scripts, a unique index |
| `sessions_nokey` | 6,500,000 | No primary key |
| `json_docs` | 3,250,000 | JSON documents |
| `attachments` | 1,300,003 | Binary files, three of them 6 MB |
| Four small tables | 20 | Edge cases for dates, numbers and encodings |

It also has a view, a trigger, a procedure and a function, all owned by a user that doesn't exist on the destination.

## How we tested

1. **Generate** the database.
2. **Migrate without interruptions,** to measure the time.
3. **Migrate and interrupt** at each stage, resuming after every failure.
4. **Fix** what went wrong, and repeat the same failure.
5. **Check with a second program.** It shares no code with TugDB, reads every row from both databases and compares them. A tool shouldn't be the only judge of its own work.

## How long it took

One migration, start to finish, with nothing else using the databases:

| Stage | Time |
|---|---|
| Preflight | under 1 s |
| Extract (4.1 GiB of compressed files) | 1 min 12 s |
| Restore | 2 min 8 s |
| Verify | 8 min 4 s |
| Cleanup | under 1 s |
| **Total** | **11 min 24 s** |

**Moving the data took 3 min 20 s. Proving that it was right took 8 minutes.** We think that's the right way round. If you only want exact row counts, `--verify quick` skips the checksums.

The separate checking program then needed another 3 min 25 s. It isn't part of a migration.

**Interruptions cost more than the copy.** To decide what to keep, a resume compares each destination table with the source. For this database that took 5 to 9 minutes. It never trusts a table just because it's there.

## What we broke, and what happened

| What we did | What happened |
|---|---|
| Cut the network during the copy | Failed within a second with a clear message. Resumed. |
| Resumed while the network was still down | Refused in preflight, saying the source couldn't be reached |
| Killed the runner during the restore | Reported as failed. TugDB refused to resume until the loading tool, which was still working, had ended. |
| Resumed after a crash **and** a failed resume | ❌ **Bug 1.** After the fix: 7 tables kept, 3 loaded again. |
| Made the network go silent during verification | Noticed after 2 min 20 s. Resumed. |
| Made the network go silent during the copy | ❌ **Bug 2.** After the fix: stopped after about 3 minutes with a clear message. |
| Closed the connections and hid that with a firewall | Stopped after 3 minutes with a clear message |
| Made the destination unreachable during the restore | Stopped after about 3 minutes. Resumed. |
| Took the network away for 60 seconds | Carried on by itself. No resume needed. |
| Held a lock on the largest table for more than 4 minutes | Waited, then carried on by itself |

The last two matter as much as the rest. A tool that gives up on a healthy migration would be no better than one that hangs.

## The two bugs

### Bug 1: a failed resume confused the next one

**What happened.** A migration was interrupted while loading, so the destination was half full. We resumed while the network was still down, and that failed, as it should. The next resume stopped with `Table 'sessions_nokey' already exists`.

**Why.** Each attempt only looked at the one just before it. The failed resume had never reached the loading stage, so the next attempt believed that nothing had been loaded.

**The fix.** TugDB now remembers, across all attempts, that loading had started ([#38](https://github.com/Williamug/tugdb/pull/38)).

### Bug 2: a silent network made the copy hang

**What happened.** We took the source off the network without any signal, as when a cable is pulled or a firewall drops a connection. 16 minutes later the migration still said `running`. Nothing was moving, and it didn't recover in the minute after the network came back.

**Why.** The copying tool relies on the operating system to notice a dead connection. On Linux that takes two hours by default. In a real move, the site would be offline all that time.

**The fix.** The runner now looks for signs of life: files that grow, or a query running on the database. After 3 minutes without any, it stops the tool and explains why ([#39](https://github.com/Williamug/tugdb/pull/39)).

Neither bug lost data: TugDB only reads from the source, and it never called these migrations completed. Both would have cost someone hours on a bad day, and neither showed up in our small tests.

## Other difficulties

- **Our data generator failed at this size.** It gave two rows the same id, which only happens above a certain scale ([#40](https://github.com/Williamug/tugdb/pull/40)).
- **Our first "silent network" wasn't silent.** The tool we used to simulate it kept answering in the background. We had to disconnect the container from the network instead.
- **One of our failures was too easy.** The copying tool noticed the closed connections by itself, so our fix hadn't been tested. We repeated it with a firewall in between.

## What we learned

- **Size finds different bugs.** Our usual test database has 9,723 rows and copies in about a second, too fast to interrupt at every stage.
- **Failures come in pairs.** Each failure worked alone. A crash followed by a network problem didn't.
- **"Still running" is a claim that needs proof.** A tool should be able to say what it's doing, or admit that it's stuck.

## Limits

- **One laptop.** Both databases, the network and the server shared the same machine. Your times will depend on your disks and on the network between your servers, so don't use ours as an estimate.
- **Generated data.** It's awkward on purpose, but it isn't a real application's.
- **One route at this size.** We've tested other MySQL and MariaDB combinations only with small databases.
- **`FLOAT` columns keep 6 digits.** MySQL and MariaDB print a `FLOAT` with 6 significant digits, so every dump-based tool copies it that way. `tug plan` names the affected columns beforehand, and "identical" here means identical at that precision. `DOUBLE` and `DECIMAL` are copied and compared exactly.
- **The size varies a little.** The same rows took up 10.3 GB in the uninterrupted run and 10.5 GB in the interrupted ones, because of how the database stores them.
- **An idle source.** No website was using the database. For the final move, your application must stop writing while TugDB copies: it doesn't do live migration.
- **A resume shows little progress.** While it compares large tables, `tug status` only says `restore …` for several minutes.

**Next step:** the same test between real servers.

## Try it

**With pretend servers,** nothing real is touched. [Try TugDB yourself](../guides/try-it.md) takes about 15 minutes on a Mac with Docker and Go. To repeat this test at full size, leave about 30 GB free and replace the pretend shop's data with:

```bash
go run ./tests/lab/cmd/seed --dsn 'root:root-pass@tcp(127.0.0.1:13306)/' \
    --schema acct_shop --scale 6500 --definer "'acct_olddev'@'localhost'"
```

**With your own database,** start with the plan. It copies nothing and changes nothing, and lists what would go wrong:

```bash
tug plan old new
```

[Your first real migration](../guides/first-real-migration.md) covers the rest. TugDB is a release candidate, so begin with a database you can afford to get wrong, take a backup first, and keep the old server until you've checked the new one.

If something breaks, [open an issue](https://github.com/Williamug/tugdb/issues). A failure we haven't seen is the most useful thing you can send us.
