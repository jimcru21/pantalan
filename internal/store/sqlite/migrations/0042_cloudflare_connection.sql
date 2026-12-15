-- The Cloudflare Connection: one row, or none. The token is kept in
-- plain text, like the GitHub Connections' secrets: the database file is
-- private to the service. The zones and missing permissions, JSON
-- arrays, are what Pantalan learned when it checked the token.
CREATE TABLE cloudflare_connection (
    id                  INTEGER PRIMARY KEY CHECK (id = 1),
    token               TEXT NOT NULL,
    account_id          TEXT NOT NULL,
    account_name        TEXT NOT NULL,
    zones               TEXT NOT NULL, -- [{"id","name"}]
    missing_permissions TEXT NOT NULL  -- ["DNS Edit", ...]
);
