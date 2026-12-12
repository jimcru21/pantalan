-- An added Node's last daily upgrade of Docker's packages: the version
-- Docker reported after the last one that worked, when the last ran
-- ('' before the first) and why it failed ('' when it didn't). The Node
-- Pantalan is installed on is never upgraded and keeps all three empty.
ALTER TABLE nodes ADD COLUMN docker_version TEXT NOT NULL DEFAULT '';
ALTER TABLE nodes ADD COLUMN docker_upgraded_at TEXT NOT NULL DEFAULT '';
ALTER TABLE nodes ADD COLUMN docker_upgrade_error TEXT NOT NULL DEFAULT '';
