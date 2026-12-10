-- The Notification Webhook (see GLOSSARY.md): one URL, or no row.
CREATE TABLE notification_webhook (
    id  INTEGER PRIMARY KEY CHECK (id = 1),
    url TEXT NOT NULL
);
