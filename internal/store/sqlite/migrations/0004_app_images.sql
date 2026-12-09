-- An App's Source may be an Image (build_type 'image'): the image
-- reference it pulls. '' for an App built from a git repository.
ALTER TABLE apps ADD COLUMN image TEXT NOT NULL DEFAULT '';
