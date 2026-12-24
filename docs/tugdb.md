# TugDB
## Product Concept, Product Requirements & Technical Architecture Document

**Document Version:** 1.0  
**Status:** Proposed – Pre-development  
**Product Name:** TugDB  
**Product Category:** Database Migration & Mobility Platform  
**Initial Database Support:** MySQL and MariaDB  
**Primary Interface:** CLI  
**Secondary Interface:** Web Dashboard  
**Core Technology:** Go  
**Dashboard Technology:** Laravel + Vue  
**Target Users:** Software developers, DevOps engineers, system administrators, hosting providers and software development teams.

---

# PART I — PRODUCT CONCEPT DOCUMENT

## 1. Executive Summary

TugDB is a database migration and mobility platform designed to simplify the process of transferring databases between different hosting environments, infrastructure providers and database servers.

Database migration is a common but often stressful responsibility for software developers and system administrators, particularly when dealing with large production databases.

Moving a database from one environment to another often involves exporting SQL files, downloading backups, uploading them to another server, importing data, resolving failures, checking database integrity and eventually switching application connections.

For large databases, this process can consume considerable time, disk space and network resources. It can also introduce application downtime and the risk of incomplete or inconsistent data transfers.

TugDB aims to eliminate much of this complexity through an intelligent migration engine that coordinates database extraction, compression, parallel processing, direct server-to-server transfer, restoration, verification and, where supported, incremental synchronization.

Rather than reinventing established database backup and replication technologies, TugDB will integrate proven open-source engines and build a unified orchestration layer around them.

The product will initially focus on MySQL and MariaDB, supporting migrations between:

- cPanel shared hosting.
- VPS environments.
- Dedicated servers.
- Cloud infrastructure.
- Self-managed database servers.
- Different hosting providers.

The long-term vision is to make database migration a predictable, observable and recoverable operation that developers can execute with a few commands.

## 2. Problem Statement

Developers frequently encounter difficulties when moving applications between hosting environments.

Consider a software company operating a Laravel application with a production database containing several years of transactional records.

The company decides to move from shared hosting to a VPS.

The existing database may contain millions of records and several gigabytes of data.

The traditional migration process involves:

1. Accessing the existing database.
2. Exporting the database using phpMyAdmin, mysqldump or another utility.
3. Waiting for the backup to complete.
4. Downloading the backup.
5. Uploading it to the destination server.
6. Importing the backup.
7. Monitoring the import process.
8. Investigating failures.
9. Verifying database completeness.
10. Updating application database credentials.
11. Testing the migrated application.

This approach creates several problems.

### 2.1 Slow database transfers

Traditional single-threaded export and import processes can become impractical for large databases.

### 2.2 Excessive intermediate storage

A large database backup may require considerable disk space on the source server, destination server and developer's local machine.

### 2.3 Interrupted migrations

Network failures, SSH disconnections, execution timeouts and hosting restrictions can interrupt migration operations.

In many traditional workflows, developers must restart the process or manually determine where the failure occurred.

### 2.4 Application downtime

Applications may continue receiving transactions during database migration.

Without an appropriate synchronization strategy, developers must either stop application writes for an extended period or risk losing changes made after the initial backup.

### 2.5 Uncertainty about data integrity

A successful import command does not necessarily prove that the destination contains everything expected.

Developers need reliable ways to verify the completeness and consistency of transferred data.

### 2.6 Hosting environment limitations

Different hosting environments expose different capabilities.

A VPS may provide root access, SSH, database server configuration and binary log access.

A shared cPanel account may only provide remote database connections or limited database administration privileges.

Existing migration workflows often require developers to understand these differences and select appropriate tools themselves.

## 3. Product Vision

To become a dependable database mobility platform that enables developers to move databases between infrastructure environments safely, efficiently and with minimal operational complexity.

## 4. Product Mission

Make database migration accessible, predictable and reliable by combining established database technologies with intelligent orchestration and developer-friendly interfaces.

## 5. Product Objectives

TugDB should:

1. Reduce the manual effort involved in database migrations.
2. Minimize unnecessary intermediate file storage.
3. Improve transfer performance through parallel processing.
4. Support direct server-to-server data movement.
5. Recover automatically from recoverable interruptions.
6. Verify database structure and data completeness.
7. Minimize application downtime where infrastructure permits.
8. Support heterogeneous hosting environments.
9. Provide visibility into migration progress and performance.
10. Make advanced database migration techniques accessible to ordinary developers.

## 6. Product Positioning

TugDB is not primarily a database backup application.

It is a database migration orchestration platform.

Its primary responsibility is coordinating the complete migration lifecycle, including preparation, execution, monitoring, recovery, verification and cutover.

### Core value proposition

**Move your database anywhere, without the migration headache.**

### Differentiation

TugDB should distinguish itself through:

- CLI-first developer experience.
- Hosting-environment awareness.
- Automatic migration strategy selection.
- Parallel data transfer.
- Direct server-to-server streaming.
- Resumable migration jobs.
- Consistency verification.
- Optional live synchronization.
- Unified migration reporting.
- Infrastructure capability assessment.

## 7. Target Users

### 7.1 Independent developers

Developers who maintain applications and occasionally migrate databases between hosting providers.

### 7.2 Software development companies

Teams responsible for managing multiple production applications and databases.

### 7.3 DevOps engineers

Engineers responsible for infrastructure migrations, deployment environments and database reliability.

### 7.4 Hosting administrators

Administrators managing VPS, dedicated server and shared hosting environments.

### 7.5 SaaS companies

Companies migrating customer databases, upgrading infrastructure or moving applications between cloud environments.

## 8. Core Use Cases

| Use case | Description |
|---|---|
| Shared hosting to VPS | Move a database from cPanel to a VPS |
| VPS to VPS | Transfer large databases between servers |
| Cloud to VPS | Move databases away from a cloud provider |
| VPS to cloud | Migrate databases to managed infrastructure |
| Hosting provider migration | Move between hosting companies |
| Database duplication | Create a consistent database copy |
| Database restoration | Restore an existing backup to another server |
| Production migration | Move a production database with controlled downtime |
| Database synchronization | Keep two databases synchronized temporarily |
| Migration verification | Compare source and destination databases |

---

# PART II — PRODUCT REQUIREMENTS DOCUMENT (PRD)

## 9. Product Scope

### 9.1 MVP Scope

The initial release will support:

