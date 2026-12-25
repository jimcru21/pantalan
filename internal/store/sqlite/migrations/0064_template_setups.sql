CREATE TABLE template_setups (
    project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    id TEXT NOT NULL,
    accepted_at TEXT NOT NULL,
    status TEXT NOT NULL CHECK (status IN ('pending', 'blocked', 'complete', 'abandoned')),
    blocker TEXT NOT NULL DEFAULT '',
    step INTEGER NOT NULL DEFAULT 0,
    plan BLOB NOT NULL,
    PRIMARY KEY (project_id, id)
) WITHOUT ROWID;

CREATE INDEX pending_template_setups ON template_setups(accepted_at) WHERE status = 'pending';
