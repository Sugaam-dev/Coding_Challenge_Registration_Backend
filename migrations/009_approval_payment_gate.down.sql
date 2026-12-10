DROP INDEX IF EXISTS idx_registrations_willingness_due;

ALTER TABLE registrations
    DROP COLUMN IF EXISTS admin_decision_note,
    DROP COLUMN IF EXISTS payment_due_at,
    DROP COLUMN IF EXISTS payment_unlocked_by,
    DROP COLUMN IF EXISTS payment_unlocked_at,
    DROP COLUMN IF EXISTS payment_unlocked,
    DROP COLUMN IF EXISTS willingness_responded_at,
    DROP COLUMN IF EXISTS willingness_note,
    DROP COLUMN IF EXISTS willing_to_pay,
    DROP COLUMN IF EXISTS intent_score,
    DROP COLUMN IF EXISTS fee_commitment_accepted,
    DROP COLUMN IF EXISTS payment_readiness;

ALTER TABLE events
    DROP COLUMN IF EXISTS payment_approval_required;
