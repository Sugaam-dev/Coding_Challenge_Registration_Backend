-- 005_categories_split_payment_submissions.up.sql
-- Adds dynamic challenge_categories, two-stage split payments (initial + selection), and round submissions/judging.

CREATE TABLE IF NOT EXISTS challenge_categories (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    event_id UUID NOT NULL REFERENCES events(id) ON DELETE CASCADE,
    slug VARCHAR(60) NOT NULL UNIQUE,
    name VARCHAR(100) NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    accent_color VARCHAR(30) NOT NULL DEFAULT '#00D4FF',
    sort_order INT NOT NULL DEFAULT 1,
    is_active BOOLEAN NOT NULL DEFAULT TRUE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_challenge_categories_event_sort
    ON challenge_categories (event_id, is_active, sort_order ASC);

ALTER TABLE challenges
    ADD COLUMN IF NOT EXISTS category_id UUID REFERENCES challenge_categories(id) ON DELETE SET NULL;

CREATE INDEX IF NOT EXISTS idx_challenges_category_id
    ON challenges (category_id, is_active, sort_order ASC);

-- Seed categories from existing distinct challenge sectors
INSERT INTO challenge_categories (event_id, slug, name, accent_color, sort_order, is_active)
SELECT DISTINCT ON (LOWER(sector))
    event_id,
    LOWER(REGEXP_REPLACE(TRIM(sector), '[^a-zA-Z0-9]+', '-', 'g')) AS slug,
    INITCAP(TRIM(sector)) AS name,
    accent_color,
    sort_order,
    TRUE
FROM challenges
WHERE TRIM(sector) <> ''
ON CONFLICT (slug) DO NOTHING;

UPDATE challenges c
SET category_id = cat.id
FROM challenge_categories cat
WHERE c.category_id IS NULL
  AND LOWER(c.sector) = LOWER(cat.name);

-- Ensure registration_tiers_json items include initial_fee_inr and selection_fee_inr
UPDATE events
SET registration_tiers_json = (
    SELECT COALESCE(jsonb_agg(
        t || jsonb_build_object(
            'initial_fee_inr', COALESCE((t->>'initial_fee_inr')::int, COALESCE((t->>'fee_inr')::int, 0)),
            'selection_fee_inr', COALESCE((t->>'selection_fee_inr')::int, 0)
        )
    ), '[]'::jsonb)
    FROM jsonb_array_elements(registration_tiers_json) AS t
)
WHERE jsonb_array_length(registration_tiers_json) > 0;

-- Two-stage split payment & selection tracking on registrations
ALTER TABLE registrations
    ADD COLUMN IF NOT EXISTS initial_fee_inr INT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS selection_fee_inr INT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS initial_paid_amount INT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS selection_paid_amount INT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS selection_status VARCHAR(30) NOT NULL DEFAULT 'NONE'
        CHECK (selection_status IN ('NONE', 'SHORTLISTED', 'WAITLISTED', 'NOT_SELECTED', 'FINALIST', 'WINNER'));

UPDATE registrations
SET initial_fee_inr = total_amount,
    initial_paid_amount = CASE WHEN payment_status = 'SUCCESS' THEN total_amount ELSE 0 END
WHERE initial_fee_inr = 0 AND total_amount > 0;

-- Track INITIAL vs SELECTION payment stage on payments and allow 1 SUCCESS per stage
ALTER TABLE payments
    ADD COLUMN IF NOT EXISTS payment_stage VARCHAR(20) NOT NULL DEFAULT 'INITIAL'
        CHECK (payment_stage IN ('INITIAL', 'SELECTION'));

DROP INDEX IF EXISTS uq_successful_payment_per_registration;
CREATE UNIQUE INDEX IF NOT EXISTS uq_successful_payment_per_reg_stage
    ON payments (registration_id, payment_stage)
    WHERE payment_status = 'SUCCESS';

-- Submissions & Judging table for Round 1 & Round 2
CREATE TABLE IF NOT EXISTS submissions (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    registration_id UUID NOT NULL REFERENCES registrations(id) ON DELETE CASCADE,
    round_number INT NOT NULL CHECK (round_number IN (1, 2)),
    title VARCHAR(200) NOT NULL,
    summary TEXT NOT NULL DEFAULT '',
    pitch_url VARCHAR(500) NOT NULL DEFAULT '',
    repo_url VARCHAR(500) NOT NULL DEFAULT '',
    demo_video_url VARCHAR(500) NOT NULL DEFAULT '',
    live_url VARCHAR(500) NOT NULL DEFAULT '',
    setup_notes TEXT NOT NULL DEFAULT '',
    test_results TEXT NOT NULL DEFAULT '',
    review_status VARCHAR(30) NOT NULL DEFAULT 'SUBMITTED'
        CHECK (review_status IN ('SUBMITTED', 'UNDER_REVIEW', 'SHORTLISTED', 'WAITLISTED', 'NOT_SELECTED', 'FINALIST', 'WINNER')),
    score INT CHECK (score IS NULL OR (score >= 0 AND score <= 100)),
    reviewer_notes TEXT NOT NULL DEFAULT '',
    reviewed_by UUID REFERENCES admin_users(id) ON DELETE SET NULL,
    reviewed_at TIMESTAMPTZ,
    submitted_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (registration_id, round_number)
);

CREATE INDEX IF NOT EXISTS idx_submissions_round_status
    ON submissions (round_number, review_status, submitted_at DESC);
