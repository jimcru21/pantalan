-- An App's run state: 'stopped' once the Admin stops it, 'running'
-- again on Start or once a new Deployment goes live.
ALTER TABLE apps ADD COLUMN run_state TEXT NOT NULL DEFAULT 'running';
