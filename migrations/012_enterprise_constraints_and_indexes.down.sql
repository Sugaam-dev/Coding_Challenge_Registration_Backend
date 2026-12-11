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
        EXECUTE format('DROP TRIGGER IF EXISTS trg_%I_updated_at ON %I', tbl, tbl);
    END LOOP;
END $$;

DROP FUNCTION IF EXISTS pmrg_set_updated_at();

DROP INDEX IF EXISTS idx_participants_email_trgm;
DROP INDEX IF EXISTS idx_participants_full_name_trgm;
DROP INDEX IF EXISTS idx_registrations_team_name_trgm;
DROP INDEX IF EXISTS idx_registrations_leader_email_trgm;
DROP INDEX IF EXISTS idx_registrations_code_trgm;

ALTER TABLE contact_inquiries
    DROP CONSTRAINT IF EXISTS contact_inquiries_status_check;

ALTER TABLE admin_users
    DROP COLUMN IF EXISTS locked_until,
    DROP COLUMN IF EXISTS failed_login_attempts;

ALTER TABLE users
    DROP COLUMN IF EXISTS locked_until,
    DROP COLUMN IF EXISTS failed_login_attempts;

DROP INDEX IF EXISTS uq_active_registration_per_leader_event;
CREATE UNIQUE INDEX IF NOT EXISTS uq_active_registration_per_leader_event
    ON registrations (event_id, LOWER(team_leader_email))
    WHERE registration_status IN ('CONFIRMED', 'PAYMENT_PROCESSING');
