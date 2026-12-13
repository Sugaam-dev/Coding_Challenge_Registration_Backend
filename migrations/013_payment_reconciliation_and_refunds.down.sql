-- 013_payment_reconciliation_and_refunds.down.sql

DROP INDEX IF EXISTS idx_payments_open_reconcile;
DROP INDEX IF EXISTS idx_payment_webhook_events_order;
DROP TABLE IF EXISTS payment_webhook_events;

ALTER TABLE payments
    DROP COLUMN IF EXISTS refunded_at,
    DROP COLUMN IF EXISTS refund_amount,
    DROP COLUMN IF EXISTS refund_id;
