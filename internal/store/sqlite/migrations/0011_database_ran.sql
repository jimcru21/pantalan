-- Whether a Database has ever been running: until then, Start may wipe
-- its half-initialised volume and begin again.
ALTER TABLE databases ADD COLUMN ran INTEGER NOT NULL DEFAULT 0;
