-- The daily Backup of each Database: whether it is on, and how many
-- scheduled Backups are kept.
ALTER TABLE databases ADD COLUMN daily_backups INTEGER NOT NULL DEFAULT 1;
ALTER TABLE databases ADD COLUMN keep_backups INTEGER NOT NULL DEFAULT 7;
