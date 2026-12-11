-- Traffic (see GLOSSARY.md): an App's requests in the minute, those
-- answered 5xx, and their p95 in ms (NULL with no request). All NULL
-- for a Database, or an App the proxy has no route for.
ALTER TABLE usage_points ADD COLUMN requests INTEGER;
ALTER TABLE usage_points ADD COLUMN errors INTEGER;
ALTER TABLE usage_points ADD COLUMN p95_ms INTEGER;
