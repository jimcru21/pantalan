-- An App's Limits, NULL for none: CPUs as a decimal number, memory in
-- whole MB. Existing Apps get none.
ALTER TABLE apps ADD COLUMN cpu_limit REAL;
ALTER TABLE apps ADD COLUMN memory_limit_mb INTEGER;