- MySQL.
- MariaDB.
- Linux-based execution environments.
- CLI-based migration management.
- Remote database connections.
- SSH-based server connections where available.
- Parallel logical extraction.
- Parallel restoration.
- Compressed data transfer.
- Direct server-to-server transfer.
- Automatic retries.
- Resumable migration jobs.
- Schema and data verification.
- Migration reports.

### 9.2 Post-MVP Scope

The following capabilities will be introduced progressively:

- Live migration using binary logs.
- Continuous replication.
- Advanced physical backup integration.
- Web dashboard.
- Migration scheduling.
- Team collaboration.
- PostgreSQL support.
- Cross-database migration.
- Managed migration orchestration.

### 9.3 Out of Scope for Initial Release

The MVP will not:

- Automatically migrate application source code.
- Automatically modify DNS records.
- Automatically modify application configuration files.
- Guarantee zero downtime on every hosting environment.
- Guarantee compatibility between arbitrary MySQL and MariaDB versions.
- Replace a full database backup and disaster recovery platform.
- Support arbitrary database engines immediately.

## 10. Functional Requirements

### FR-01: Database Connection Management

Users must be able to configure source and destination database connections.

Supported connection methods:

- Direct TCP connection.
- Unix socket where available.
- SSH tunnel.
- SSH-based remote execution.

Connection configuration should include:

- Host.
- Port.
- Database name.
- Username.
- Password.
- TLS configuration.
- Connection timeout.
- Optional SSH credentials.

Requirements:

- Credentials must be stored securely.
- Passwords must not appear in terminal logs.
- Connections must be tested before migration.
- The system must identify the database engine and version.
- The system must identify available database privileges.

### FR-02: Environment Inspection

TugDB must inspect both environments before migration.

Source inspection should identify:

- Database engine.
- Database version.
- Database size.
- Number of tables.
- Table sizes.
- Storage engines.
- Character sets.
- Collations.
- Indexes.
- Foreign keys.
- Views.
- Triggers.
- Stored procedures.
- Functions.
- Events.
- Available privileges.
- Replication and binary log capabilities.

Destination inspection should identify:

- Engine compatibility.
- Version compatibility.
- Available storage.
- Connection limits.
- Available privileges.
- Character set support.
- Potential compatibility problems.

### FR-03: Migration Strategy Selection

TugDB must recommend an appropriate migration strategy based on infrastructure capabilities.

Supported strategies:

**Logical Migration**

Uses MyDumper/MyLoader or native database clients.

Best suited for remote database access and environments where filesystem access is unavailable.

**Physical Migration**

Uses compatible physical backup technologies such as Percona XtraBackup or MariaDB Backup.

Best suited for environments where the required operating system and database filesystem access is available.

**Incremental Synchronization**

Uses database binary logs and replication mechanisms to transfer changes after the initial snapshot.

Best suited for migrations where the source database continues receiving writes.

The strategy selector must explain why a particular strategy is recommended.

### FR-04: Migration Estimation

Before execution, TugDB must provide an estimated migration plan.

The estimate should consider:

- Total database size.
- Available network bandwidth.
- Database engine and version.
- Source and destination capabilities.
- Available CPU resources.
- Number of workers.
- Compression settings.
- Table distribution.
- Expected destination import performance.

The estimated duration must be presented as an approximation rather than a guarantee.

### FR-05: Parallel Extraction

The migration engine must support concurrent database extraction.

Requirements:

- Tables should be processed concurrently where possible.
- Large tables should be divided into manageable chunks.
- Chunk boundaries must be deterministic.
- Extraction should use a consistent database snapshot where supported.
- Worker counts should be configurable.
- Workers should be resource-aware.
- Failed chunks should be retried independently.

### FR-06: Compression and Streaming

TugDB must support streaming extracted data directly to the transfer layer.

The pipeline should support:

1. Reading database data.
2. Chunk generation.
3. Compression.
4. Encryption.
5. Transfer.
6. Decompression.
7. Destination restoration.

Zstandard (Zstd) should be the preferred compression format where the selected engine supports it.

Other formats may be supported depending on the underlying engine.

### FR-07: Direct Server-to-Server Transfer

TugDB should avoid requiring the developer's local machine to act as an intermediate storage location.

Supported transfer mechanisms:

- SSH.
- Secure TCP transfer.
- TLS-encrypted transfer.
- Object storage relay as a later option.

The system should select an appropriate transfer path based on network connectivity and execution permissions.

### FR-08: Resumable Migrations

Migration jobs must maintain persistent progress information.

The system must track:

- Completed tables.
- Completed chunks.
- Failed chunks.
- Pending chunks.
- Transfer status.
- Restoration status.
- Verification status.

When a migration is interrupted, TugDB should resume from successfully completed work.

It must not assume that a partially written destination chunk is complete.

Each chunk should have a stable identity and completion state.

### FR-09: Database Restoration

The restoration engine must:

- Create required schemas.
- Reconstruct table structures.
- Restore table data.
- Restore indexes.
- Restore foreign keys.
- Restore views.
- Restore triggers.
- Restore routines and functions.
- Restore events where supported.

Object restoration order must account for database dependencies.

### FR-10: Migration Verification

TugDB must provide multiple verification levels.

**Level 1: Structural Verification**

- Database existence.
- Table existence.
- Column definitions.
- Index definitions.
- Foreign key definitions.
- Views and triggers.
- Other supported database objects.

**Level 2: Quantitative Verification**

- Source and destination row counts.
- Table sizes where meaningful.
- Number of database objects.

**Level 3: Data Integrity Verification**

- Chunk-level checksums.
- Deterministic row comparisons.
- Checksums using canonicalized values.

Checksums must account for data types, NULL values, character encodings and deterministic ordering.

The tool must distinguish between a quick verification and a comprehensive verification.

A matching row count alone must never be presented as proof that all data is identical.

### FR-11: Migration Reporting

Each migration must produce a report containing:

- Source environment.
- Destination environment.
- Database name.
- Database engine and version.
- Migration strategy.
- Start time.
- Completion time.
- Total data processed.
- Data transferred.
- Number of workers.
- Compression ratio.
- Transfer speed.
- Number of retries.
- Failed operations.
- Verification results.
- Warnings.
- Final status.

Reports should be available in terminal output and JSON format.

### FR-12: Migration Safety

Before starting a production migration, TugDB must:

