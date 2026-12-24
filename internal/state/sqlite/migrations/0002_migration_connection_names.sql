-- A migration's record keeps the names of its connections instead of
-- references to them: with the references, a connection could never be removed
-- once a migration had used it. (The tables that refer to migrations have
-- never been written to, so replacing it deletes nothing from them.)

CREATE TABLE migrations_new (
    id            TEXT PRIMARY KEY,
    name          TEXT NOT NULL DEFAULT '',
    source        TEXT NOT NULL,   -- connection names; the connections may be gone
    destination   TEXT NOT NULL,
    strategy      TEXT NOT NULL,
    status        TEXT NOT NULL,
    configuration TEXT NOT NULL DEFAULT '{}',
    started_at    TEXT,
    completed_at  TEXT,
    created_at    TEXT NOT NULL,
    updated_at    TEXT NOT NULL
);

INSERT INTO migrations_new
SELECT m.id, m.name, s.name, d.name, m.strategy, m.status, m.configuration, m.started_at, m.completed_at, m.created_at, m.updated_at
FROM migrations m
JOIN connections s ON s.id = m.source_connection_id
JOIN connections d ON d.id = m.destination_connection_id;

DROP TABLE migrations;
ALTER TABLE migrations_new RENAME TO migrations;
