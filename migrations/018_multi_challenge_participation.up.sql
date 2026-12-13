-- 018_multi_challenge_participation.up.sql
-- Enables configurable multi-challenge participation per event while preserving
-- strict 1-active-entry-per-challenge uniqueness and per-challenge draft isolation.

ALTER TABLE events
    ADD COLUMN IF NOT EXISTS max_challenges_per_participant INT NOT NULL DEFAULT 2
        CHECK (max_challenges_per_participant >= 1 AND max_challenges_per_participant <= 20);

-- Replace per-event leader uniqueness with per-(event, challenge, leader) uniqueness
-- so a leader/team may hold active registrations in distinct challenges up to the event cap,
-- while duplicate entries in the same challenge remain strictly prevented.
DROP INDEX IF EXISTS uq_active_registration_per_leader_event;
CREATE UNIQUE INDEX IF NOT EXISTS uq_active_registration_per_leader_challenge
    ON registrations (event_id, challenge_id, LOWER(team_leader_email))
    WHERE registration_status IN ('UNDER_REVIEW', 'PAYMENT_ELIGIBLE', 'PENDING_PAYMENT', 'PAYMENT_PROCESSING', 'WAITLISTED', 'CONFIRMED');

-- Scope active registration drafts per (event, challenge, email) so working on a second
-- challenge track does not overwrite an active draft for a different challenge.
DROP INDEX IF EXISTS uq_active_draft_per_email_event;
CREATE UNIQUE INDEX IF NOT EXISTS uq_active_draft_per_email_event_challenge
    ON registration_drafts (
        event_id,
        COALESCE(challenge_id, '00000000-0000-0000-0000-000000000000'::uuid),
        LOWER(email)
    )
    WHERE status = 'ACTIVE';
