-- 013_payment_reconciliation_and_refunds.up.sql
-- Adds REFUNDED status support, webhook SHA-256 deduplication table, refund metadata columns,
-- and an index for the background payment reconciliation worker.

DO $$
DECLARE
    c_name text;
BEGIN
    SELECT conname INTO c_name
    FROM pg_constraint
    WHERE conrelid = 'payments'::regclass
      AND contype = 'c'
      AND pg_get_constraintdef(oid) LIKE '%payment_status%';
    IF c_name IS NOT NULL THEN
        EXECUTE format('ALTER TABLE payments DROP CONSTRAINT %I', c_name);
    END IF;
END $$;

ALTER TABLE payments
    ADD CONSTRAINT payments_payment_status_check
    CHECK (payment_status IN ('CREATED', 'PENDING', 'SUCCESS', 'FAILED', 'CANCELLED', 'EXPIRED', 'REFUNDED'));

DO $$
DECLARE
    c_name text;
BEGIN
    SELECT conname INTO c_name
    FROM pg_constraint
    WHERE conrelid = 'registrations'::regclass
      AND contype = 'c'
      AND pg_get_constraintdef(oid) LIKE '%payment_status%';
    IF c_name IS NOT NULL THEN
        EXECUTE format('ALTER TABLE registrations DROP CONSTRAINT %I', c_name);
    END IF;
END $$;

ALTER TABLE registrations
    ADD CONSTRAINT registrations_payment_status_check
    CHECK (payment_status IN ('CREATED', 'PENDING', 'SUCCESS', 'FAILED', 'CANCELLED', 'EXPIRED', 'REFUNDED'));

ALTER TABLE payments
    ADD COLUMN IF NOT EXISTS refund_id VARCHAR(100),
    ADD COLUMN IF NOT EXISTS refund_amount INT,
    ADD COLUMN IF NOT EXISTS refunded_at TIMESTAMPTZ;

CREATE TABLE IF NOT EXISTS payment_webhook_events (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    provider VARCHAR(40) NOT NULL,
    fingerprint VARCHAR(64) NOT NULL,
    order_id VARCHAR(100) NOT NULL,
    event_type VARCHAR(80) NOT NULL DEFAULT '',
    refund_id VARCHAR(100) NOT NULL DEFAULT '',
    signed_at TIMESTAMPTZ,
    received_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    processed_at TIMESTAMPTZ,
    UNIQUE (provider, fingerprint)
);

CREATE INDEX IF NOT EXISTS idx_payment_webhook_events_order ON payment_webhook_events (order_id);
CREATE INDEX IF NOT EXISTS idx_payments_open_reconcile ON payments (provider, payment_status, created_at)
    WHERE payment_status IN ('CREATED', 'PENDING');
