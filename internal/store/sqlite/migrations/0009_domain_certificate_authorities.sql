-- A Domain's Certificate authority (see GLOSSARY.md, ADR 0006): none,
-- letsencrypt or letsencrypt-staging. Every Domain so far gets letsencrypt.
ALTER TABLE domains ADD COLUMN certificate_authority TEXT NOT NULL DEFAULT 'letsencrypt';
