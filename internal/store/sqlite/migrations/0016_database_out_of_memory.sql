-- When the kernel last killed something in a Database's container for
-- running out of memory, while the Admin hasn't dismissed it or changed
-- the Size since; '' for none.
ALTER TABLE databases ADD COLUMN out_of_memory_at TEXT NOT NULL DEFAULT '';
