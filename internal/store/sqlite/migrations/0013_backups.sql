-- Backups of Databases (see GLOSSARY.md). Their files are in the data
-- directory, one folder per Database; a row is the Backup's record.
CREATE TABLE backups (
    id          TEXT PRIMARY KEY,
    database_id TEXT NOT NULL REFERENCES databases (id) ON DELETE CASCADE,
    kind        TEXT NOT NULL,
    state       TEXT NOT NULL,
    size        INTEGER NOT NULL DEFAULT 0,
    error       TEXT NOT NULL DEFAULT '', -- why it failed, while state is 'failed'
    created_at  TEXT NOT NULL
);

CREATE INDEX backups_by_database ON backups (database_id, created_at);
