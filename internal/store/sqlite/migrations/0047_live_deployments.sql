-- Polling can find or rule out a live Deployment without scanning history.
CREATE INDEX live_deployments_by_app ON deployments (app_id, created_at DESC, id DESC) WHERE status = 'live';
