-- 001_initial_schema.up.sql
-- Complete relational PostgreSQL schema for PMRG Code for Society Challenge

CREATE EXTENSION IF NOT EXISTS "pgcrypto";

-- 1. Users (Participants)
CREATE TABLE users (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    email VARCHAR(255) NOT NULL UNIQUE,
    full_name VARCHAR(150),
    phone VARCHAR(30),
    email_verified BOOLEAN NOT NULL DEFAULT FALSE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX idx_users_email ON users (LOWER(email));

-- 2. User Sessions (Refresh Token Rotation + Family Reuse Detection)
CREATE TABLE user_sessions (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    refresh_token_hash VARCHAR(128) NOT NULL UNIQUE,
    session_family_id UUID NOT NULL,
    user_agent TEXT,
    ip_address VARCHAR(64),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    last_activity TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    expires_at TIMESTAMPTZ NOT NULL,
    revoked_at TIMESTAMPTZ,
    revoked_reason VARCHAR(100)
);

CREATE INDEX idx_user_sessions_user_id ON user_sessions (user_id);
CREATE INDEX idx_user_sessions_family_id ON user_sessions (session_family_id);
CREATE INDEX idx_user_sessions_expires_at ON user_sessions (expires_at);

-- 3. OTP Verifications
CREATE TABLE otp_verifications (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    email VARCHAR(255) NOT NULL,
    purpose VARCHAR(50) NOT NULL DEFAULT 'participant_login', -- participant_login, admin_mfa
    otp_hash VARCHAR(128) NOT NULL,
    attempts INT NOT NULL DEFAULT 0,
    max_attempts INT NOT NULL DEFAULT 5,
    expires_at TIMESTAMPTZ NOT NULL,
    consumed_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    ip_address VARCHAR(64)
);

CREATE INDEX idx_otp_email_purpose ON otp_verifications (LOWER(email), purpose, created_at DESC);

-- 4. Admin Users & Sessions
CREATE TABLE admin_users (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    email VARCHAR(255) NOT NULL UNIQUE,
    full_name VARCHAR(150) NOT NULL,
    password_hash TEXT NOT NULL, -- Argon2id encoded hash
    role VARCHAR(40) NOT NULL CHECK (role IN ('super_admin', 'event_manager', 'finance_manager', 'read_only_analyst')),
    is_active BOOLEAN NOT NULL DEFAULT TRUE,
    mfa_enabled BOOLEAN NOT NULL DEFAULT FALSE,
    last_login_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE admin_sessions (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    admin_user_id UUID NOT NULL REFERENCES admin_users(id) ON DELETE CASCADE,
    refresh_token_hash VARCHAR(128) NOT NULL UNIQUE,
    session_family_id UUID NOT NULL,
    user_agent TEXT,
    ip_address VARCHAR(64),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    last_activity TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    expires_at TIMESTAMPTZ NOT NULL,
    revoked_at TIMESTAMPTZ,
    revoked_reason VARCHAR(100)
);

CREATE INDEX idx_admin_sessions_admin_id ON admin_sessions (admin_user_id);

-- 5. Events
CREATE TABLE events (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    slug VARCHAR(100) NOT NULL UNIQUE,
    name VARCHAR(200) NOT NULL,
    organiser VARCHAR(150) NOT NULL,
    tagline VARCHAR(255) NOT NULL,
    description TEXT NOT NULL,
    is_registration_open BOOLEAN NOT NULL DEFAULT TRUE,
    registration_capacity INT, -- NULL means unlimited/not capped yet
    registration_deadline TIMESTAMPTZ,
    event_start_date TIMESTAMPTZ,
    finale_date TIMESTAMPTZ,
    finale_venue TEXT,
    solo_fee_inr INT NOT NULL DEFAULT 999,
    team2_fee_inr INT NOT NULL DEFAULT 1499,
    team4_fee_inr INT NOT NULL DEFAULT 1999,
    prize_pool_total_inr INT NOT NULL DEFAULT 100000,
    prize_pool_confirmed BOOLEAN NOT NULL DEFAULT FALSE,
    prizes_json JSONB NOT NULL DEFAULT '[]'::jsonb,
    faqs_json JSONB NOT NULL DEFAULT '[]'::jsonb,
    contact_email VARCHAR(255),
    contact_phone VARCHAR(40),
    social_links_json JSONB NOT NULL DEFAULT '{}'::jsonb,
    announcement_banner TEXT,
    refund_policy TEXT,
    terms_version VARCHAR(30) NOT NULL DEFAULT 'v1.0',
    privacy_version VARCHAR(30) NOT NULL DEFAULT 'v1.0',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- 6. Event Settings (Key-value extensible configuration)
CREATE TABLE event_settings (
    key VARCHAR(100) PRIMARY KEY,
    value JSONB NOT NULL,
    updated_by UUID REFERENCES admin_users(id) ON DELETE SET NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- 7. Challenges
CREATE TABLE challenges (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    event_id UUID NOT NULL REFERENCES events(id) ON DELETE CASCADE,
    slug VARCHAR(60) NOT NULL UNIQUE,
    code VARCHAR(20) NOT NULL,
    sector VARCHAR(60) NOT NULL,
    title VARCHAR(255) NOT NULL,
    short_summary TEXT NOT NULL,
    problem_statement TEXT NOT NULL,
    what_to_build JSONB NOT NULL DEFAULT '[]'::jsonb,
    expected_features JSONB NOT NULL DEFAULT '[]'::jsonb,
    live_demo_scenario JSONB NOT NULL DEFAULT '{}'::jsonb,
    expected_social_impact TEXT NOT NULL,
    important_notes TEXT,
    deliverables JSONB NOT NULL DEFAULT '[]'::jsonb,
    accent_color VARCHAR(30) NOT NULL DEFAULT '#4263FF',
    sort_order INT NOT NULL DEFAULT 1,
    is_active BOOLEAN NOT NULL DEFAULT TRUE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- 8. Teams
CREATE TABLE teams (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    event_id UUID NOT NULL REFERENCES events(id) ON DELETE CASCADE,
    name VARCHAR(150) NOT NULL,
    primary_languages JSONB NOT NULL DEFAULT '[]'::jsonb,
    technical_skills JSONB NOT NULL DEFAULT '[]'::jsonb,
    tech_stack JSONB NOT NULL DEFAULT '[]'::jsonb,
    github_url VARCHAR(500),
    linkedin_url VARCHAR(500),
    technical_interests TEXT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- 9. Registrations
CREATE TABLE registrations (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    registration_code VARCHAR(40) NOT NULL UNIQUE,
    event_id UUID NOT NULL REFERENCES events(id) ON DELETE RESTRICT,
    challenge_id UUID NOT NULL REFERENCES challenges(id) ON DELETE RESTRICT,
    registration_type VARCHAR(20) NOT NULL CHECK (registration_type IN ('solo', 'team_2', 'team_4')),
    team_size INT NOT NULL CHECK (team_size IN (1, 2, 4)),
    team_id UUID REFERENCES teams(id) ON DELETE SET NULL,
    team_name VARCHAR(150),
    team_leader_user_id UUID NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    team_leader_email VARCHAR(255) NOT NULL,
    total_amount INT NOT NULL, -- Stored in INR integer (e.g. 999, 1499, 1999)
    currency VARCHAR(10) NOT NULL DEFAULT 'INR',
    registration_status VARCHAR(30) NOT NULL DEFAULT 'DRAFT'
        CHECK (registration_status IN ('DRAFT', 'PENDING_PAYMENT', 'PAYMENT_PROCESSING', 'CONFIRMED', 'CANCELLED', 'EXPIRED')),
    payment_status VARCHAR(30) NOT NULL DEFAULT 'CREATED'
        CHECK (payment_status IN ('CREATED', 'PENDING', 'SUCCESS', 'FAILED', 'CANCELLED', 'EXPIRED')),
    consent_accurate BOOLEAN NOT NULL DEFAULT FALSE,
    consent_rules BOOLEAN NOT NULL DEFAULT FALSE,
    consent_terms BOOLEAN NOT NULL DEFAULT FALSE,
    consent_privacy BOOLEAN NOT NULL DEFAULT FALSE,
    consent_version VARCHAR(30),
    consent_accepted_at TIMESTAMPTZ,
    confirmed_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX idx_registrations_leader_user ON registrations (team_leader_user_id);
CREATE INDEX idx_registrations_leader_email ON registrations (LOWER(team_leader_email));
CREATE INDEX idx_registrations_status ON registrations (registration_status, payment_status);
CREATE INDEX idx_registrations_challenge ON registrations (challenge_id);
CREATE INDEX idx_registrations_created_at ON registrations (created_at DESC);

-- Prevent a leader from creating multiple concurrent active/confirmed registrations for the same event
CREATE UNIQUE INDEX uq_active_registration_per_leader_event
    ON registrations (event_id, LOWER(team_leader_email))
    WHERE registration_status IN ('CONFIRMED', 'PAYMENT_PROCESSING');

-- 10. Participants
CREATE TABLE participants (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    registration_id UUID NOT NULL REFERENCES registrations(id) ON DELETE CASCADE,
    user_id UUID REFERENCES users(id) ON DELETE SET NULL,
    full_name VARCHAR(150) NOT NULL,
    email VARCHAR(255) NOT NULL,
    phone VARCHAR(30) NOT NULL,
    participant_category VARCHAR(50) NOT NULL CHECK (participant_category IN (
        'college_student', 'recent_graduate', 'working_professional', 'freelancer', 'other'
    )),
    college_name VARCHAR(200),
    degree VARCHAR(120),
    branch VARCHAR(120),
    current_year_of_study VARCHAR(40),
    graduation_year INT,
    college_city VARCHAR(100),
    college_state VARCHAR(100),
    organisation VARCHAR(200),
    designation VARCHAR(120),
    experience_years NUMERIC(4,1),
    industry_domain VARCHAR(120),
    current_occupation VARCHAR(150),
    primary_skills JSONB NOT NULL DEFAULT '[]'::jsonb,
    technical_background TEXT,
    portfolio_url VARCHAR(500),
    github_url VARCHAR(500),
    linkedin_url VARCHAR(500),
    city VARCHAR(100) NOT NULL,
    state VARCHAR(100) NOT NULL,
    country VARCHAR(100) NOT NULL DEFAULT 'India',
    is_team_leader BOOLEAN NOT NULL DEFAULT FALSE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE UNIQUE INDEX uq_participant_email_per_registration ON participants (registration_id, LOWER(email));
CREATE INDEX idx_participants_email ON participants (LOWER(email));
CREATE INDEX idx_participants_state ON participants (state);
CREATE INDEX idx_participants_category ON participants (participant_category);

-- 11. Registration Drafts (Abandoned Registration Recovery)
CREATE TABLE registration_drafts (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    draft_token VARCHAR(128) NOT NULL UNIQUE,
    user_id UUID REFERENCES users(id) ON DELETE CASCADE,
    email VARCHAR(255) NOT NULL,
    event_id UUID NOT NULL REFERENCES events(id) ON DELETE CASCADE,
    current_step INT NOT NULL DEFAULT 1,
    registration_type VARCHAR(20),
    challenge_id UUID REFERENCES challenges(id) ON DELETE SET NULL,
    payload_json JSONB NOT NULL DEFAULT '{}'::jsonb,
    linked_registration_id UUID REFERENCES registrations(id) ON DELETE SET NULL,
    status VARCHAR(30) NOT NULL DEFAULT 'ACTIVE' CHECK (status IN ('ACTIVE', 'SUBMITTED', 'EXPIRED')),
    expires_at TIMESTAMPTZ NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE UNIQUE INDEX uq_active_draft_per_email_event
    ON registration_drafts (event_id, LOWER(email))
    WHERE status = 'ACTIVE';
CREATE INDEX idx_drafts_expires_at ON registration_drafts (expires_at);

-- 12. Payments
CREATE TABLE payments (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    registration_id UUID NOT NULL REFERENCES registrations(id) ON DELETE CASCADE,
    order_id VARCHAR(100) NOT NULL UNIQUE,
    transaction_id VARCHAR(150),
    amount INT NOT NULL,
    currency VARCHAR(10) NOT NULL DEFAULT 'INR',
    provider VARCHAR(40) NOT NULL, -- dummy, cashfree
    payment_status VARCHAR(30) NOT NULL DEFAULT 'CREATED'
        CHECK (payment_status IN ('CREATED', 'PENDING', 'SUCCESS', 'FAILED', 'CANCELLED', 'EXPIRED')),
    provider_reference VARCHAR(200),
    provider_session_id VARCHAR(200),
    failure_reason TEXT,
    verified_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX idx_payments_registration_id ON payments (registration_id);
CREATE INDEX idx_payments_status ON payments (payment_status);

-- Only one successful payment allowed per registration
CREATE UNIQUE INDEX uq_successful_payment_per_registration
    ON payments (registration_id)
    WHERE payment_status = 'SUCCESS';

-- 13. Payment Attempts (Immutable attempt & webhook log)
CREATE TABLE payment_attempts (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    payment_id UUID NOT NULL REFERENCES payments(id) ON DELETE CASCADE,
    registration_id UUID NOT NULL REFERENCES registrations(id) ON DELETE CASCADE,
    attempt_number INT NOT NULL DEFAULT 1,
    provider VARCHAR(40) NOT NULL,
    status VARCHAR(30) NOT NULL,
    request_payload JSONB NOT NULL DEFAULT '{}'::jsonb,
    response_payload JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX idx_payment_attempts_payment_id ON payment_attempts (payment_id);

-- 14. Registration Status History
CREATE TABLE registration_status_history (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    registration_id UUID NOT NULL REFERENCES registrations(id) ON DELETE CASCADE,
    from_status VARCHAR(30),
    to_status VARCHAR(30) NOT NULL,
    changed_by_type VARCHAR(30) NOT NULL, -- system, user, admin, webhook
    changed_by_id UUID,
    reason TEXT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX idx_reg_status_history_reg_id ON registration_status_history (registration_id, created_at DESC);

-- 15. Notifications
CREATE TABLE notifications (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    recipient_email VARCHAR(255) NOT NULL,
    recipient_name VARCHAR(150),
    template_key VARCHAR(80) NOT NULL,
    subject VARCHAR(255) NOT NULL,
    body_text TEXT NOT NULL,
    body_html TEXT,
    provider VARCHAR(40) NOT NULL, -- console, smtp
    delivery_status VARCHAR(30) NOT NULL DEFAULT 'LOGGED_DEV'
        CHECK (delivery_status IN ('QUEUED', 'SENT', 'FAILED', 'LOGGED_DEV')),
    error_message TEXT,
    metadata JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    sent_at TIMESTAMPTZ
);

CREATE INDEX idx_notifications_email ON notifications (LOWER(recipient_email), created_at DESC);

-- 16. Audit Logs
CREATE TABLE audit_logs (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    actor_type VARCHAR(30) NOT NULL, -- admin, user, system
    actor_id UUID,
    actor_email VARCHAR(255),
    action VARCHAR(100) NOT NULL,
    resource_type VARCHAR(80) NOT NULL,
    resource_id VARCHAR(120),
    details JSONB NOT NULL DEFAULT '{}'::jsonb,
    ip_address VARCHAR(64),
    user_agent TEXT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX idx_audit_logs_created_at ON audit_logs (created_at DESC);
CREATE INDEX idx_audit_logs_actor ON audit_logs (actor_type, actor_id);

-- 17. Idempotency Records
CREATE TABLE idempotency_records (
    key VARCHAR(200) PRIMARY KEY,
    scope VARCHAR(100) NOT NULL,
    request_hash VARCHAR(128) NOT NULL,
    response_status INT NOT NULL,
    response_body JSONB NOT NULL,
    expires_at TIMESTAMPTZ NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX idx_idempotency_expires_at ON idempotency_records (expires_at);

-- 18. Analytics Events (Privacy-preserving funnel & page telemetry)
CREATE TABLE analytics_events (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    event_name VARCHAR(80) NOT NULL,
    session_fingerprint VARCHAR(128),
    page_path VARCHAR(255),
    challenge_slug VARCHAR(60),
    registration_type VARCHAR(20),
    metadata JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX idx_analytics_events_name_time ON analytics_events (event_name, created_at DESC);

-- 19. Contact Inquiries
CREATE TABLE contact_inquiries (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    name VARCHAR(150) NOT NULL,
    email VARCHAR(255) NOT NULL,
    subject VARCHAR(200) NOT NULL,
    message TEXT NOT NULL,
    status VARCHAR(30) NOT NULL DEFAULT 'NEW',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
