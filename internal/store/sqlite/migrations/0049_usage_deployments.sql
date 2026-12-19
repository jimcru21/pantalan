CREATE INDEX deployments_live_since ON deployments (app_id, finished_at)
WHERE status IN ('live', 'superseded');