- Warn about existing destination data.
- Detect potential overwrites.
- Validate database compatibility.
- Check available disk space where possible.
- Check required privileges.
- Identify unsupported database objects.
- Recommend a source backup.
- Require explicit confirmation for destructive operations.

TugDB must never silently overwrite a production database.

---

# PART III — TECHNICAL ARCHITECTURE

## 11. Architectural Principles

The architecture must follow these principles:

1. Engine independence: migration orchestration must not be tied to one database utility.
2. Capability detection: migration strategies must depend on actual infrastructure capabilities.
3. Fault tolerance: interrupted jobs must recover without restarting everything.
4. Data integrity: successful migration requires verification.
5. Security first: credentials and transferred data must be protected.
6. Resource awareness: worker counts and transfer rates must respect available resources.
7. Extensibility: new database engines and transfer mechanisms must be added through adapters.
8. Observability: every migration stage must be measurable.
9. Separation of concerns: the CLI, dashboard and migration engine must remain independent.
10. No unnecessary reinvention: established open-source tools should be reused where technically appropriate.

## 12. High-Level Architecture

The system will contain the following major components:

### 12.1 CLI Application

The primary interface through which developers interact with TugDB.

Responsibilities:

- Configuration.
- Environment registration.
- Connection testing.
- Environment inspection.
- Migration planning.
- Migration execution.
- Progress monitoring.
- Verification.
- Report generation.

### 12.2 Migration Orchestrator

The central coordinator responsible for managing migration jobs.

Responsibilities:

- Selecting migration strategies.
- Scheduling workers.
- Managing migration stages.
- Tracking progress.
- Handling retries.
- Managing failures.
- Coordinating restoration.
- Managing verification.
- Maintaining migration state.

### 12.3 Database Adapter Layer

Provides a standardized interface for different database engines.

Initial adapters:

- MySQL adapter.
- MariaDB adapter.

Future adapters:

- PostgreSQL adapter.
- Additional database engines.

### 12.4 Engine Adapter Layer

Integrates external database utilities.

Initial integrations:

| Engine | Responsibility |
|---|---|
| MyDumper | Parallel logical extraction |
| MyLoader | Parallel logical restoration |
| MySQL client tools | Native database operations |
| MariaDB client tools | Native MariaDB operations |
| mysqlbinlog | Binary log inspection and processing |
| Percona XtraBackup | Physical backup and streaming |
| MariaDB Backup | MariaDB physical backup and restoration |

The engine adapter layer should abstract the differences between these utilities.

TugDB must detect available binaries and supported versions before selecting an engine.

### 12.5 Transfer Manager

Responsible for moving migration data between environments.

Responsibilities:

- Direct streaming.
- SSH transport.
- TLS transport.
- Compression.
- Encryption.
- Chunk delivery.
- Retry management.
- Transfer rate monitoring.

### 12.6 Verification Engine

Responsible for comparing source and destination database structures and data.

### 12.7 State Manager

Responsible for maintaining migration progress and recovery information.

### 12.8 Web Dashboard

An optional management interface for:

- Migration history.
- Active jobs.
- Progress monitoring.
- Environment management.
- Reports.
- Team access.
- Notifications.

The dashboard must not be a prerequisite for executing migrations.

## 13. Architecture Diagram

```mermaid
flowchart TD
    A[Developer] --> B[TugDB CLI]
    A --> C[Web Dashboard]

    B --> D[Migration Orchestrator]
    C --> E[Dashboard API]
    E --> D

    D --> F[Capability Inspector]
    D --> G[Strategy Selector]
    D --> H[State Manager]

    G --> I[Engine Adapter Layer]

    I --> J[MyDumper / MyLoader]
    I --> K[MySQL / MariaDB Clients]
    I --> L[Percona XtraBackup]
    I --> M[MariaDB Backup]
    I --> N[Binlog / CDC Engine]

    I --> O[Transfer Manager]
    O --> P[SSH / TLS / Streaming]

    P --> Q[Destination Engine]

    D --> R[Verification Engine]
    R --> S[Migration Report]
    H --> T[Job State Database]
```

## 14. Logical Migration Workflow

```mermaid
flowchart TD
    A[Start Migration] --> B[Inspect Source]
    B --> C[Inspect Destination]
    C --> D[Compatibility Assessment]
    D --> E{Migration Feasible?}

    E -->|No| F[Generate Blockers Report]
    E -->|Yes| G[Select Migration Strategy]

    G --> H[Create Migration Plan]
    H --> I[User Confirmation]
    I --> J[Prepare Destination]

    J --> K[Extract Database]
    K --> L[Chunk and Compress]
    L --> M[Transfer Chunks]
    M --> N[Restore Chunks]

    N --> O{All Chunks Complete?}
    O -->|No| P[Retry or Resume]
    P --> M

    O -->|Yes| Q[Restore Database Objects]
    Q --> R[Verify Database]
    R --> S{Verification Passed?}

    S -->|No| T[Report Differences]
    S -->|Yes| U[Mark Migration Successful]
```

## 15. Engine Integration Strategy

TugDB should implement a pluggable engine architecture.

It should not assume that all migrations can use the same underlying technology.

### 15.1 MyDumper / MyLoader

Primary logical migration engine.

MyDumper supports parallel logical backups and MyLoader provides parallel restoration.

Advantages:

- Mature open-source implementation.
- Parallel processing.
- Consistent snapshots.
- Table-level backup files.
- Chunked data.
- Compression support.
- Selective table processing.

Recommended use:

- Remote MySQL migrations.
- cPanel to VPS.
- VPS to VPS where physical backup is unavailable.
- Migrations requiring selective database restoration.

TugDB should invoke and supervise these utilities through an adapter rather than immediately reimplementing their internal extraction and restoration logic.

Official documentation:

https://mydumper.github.io/mydumper/docs/html/

https://github.com/mydumper/mydumper

### 15.2 Percona XtraBackup

Physical backup integration.

Advantages:

- Physical database backup.
- Streaming.
- Incremental backups.
- Compression.
- Reduced logical SQL processing overhead.

Limitations:

- Requires operating-system-level access.
- Requires compatible database versions.
- Restoration involves database server administration.
- Not suitable for ordinary shared hosting.
- Compatibility must be checked carefully.

Recommended use:

Large MySQL environments where both servers are controlled by the migration operator.

Documentation:

https://docs.percona.com/percona-xtrabackup/

### 15.3 MariaDB Backup

Physical backup utility for MariaDB environments.

It should be treated as a separate engine adapter rather than assuming Percona XtraBackup is interchangeable with every MariaDB version.

