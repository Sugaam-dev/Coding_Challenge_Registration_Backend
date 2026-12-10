ALTER TABLE events
    ADD COLUMN IF NOT EXISTS gst_rate_percent INTEGER NOT NULL DEFAULT 18;

ALTER TABLE registrations
    ADD COLUMN IF NOT EXISTS gst_rate_percent INTEGER NOT NULL DEFAULT 18,
    ADD COLUMN IF NOT EXISTS initial_base_fee_inr INTEGER NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS initial_gst_inr INTEGER NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS selection_base_fee_inr INTEGER NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS selection_gst_inr INTEGER NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS willingness_requested_at TIMESTAMPTZ;

UPDATE registrations
SET initial_base_fee_inr = CASE
        WHEN initial_base_fee_inr = 0 AND initial_fee_inr > 0 THEN initial_fee_inr
        WHEN initial_base_fee_inr = 0 AND total_amount > 0 THEN total_amount
        ELSE initial_base_fee_inr
    END,
    selection_base_fee_inr = CASE
        WHEN selection_base_fee_inr = 0 AND selection_fee_inr > 0 THEN selection_fee_inr
        ELSE selection_base_fee_inr
    END
WHERE initial_base_fee_inr = 0 OR selection_base_fee_inr = 0;
