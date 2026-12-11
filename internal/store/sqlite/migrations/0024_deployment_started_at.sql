-- When a Deployment left queued; NULL while queued and on one that failed
-- before it started.
ALTER TABLE deployments ADD COLUMN started_at TEXT;
