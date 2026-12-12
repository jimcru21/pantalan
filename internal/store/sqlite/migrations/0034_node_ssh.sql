-- The SSH port and user the Admin gave to reach an added Node, which
-- "Set up again" starts from. The Node Pantalan is installed on has
-- neither.
ALTER TABLE nodes ADD COLUMN ssh_port INTEGER NOT NULL DEFAULT 0;
ALTER TABLE nodes ADD COLUMN ssh_user TEXT NOT NULL DEFAULT '';
