-- 020_normalized_challenge_collections.up.sql
-- Normalizes challenge specifications, demo steps, judging rubric, sample inputs, and submission checklists
-- into dedicated relational child tables with foreign keys, triggers, and automatic backfill.

ALTER TABLE challenges
    ADD COLUMN IF NOT EXISTS demo_scenario_title VARCHAR(200) NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS tech_rules TEXT NOT NULL DEFAULT '';

UPDATE challenges
SET
    demo_scenario_title = CASE
        WHEN TRIM(demo_scenario_title) = '' THEN COALESCE(live_demo_scenario->>'title', '')
        ELSE demo_scenario_title
    END,
    tech_rules = CASE
        WHEN TRIM(tech_rules) = '' THEN COALESCE(submission_guide->>'tech_rules', '')
        ELSE tech_rules
    END;

CREATE TABLE IF NOT EXISTS challenge_build_items (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    challenge_id UUID NOT NULL REFERENCES challenges(id) ON DELETE CASCADE,
    content TEXT NOT NULL,
    sort_order INT NOT NULL DEFAULT 0,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_challenge_build_items_ch_sort ON challenge_build_items (challenge_id, sort_order, created_at);

CREATE TABLE IF NOT EXISTS challenge_features (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    challenge_id UUID NOT NULL REFERENCES challenges(id) ON DELETE CASCADE,
    content TEXT NOT NULL,
    sort_order INT NOT NULL DEFAULT 0,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_challenge_features_ch_sort ON challenge_features (challenge_id, sort_order, created_at);

CREATE TABLE IF NOT EXISTS challenge_deliverables (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    challenge_id UUID NOT NULL REFERENCES challenges(id) ON DELETE CASCADE,
    content TEXT NOT NULL,
    sort_order INT NOT NULL DEFAULT 0,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_challenge_deliverables_ch_sort ON challenge_deliverables (challenge_id, sort_order, created_at);

CREATE TABLE IF NOT EXISTS challenge_demo_steps (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    challenge_id UUID NOT NULL REFERENCES challenges(id) ON DELETE CASCADE,
    content TEXT NOT NULL,
    sort_order INT NOT NULL DEFAULT 0,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_challenge_demo_steps_ch_sort ON challenge_demo_steps (challenge_id, sort_order, created_at);

CREATE TABLE IF NOT EXISTS challenge_rubric_criteria (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    challenge_id UUID NOT NULL REFERENCES challenges(id) ON DELETE CASCADE,
    criterion VARCHAR(200) NOT NULL,
    weight_percent INT NOT NULL DEFAULT 0 CHECK (weight_percent >= 0 AND weight_percent <= 100),
    description TEXT NOT NULL DEFAULT '',
    sort_order INT NOT NULL DEFAULT 0,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_challenge_rubric_ch_sort ON challenge_rubric_criteria (challenge_id, sort_order, created_at);

CREATE TABLE IF NOT EXISTS challenge_sample_inputs (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    challenge_id UUID NOT NULL REFERENCES challenges(id) ON DELETE CASCADE,
    label VARCHAR(200) NOT NULL,
    example TEXT NOT NULL DEFAULT '',
    sort_order INT NOT NULL DEFAULT 0,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_challenge_samples_ch_sort ON challenge_sample_inputs (challenge_id, sort_order, created_at);

CREATE TABLE IF NOT EXISTS challenge_checklist_items (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    challenge_id UUID NOT NULL REFERENCES challenges(id) ON DELETE CASCADE,
    round_number SMALLINT NOT NULL CHECK (round_number IN (1, 2)),
    content TEXT NOT NULL,
    sort_order INT NOT NULL DEFAULT 0,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_challenge_checklists_ch_round ON challenge_checklist_items (challenge_id, round_number, sort_order, created_at);

-- Backfill from existing challenges JSONB columns idempotently
INSERT INTO challenge_build_items (challenge_id, content, sort_order)
SELECT c.id, TRIM(elem), ord::int - 1
FROM challenges c
CROSS JOIN LATERAL jsonb_array_elements_text(COALESCE(c.what_to_build, '[]'::jsonb)) WITH ORDINALITY AS t(elem, ord)
WHERE TRIM(elem) <> ''
  AND NOT EXISTS (SELECT 1 FROM challenge_build_items b WHERE b.challenge_id = c.id);

INSERT INTO challenge_features (challenge_id, content, sort_order)
SELECT c.id, TRIM(elem), ord::int - 1
FROM challenges c
CROSS JOIN LATERAL jsonb_array_elements_text(COALESCE(c.expected_features, '[]'::jsonb)) WITH ORDINALITY AS t(elem, ord)
WHERE TRIM(elem) <> ''
  AND NOT EXISTS (SELECT 1 FROM challenge_features f WHERE f.challenge_id = c.id);

INSERT INTO challenge_deliverables (challenge_id, content, sort_order)
SELECT c.id, TRIM(elem), ord::int - 1
FROM challenges c
CROSS JOIN LATERAL jsonb_array_elements_text(COALESCE(c.deliverables, '[]'::jsonb)) WITH ORDINALITY AS t(elem, ord)
WHERE TRIM(elem) <> ''
  AND NOT EXISTS (SELECT 1 FROM challenge_deliverables d WHERE d.challenge_id = c.id);

INSERT INTO challenge_demo_steps (challenge_id, content, sort_order)
SELECT c.id, TRIM(elem), ord::int - 1
FROM challenges c
CROSS JOIN LATERAL jsonb_array_elements_text(COALESCE(c.live_demo_scenario->'steps', '[]'::jsonb)) WITH ORDINALITY AS t(elem, ord)
WHERE jsonb_typeof(c.live_demo_scenario->'steps') = 'array'
  AND TRIM(elem) <> ''
  AND NOT EXISTS (SELECT 1 FROM challenge_demo_steps ds WHERE ds.challenge_id = c.id);

INSERT INTO challenge_rubric_criteria (challenge_id, criterion, weight_percent, description, sort_order)
SELECT c.id,
       COALESCE(NULLIF(TRIM(elem->>'criterion'), ''), 'Criterion'),
       GREATEST(0, LEAST(100, COALESCE(NULLIF(TRIM(elem->>'weight_percent'), '')::int, 0))),
       COALESCE(elem->>'description', ''),
       ord::int - 1
FROM challenges c
CROSS JOIN LATERAL jsonb_array_elements(COALESCE(c.judging_rubric, '[]'::jsonb)) WITH ORDINALITY AS t(elem, ord)
WHERE jsonb_typeof(c.judging_rubric) = 'array'
  AND NOT EXISTS (SELECT 1 FROM challenge_rubric_criteria rc WHERE rc.challenge_id = c.id);

INSERT INTO challenge_sample_inputs (challenge_id, label, example, sort_order)
SELECT c.id,
       COALESCE(NULLIF(TRIM(elem->>'label'), ''), 'Sample Input'),
       COALESCE(elem->>'example', ''),
       ord::int - 1
FROM challenges c
CROSS JOIN LATERAL jsonb_array_elements(COALESCE(c.sample_test_inputs, '[]'::jsonb)) WITH ORDINALITY AS t(elem, ord)
WHERE jsonb_typeof(c.sample_test_inputs) = 'array'
  AND NOT EXISTS (SELECT 1 FROM challenge_sample_inputs si WHERE si.challenge_id = c.id);

INSERT INTO challenge_checklist_items (challenge_id, round_number, content, sort_order)
SELECT c.id, 1, TRIM(elem), ord::int - 1
FROM challenges c
CROSS JOIN LATERAL jsonb_array_elements_text(COALESCE(c.submission_guide->'round1_checklist', '[]'::jsonb)) WITH ORDINALITY AS t(elem, ord)
WHERE jsonb_typeof(c.submission_guide->'round1_checklist') = 'array'
  AND TRIM(elem) <> ''
  AND NOT EXISTS (SELECT 1 FROM challenge_checklist_items ci WHERE ci.challenge_id = c.id AND ci.round_number = 1);

INSERT INTO challenge_checklist_items (challenge_id, round_number, content, sort_order)
SELECT c.id, 2, TRIM(elem), ord::int - 1
FROM challenges c
CROSS JOIN LATERAL jsonb_array_elements_text(COALESCE(c.submission_guide->'round2_checklist', '[]'::jsonb)) WITH ORDINALITY AS t(elem, ord)
WHERE jsonb_typeof(c.submission_guide->'round2_checklist') = 'array'
  AND TRIM(elem) <> ''
  AND NOT EXISTS (SELECT 1 FROM challenge_checklist_items ci WHERE ci.challenge_id = c.id AND ci.round_number = 2);

DO $$
DECLARE
    tbl TEXT;
BEGIN
    FOREACH tbl IN ARRAY ARRAY[
        'challenge_build_items',
        'challenge_features',
        'challenge_deliverables',
        'challenge_demo_steps',
        'challenge_rubric_criteria',
        'challenge_sample_inputs',
        'challenge_checklist_items'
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
