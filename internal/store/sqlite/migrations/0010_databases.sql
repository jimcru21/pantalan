-- Databases (see GLOSSARY.md). A Database's Internal name is unique
-- among the Apps and Databases of its Project: the UNIQUE constraint
-- covers Databases, and the triggers each kind against the other. A
-- trigger's refusal is told from other errors by its code
-- (SQLITE_CONSTRAINT_TRIGGER), so its message is never shown.
CREATE TABLE databases (
    id            TEXT PRIMARY KEY,
    project_id    TEXT NOT NULL REFERENCES projects (id),
    name          TEXT NOT NULL,
    internal_name TEXT NOT NULL, -- domain.InternalName(name)
    engine        TEXT NOT NULL,
    version       TEXT NOT NULL,
    size          TEXT NOT NULL,
    username      TEXT NOT NULL,
    database_name TEXT NOT NULL,
    password      TEXT NOT NULL,
    state         TEXT NOT NULL,
    error         TEXT NOT NULL DEFAULT '', -- why it failed, while state is 'failed'
    created_at    TEXT NOT NULL,
    UNIQUE (project_id, internal_name)
);

CREATE TRIGGER databases_internal_name_free BEFORE INSERT ON databases
WHEN EXISTS (SELECT 1 FROM apps WHERE project_id = NEW.project_id AND internal_name = NEW.internal_name)
BEGIN
    SELECT RAISE(ABORT, 'an App of the Project has the Internal name');
END;

CREATE TRIGGER apps_internal_name_free_on_insert BEFORE INSERT ON apps
WHEN EXISTS (SELECT 1 FROM databases WHERE project_id = NEW.project_id AND internal_name = NEW.internal_name)
BEGIN
    SELECT RAISE(ABORT, 'a Database of the Project has the Internal name');
END;

CREATE TRIGGER apps_internal_name_free_on_update BEFORE UPDATE OF project_id, internal_name ON apps
WHEN EXISTS (SELECT 1 FROM databases WHERE project_id = NEW.project_id AND internal_name = NEW.internal_name)
BEGIN
    SELECT RAISE(ABORT, 'a Database of the Project has the Internal name');
END;
