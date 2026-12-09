-- An App's Source may be an Image (build_type 'image'): the image
-- reference it pulls. '' for an App built from a git repository.
ALTER TABLE apps ADD COLUMN image TEXT NOT NULL DEFAULT '';
-- The registry login an Image App pulls with, both '' to pull
-- anonymously. The password is kept as plain text, as env values and the
-- GitHub Connection's private key are.
ALTER TABLE apps ADD COLUMN registry_username TEXT NOT NULL DEFAULT '';
ALTER TABLE apps ADD COLUMN registry_password TEXT NOT NULL DEFAULT '';