Documentation:

https://mariadb.com/docs/server/server-usage/backup-and-restore/mariadb-backup

### 15.4 MySQL Binary Logs

Binary logs provide a mechanism for capturing database changes after an initial snapshot.

They form the foundation of the optional live migration functionality.

The proposed process:

1. Create a consistent initial snapshot.
2. Record the corresponding binary log position or GTID.
3. Transfer the initial database.
4. Capture subsequent database changes.
5. Apply changes to the destination.
6. Monitor replication lag.
7. Perform controlled cutover.

Requirements:

- Binary logging enabled.
- Appropriate privileges.
- Sufficient binlog retention.
- Compatible replication configuration.
- Reliable handling of transaction ordering.
- Monitoring of replication errors.

This functionality should be implemented as a separate synchronization subsystem.

It must not be confused with ordinary chunk-based file transfer.

Documentation:

https://dev.mysql.com/doc/refman/8.4/en/replication.html

### 15.5 Native Database Utilities

Native clients provide a compatibility fallback.

For example:

- mysqldump.
- mysql.
- mariadb-dump.
- mariadb.

These utilities may be slower than parallel alternatives, but they are useful when the preferred engine is unavailable.

TugDB must explicitly communicate when it falls back to a slower strategy.

## 16. Engine Selection Matrix

| Environment | Preferred strategy | Requirements |
|---|---|---|
| cPanel to VPS | MyDumper/MyLoader | Remote DB access |
| VPS to VPS | MyDumper or physical backup | Depends on access and compatibility |
| Dedicated MySQL servers | XtraBackup or logical | Host-level access for physical |
| MariaDB to MariaDB | MyDumper or MariaDB Backup | Version compatibility |
| Shared hosting to shared hosting | Logical migration | Remote access or permitted execution |
| Cloud-managed database to VPS | Logical migration or supported replication | Provider permissions |
| Large production migration | Snapshot + CDC | Binary logs and replication permissions |

The matrix is advisory. The capability inspector must determine the actual supported options for each environment.

---

# PART IV — INTERNAL ENGINE DESIGN

## 17. Migration Pipeline

The migration engine should implement a staged pipeline.

### Stage 1: Discovery

Collect information about both database environments.

### Stage 2: Assessment

Determine compatibility, privileges, available engines and resource limitations.

### Stage 3: Planning

Generate an execution plan including:

- Tables to migrate.
- Extraction strategy.
- Chunk sizes.
- Worker counts.
- Compression settings.
- Transfer mechanism.
- Restoration order.
- Verification method.

### Stage 4: Extraction

Extract database schema and data.

### Stage 5: Chunk Management

Large tables should be divided into manageable data chunks.

Where possible, chunking should use primary key ranges or another deterministic indexed boundary.

Tables without suitable keys require special handling.

The system must avoid assuming that every table has an integer primary key.

### Stage 6: Compression

Compress chunks before transfer.

Compression must be configurable.

### Stage 7: Transfer

Move chunks to the destination.

### Stage 8: Restoration

Restore chunks and database objects.

### Stage 9: Verification

Compare source and destination.

### Stage 10: Completion

Generate the migration report and prepare the application for cutover.

## 18. Chunk Management

Chunk management is one of TugDB's most important internal subsystems.

Each chunk should have:

- Unique identifier.
- Migration identifier.
- Database identifier.
- Table identifier.
- Extraction boundaries.
- Sequence number.
- Data size.
- Compressed size.
- Checksum.
- Transfer status.
- Restoration status.
- Retry count.
- Creation timestamp.
- Completion timestamp.

Possible states:

```text
PENDING
EXTRACTING
EXTRACTED
COMPRESSING
READY_FOR_TRANSFER
TRANSFERRING
TRANSFERRED
RESTORING
RESTORED
VERIFYING
VERIFIED
FAILED
```

A chunk must only be marked complete after successful restoration and appropriate validation.

### Idempotency

Retrying a chunk must not duplicate records.

The implementation must use deterministic chunk identities and safe restoration semantics.

The system must account for the possibility that a destination operation succeeded even when the client failed to receive confirmation.

Blindly repeating INSERT operations is not an acceptable recovery strategy.

## 19. Worker Management

The worker manager should control concurrency.

Example:

```yaml
workers:
  extraction: 4
  compression: 2
  transfer: 4
  restoration: 4

limits:
  max_memory: 2048MB
  max_cpu_percent: 75
  max_transfer_rate: 100MB/s
```

These values are illustrative configuration settings, not universal recommended defaults.

TugDB should consider:

- Available CPU.
- Available memory.
- Network bandwidth.
- Database connection limits.
- Destination write performance.
- Source server load.

The system should support configurable throttling to avoid overwhelming production databases.

## 20. Consistency Model

Consistency must be explicitly defined for each migration strategy.

For transactional InnoDB tables, logical extraction should use a consistent snapshot where supported.

However, databases may contain:

- Non-transactional tables.
- Tables using different storage engines.
- DDL changes during extraction.
- Events and routines.
- External writes.

TugDB must identify these conditions and explain their implications.

A consistent snapshot is not automatically equivalent to a fully consistent migration of every possible database object.

The tool must define the snapshot boundary and document any limitations.

---

# PART V — DATA MODEL AND STATE MANAGEMENT

## 21. State Storage

The CLI should maintain a local state database using SQLite.

This database will contain migration metadata, progress, configuration references and recovery information.

The actual database contents should not be stored in the state database.

Suggested tables:

### migrations

- id
- name
- source_connection_id
- destination_connection_id
- strategy
- status
- configuration
- started_at
- completed_at
- created_at
- updated_at

### connections

- id
- name
- connection_type
- host
- port
- database_name
- username
- encrypted_credentials_reference
- created_at
- updated_at

### migration_stages

- id
- migration_id
- stage_name
- status
- started_at
- completed_at
- error_message

### migration_tables

- id
- migration_id
- table_name
- estimated_rows
- source_rows
- destination_rows
- status
- total_chunks

### migration_chunks

- id
- migration_id
- table_id
- chunk_identifier
- start_boundary
- end_boundary
- checksum
- size_bytes
- compressed_size_bytes
- transfer_status
- restore_status
- retry_count
- completed_at

### migration_logs

- id
- migration_id
- level
- stage
- message
- created_at

### migration_verifications

- id
- migration_id
- table_id
- verification_type
- source_value
- destination_value
- status
- details

