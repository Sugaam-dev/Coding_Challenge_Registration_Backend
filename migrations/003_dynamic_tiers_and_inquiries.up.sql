-- 003_dynamic_tiers_and_inquiries.up.sql
-- Adds dynamic registration tiers, editable event timeline, relaxed tier constraints, and inquiry management fields.

ALTER TABLE events
    ADD COLUMN IF NOT EXISTS registration_tiers_json JSONB NOT NULL DEFAULT '[]'::jsonb,
    ADD COLUMN IF NOT EXISTS timeline_json JSONB NOT NULL DEFAULT '[]'::jsonb;

-- Backfill registration_tiers_json from existing fee columns if empty
UPDATE events
SET registration_tiers_json = jsonb_build_array(
    jsonb_build_object('code', 'solo', 'label', 'Solo Participant', 'team_size', 1, 'fee_inr', solo_fee_inr, 'description', '1 Member • Individual Builder', 'is_active', true, 'sort_order', 1),
    jsonb_build_object('code', 'team_2', 'label', 'Team of Two', 'team_size', 2, 'fee_inr', team2_fee_inr, 'description', '2 Members • Duo Team', 'is_active', true, 'sort_order', 2),
    jsonb_build_object('code', 'team_4', 'label', 'Team of Four', 'team_size', 4, 'fee_inr', team4_fee_inr, 'description', '4 Members • Full Squad', 'is_active', true, 'sort_order', 3)
)
WHERE jsonb_array_length(registration_tiers_json) = 0;

-- Backfill timeline_json if empty
UPDATE events
SET timeline_json = '[
  {"stage": "Round 1", "title": "Problem Pitch Proposal", "window": "Week 1–2", "description": "Submit a concise 1-page architecture and societal impact pitch for your selected challenge."},
  {"stage": "Round 2", "title": "Working Prototype & Demo Video", "window": "Week 3–4", "description": "Shortlisted teams build a working prototype with setup notes, test results, and a 3-minute demo video."},
  {"stage": "Round 3", "title": "Grand Finale & Live Demo", "window": "Finale Day", "description": "Finalists present a 5-minute live technical demonstration and edge-case verification before the jury."}
]'::jsonb
WHERE jsonb_array_length(timeline_json) = 0;

-- Allow dynamic admin-configured registration types and team sizes >= 1
ALTER TABLE registrations
    DROP CONSTRAINT IF EXISTS registrations_registration_type_check,
    DROP CONSTRAINT IF EXISTS registrations_team_size_check;

ALTER TABLE registrations
    ADD CONSTRAINT registrations_registration_type_check CHECK (char_length(trim(registration_type)) > 0),
    ADD CONSTRAINT registrations_team_size_check CHECK (team_size >= 1 AND team_size <= 20);

-- Enhance contact_inquiries for admin workflow
ALTER TABLE contact_inquiries
    ADD COLUMN IF NOT EXISTS admin_notes TEXT,
    ADD COLUMN IF NOT EXISTS updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW();

CREATE INDEX IF NOT EXISTS idx_contact_inquiries_status_time
    ON contact_inquiries (status, created_at DESC);
