CREATE TABLE volume_capture (
    app_id TEXT PRIMARY KEY NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    node_id TEXT NOT NULL,
    pending INTEGER NOT NULL CHECK (pending IN (0, 1)),
    status TEXT NOT NULL
);
