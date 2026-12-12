-- An added Node's setup: the host the Admin reached it at over SSH, the
-- host:port its Node agent connects to, and whether setup has finished.
-- The Node Pantalan is installed on is ready and has neither address.
ALTER TABLE nodes ADD COLUMN address TEXT NOT NULL DEFAULT '';
ALTER TABLE nodes ADD COLUMN agent_address TEXT NOT NULL DEFAULT '';
ALTER TABLE nodes ADD COLUMN state TEXT NOT NULL DEFAULT 'ready' CHECK (state IN ('setting-up', 'ready'));

-- Pantalan's own SSH key, made once for the whole install when first
-- needed: the one row's private key, in OpenSSH PEM form.
CREATE TABLE ssh_key (
    id          INTEGER PRIMARY KEY CHECK (id = 1),
    private_key BLOB NOT NULL
);
