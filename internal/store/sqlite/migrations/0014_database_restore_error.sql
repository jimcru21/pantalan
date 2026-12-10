-- Why a Database's last restore failed, if it did.
ALTER TABLE databases ADD COLUMN restore_error TEXT NOT NULL DEFAULT '';
