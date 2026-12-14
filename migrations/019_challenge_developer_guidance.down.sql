ALTER TABLE challenges
    DROP COLUMN IF EXISTS submission_guide,
    DROP COLUMN IF EXISTS sample_test_inputs,
    DROP COLUMN IF EXISTS judging_rubric;
