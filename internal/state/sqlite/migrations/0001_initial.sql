-- Local state for the CLI. Holds metadata and progress only:
-- never database contents and never credentials (those live in the OS keyring).

CREATE TABLE connections (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    name          TEXT    NOT NULL UNIQUE,
    host          TEXT    NOT NULL DEFAULT '',
    port          INTEGER NOT NULL DEFAULT 3306,
    socket        TEXT    NOT NULL DEFAULT '',
    database_name TEXT    NOT NULL,
    username      TEXT    NOT NULL,
    tls_mode      TEXT    NOT NULL DEFAULT 'preferred',
    timeout_ms    INTEGER NOT NULL DEFAULT 10000,
    ssh_config    TEXT,              -- JSON, NULL when no tunnel
    created_at    TEXT    NOT NULL,
    updated_at    TEXT    NOT NULL
);

CREATE TABLE migrations (
    id                        TEXT PRIMARY KEY,   -- e.g. mig_20261219_ab12cd
    name                      TEXT NOT NULL DEFAULT '',
    source_connection_id      INTEGER NOT NULL REFERENCES connections(id),
    destination_connection_id INTEGER NOT NULL REFERENCES connections(id),
    strategy                  TEXT NOT NULL,
    status                    TEXT NOT NULL,
    configuration             TEXT NOT NULL DEFAULT '{}',  -- JSON plan/config snapshot
    started_at                TEXT,
    completed_at              TEXT,
    created_at                TEXT NOT NULL,
    updated_at                TEXT NOT NULL
);

CREATE TABLE migration_stages (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    migration_id  TEXT NOT NULL REFERENCES migrations(id) ON DELETE CASCADE,
    stage_name    TEXT NOT NULL,
    status        TEXT NOT NULL,
    started_at    TEXT,
    completed_at  TEXT,
    error_message TEXT
);

CREATE TABLE migration_tables (
    id               INTEGER PRIMARY KEY AUTOINCREMENT,
    migration_id     TEXT NOT NULL REFERENCES migrations(id) ON DELETE CASCADE,
    table_name       TEXT NOT NULL,
    estimated_rows   INTEGER,
    source_rows      INTEGER,
    destination_rows INTEGER,
    status           TEXT NOT NULL,
    total_chunks     INTEGER NOT NULL DEFAULT 0,
    UNIQUE (migration_id, table_name)
);

CREATE TABLE migration_chunks (
    id                    INTEGER PRIMARY KEY AUTOINCREMENT,
    migration_id          TEXT NOT NULL REFERENCES migrations(id) ON DELETE CASCADE,
    table_id              INTEGER NOT NULL REFERENCES migration_tables(id) ON DELETE CASCADE,
    chunk_identifier      TEXT NOT NULL,     -- stable, deterministic identity
    sequence              INTEGER NOT NULL,
    start_boundary        TEXT,
    end_boundary          TEXT,
    checksum              TEXT,
    size_bytes            INTEGER,
    compressed_size_bytes INTEGER,
    status                TEXT NOT NULL DEFAULT 'PENDING',
    retry_count           INTEGER NOT NULL DEFAULT 0,
    created_at            TEXT NOT NULL,
    completed_at          TEXT,
    UNIQUE (migration_id, chunk_identifier)
);

CREATE TABLE migration_logs (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    migration_id TEXT NOT NULL REFERENCES migrations(id) ON DELETE CASCADE,
    level        TEXT NOT NULL,
    stage        TEXT,
    message      TEXT NOT NULL,
    created_at   TEXT NOT NULL
);

CREATE TABLE migration_verifications (
    id                INTEGER PRIMARY KEY AUTOINCREMENT,
    migration_id      TEXT NOT NULL REFERENCES migrations(id) ON DELETE CASCADE,
    table_id          INTEGER REFERENCES migration_tables(id) ON DELETE CASCADE,
    verification_type TEXT NOT NULL,   -- structural | quantitative | checksum
    source_value      TEXT,
    destination_value TEXT,
    status            TEXT NOT NULL,
    details           TEXT
);

CREATE INDEX idx_chunks_status ON migration_chunks (migration_id, status);
CREATE INDEX idx_logs_migration ON migration_logs (migration_id, created_at);
