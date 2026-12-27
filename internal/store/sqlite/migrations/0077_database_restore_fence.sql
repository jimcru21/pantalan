ALTER TABLE databases ADD COLUMN restore_operation TEXT NOT NULL DEFAULT '';
ALTER TABLE databases ADD COLUMN restore_container TEXT NOT NULL DEFAULT '';
ALTER TABLE databases ADD COLUMN restore_generation TEXT NOT NULL DEFAULT '';
ALTER TABLE databases ADD COLUMN restore_before TEXT NOT NULL DEFAULT '';
