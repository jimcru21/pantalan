-- The App of a Domain whose Certificate failed, so its Notification
-- links to the App's page.
ALTER TABLE notifications ADD COLUMN app_id TEXT NOT NULL DEFAULT '';
