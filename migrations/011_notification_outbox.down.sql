DROP INDEX IF EXISTS idx_notifications_outbox_pending;

ALTER TABLE notifications
    DROP COLUMN IF EXISTS next_attempt_at,
    DROP COLUMN IF EXISTS max_attempts,
    DROP COLUMN IF EXISTS attempts,
    DROP COLUMN IF EXISTS priority;
