ALTER TABLE databases ADD COLUMN first_start_pending INTEGER NOT NULL DEFAULT 0;
ALTER TABLE template_setups ADD COLUMN database_blocker TEXT NOT NULL DEFAULT '';
