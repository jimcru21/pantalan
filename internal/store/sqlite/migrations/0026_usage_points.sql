-- Usage (see GLOSSARY.md, ADR 0011): one point per App or Database per
-- minute, kept 7 days. A point holds only the measures it has; the rest
-- are NULL. Deleting an App or a Database deletes its points.
CREATE TABLE usage_points (
    subject      TEXT NOT NULL,    -- the App's or the Database's ID
    at           INTEGER NOT NULL, -- the minute, in Unix seconds
    cpu          REAL,             -- CPUs used, on average over the minute
    memory_used  INTEGER,
    memory_limit INTEGER,
    PRIMARY KEY (subject, at)
) WITHOUT ROWID;

CREATE INDEX usage_points_by_time ON usage_points (at);
