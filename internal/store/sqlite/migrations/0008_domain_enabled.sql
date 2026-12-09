-- A Domain can be turned off (see GLOSSARY.md): the proxy stops answering
-- for it, but its hostname stays the App's. Every Domain so far is on.
ALTER TABLE domains ADD COLUMN enabled INTEGER NOT NULL DEFAULT 1;
