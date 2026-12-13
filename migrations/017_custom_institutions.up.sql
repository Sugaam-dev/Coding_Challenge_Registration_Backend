-- 017_custom_institutions.up.sql
-- Stores participant-submitted or organizer-approved institutions so manually entered colleges ("Other")
-- become automatically searchable for future registrations.

CREATE TABLE IF NOT EXISTS custom_institutions (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    name VARCHAR(200) NOT NULL,
    normalized_name VARCHAR(200) NOT NULL UNIQUE,
    city VARCHAR(100) NOT NULL DEFAULT '',
    state VARCHAR(100) NOT NULL DEFAULT '',
    usage_count INT NOT NULL DEFAULT 1,
    is_approved BOOLEAN NOT NULL DEFAULT TRUE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_custom_institutions_search
    ON custom_institutions (is_approved, usage_count DESC, name);

INSERT INTO custom_institutions (name, normalized_name, city, state, usage_count)
SELECT
    MIN(TRIM(pa.college_name)) AS name,
    LOWER(TRIM(pa.college_name)) AS normalized_name,
    COALESCE(MIN(NULLIF(TRIM(pa.college_city), '')), '') AS city,
    COALESCE(MIN(NULLIF(TRIM(pa.college_state), '')), '') AS state,
    COUNT(*)::int AS usage_count
FROM participant_academic_profiles pa
WHERE LENGTH(TRIM(COALESCE(pa.college_name, ''))) >= 3
GROUP BY LOWER(TRIM(pa.college_name))
ON CONFLICT (normalized_name) DO NOTHING;

DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_trigger WHERE tgname = 'trg_custom_institutions_updated_at') THEN
        CREATE TRIGGER trg_custom_institutions_updated_at
        BEFORE UPDATE ON custom_institutions
        FOR EACH ROW EXECUTE FUNCTION pmrg_set_updated_at();
    END IF;
END $$;