### Important design decision

Credentials should not be stored as plaintext in SQLite or configuration files.

Use operating-system credential stores where available, encrypted secret storage, or externally supplied secrets.

Migration state must also be protected because it may contain sensitive infrastructure metadata.

---

# PART VI — TECHNOLOGY STACK

## 22. Recommended Technologies

### Core Engine

**Go**

Reasons:

- Efficient concurrency.
- Good network programming capabilities.
- Low runtime overhead.
- Cross-platform compilation.
- Single-binary distribution.
- Strong standard library.
- Suitable for long-running CLI processes.

Recommended packages:

| Purpose | Technology |
|---|---|
| CLI framework | Cobra |
| CLI formatting | Charmbracelet libraries |
| Configuration | Viper |
| Structured logging | Zap or Zerolog |
| State database | SQLite |
| Database connectivity | Go database/sql |
| MySQL driver | go-sql-driver/mysql |
| MariaDB connectivity | MySQL-compatible driver with capability checks |
| SSH | golang.org/x/crypto/ssh |
| Compression | Zstandard |
| Metrics | Prometheus-compatible metrics |
| Testing | Go testing framework |

These are proposed choices and should be validated during the technical spike.

### Dashboard

**Laravel + Vue**

Responsibilities:

- User authentication.
- Team management.
- Migration history.
- Environment management.
- Reports.
- Notifications.
- API management.

Suggested stack:

- Laravel.
- Vue.
- Inertia.js.
- Tailwind CSS.
- PostgreSQL for hosted platform metadata.
- Redis for dashboard background jobs, where needed.

The dashboard must communicate with a separate migration execution service.

### Agent

A lightweight Go agent may be introduced for VPS environments.

Responsibilities:

- Remote execution.
- Local database inspection.
- Physical backup execution.
- Secure transfer.
- Health monitoring.
- Optional CDC coordination.

It should be optional, not mandatory for basic remote logical migrations.

---

# PART VII — SECURITY AND RELIABILITY

## 23. Security Requirements

Database migration involves highly sensitive information.

Security must be designed into the system from the beginning.

### Authentication

- Secure database authentication.
- SSH key authentication.
- TLS certificate verification.
- Optional agent authentication.

### Encryption

- Encrypt data in transit.
- Protect stored credentials.
- Use secure temporary files.
- Avoid exposing passwords in process arguments.
- Support encrypted migration artifacts.

### Least Privilege

TugDB should request only the permissions needed for the selected operation.

It should not require database root credentials for every migration.

Physical backup and CDC modes may require additional permissions, which must be explained.

### Temporary Data

Temporary migration files should:

- Be stored in restricted directories.
- Have appropriate filesystem permissions.
- Be deleted after successful completion according to configured retention.
- Be securely handled after failures.
- Never be exposed through public web directories.

### Auditability

Record:

- Who initiated a migration.
- Which source and destination were involved.
- Which strategy was used.
- What operations were performed.
- Whether destructive operations were authorized.
- Final verification results.

### Dashboard Security

- Role-based access control.
- Tenant isolation.
- Secure API authentication.
- Secret masking.
- Audit logs.
- Session security.

---

# PART VIII — CUTOVER AND DOWNTIME MANAGEMENT

## 24. Cutover Strategy

A database transfer is not complete merely because the destination has received the initial data.

The application must eventually start using the destination database.

TugDB should support three cutover approaches.

### Approach A: Offline Migration

1. Put the application into maintenance mode.
2. Stop application writes.
3. Export the database.
4. Transfer and restore it.
5. Verify the destination.
6. Update application credentials.
7. Restart the application.

This is the simplest and most reliable MVP approach.

### Approach B: Snapshot and Synchronization

1. Establish a consistent initial snapshot.
2. Start transferring the database.
3. Capture changes through supported binlog replication.
4. Apply changes to the destination.
5. Monitor replication lag.
6. Schedule cutover.
7. Stop writes at the source.
8. Allow replication to catch up.
9. Verify the final state.
10. Switch the application to the destination.

This is the preferred low-downtime approach where supported.

### Approach C: Continuous Replication

Maintain synchronization between source and destination for a defined period.

This may be useful for staged infrastructure migrations.

It introduces additional complexity, including replication conflict handling, schema compatibility and operational monitoring.

It should not be included in the first MVP.

### Rollback Considerations

Before cutover, the source remains the authoritative database.

After cutover, the destination becomes authoritative.

If new writes occur on the destination, switching back to the source without reverse synchronization can lose those writes.

TugDB must therefore provide a cutover state machine and explicit rollback warnings.

It must never imply that rollback is safe simply because the old server is still running.

---

# PART IX — IMPLEMENTATION PLAN

## 25. Development Philosophy

Implementation should be incremental and driven by working, testable components.

We should not begin by building a large dashboard or trying to support every database engine.

The first objective is to establish a reliable migration engine.

Every stage must produce a working capability that can be tested independently.

## 26. Development Phases

### Phase 0: Technical Research and Validation

**Objective:** Validate the underlying technologies before committing to the architecture.

Tasks:

1. Study MyDumper/MyLoader capabilities.
2. Test parallel exports.
3. Test restoration of large datasets.
4. Test MySQL-to-MySQL migration.
5. Test MariaDB-to-MariaDB migration.
6. Test MySQL-to-MariaDB compatibility.
7. Investigate cPanel connection restrictions.
8. Test SSH streaming.
9. Evaluate Zstandard compression.
10. Investigate binary log access.
11. Evaluate Percona XtraBackup integration.
12. Evaluate MariaDB Backup integration.

Deliverables:

- Technical research report.
- Engine compatibility matrix.
- Proof-of-concept migrations.
- Initial performance benchmarks.
- Confirmed MVP architecture.

**Exit criteria:** The team demonstrates a successful migration between two independently hosted MySQL environments without routing the database through the developer's local machine.

### Phase 1: Core CLI Foundation

**Objective:** Establish the application structure.

Tasks:

1. Initialize Go project.
2. Implement CLI using Cobra.
3. Implement configuration management.
4. Implement logging.
5. Implement SQLite state management.
6. Implement connection management.
7. Implement database adapters.
8. Implement environment inspection.
9. Implement capability detection.
10. Implement migration planning.

Deliverables:

- Working CLI.
- Connection configuration.
- Environment inspector.
- Migration plan generator.

**Exit criteria:** TugDB can connect to two database environments and produce a valid migration assessment without moving data.

