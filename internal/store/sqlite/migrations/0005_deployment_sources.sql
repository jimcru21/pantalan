-- Each Deployment records the Source it runs, so rolling back to it runs
-- that Source again after the App's Source changes. An Image
-- Deployment's image reference is its ref.
ALTER TABLE deployments ADD COLUMN build_type TEXT NOT NULL DEFAULT '';
ALTER TABLE deployments ADD COLUMN repo_url TEXT NOT NULL DEFAULT '';
ALTER TABLE deployments ADD COLUMN dockerfile_path TEXT NOT NULL DEFAULT '';
ALTER TABLE deployments ADD COLUMN docker_context TEXT NOT NULL DEFAULT '';
ALTER TABLE deployments ADD COLUMN build_stage TEXT NOT NULL DEFAULT '';
-- Deployments made before this migration take their App's Source as it
-- is now, the best record there is, so they can roll back too.
UPDATE deployments SET (build_type, repo_url, dockerfile_path, docker_context, build_stage) =
    (SELECT build_type, repo_url, dockerfile_path, docker_context, build_stage FROM apps WHERE apps.id = deployments.app_id);
