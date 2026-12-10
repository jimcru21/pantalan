-- When the kernel last killed something in an App's container for
-- running out of memory, while the Admin hasn't dismissed it and no new
-- Deployment has gone live since; '' for none.
ALTER TABLE apps ADD COLUMN out_of_memory_at TEXT NOT NULL DEFAULT '';