### Phase 2: Logical Migration Engine

**Objective:** Implement the first complete database migration workflow.

Tasks:

1. Integrate MyDumper.
2. Integrate MyLoader.
3. Build engine adapters.
4. Implement schema discovery.
5. Implement migration orchestration.
6. Implement direct transfer.
7. Implement chunk tracking.
8. Implement parallel worker supervision.
9. Implement progress reporting.
10. Implement migration state persistence.

Deliverables:

- Working logical migration engine.
- Direct transfer capability.
- Migration progress reporting.

**Exit criteria:** A complete MySQL/MariaDB logical migration can be performed from source to destination using the CLI.

### Phase 3: Reliability and Verification

**Objective:** Make migrations recoverable and trustworthy.

Tasks:

1. Implement resumable migration jobs.
2. Implement failed-chunk recovery.
3. Implement safe restoration retries.
4. Implement schema comparison.
5. Implement row-count verification.
6. Implement chunk-level checksum verification.
7. Implement detailed migration reports.
8. Implement migration failure diagnostics.
9. Implement disk-space monitoring.
10. Implement performance throttling.

Deliverables:

- Reliable recovery mechanism.
- Verification engine.
- Migration reports.

**Exit criteria:** The system can recover from interrupted transfers and detect deliberately introduced data differences.

### Phase 4: Performance Optimization

**Objective:** Improve performance for large databases.

Tasks:

1. Implement intelligent chunk sizing.
2. Optimize worker allocation.
3. Benchmark compression algorithms.
4. Optimize transfer buffering.
5. Optimize restoration concurrency.
6. Implement resource-aware throttling.
7. Benchmark different database sizes.
8. Optimize large-table processing.

Deliverables:

- Performance benchmark report.
- Adaptive worker management.
- Tunable transfer engine.

### Phase 5: Live Migration and CDC

**Objective:** Enable migrations with minimal application downtime.

Tasks:

1. Implement binary log capability detection.
2. Implement initial snapshot coordination.
3. Record replication positions or GTIDs.
4. Implement binlog capture.
5. Implement change-event processing.
6. Implement ordered application of changes.
7. Implement replication lag monitoring.
8. Implement synchronization health checks.
9. Implement controlled cutover.
10. Implement rollback safety checks.

Deliverables:

- Incremental synchronization engine.
- Live migration workflow.
- Cutover management.

**Exit criteria:** A supported source and destination environment can remain synchronized during an initial migration and complete a controlled cutover without losing committed changes within the documented consistency model.

### Phase 6: Web Dashboard

**Objective:** Provide an optional graphical interface.

Tasks:

1. Initialize Laravel application.
2. Implement authentication.
3. Implement environment management.
4. Implement migration history.
5. Implement migration monitoring.
6. Implement reports.
7. Implement notifications.
8. Integrate with migration execution service.
9. Implement team permissions.

Deliverables:

- Web dashboard.
- Management API.
- Migration monitoring interface.

### Phase 7: PostgreSQL and Future Expansion

**Objective:** Expand TugDB into a multi-engine database mobility platform.

Tasks:

1. Design PostgreSQL adapter.
2. Integrate PostgreSQL backup utilities.
3. Integrate parallel PostgreSQL restoration.
4. Implement PostgreSQL verification.
5. Implement PostgreSQL migration workflows.
6. Evaluate cross-database transformation.

Potential technologies:

- pg_dump.
- pg_restore.
- pg_basebackup.
- PostgreSQL logical replication.

Cross-database migration should be treated as a separate transformation problem rather than a simple backup-and-restore operation.

---

# PART X — TESTING AND QUALITY ASSURANCE

## 27. Testing Strategy

Database migration software requires stronger testing than an ordinary CRUD application.

Testing must cover correctness, reliability, performance and recovery.

### Unit Testing

Test:

- Chunk generation.
- Chunk identity.
- State transitions.
- Retry logic.
- Configuration parsing.
- Checksum generation.
- Capability detection.
- Migration planning.

### Integration Testing

Test:

- MySQL-to-MySQL.
- MariaDB-to-MariaDB.
- MySQL-to-MariaDB.
- Different database versions.
- Remote connections.
- SSH transfers.
- MyDumper/MyLoader execution.
- Database object restoration.

### Failure Testing

Simulate:

- Network interruption.
- Database disconnection.
- Destination disk exhaustion.
- Process termination.
- Permission failures.
- Failed SQL statements.
- Partial chunk transfers.
- Source server restarts.
- Destination server restarts.

### Data Integrity Testing

Use datasets containing:

- Millions of records.
- NULL values.
- Large text fields.
- Binary data.
- JSON columns.
- Decimal values.
- Date and time values.
- Unicode characters.
- Foreign keys.
- Composite indexes.
- Views.
- Stored procedures.
- Triggers.

### Performance Testing

Benchmark:

- 1 GB database.
- 5 GB database.
- 10 GB database.
- 50 GB database.
- 100 GB database.

These are benchmark targets, not guaranteed supported database sizes.

Measure:

- Extraction speed.
- Compression ratio.
- Transfer throughput.
- Restoration speed.
- Total migration duration.
- CPU consumption.
- Memory consumption.
- Database load.
- Recovery time.

---

# PART XI — NON-FUNCTIONAL REQUIREMENTS

## 28. Performance

- Support configurable concurrency.
- Support large database migrations.
- Avoid unnecessary intermediate storage.
- Support transfer throttling.
- Support streaming.
- Avoid loading entire tables into memory.
- Provide accurate progress measurements.

## 29. Reliability

- Persist migration state.
- Recover from interrupted operations.
- Maintain chunk-level progress.
- Detect partial transfers.
- Detect failed restorations.
- Provide clear failure messages.

## 30. Portability

The CLI should support:

- Linux.
- macOS.
- Windows where supported by its execution dependencies.

The migration execution environment will initially prioritize Linux.

## 31. Maintainability

- Modular architecture.
- Clear adapter interfaces.
- Structured logs.
- Automated tests.
- Versioned configuration.
- Documented compatibility matrix.

## 32. Security

- Secure credential management.
- Encrypted transfers.
- TLS verification.
- Least-privilege database access.
- Secure temporary files.
- Explicit destructive-operation confirmation.

---

# PART XII — USER EXPERIENCE AND CLI DESIGN

## 33. Proposed CLI Commands

