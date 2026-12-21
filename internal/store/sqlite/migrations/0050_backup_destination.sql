CREATE TABLE backup_destination (
    id INTEGER PRIMARY KEY CHECK (id = 1),
    provider TEXT NOT NULL,
    endpoint TEXT NOT NULL,
    bucket TEXT NOT NULL,
    region TEXT NOT NULL,
    access_key TEXT NOT NULL,
    secret_key TEXT NOT NULL
);

ALTER TABLE backups ADD COLUMN bucket TEXT NOT NULL DEFAULT '';
ALTER TABLE backups ADD COLUMN object_key TEXT NOT NULL DEFAULT '';
ALTER TABLE backups ADD COLUMN staging_path TEXT NOT NULL DEFAULT '';
ALTER TABLE backups ADD COLUMN cleanup_error TEXT NOT NULL DEFAULT '';
