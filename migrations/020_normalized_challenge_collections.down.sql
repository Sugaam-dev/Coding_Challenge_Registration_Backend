DROP TABLE IF EXISTS challenge_checklist_items;
DROP TABLE IF EXISTS challenge_sample_inputs;
DROP TABLE IF EXISTS challenge_rubric_criteria;
DROP TABLE IF EXISTS challenge_demo_steps;
DROP TABLE IF EXISTS challenge_deliverables;
DROP TABLE IF EXISTS challenge_features;
DROP TABLE IF EXISTS challenge_build_items;

ALTER TABLE challenges
    DROP COLUMN IF EXISTS tech_rules,
    DROP COLUMN IF EXISTS demo_scenario_title;
