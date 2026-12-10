-- An App's Volumes (see GLOSSARY.md). Each Volume's files are in a
-- Docker volume named after the App's and the Volume's IDs. A removed
-- Volume stays until its files are deleted, after the next Deployment
-- goes live.
CREATE TABLE volumes (
    id         TEXT PRIMARY KEY,
    app_id     TEXT NOT NULL REFERENCES apps (id) ON DELETE CASCADE,
    path       TEXT NOT NULL,
    removed    INTEGER NOT NULL DEFAULT 0,
    created_at TEXT NOT NULL
);
CREATE INDEX volumes_by_app ON volumes (app_id);
