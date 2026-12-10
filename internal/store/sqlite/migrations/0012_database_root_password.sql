-- MariaDB's root password, which Pantalan generates and never hands
-- out; '' for PostgreSQL.
ALTER TABLE databases ADD COLUMN root_password TEXT NOT NULL DEFAULT '';
