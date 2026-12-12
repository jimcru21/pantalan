-- An added Node's Node agent proves itself with a secret made for that
-- Node; only the secret's SHA-256 is kept. The Node Pantalan is installed
-- on has none. hostname is the one the Node agent last reported.
ALTER TABLE nodes ADD COLUMN hostname TEXT NOT NULL DEFAULT '';
ALTER TABLE nodes ADD COLUMN secret_sha256 TEXT;
CREATE UNIQUE INDEX nodes_secret_sha256 ON nodes (secret_sha256);
