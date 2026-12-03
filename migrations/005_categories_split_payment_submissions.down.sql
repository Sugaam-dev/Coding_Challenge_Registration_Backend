-- 005_categories_split_payment_submissions.down.sql

DROP TABLE IF EXISTS submissions;
DROP INDEX IF EXISTS uq_successful_payment_per_reg_stage;
CREATE UNIQUE INDEX IF NOT EXISTS uq_successful_payment_per_registration
    ON payments (registration_id)
    WHERE payment_status = 'SUCCESS';

ALTER TABLE payments DROP COLUMN IF EXISTS payment_stage;

ALTER TABLE registrations
    DROP COLUMN IF EXISTS selection_status,
    DROP COLUMN IF EXISTS selection_paid_amount,
    DROP COLUMN IF EXISTS initial_paid_amount,
    DROP COLUMN IF EXISTS selection_fee_inr,
    DROP COLUMN IF EXISTS initial_fee_inr;

DROP INDEX IF EXISTS idx_challenges_category_id;
ALTER TABLE challenges DROP COLUMN IF EXISTS category_id;
DROP TABLE IF EXISTS challenge_categories;
