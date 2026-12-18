-- Whether a Redis Database keeps its data across restarts; NULL for the
-- other engines, which always do.
ALTER TABLE databases ADD COLUMN persistence INTEGER;
