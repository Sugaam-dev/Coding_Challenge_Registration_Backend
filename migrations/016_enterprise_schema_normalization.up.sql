-- 016_enterprise_schema_normalization.up.sql
-- Completes full enterprise 3NF/subtype normalization across all 5 overloaded/denormalized schema areas:
--   1. payments             -> payment_refunds (1:N refund history + partial/multi-refund support)
--   2. registrations / teams -> registration_reviews, registration_consents, registration_proposals
--   3. participants         -> participant_academic_profiles, participant_professional_profiles
--   4. events               -> event_contacts (and drops redundant fee/JSONB cache columns)
--   5. otp_verifications    -> pending_signups

-- =====================================================================
-- 1. PAYMENT REFUNDS (1 Payment -> N Refunds)
-- =====================================================================
CREATE TABLE IF NOT EXISTS payment_refunds (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    payment_id UUID NOT NULL REFERENCES payments(id) ON DELETE CASCADE,
    registration_id UUID NOT NULL REFERENCES registrations(id) ON DELETE CASCADE,
    refund_id VARCHAR(100) NOT NULL UNIQUE,
    cf_refund_id VARCHAR(100) NOT NULL DEFAULT '',
    amount INT NOT NULL CHECK (amount > 0),
    currency VARCHAR(10) NOT NULL DEFAULT 'INR',
    refund_status VARCHAR(30) NOT NULL DEFAULT 'PENDING'
        CHECK (refund_status IN ('PENDING', 'SUCCESS', 'FAILED', 'CANCELLED')),
    reason TEXT NOT NULL DEFAULT '',
    initiated_by UUID REFERENCES admin_users(id) ON DELETE SET NULL,
    provider_payload JSONB NOT NULL DEFAULT '{}'::jsonb,
    refunded_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_payment_refunds_payment ON payment_refunds (payment_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_payment_refunds_reg ON payment_refunds (registration_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_payment_refunds_status ON payment_refunds (refund_status)
    WHERE refund_status = 'PENDING';

INSERT INTO payment_refunds (
    payment_id, registration_id, refund_id, amount, currency, refund_status, reason, refunded_at, created_at, updated_at
)
SELECT
    p.id,
    p.registration_id,
    COALESCE(NULLIF(TRIM(p.refund_id), ''), 'REF-LEGACY-' || LEFT(p.id::text, 8)),
    GREATEST(1, COALESCE(NULLIF(p.refund_amount, 0), p.amount)),
    p.currency,
    CASE WHEN p.payment_status = 'REFUNDED' THEN 'SUCCESS' ELSE 'PENDING' END,
    COALESCE(p.failure_reason, ''),
    p.refunded_at,
    COALESCE(p.refunded_at, p.updated_at, NOW()),
    NOW()
FROM payments p
WHERE COALESCE(TRIM(p.refund_id), '') <> '' OR p.payment_status = 'REFUNDED'
ON CONFLICT (refund_id) DO NOTHING;

ALTER TABLE payments
    DROP COLUMN IF EXISTS refund_id,
    DROP COLUMN IF EXISTS refund_amount,
    DROP COLUMN IF EXISTS refunded_at;

-- =====================================================================
-- 2. REGISTRATION REVIEWS, CONSENTS & PROPOSALS
-- =====================================================================
CREATE TABLE IF NOT EXISTS registration_reviews (
    registration_id UUID PRIMARY KEY REFERENCES registrations(id) ON DELETE CASCADE,
    payment_readiness VARCHAR(40) NOT NULL DEFAULT 'SELF_OR_TEAM',
    fee_commitment_accepted BOOLEAN NOT NULL DEFAULT FALSE,
    intent_score INT NOT NULL DEFAULT 0,
    willing_to_pay VARCHAR(20) NOT NULL DEFAULT 'PENDING',
    willingness_note TEXT,
    willingness_requested_at TIMESTAMPTZ,
    willingness_responded_at TIMESTAMPTZ,
    payment_unlocked BOOLEAN NOT NULL DEFAULT FALSE,
    payment_unlocked_at TIMESTAMPTZ,
    payment_unlocked_by UUID REFERENCES admin_users(id) ON DELETE SET NULL,
    payment_due_at TIMESTAMPTZ,
    admin_decision_note TEXT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_reg_reviews_willing ON registration_reviews (willing_to_pay, intent_score DESC);
CREATE INDEX IF NOT EXISTS idx_reg_reviews_due ON registration_reviews (payment_due_at)
    WHERE payment_unlocked = TRUE AND payment_due_at IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_reg_reviews_unlocked_by ON registration_reviews (payment_unlocked_by)
    WHERE payment_unlocked_by IS NOT NULL;

INSERT INTO registration_reviews (
    registration_id, payment_readiness, fee_commitment_accepted, intent_score,
    willing_to_pay, willingness_note, willingness_requested_at, willingness_responded_at,
    payment_unlocked, payment_unlocked_at, payment_unlocked_by, payment_due_at, admin_decision_note,
    created_at, updated_at
)
SELECT
    r.id,
    COALESCE(NULLIF(r.payment_readiness, ''), 'SELF_OR_TEAM'),
    COALESCE(r.fee_commitment_accepted, FALSE),
    COALESCE(r.intent_score, 0),
    COALESCE(NULLIF(r.willing_to_pay, ''), 'PENDING'),
    r.willingness_note,
    r.willingness_requested_at,
    r.willingness_responded_at,
    COALESCE(r.payment_unlocked, FALSE),
    r.payment_unlocked_at,
    r.payment_unlocked_by,
    r.payment_due_at,
    r.admin_decision_note,
    r.created_at,
    r.updated_at
FROM registrations r
ON CONFLICT (registration_id) DO NOTHING;

CREATE TABLE IF NOT EXISTS registration_consents (
    registration_id UUID PRIMARY KEY REFERENCES registrations(id) ON DELETE CASCADE,
    consent_accurate BOOLEAN NOT NULL DEFAULT FALSE,
    consent_rules BOOLEAN NOT NULL DEFAULT FALSE,
    consent_terms BOOLEAN NOT NULL DEFAULT FALSE,
    consent_privacy BOOLEAN NOT NULL DEFAULT FALSE,
    consent_version VARCHAR(30),
    consent_accepted_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

INSERT INTO registration_consents (
    registration_id, consent_accurate, consent_rules, consent_terms, consent_privacy,
    consent_version, consent_accepted_at, created_at, updated_at
)
SELECT
    r.id,
    r.consent_accurate,
    r.consent_rules,
    r.consent_terms,
    r.consent_privacy,
    r.consent_version,
    r.consent_accepted_at,
    r.created_at,
    r.updated_at
FROM registrations r
ON CONFLICT (registration_id) DO NOTHING;

CREATE TABLE IF NOT EXISTS registration_proposals (
    registration_id UUID PRIMARY KEY REFERENCES registrations(id) ON DELETE CASCADE,
    solution_approach TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

INSERT INTO registration_proposals (registration_id, solution_approach, created_at, updated_at)
SELECT
    r.id,
    COALESCE(t.technical_interests, ''),
    r.created_at,
    r.updated_at
FROM registrations r
LEFT JOIN teams t ON t.id = r.team_id
WHERE COALESCE(TRIM(t.technical_interests), '') <> ''
ON CONFLICT (registration_id) DO NOTHING;

ALTER TABLE registrations
    DROP COLUMN IF EXISTS payment_readiness,
    DROP COLUMN IF EXISTS fee_commitment_accepted,
    DROP COLUMN IF EXISTS intent_score,
    DROP COLUMN IF EXISTS willing_to_pay,
    DROP COLUMN IF EXISTS willingness_note,
    DROP COLUMN IF EXISTS willingness_requested_at,
    DROP COLUMN IF EXISTS willingness_responded_at,
    DROP COLUMN IF EXISTS payment_unlocked,
    DROP COLUMN IF EXISTS payment_unlocked_at,
    DROP COLUMN IF EXISTS payment_unlocked_by,
    DROP COLUMN IF EXISTS payment_due_at,
    DROP COLUMN IF EXISTS admin_decision_note,
    DROP COLUMN IF EXISTS consent_accurate,
    DROP COLUMN IF EXISTS consent_rules,
    DROP COLUMN IF EXISTS consent_terms,
    DROP COLUMN IF EXISTS consent_privacy,
    DROP COLUMN IF EXISTS consent_version,
    DROP COLUMN IF EXISTS consent_accepted_at;

ALTER TABLE teams
    DROP COLUMN IF EXISTS technical_interests;

-- =====================================================================
-- 3. PARTICIPANT SUBTYPE PROFILES (Academic & Professional)
-- =====================================================================
CREATE TABLE IF NOT EXISTS participant_academic_profiles (
    participant_id UUID PRIMARY KEY REFERENCES participants(id) ON DELETE CASCADE,
    college_name VARCHAR(200),
    degree VARCHAR(120),
    branch VARCHAR(120),
    current_year_of_study VARCHAR(40),
    graduation_year INT,
    college_city VARCHAR(100),
    college_state VARCHAR(100),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

INSERT INTO participant_academic_profiles (
    participant_id, college_name, degree, branch, current_year_of_study,
    graduation_year, college_city, college_state, created_at, updated_at
)
SELECT
    p.id,
    NULLIF(TRIM(p.college_name), ''),
    NULLIF(TRIM(p.degree), ''),
    NULLIF(TRIM(p.branch), ''),
    NULLIF(TRIM(p.current_year_of_study), ''),
    p.graduation_year,
    NULLIF(TRIM(p.college_city), ''),
    NULLIF(TRIM(p.college_state), ''),
    p.created_at,
    p.updated_at
FROM participants p
WHERE COALESCE(TRIM(p.college_name), '') <> ''
   OR COALESCE(TRIM(p.degree), '') <> ''
   OR COALESCE(TRIM(p.branch), '') <> ''
   OR COALESCE(TRIM(p.current_year_of_study), '') <> ''
   OR p.graduation_year IS NOT NULL
   OR COALESCE(TRIM(p.college_city), '') <> ''
   OR COALESCE(TRIM(p.college_state), '') <> ''
ON CONFLICT (participant_id) DO NOTHING;

CREATE TABLE IF NOT EXISTS participant_professional_profiles (
    participant_id UUID PRIMARY KEY REFERENCES participants(id) ON DELETE CASCADE,
    organisation VARCHAR(200),
    designation VARCHAR(120),
    experience_years NUMERIC(4,1),
    industry_domain VARCHAR(120),
    current_occupation VARCHAR(150),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

INSERT INTO participant_professional_profiles (
    participant_id, organisation, designation, experience_years,
    industry_domain, current_occupation, created_at, updated_at
)
SELECT
    p.id,
    NULLIF(TRIM(p.organisation), ''),
    NULLIF(TRIM(p.designation), ''),
    p.experience_years,
    NULLIF(TRIM(p.industry_domain), ''),
    NULLIF(TRIM(p.current_occupation), ''),
    p.created_at,
    p.updated_at
FROM participants p
WHERE COALESCE(TRIM(p.organisation), '') <> ''
   OR COALESCE(TRIM(p.designation), '') <> ''
   OR p.experience_years IS NOT NULL
   OR COALESCE(TRIM(p.industry_domain), '') <> ''
   OR COALESCE(TRIM(p.current_occupation), '') <> ''
ON CONFLICT (participant_id) DO NOTHING;

ALTER TABLE participants
    DROP COLUMN IF EXISTS college_name,
    DROP COLUMN IF EXISTS degree,
    DROP COLUMN IF EXISTS branch,
    DROP COLUMN IF EXISTS current_year_of_study,
    DROP COLUMN IF EXISTS graduation_year,
    DROP COLUMN IF EXISTS college_city,
    DROP COLUMN IF EXISTS college_state,
    DROP COLUMN IF EXISTS organisation,
    DROP COLUMN IF EXISTS designation,
    DROP COLUMN IF EXISTS experience_years,
    DROP COLUMN IF EXISTS industry_domain,
    DROP COLUMN IF EXISTS current_occupation;

-- =====================================================================
-- 4. EVENT CONTACTS & REMOVAL OF REDUNDANT EVENT CACHE/FEE COLUMNS
-- =====================================================================
CREATE TABLE IF NOT EXISTS event_contacts (
    event_id UUID PRIMARY KEY REFERENCES events(id) ON DELETE CASCADE,
    contact_email VARCHAR(255),
    contact_phone VARCHAR(40),
    social_links_json JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

INSERT INTO event_contacts (event_id, contact_email, contact_phone, social_links_json, created_at, updated_at)
SELECT
    e.id,
    NULLIF(TRIM(e.contact_email), ''),
    NULLIF(TRIM(e.contact_phone), ''),
    COALESCE(e.social_links_json, '{}'::jsonb),
    e.created_at,
    e.updated_at
FROM events e
ON CONFLICT (event_id) DO NOTHING;

ALTER TABLE events
    DROP COLUMN IF EXISTS contact_email,
    DROP COLUMN IF EXISTS contact_phone,
    DROP COLUMN IF EXISTS social_links_json,
    DROP COLUMN IF EXISTS solo_fee_inr,
    DROP COLUMN IF EXISTS team2_fee_inr,
    DROP COLUMN IF EXISTS team4_fee_inr,
    DROP COLUMN IF EXISTS registration_tiers_json,
    DROP COLUMN IF EXISTS timeline_json,
    DROP COLUMN IF EXISTS prizes_json,
    DROP COLUMN IF EXISTS faqs_json;

-- =====================================================================
-- 5. PENDING SIGNUPS (Separated from otp_verifications)
-- =====================================================================
CREATE TABLE IF NOT EXISTS pending_signups (
    email VARCHAR(255) PRIMARY KEY,
    full_name VARCHAR(150) NOT NULL DEFAULT '',
    phone VARCHAR(30) NOT NULL DEFAULT '',
    password_hash TEXT NOT NULL,
    expires_at TIMESTAMPTZ NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_pending_signups_expires ON pending_signups (expires_at);

INSERT INTO pending_signups (email, full_name, phone, password_hash, expires_at, created_at)
SELECT DISTINCT ON (LOWER(email))
    LOWER(email),
    COALESCE(pending_full_name, ''),
    COALESCE(pending_phone, ''),
    pending_password_hash,
    expires_at,
    created_at
FROM otp_verifications
WHERE consumed_at IS NULL
  AND COALESCE(pending_password_hash, '') <> ''
  AND expires_at > NOW()
ORDER BY LOWER(email), created_at DESC
ON CONFLICT (email) DO NOTHING;

ALTER TABLE otp_verifications
    DROP COLUMN IF EXISTS pending_password_hash,
    DROP COLUMN IF EXISTS pending_full_name,
    DROP COLUMN IF EXISTS pending_phone;

-- Attach shared pmrg_set_updated_at trigger across all new tables
DO $$
DECLARE
    tbl TEXT;
BEGIN
    FOREACH tbl IN ARRAY ARRAY[
        'payment_refunds',
        'registration_reviews',
        'registration_consents',
        'registration_proposals',
        'participant_academic_profiles',
        'participant_professional_profiles',
        'event_contacts',
        'pending_signups'
    ]
    LOOP
        IF NOT EXISTS (SELECT 1 FROM pg_trigger WHERE tgname = 'trg_' || tbl || '_updated_at') THEN
            EXECUTE format(
                'CREATE TRIGGER trg_%I_updated_at BEFORE UPDATE ON %I FOR EACH ROW EXECUTE FUNCTION pmrg_set_updated_at()',
                tbl, tbl
            );
        END IF;
    END LOOP;
END $$;
