-- The daily upgrade of an added Node's Docker packages became its Node
-- refresh: its columns are named for it.
ALTER TABLE nodes RENAME COLUMN docker_upgraded_at TO refreshed_at;
ALTER TABLE nodes RENAME COLUMN docker_upgrade_error TO refresh_error;
