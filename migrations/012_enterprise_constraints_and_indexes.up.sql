-- 012_enterprise_constraints_and_indexes.up.sql
-- Hardens unique active registration constraints, account lockouts, inquiry status CHECK,
-- trigram search indexes, participant user_id backfill, and automatic updated_at triggers.

-- 1. Expand unique active registration constraint to also block concurrent UNDER_REVIEW / PAYMENT_ELIGIBLE races.
DROP INDEX IF EXISTS uq_active_registration_per_leader_event;
CREATE UNIQUE INDEX IF NOT EXISTS uq_active_registration_per_leader_event
    ON registrations (event_id, LOWER(team_leader_email))
    WHERE registration_status IN ('UNDER_REVIEW', 'PAYMENT_ELIGIBLE', 'PENDING_PAYMENT', 'PAYMENT_PROCESSING', 'CONFIRMED');

-- 2. Account lockout tracking for brute-force resistance on participant & admin logins.
ALTER TABLE users
    ADD COLUMN IF NOT EXISTS failed_login_attempts INT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS locked_until TIMESTAMPTZ;

ALTER TABLE admin_users
    ADD COLUMN IF NOT EXISTS failed_login_attempts INT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS locked_until TIMESTAMPTZ;

-- 3. Enforce valid status values on contact_inquiries.
UPDATE contact_inquiries
SET status = 'NEW'
WHERE status IS NULL OR status NOT IN ('NEW', 'IN_PROGRESS', 'RESOLVED', 'CLOSED');

DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint
        WHERE conrelid = 'contact_inquiries'::regclass
          AND conname = 'contact_inquiries_status_check'
    ) THEN
        ALTER TABLE contact_inquiries
            ADD CONSTRAINT contact_inquiries_status_check
            CHECK (status IN ('NEW', 'IN_PROGRESS', 'RESOLVED', 'CLOSED'));
    END IF;
END $$;

-- 4. Backfill participants.user_id where participant email already has a verified user account.
UPDATE participants p
SET user_id = u.id
FROM users u
WHERE p.user_id IS NULL
  AND LOWER(p.email) = LOWER(u.email);

-- 5. Trigram GIN indexes for fast ILIKE '%...%' admin searches (skip cleanly if pg_trgm privilege is absent).
DO $$
BEGIN
    CREATE EXTENSION IF NOT EXISTS pg_trgm;
    CREATE INDEX IF NOT EXISTS idx_registrations_code_trgm ON registrations USING gin (registration_code gin_trgm_ops);
    CREATE INDEX IF NOT EXISTS idx_registrations_leader_email_trgm ON registrations USING gin (team_leader_email gin_trgm_ops);
    CREATE INDEX IF NOT EXISTS idx_registrations_team_name_trgm ON registrations USING gin ((COALESCE(team_name, '')) gin_trgm_ops);
    CREATE INDEX IF NOT EXISTS idx_participants_full_name_trgm ON participants USING gin (full_name gin_trgm_ops);
    CREATE INDEX IF NOT EXISTS idx_participants_email_trgm ON participants USING gin (email gin_trgm_ops);
EXCEPTION WHEN OTHERS THEN
    RAISE NOTICE 'Skipping pg_trgm index creation: %', SQLERRM;
END $$;

-- 6. Automatic updated_at trigger across mutable tables.
CREATE OR REPLACE FUNCTION pmrg_set_updated_at()
RETURNS TRIGGER AS $$
BEGIN
    NEW.updated_at = NOW();
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

DO $$
DECLARE
    tbl TEXT;
BEGIN
    FOREACH tbl IN ARRAY ARRAY[
        'users',
        'admin_users',
        'events',
        'challenges',
        'challenge_categories',
        'teams',
        'registrations',
        'participants',
        'payments',
        'submissions',
        'contact_inquiries'
    ]
    LOOP
        IF NOT EXISTS (
            SELECT 1 FROM pg_trigger
            WHERE tgname = 'trg_' || tbl || '_updated_at'
        ) THEN
            EXECUTE format(
                'CREATE TRIGGER trg_%I_updated_at BEFORE UPDATE ON %I FOR EACH ROW EXECUTE FUNCTION pmrg_set_updated_at()',
                tbl, tbl
            );
        END IF;
    END LOOP;
END $$;
