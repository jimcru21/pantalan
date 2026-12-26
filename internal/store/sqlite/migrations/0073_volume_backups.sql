CREATE TABLE volume_backups (
    id TEXT PRIMARY KEY NOT NULL,
    app_id TEXT NOT NULL,
    outstanding INTEGER NOT NULL CHECK (outstanding IN (0, 1)),
    record TEXT NOT NULL
);

CREATE INDEX volume_backups_app ON volume_backups (app_id);
CREATE UNIQUE INDEX volume_backups_one_outstanding ON volume_backups (app_id) WHERE outstanding = 1;
