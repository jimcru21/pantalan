ALTER TABLE deployments ADD COLUMN move_node_id TEXT NOT NULL DEFAULT '';

CREATE UNIQUE INDEX pending_app_moves ON deployments (app_id)
    WHERE move_node_id != '' AND status IN ('queued', 'building', 'starting');
