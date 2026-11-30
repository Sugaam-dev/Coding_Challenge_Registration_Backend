-- 003_dynamic_tiers_and_inquiries.down.sql

DROP INDEX IF EXISTS idx_contact_inquiries_status_time;

ALTER TABLE contact_inquiries
    DROP COLUMN IF EXISTS admin_notes,
    DROP COLUMN IF EXISTS updated_at;

ALTER TABLE events
    DROP COLUMN IF EXISTS registration_tiers_json,
    DROP COLUMN IF EXISTS timeline_json;
