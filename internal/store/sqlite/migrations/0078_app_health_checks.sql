ALTER TABLE apps ADD COLUMN http_health_timeout_seconds INTEGER NOT NULL DEFAULT 0;
ALTER TABLE apps ADD COLUMN http_health_grace_seconds INTEGER NOT NULL DEFAULT 0;

ALTER TABLE deployments ADD COLUMN http_health_path TEXT NOT NULL DEFAULT '';
ALTER TABLE deployments ADD COLUMN http_health_timeout_seconds INTEGER NOT NULL DEFAULT 0;
ALTER TABLE deployments ADD COLUMN http_health_grace_seconds INTEGER NOT NULL DEFAULT 0;

-- Before snapshots, queued Deployments used the Template path saved on the App.
UPDATE deployments
SET http_health_path = (SELECT http_health_path FROM apps WHERE apps.id = deployments.app_id)
WHERE status = 'queued';
