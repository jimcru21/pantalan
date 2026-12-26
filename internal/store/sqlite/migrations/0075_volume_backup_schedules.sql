CREATE TABLE volume_backup_schedules (
    app_id TEXT PRIMARY KEY NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    enabled INTEGER NOT NULL DEFAULT 0 CHECK (enabled IN (0, 1)),
    time_utc TEXT NOT NULL DEFAULT '02:00',
    capture_timeout_minutes INTEGER NOT NULL DEFAULT 30,
    configured_at INTEGER NOT NULL DEFAULT 0,
    revision INTEGER NOT NULL DEFAULT 0,
    awaiting_service INTEGER NOT NULL DEFAULT 0 CHECK (awaiting_service IN (0, 1)),
    last_protected_at INTEGER NOT NULL DEFAULT 0,
    stale_notified INTEGER NOT NULL DEFAULT 0 CHECK (stale_notified IN (0, 1))
);

CREATE TABLE volume_backup_slots (
    app_id TEXT NOT NULL REFERENCES volume_backup_schedules(app_id) ON DELETE CASCADE,
    utc_day INTEGER NOT NULL,
    scheduled_at INTEGER NOT NULL,
    status TEXT NOT NULL,
    reason TEXT NOT NULL,
    backup_id TEXT NOT NULL,
    notified INTEGER NOT NULL DEFAULT 0 CHECK (notified IN (0, 1)),
    PRIMARY KEY (app_id, utc_day)
);
CREATE INDEX volume_backup_slots_pending ON volume_backup_slots (app_id, utc_day) WHERE notified = 0;
CREATE INDEX volume_backup_slots_running ON volume_backup_slots (backup_id) WHERE status = 'running';

-- Keep the capture's first outcome even if the Admin retries or deletes its history before the next tick.
CREATE TRIGGER volume_backup_slot_outcome AFTER UPDATE OF record ON volume_backups
WHEN json_extract(NEW.record, '$.origin') = 'scheduled'
    AND (json_extract(NEW.record, '$.status') != 'running' OR json_extract(NEW.record, '$.phase') = 'recovering')
BEGIN
    UPDATE volume_backup_slots SET
        status = CASE json_extract(NEW.record, '$.status')
            WHEN 'protected' THEN 'protected'
            WHEN 'missed' THEN 'missed'
            WHEN 'skipped' THEN 'skipped'
            ELSE 'failed' END,
        reason = coalesce(json_extract(NEW.record, '$.error'), json_extract(NEW.record, '$.recovery_error'), '')
    WHERE backup_id = NEW.id AND status = 'running';
END;

-- A successful receipt remains evidence after the Admin removes its history entry.
INSERT INTO volume_backup_schedules (app_id, last_protected_at)
SELECT b.app_id, max(unixepoch(json_extract(b.record, '$.completed_at')))
FROM volume_backups AS b JOIN apps ON apps.id = b.app_id
WHERE json_extract(b.record, '$.status') = 'protected' AND unixepoch(json_extract(b.record, '$.completed_at')) IS NOT NULL
GROUP BY b.app_id;

CREATE TRIGGER volume_backup_receipt_insert AFTER INSERT ON volume_backups
WHEN json_extract(NEW.record, '$.status') = 'protected' AND unixepoch(json_extract(NEW.record, '$.completed_at')) IS NOT NULL
BEGIN
    INSERT INTO volume_backup_schedules (app_id, last_protected_at)
    SELECT id, unixepoch(json_extract(NEW.record, '$.completed_at')) FROM apps WHERE id = NEW.app_id
    ON CONFLICT(app_id) DO UPDATE SET last_protected_at = excluded.last_protected_at, stale_notified = 0
    WHERE excluded.last_protected_at > volume_backup_schedules.last_protected_at;
END;

CREATE TRIGGER volume_backup_receipt_update AFTER UPDATE OF record ON volume_backups
WHEN json_extract(NEW.record, '$.status') = 'protected' AND unixepoch(json_extract(NEW.record, '$.completed_at')) IS NOT NULL
BEGIN
    INSERT INTO volume_backup_schedules (app_id, last_protected_at)
    SELECT id, unixepoch(json_extract(NEW.record, '$.completed_at')) FROM apps WHERE id = NEW.app_id
    ON CONFLICT(app_id) DO UPDATE SET last_protected_at = excluded.last_protected_at, stale_notified = 0
    WHERE excluded.last_protected_at > volume_backup_schedules.last_protected_at;
END;
