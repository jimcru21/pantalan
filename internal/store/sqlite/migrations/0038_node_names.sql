-- Each Node's Node name (see GLOSSARY.md), unique among Nodes without
-- regard to case: what the Dashboard showed until now, the hostname its
-- Node agent reported, else the address the Admin gave. The Node
-- Pantalan is installed on is named by its own hostname when Pantalan
-- starts, as only Pantalan knows it.
ALTER TABLE nodes ADD COLUMN name TEXT NOT NULL DEFAULT '' COLLATE NOCASE;
UPDATE nodes SET name = CASE WHEN hostname != '' THEN hostname ELSE address END;
CREATE UNIQUE INDEX nodes_name ON nodes (name) WHERE name != '';
