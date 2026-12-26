CREATE TABLE installation_recovery (
    id INTEGER PRIMARY KEY CHECK (id = 1),
    generation TEXT NOT NULL CHECK (generation <> ''),
    state TEXT NOT NULL
);
