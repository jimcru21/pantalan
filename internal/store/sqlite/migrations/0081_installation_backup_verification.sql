CREATE TABLE installation_backup_verification (
    id INTEGER PRIMARY KEY CHECK (id = 1),
    verifier_public_key BLOB NOT NULL DEFAULT X'',
    verifier_revision INTEGER NOT NULL DEFAULT 0,
    receipt TEXT NOT NULL DEFAULT ''
);

INSERT INTO installation_backup_verification (id) VALUES (1);
