-- Crashes (see GLOSSARY.md, ADR 0011): kept 7 days, as the Usage points
-- are. Deleting an App or a Database deletes its Crashes.
CREATE TABLE crashes (
    subject       TEXT NOT NULL,    -- the App's or the Database's ID
    at            INTEGER NOT NULL, -- in Unix nanoseconds
    exit_code     INTEGER,          -- NULL when Docker reported none
    out_of_memory INTEGER NOT NULL,
    PRIMARY KEY (subject, at)
) WITHOUT ROWID;

CREATE INDEX crashes_by_time ON crashes (at);
