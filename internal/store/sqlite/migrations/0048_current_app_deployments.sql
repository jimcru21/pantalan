DROP INDEX deployments_by_app;
CREATE INDEX deployments_by_app ON deployments (app_id, created_at DESC, id DESC);
CREATE INDEX active_deployments_by_app ON deployments (app_id, created_at DESC, id DESC)
    WHERE status IN ('queued', 'building', 'starting');

-- Keep an exact total without counting retained history on each poll.
ALTER TABLE apps ADD COLUMN deployment_count INTEGER NOT NULL DEFAULT 0;
UPDATE apps SET deployment_count = (SELECT COUNT(*) FROM deployments WHERE app_id = apps.id);

CREATE TRIGGER deployment_count_insert AFTER INSERT ON deployments BEGIN
    UPDATE apps SET deployment_count = deployment_count + 1 WHERE id = NEW.app_id;
END;
CREATE TRIGGER deployment_count_delete AFTER DELETE ON deployments BEGIN
    UPDATE apps SET deployment_count = deployment_count - 1 WHERE id = OLD.app_id;
END;
CREATE TRIGGER deployment_count_move AFTER UPDATE OF app_id ON deployments WHEN NEW.app_id <> OLD.app_id BEGIN
    UPDATE apps SET deployment_count = deployment_count - 1 WHERE id = OLD.app_id;
    UPDATE apps SET deployment_count = deployment_count + 1 WHERE id = NEW.app_id;
END;
