-- 004_enterprise_indexes.up.sql
-- Adds performance indexes for admin notifications listing and capacity/status counts.

CREATE INDEX IF NOT EXISTS idx_notifications_created_at
    ON notifications (created_at DESC);

CREATE INDEX IF NOT EXISTS idx_registrations_event_status
    ON registrations (event_id, registration_status);
