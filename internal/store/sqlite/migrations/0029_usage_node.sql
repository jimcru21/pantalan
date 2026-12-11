-- The Node's Usage (see GLOSSARY.md): its point (subject 'node') holds
-- its CPU, memory and 1-minute load; each of its disks' (subject
-- 'node:' and the disk's path) the disk's used and total bytes.
ALTER TABLE usage_points ADD COLUMN load1 REAL;
ALTER TABLE usage_points ADD COLUMN disk_used INTEGER;
ALTER TABLE usage_points ADD COLUMN disk_total INTEGER;
