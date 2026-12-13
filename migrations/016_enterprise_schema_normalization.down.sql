-- 016_enterprise_schema_normalization.down.sql
-- Reverses migration 016 cleanly if rollback is ever required.

ALTER TABLE otp_verifications
    ADD COLUMN IF NOT EXISTS pending_password_hash TEXT,
    ADD COLUMN IF NOT EXISTS pending_full_name VARCHAR(150),
    ADD COLUMN IF NOT EXISTS pending_phone VARCHAR(30);

DROP TABLE IF EXISTS pending_signups;

ALTER TABLE events
    ADD COLUMN IF NOT EXISTS contact_email VARCHAR(255),
    ADD COLUMN IF NOT EXISTS contact_phone VARCHAR(40),
    ADD COLUMN IF NOT EXISTS social_links_json JSONB NOT NULL DEFAULT '{}'::jsonb,
    ADD COLUMN IF NOT EXISTS solo_fee_inr INT NOT NULL DEFAULT 999,
    ADD COLUMN IF NOT EXISTS team2_fee_inr INT NOT NULL DEFAULT 1499,
    ADD COLUMN IF NOT EXISTS team4_fee_inr INT NOT NULL DEFAULT 1999,
    ADD COLUMN IF NOT EXISTS registration_tiers_json JSONB NOT NULL DEFAULT '[]'::jsonb,
    ADD COLUMN IF NOT EXISTS timeline_json JSONB NOT NULL DEFAULT '[]'::jsonb,
    ADD COLUMN IF NOT EXISTS prizes_json JSONB NOT NULL DEFAULT '[]'::jsonb,
    ADD COLUMN IF NOT EXISTS faqs_json JSONB NOT NULL DEFAULT '[]'::jsonb;

DROP TABLE IF EXISTS event_contacts;

ALTER TABLE participants
    ADD COLUMN IF NOT EXISTS college_name VARCHAR(200),
    ADD COLUMN IF NOT EXISTS degree VARCHAR(120),
    ADD COLUMN IF NOT EXISTS branch VARCHAR(120),
    ADD COLUMN IF NOT EXISTS current_year_of_study VARCHAR(40),
    ADD COLUMN IF NOT EXISTS graduation_year INT,
    ADD COLUMN IF NOT EXISTS college_city VARCHAR(100),
    ADD COLUMN IF NOT EXISTS college_state VARCHAR(100),
    ADD COLUMN IF NOT EXISTS organisation VARCHAR(200),
    ADD COLUMN IF NOT EXISTS designation VARCHAR(120),
    ADD COLUMN IF NOT EXISTS experience_years NUMERIC(4,1),
    ADD COLUMN IF NOT EXISTS industry_domain VARCHAR(120),
    ADD COLUMN IF NOT EXISTS current_occupation VARCHAR(150);

DROP TABLE IF EXISTS participant_professional_profiles;
DROP TABLE IF EXISTS participant_academic_profiles;

ALTER TABLE teams
    ADD COLUMN IF NOT EXISTS technical_interests TEXT;

ALTER TABLE registrations
    ADD COLUMN IF NOT EXISTS payment_readiness VARCHAR(40) NOT NULL DEFAULT 'SELF_OR_TEAM',
    ADD COLUMN IF NOT EXISTS fee_commitment_accepted BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS intent_score INT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS willing_to_pay VARCHAR(20) NOT NULL DEFAULT 'PENDING',
    ADD COLUMN IF NOT EXISTS willingness_note TEXT,
    ADD COLUMN IF NOT EXISTS willingness_requested_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS willingness_responded_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS payment_unlocked BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS payment_unlocked_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS payment_unlocked_by UUID REFERENCES admin_users(id) ON DELETE SET NULL,
    ADD COLUMN IF NOT EXISTS payment_due_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS admin_decision_note TEXT,
    ADD COLUMN IF NOT EXISTS consent_accurate BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS consent_rules BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS consent_terms BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS consent_privacy BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS consent_version VARCHAR(30),
    ADD COLUMN IF NOT EXISTS consent_accepted_at TIMESTAMPTZ;

DROP TABLE IF EXISTS registration_proposals;
DROP TABLE IF EXISTS registration_consents;
DROP TABLE IF EXISTS registration_reviews;

ALTER TABLE payments
    ADD COLUMN IF NOT EXISTS refund_id VARCHAR(100),
    ADD COLUMN IF NOT EXISTS refund_amount INT,
    ADD COLUMN IF NOT EXISTS refunded_at TIMESTAMPTZ;

DROP TABLE IF EXISTS payment_refunds;
