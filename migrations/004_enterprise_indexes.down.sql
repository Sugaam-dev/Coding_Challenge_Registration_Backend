-- 004_enterprise_indexes.down.sql

DROP INDEX IF EXISTS idx_registrations_event_status;
DROP INDEX IF EXISTS idx_notifications_created_at;
