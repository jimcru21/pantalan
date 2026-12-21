CREATE TABLE app_move_retirements (
    deployment_id TEXT PRIMARY KEY REFERENCES deployments(id) ON DELETE CASCADE,
    hostnames TEXT NOT NULL
);