> **This is the original proposal.** The commands that exist are in the [CLI reference](reference/cli.md). Where they differ from the ones below:
>
> | Proposed | In TugDB |
> |---|---|
> | `tug connection inspect` | `tug inspect <connection>` |
> | `tug estimate` | Doesn't exist; `tug plan` checks feasibility but doesn't predict how long a migration takes |
> | `tug migrate --strategy`, `--compression` | Not options: there is one strategy, and dumps are always compressed with Zstandard |
> | `tug migrate --resume`, `tug retry` | `tug resume <id>` |
> | `tug progress` | `tug status <id> --follow` |
> | `tug verify <id>` | `tug verify <source> <destination>` |
> | `tug report` | `tug status <id>`, with `--json` for JSON |
> | Not proposed | `tug clean` |

### Environment Management

```bash
tug connection add source
tug connection add destination

tug connection list
tug connection test source
tug connection inspect source
```

### Migration Assessment

```bash
tug inspect source
tug inspect destination

tug plan source destination

tug estimate source destination
```

### Migration Execution

```bash
tug migrate source destination
```

### Advanced Configuration

```bash
tug migrate source destination \
  --strategy logical \
  --workers 4 \
  --compression zstd \
  --resume
```

### Monitoring

```bash
tug status
tug status migration-123
tug logs migration-123
tug progress migration-123
```

### Verification

```bash
tug verify migration-123
```

### Recovery

```bash
tug resume migration-123
tug retry migration-123
```

### Reporting

```bash
tug report migration-123
tug report migration-123 --format json
```

These commands are proposed interfaces and should be finalized during CLI design.

## 34. Example User Experience

```text
$ tug migrate production hetzner

TugDB Database Migration Engine

Inspecting source...
  Database: production_db
  Engine: MySQL
  Version: 8.x
  Tables: 184
  Estimated size: 15.4 GB

Inspecting destination...
  Database: production_db
  Engine: MySQL
  Version: 8.x
  Connection: Successful

Migration assessment:
  Compatibility: Compatible
  Recommended strategy: Logical parallel migration
  Transfer mode: Direct server-to-server
  Compression: Zstandard
  Workers: 4

Estimated migration time: 35-65 minutes

Proceed with migration? [y/N]

Starting migration...

[1/5] Preparing destination
[2/5] Extracting database
[3/5] Transferring data
[4/5] Restoring database
[5/5] Verifying database

Migration completed.

Verification:
  Tables checked: 184
  Tables matched: 184
  Failed chunks: 0
  Unverified objects: 0

Migration report saved.
```

The displayed times and performance values are illustrative only.

---

# PART XIII — PRODUCT SUCCESS METRICS

## 35. Key Performance Indicators

### Reliability

- Percentage of migrations completed successfully.
- Percentage of interrupted migrations successfully resumed.
- Number of unrecoverable migration failures.
- Verification failure rate.

### Performance

- Average transfer throughput.
- Average migration duration.
- Compression ratio.
- Restoration throughput.
- Resource utilization.

### User Experience

- Time required to configure a migration.
- Number of manual intervention steps.
- Number of successful migrations initiated through CLI.
- Number of migrations completed without manual recovery.

### Product Adoption

- Active CLI installations.
- Monthly migration jobs.
- Repeat usage.
- Conversion to paid plans, if commercialized.

### Initial Product Targets

These should be treated as engineering targets to validate through testing, not promises to customers.

- Complete a supported 10 GB migration without requiring local intermediate storage.
- Successfully resume interrupted chunk transfers.
- Verify all supported tables and database objects.
- Provide a clear migration report.
- Require minimal manual intervention after initial configuration.

---

# PART XIV — RISKS AND MITIGATION

## 36. Technical Risks

| Risk | Mitigation |
|---|---|
| Insufficient cPanel privileges | Provide remote logical migration mode |
| Network interruptions | Resumable chunk transfer |
| Inconsistent source data | Consistent snapshots and controlled cutover |
| Database incompatibility | Capability and version checks |
| Large memory consumption | Streaming and bounded buffers |
| Destination overload | Adaptive throttling |
| Failed imports | Chunk-level retry and recovery |
| Missing database objects | Object inventory and verification |
| Binary log restrictions | Clearly identify unsupported CDC environments |
| Physical backup incompatibility | Strict engine/version compatibility checks |

## 37. Product Risks

### Existing competition

There are already mature database backup and migration utilities.

Mitigation: Differentiate through orchestration, hosting awareness, usability, recovery and verification.

### Scope expansion

Supporting multiple database engines, cloud providers and hosting configurations immediately would significantly increase development complexity.

Mitigation: Begin with MySQL/MariaDB and logical migration.

### Hosting restrictions

Some shared hosting environments may not support the advanced functionality required for direct execution or live synchronization.

Mitigation: Build a capability-based architecture with different execution modes.

---

# PART XV — PROPOSED PROJECT STRUCTURE

## 38. Go Project Structure

```text
tugdb/
│
├── cmd/
│   └── tug/
│       └── main.go
│
├── internal/
│   │
│   ├── cli/
│   │   ├── commands/
│   │   └── output/
│   │
│   ├── config/
│   │
│   ├── connection/
│   │   ├── database/
│   │   └── ssh/
│   │
│   ├── database/
│   │   ├── interfaces/
│   │   ├── mysql/
│   │   └── mariadb/
│   │
│   ├── engines/
│   │   ├── interfaces/
│   │   ├── mydumper/
│   │   ├── native/
│   │   ├── xtrabackup/
│   │   ├── mariabackup/
│   │   └── binlog/
│   │
│   ├── migration/
│   │   ├── orchestrator/
│   │   ├── planner/
│   │   ├── stages/
│   │   ├── workers/
│   │   └── recovery/
│   │
│   ├── transfer/
│   │   ├── streaming/
│   │   ├── ssh/
│   │   ├── tls/
│   │   └── compression/
│   │
│   ├── chunks/
│   │
│   ├── verification/
│   │
│   ├── state/
│   │   └── sqlite/
│   │
│   ├── reporting/
│   │
│   └── logging/
│
├── pkg/
│   └── public/
│
├── migrations/
│
├── tests/
│   ├── integration/
│   ├── performance/
│   └── fixtures/
│
├── docs/
│
├── scripts/
│
├── go.mod
├── go.sum
└── README.md
```

The project structure is a proposed starting point. Package boundaries should evolve as the technical implementation becomes clearer.

---

# PART XVI — DEVELOPMENT GOVERNANCE

