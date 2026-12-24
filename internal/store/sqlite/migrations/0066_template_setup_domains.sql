ALTER TABLE apps ADD COLUMN http_health_path TEXT NOT NULL DEFAULT '';

-- An accepted Setup owns its names before the worker writes any App resources.
CREATE TABLE template_domain_reservations (
    hostname   TEXT PRIMARY KEY COLLATE NOCASE,
    app_id     TEXT NOT NULL,
    project_id TEXT NOT NULL,
    setup_id   TEXT NOT NULL,
    resource_step INTEGER NOT NULL,
    installing INTEGER NOT NULL DEFAULT 0,
    FOREIGN KEY (project_id, setup_id) REFERENCES template_setups(project_id, id) ON DELETE CASCADE
) WITHOUT ROWID;

CREATE INDEX template_domain_reservations_by_setup ON template_domain_reservations(project_id, setup_id, resource_step);

CREATE TRIGGER domain_is_not_reserved BEFORE INSERT ON domains
WHEN EXISTS (SELECT 1 FROM template_domain_reservations WHERE hostname = NEW.hostname
    AND (NOT installing OR app_id != NEW.app_id))
BEGIN
    SELECT RAISE(ABORT, 'the hostname is reserved by a Template Setup');
END;

CREATE TRIGGER dashboard_domain_is_not_reserved BEFORE INSERT ON dashboard_domain
WHEN EXISTS (SELECT 1 FROM template_domain_reservations WHERE hostname = NEW.hostname)
BEGIN
    SELECT RAISE(ABORT, 'the hostname is reserved by a Template Setup');
END;

CREATE TRIGGER dashboard_domain_change_is_not_reserved BEFORE UPDATE ON dashboard_domain
WHEN EXISTS (SELECT 1 FROM template_domain_reservations WHERE hostname = NEW.hostname)
BEGIN
    SELECT RAISE(ABORT, 'the hostname is reserved by a Template Setup');
END;

CREATE TRIGGER release_template_domain_reservations AFTER UPDATE ON template_setups
WHEN NEW.step > OLD.step OR NEW.status = 'abandoned'
BEGIN
    DELETE FROM template_domain_reservations WHERE project_id = NEW.project_id AND setup_id = NEW.id
        AND (resource_step <= NEW.step OR NEW.status = 'abandoned');
END;
