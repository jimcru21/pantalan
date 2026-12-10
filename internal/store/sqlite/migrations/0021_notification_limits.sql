-- When each kind of failure of each subject last made a Notification:
-- the hourly limit reads this, not the kept Notifications, so it holds
-- however many newer ones pushed that Notification out.
CREATE TABLE notification_limits (
    kind        TEXT NOT NULL,
    subject_id  TEXT NOT NULL,
    notified_at TEXT NOT NULL,
    PRIMARY KEY (kind, subject_id)
);

-- The hourly limit's old lookup on the kept Notifications.
DROP INDEX notifications_by_subject;
