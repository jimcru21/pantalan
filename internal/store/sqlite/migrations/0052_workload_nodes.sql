-- Backfill the legacy assignment, not the Node of a live Deployment.
-- Serving must keep using the Deployment's actual Node until cutover.
ALTER TABLE apps ADD COLUMN node_id TEXT NOT NULL DEFAULT 'node';
ALTER TABLE databases ADD COLUMN node_id TEXT NOT NULL DEFAULT 'node';

UPDATE apps SET node_id = (
    SELECT COALESCE(NULLIF(projects.node_id, ''), 'node') FROM projects WHERE projects.id = apps.project_id
);
UPDATE databases SET node_id = (
    SELECT COALESCE(NULLIF(projects.node_id, ''), 'node') FROM projects WHERE projects.id = databases.project_id
);
