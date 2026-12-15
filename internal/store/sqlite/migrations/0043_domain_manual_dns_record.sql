-- 1 for a Domain whose DNS record the Admin kept when adding it, rather
-- than have Pantalan replace the records in conflict with its own.
ALTER TABLE domains ADD COLUMN manual_dns_record INTEGER NOT NULL DEFAULT 0;
