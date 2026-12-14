-- SSH keys the Admin saved, which setup can sign in to a server with
-- instead of Pantalan's own (ssh_key): each private key in OpenSSH PEM
-- form, and its public key as one line of authorized_keys.
CREATE TABLE ssh_keys (
    id          TEXT PRIMARY KEY,
    name        TEXT NOT NULL UNIQUE,
    public_key  TEXT NOT NULL,
    private_key BLOB NOT NULL,
    created_at  TEXT NOT NULL
);
