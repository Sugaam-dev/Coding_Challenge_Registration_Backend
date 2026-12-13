-- 015_normalized_event_collections.up.sql
-- Normalizes event FAQs, timeline stages, prizes, and registration tiers into dedicated child tables
-- with foreign keys, triggers, and automatic backfill from existing JSONB columns on events.

CREATE TABLE IF NOT EXISTS event_faqs (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    event_id UUID NOT NULL REFERENCES events(id) ON DELETE CASCADE,
    question TEXT NOT NULL,
    answer TEXT NOT NULL,
    sort_order INT NOT NULL DEFAULT 0,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_event_faqs_event_sort ON event_faqs (event_id, sort_order, created_at);

CREATE TABLE IF NOT EXISTS event_timeline_stages (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    event_id UUID NOT NULL REFERENCES events(id) ON DELETE CASCADE,
    stage VARCHAR(80) NOT NULL,
    title VARCHAR(150) NOT NULL,
    window_label VARCHAR(120) NOT NULL DEFAULT '',
    description TEXT NOT NULL DEFAULT '',
    deadline_at VARCHAR(64) NOT NULL DEFAULT '',
    sort_order INT NOT NULL DEFAULT 0,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_event_timeline_event_sort ON event_timeline_stages (event_id, sort_order, created_at);

CREATE TABLE IF NOT EXISTS event_prizes (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    event_id UUID NOT NULL REFERENCES events(id) ON DELETE CASCADE,
    rank INT NOT NULL DEFAULT 1,
    title VARCHAR(150) NOT NULL,
    amount_inr INT NOT NULL DEFAULT 0 CHECK (amount_inr >= 0),
    status VARCHAR(30) NOT NULL DEFAULT 'proposed',
    sort_order INT NOT NULL DEFAULT 0,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_event_prizes_event_sort ON event_prizes (event_id, sort_order, rank, created_at);

CREATE TABLE IF NOT EXISTS event_registration_tiers (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    event_id UUID NOT NULL REFERENCES events(id) ON DELETE CASCADE,
    code VARCHAR(60) NOT NULL,
    label VARCHAR(120) NOT NULL,
    team_size INT NOT NULL CHECK (team_size >= 1 AND team_size <= 20),
    initial_base_fee_inr INT NOT NULL DEFAULT 0 CHECK (initial_base_fee_inr >= 0),
    selection_base_fee_inr INT NOT NULL DEFAULT 0 CHECK (selection_base_fee_inr >= 0),
    description TEXT NOT NULL DEFAULT '',
    is_active BOOLEAN NOT NULL DEFAULT TRUE,
    sort_order INT NOT NULL DEFAULT 0,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (event_id, code)
);
CREATE INDEX IF NOT EXISTS idx_event_tiers_event_sort ON event_registration_tiers (event_id, sort_order, created_at);

-- Backfill from events JSONB arrays idempotently
INSERT INTO event_faqs (event_id, question, answer, sort_order)
SELECT e.id,
       COALESCE(NULLIF(TRIM(elem->>'q'), ''), 'Question'),
       COALESCE(elem->>'a', ''),
       ord::int - 1
FROM events e
CROSS JOIN LATERAL jsonb_array_elements(COALESCE(e.faqs_json::jsonb, '[]'::jsonb)) WITH ORDINALITY AS t(elem, ord)
WHERE NOT EXISTS (SELECT 1 FROM event_faqs f WHERE f.event_id = e.id);

INSERT INTO event_timeline_stages (event_id, stage, title, window_label, description, deadline_at, sort_order)
SELECT e.id,
       COALESCE(NULLIF(TRIM(elem->>'stage'), ''), 'Stage'),
       COALESCE(NULLIF(TRIM(elem->>'title'), ''), 'Round'),
       COALESCE(elem->>'window', ''),
       COALESCE(elem->>'description', ''),
       COALESCE(elem->>'deadline_at', ''),
       ord::int - 1
FROM events e
CROSS JOIN LATERAL jsonb_array_elements(COALESCE(e.timeline_json::jsonb, '[]'::jsonb)) WITH ORDINALITY AS t(elem, ord)
WHERE NOT EXISTS (SELECT 1 FROM event_timeline_stages s WHERE s.event_id = e.id);

INSERT INTO event_prizes (event_id, rank, title, amount_inr, status, sort_order)
SELECT e.id,
       COALESCE(NULLIF(TRIM(elem->>'rank'), '')::int, ord::int),
       COALESCE(NULLIF(TRIM(elem->>'title'), ''), 'Award'),
       GREATEST(0, COALESCE(NULLIF(TRIM(elem->>'amount_inr'), '')::int, 0)),
       COALESCE(NULLIF(TRIM(elem->>'status'), ''), 'proposed'),
       ord::int - 1
FROM events e
CROSS JOIN LATERAL jsonb_array_elements(COALESCE(e.prizes_json::jsonb, '[]'::jsonb)) WITH ORDINALITY AS t(elem, ord)
WHERE NOT EXISTS (SELECT 1 FROM event_prizes p WHERE p.event_id = e.id);

INSERT INTO event_registration_tiers (
    event_id, code, label, team_size, initial_base_fee_inr, selection_base_fee_inr, description, is_active, sort_order
)
SELECT e.id,
       LOWER(TRIM(elem->>'code')),
       COALESCE(NULLIF(TRIM(elem->>'label'), ''), TRIM(elem->>'code')),
       GREATEST(1, COALESCE(NULLIF(TRIM(elem->>'team_size'), '')::int, 1)),
       GREATEST(0, COALESCE(NULLIF(TRIM(elem->>'initial_base_fee_inr'), '')::int, NULLIF(TRIM(elem->>'initial_fee_inr'), '')::int, NULLIF(TRIM(elem->>'fee_inr'), '')::int, 0)),
       GREATEST(0, COALESCE(NULLIF(TRIM(elem->>'selection_base_fee_inr'), '')::int, NULLIF(TRIM(elem->>'selection_fee_inr'), '')::int, 0)),
       COALESCE(elem->>'description', ''),
       COALESCE(NULLIF(TRIM(elem->>'is_active'), '')::boolean, TRUE),
       COALESCE(NULLIF(TRIM(elem->>'sort_order'), '')::int, ord::int - 1)
FROM events e
CROSS JOIN LATERAL jsonb_array_elements(COALESCE(e.registration_tiers_json::jsonb, '[]'::jsonb)) WITH ORDINALITY AS t(elem, ord)
WHERE NULLIF(TRIM(elem->>'code'), '') IS NOT NULL
  AND NOT EXISTS (SELECT 1 FROM event_registration_tiers rt WHERE rt.event_id = e.id);

DO $$
DECLARE
    tbl TEXT;
BEGIN
    FOREACH tbl IN ARRAY ARRAY[
        'event_faqs',
        'event_timeline_stages',
        'event_prizes',
        'event_registration_tiers'
    ]
    LOOP
        IF NOT EXISTS (SELECT 1 FROM pg_trigger WHERE tgname = 'trg_' || tbl || '_updated_at') THEN
            EXECUTE format(
                'CREATE TRIGGER trg_%I_updated_at BEFORE UPDATE ON %I FOR EACH ROW EXECUTE FUNCTION pmrg_set_updated_at()',
                tbl, tbl
            );
        END IF;
    END LOOP;
END $$;
