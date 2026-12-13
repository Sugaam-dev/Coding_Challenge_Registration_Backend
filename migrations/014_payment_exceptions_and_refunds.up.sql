-- 014_payment_exceptions_and_refunds.up.sql
-- Adds payment_exceptions queue table for finance/admin review of mismatches, late settlements, and webhook anomalies.

CREATE TABLE IF NOT EXISTS payment_exceptions (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    payment_id UUID REFERENCES payments(id) ON DELETE SET NULL,
    registration_id UUID REFERENCES registrations(id) ON DELETE SET NULL,
    order_id VARCHAR(100) NOT NULL DEFAULT '',
    evidence_ref VARCHAR(150) NOT NULL DEFAULT '',
    code VARCHAR(80) NOT NULL,
    details TEXT NOT NULL DEFAULT '',
    resolved_at TIMESTAMPTZ,
    resolved_by UUID REFERENCES admin_users(id) ON DELETE SET NULL,
    resolution_note TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_payment_exceptions_open
    ON payment_exceptions (created_at DESC)
    WHERE resolved_at IS NULL;

CREATE INDEX IF NOT EXISTS idx_payment_exceptions_order
    ON payment_exceptions (order_id);
