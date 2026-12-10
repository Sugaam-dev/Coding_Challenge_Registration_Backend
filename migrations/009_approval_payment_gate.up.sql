ALTER TABLE events
ADD COLUMN IF NOT EXISTS payment_approval_required BOOLEAN NOT NULL DEFAULT TRUE;

DO $$
DECLARE
    c_name text;
BEGIN
    SELECT conname INTO c_name
    FROM pg_constraint
    WHERE conrelid = 'registrations'::regclass
      AND contype = 'c'
      AND pg_get_constraintdef(oid) LIKE '%registration_status%';
    IF c_name IS NOT NULL THEN
        EXECUTE format('ALTER TABLE registrations DROP CONSTRAINT %I', c_name);
    END IF;
END $$;

ALTER TABLE registrations
    ADD CONSTRAINT registrations_registration_status_check
    CHECK (registration_status IN (
        'DRAFT',
        'UNDER_REVIEW',
        'PAYMENT_ELIGIBLE',
        'PAYMENT_EXPIRED',
        'WAITLISTED',
        'REJECTED',
        'PENDING_PAYMENT',
        'PAYMENT_PROCESSING',
        'CONFIRMED',
        'CANCELLED',
        'EXPIRED'
    ));

ALTER TABLE registrations
    ADD COLUMN IF NOT EXISTS payment_readiness VARCHAR(40) NOT NULL DEFAULT 'SELF_OR_TEAM',
    ADD COLUMN IF NOT EXISTS fee_commitment_accepted BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS intent_score INT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS willing_to_pay VARCHAR(20) NOT NULL DEFAULT 'PENDING',
    ADD COLUMN IF NOT EXISTS willingness_note TEXT,
    ADD COLUMN IF NOT EXISTS willingness_responded_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS payment_unlocked BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS payment_unlocked_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS payment_unlocked_by UUID REFERENCES admin_users(id) ON DELETE SET NULL,
    ADD COLUMN IF NOT EXISTS payment_due_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS admin_decision_note TEXT;

UPDATE registrations
SET payment_unlocked = TRUE,
    willing_to_pay = 'YES',
    fee_commitment_accepted = TRUE
WHERE registration_status = 'CONFIRMED';

CREATE INDEX IF NOT EXISTS idx_registrations_willingness_due
    ON registrations (event_id, registration_status, willing_to_pay, payment_due_at);
