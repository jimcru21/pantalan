-- The Nodes (see GLOSSARY.md), each with its fixed role. The Node
-- Pantalan is installed on is the first, an App Node, on a fresh install
-- and on an upgrade alike; its ID is the subject its Usage and
-- Notifications already have.
CREATE TABLE nodes (
    id   TEXT PRIMARY KEY,
    role TEXT NOT NULL CHECK (role IN ('app', 'build'))
);

INSERT INTO nodes (id, role) VALUES ('node', 'app');
