CREATE TABLE ssh_bans (
    id INTEGER PRIMARY KEY CHECK (id = 1),
    state TEXT NOT NULL
);
