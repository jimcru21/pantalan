-- Each Project's Upload limit: the largest file, in MB, the Admin can
-- upload to its phpMyAdmin. Every Project made so far gets the default.
ALTER TABLE projects ADD COLUMN upload_limit_mb INTEGER NOT NULL DEFAULT 512;
