ALTER TABLE notifications
    ADD COLUMN IF NOT EXISTS priority INTEGER NOT NULL DEFAULT 3,
    ADD COLUMN IF NOT EXISTS attempts INTEGER NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS max_attempts INTEGER NOT NULL DEFAULT 5,
    ADD COLUMN IF NOT EXISTS next_attempt_at TIMESTAMPTZ NOT NULL DEFAULT NOW();

CREATE INDEX IF NOT EXISTS idx_notifications_outbox_pending
    ON notifications (priority ASC, next_attempt_at ASC, created_at ASC)
    WHERE delivery_status = 'QUEUED';
