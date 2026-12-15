-- The App Node each Project runs on, fixed at its creation: every Project
-- made so far runs on the Node Pantalan is installed on. No foreign key:
-- SQLite can't add one with a default; removing a Node with Projects is
-- refused by the service.
ALTER TABLE projects ADD COLUMN node_id TEXT NOT NULL DEFAULT 'node';

-- The App Node a Deployment ran on, '' until it runs. One that ran so far
-- ran on the Node Pantalan is installed on.
ALTER TABLE deployments ADD COLUMN node_id TEXT NOT NULL DEFAULT 'node';
