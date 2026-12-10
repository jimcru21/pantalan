-- Notifications (see GLOSSARY.md): the newest 100 are kept. The subject
-- is copied, not referenced, so a Notification outlives what it names.
CREATE TABLE notifications (
    id           TEXT PRIMARY KEY,
    kind         TEXT NOT NULL,
    subject_id   TEXT NOT NULL,
    subject_name TEXT NOT NULL,
    project_id   TEXT NOT NULL DEFAULT '',
    project_name TEXT NOT NULL DEFAULT '',
    message      TEXT NOT NULL,
    seen         INTEGER NOT NULL DEFAULT 0,
    created_at   TEXT NOT NULL
);

-- The hourly limit's lookup: the same kind for the same subject.
CREATE INDEX notifications_by_subject ON notifications (kind, subject_id, created_at);