## 39. Engineering Standards

The development team must follow these standards:

1. Do not implement a migration engine before investigating existing solutions.
2. Do not duplicate MyDumper/MyLoader functionality without a demonstrated technical reason.
3. Every external engine integration must have a documented compatibility matrix.
4. Every migration operation must have an identifiable state.
5. Every retryable operation must have a recovery strategy.
6. Never assume that an interrupted operation failed before making changes.
7. Never mark a migration successful without verification.
8. Do not expose credentials in logs or terminal output.
9. Never perform destructive operations without explicit authorization.
10. Document unsupported capabilities rather than silently degrading behavior.
11. Test migration failures, not just successful migrations.
12. Keep the core migration engine independent of the web dashboard.

## 40. Technical Documentation Requirements

The project should maintain the following documentation:

| Document | Purpose |
|---|---|
| Product concept | Product vision and problem |
| PRD | Functional and non-functional requirements |
| System architecture | Component relationships |
| Engine integration guide | Existing utilities and adapters |
| Database compatibility matrix | Supported engine/version combinations |
| CLI reference | Commands and options |
| Configuration reference | Environment and migration configuration |
| Security documentation | Credential and data protection |
| Migration workflow guide | How migrations work |
| Recovery guide | Failure handling and resumption |
| Testing strategy | Correctness and performance testing |
| Deployment guide | Installation and distribution |
| Contribution guide | Engineering standards |

---

# PART XVII — FINAL PRODUCT DIRECTION

## 41. Recommended Development Priorities

The product should be developed around three major capabilities.

**First: Reliable logical migration.**

Make it possible to migrate large MySQL/MariaDB databases between cPanel, VPS and cloud environments without manually downloading and uploading enormous SQL files.

**Second: Intelligent migration orchestration.**

Make the product capable of inspecting environments, selecting migration engines, estimating resource requirements, managing workers, resuming interrupted transfers and verifying the destination.

**Third: Low-downtime migration.**

Introduce incremental synchronization and controlled cutover for environments that support binary logs and replication.

These three capabilities form the foundation of the product.

## 42. Important Architectural Decisions

The following decisions are recommended for the initial development:

| Decision | Recommendation |
|---|---|
| Product approach | CLI-first |
| Core language | Go |
| Initial database engines | MySQL and MariaDB |
| Primary migration method | Logical |
| Primary logical engine | MyDumper/MyLoader |
| Fallback | Native database clients |
| Physical migration | Optional compatible engine adapters |
| CDC | Separate later subsystem |
| Transfer | Direct streaming where possible |
| Compression | Zstandard where supported |
| Local state | SQLite |
| Dashboard | Laravel + Vue |
| VPS execution | Optional Go agent |
| Shared hosting execution | Remote logical access |
| Verification | Structural, quantitative and checksum-based |

## 43. Definition of a Successful MVP

The first production-ready TugDB release should allow a developer to:

1. Install TugDB.
2. Register a source database.
3. Register a destination database.
4. Inspect both environments.
5. Receive a migration readiness assessment.
6. Generate a migration plan.
7. Start a migration.
8. Transfer database data without using their local computer as an intermediate storage location.
9. Monitor migration progress.
10. Recover an interrupted migration.
11. Verify the destination.
12. Generate a migration report.

If TugDB can perform these operations reliably across common MySQL/MariaDB hosting environments, it will have delivered a meaningful first product.

## 44. Long-Term Vision

TugDB should eventually become more than a database transfer utility.

It can evolve into a platform for database mobility and infrastructure transitions.

Potential future capabilities include:

- Database migration between cloud providers.
- Database cloning.
- Production-to-staging synchronization.
- Scheduled database replication.
- Database version upgrades.
- Database consolidation.
- Multi-database migration orchestration.
- Migration readiness assessments.
- Cross-database transformation.
- Infrastructure migration planning.

The long-term objective is to make moving data between infrastructure environments as straightforward as deploying application code.

---

# APPENDIX A — TECHNICAL REFERENCES

The following official and project resources should guide implementation.

1. **MyDumper / MyLoader**
   - https://github.com/mydumper/mydumper
   - https://mydumper.github.io/mydumper/docs/html/

2. **Percona XtraBackup**
   - https://docs.percona.com/percona-xtrabackup/

3. **MariaDB Backup**
   - https://mariadb.com/docs/server/server-usage/backup-and-restore/mariadb-backup

4. **MariaDB Dump**
   - https://mariadb.com/docs/server/clients-and-utilities/backup-restore-and-import-clients/mariadb-dump

5. **MySQL Replication**
   - https://dev.mysql.com/doc/refman/8.4/en/replication.html

6. **MySQL Binary Log**
   - https://dev.mysql.com/doc/refman/8.4/en/binary-log.html

7. **Go Documentation**
   - https://go.dev/doc/

8. **Cobra CLI**
   - https://github.com/spf13/cobra

9. **Zstandard**
   - https://github.com/facebook/zstd

10. **SQLite**
    - https://www.sqlite.org/docs.html

---

# APPENDIX B — INITIAL ENGINEERING SPIKES

Before the full implementation begins, the engineering team should conduct these focused experiments.

| Spike | Experiment | Expected outcome |
|---|---|---|
| SP-01 | MyDumper remote extraction | Confirm remote logical extraction |
| SP-02 | MyLoader parallel restoration | Measure restoration performance |
| SP-03 | Direct SSH streaming | Demonstrate transfer without local database files |
| SP-04 | Zstd compression | Compare CPU, bandwidth and transfer duration |
| SP-05 | Interrupted transfer | Prove chunk-level recovery |
| SP-06 | MySQL/MariaDB compatibility | Identify supported version combinations |
| SP-07 | Database checksum | Demonstrate reliable data comparison |
| SP-08 | cPanel restrictions | Establish practical shared-hosting capabilities |
| SP-09 | Binary log synchronization | Validate initial snapshot plus incremental changes |
| SP-10 | Physical backup integration | Establish XtraBackup and MariaDB Backup feasibility |

The results of these experiments should inform the final engineering implementation plan.

---

# FINAL PRODUCT STATEMENT

**TugDB is a developer-focused database migration platform that intelligently orchestrates existing database technologies to move, synchronize and verify databases across different hosting environments.**

Its value is not simply in transferring data faster.

Its real value is removing uncertainty from one of the most stressful infrastructure operations developers regularly perform: moving production data safely from one server to another.