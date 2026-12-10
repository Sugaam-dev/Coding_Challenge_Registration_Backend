ALTER TABLE registrations
    DROP COLUMN IF EXISTS willingness_requested_at,
    DROP COLUMN IF EXISTS selection_gst_inr,
    DROP COLUMN IF EXISTS selection_base_fee_inr,
    DROP COLUMN IF EXISTS initial_gst_inr,
    DROP COLUMN IF EXISTS initial_base_fee_inr,
    DROP COLUMN IF EXISTS gst_rate_percent;

ALTER TABLE events
    DROP COLUMN IF EXISTS gst_rate_percent;
