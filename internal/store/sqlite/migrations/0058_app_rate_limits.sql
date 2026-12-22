ALTER TABLE apps ADD COLUMN rate_limit_rps INTEGER;
ALTER TABLE apps ADD COLUMN rate_limit_revision INTEGER NOT NULL DEFAULT 0;
ALTER TABLE apps ADD COLUMN rate_limit_burst INTEGER CHECK (
    (rate_limit_rps IS NULL AND rate_limit_burst IS NULL) OR
    (rate_limit_rps IS NOT NULL AND rate_limit_burst IS NOT NULL AND rate_limit_rps > 0 AND rate_limit_burst > 0)
);
