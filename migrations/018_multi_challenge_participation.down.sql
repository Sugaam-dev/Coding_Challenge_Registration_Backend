-- 018_multi_challenge_participation.down.sql

DROP INDEX IF EXISTS uq_active_draft_per_email_event_challenge;
CREATE UNIQUE INDEX IF NOT EXISTS uq_active_draft_per_email_event
    ON registration_drafts (event_id, LOWER(email))
    WHERE status = 'ACTIVE';

DROP INDEX IF EXISTS uq_active_registration_per_leader_challenge;
CREATE UNIQUE INDEX IF NOT EXISTS uq_active_registration_per_leader_event
    ON registrations (event_id, LOWER(team_leader_email))
    WHERE registration_status IN ('UNDER_REVIEW', 'PAYMENT_ELIGIBLE', 'PENDING_PAYMENT', 'PAYMENT_PROCESSING', 'CONFIRMED');

ALTER TABLE events
    DROP COLUMN IF EXISTS max_challenges_per_participant;
