CREATE TABLE installation_backup_schedule (
    id INTEGER PRIMARY KEY CHECK (id = 1),
    daily INTEGER NOT NULL CHECK (daily IN (0, 1))
);
INSERT INTO installation_backup_schedule (id, daily) VALUES (1, 0);

CREATE TABLE installation_backups (
    id TEXT PRIMARY KEY,
    destination TEXT NOT NULL CHECK (destination IN ('local', 's3')),
    scheduled INTEGER NOT NULL CHECK (scheduled IN (0, 1)),
    started_at TEXT NOT NULL,
    completed_at TEXT NOT NULL,
    error TEXT NOT NULL,
    release TEXT NOT NULL,
    recipient_fingerprint TEXT NOT NULL,
    bucket TEXT NOT NULL,
    object_key TEXT NOT NULL,
    endpoint TEXT NOT NULL,
    region TEXT NOT NULL
);

CREATE INDEX installation_backups_scheduled ON installation_backups (started_at DESC) WHERE scheduled = 1;
