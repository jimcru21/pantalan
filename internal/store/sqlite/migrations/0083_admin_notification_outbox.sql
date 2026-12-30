-- Queued Admin notifications survive retries, restarts and Dashboard clearing.
CREATE TABLE admin_notification_outbox (
    id TEXT NOT NULL PRIMARY KEY,
    message TEXT NOT NULL,
    created_at TEXT NOT NULL,
    retry_at TEXT NOT NULL DEFAULT ''
);
CREATE INDEX admin_notification_outbox_due ON admin_notification_outbox (retry_at);

-- A rotation event may still be in the installed settings after import, even
-- after its Notification has been cleared or pruned.
CREATE TABLE imported_admin_token_rotations (id TEXT NOT NULL PRIMARY KEY);
