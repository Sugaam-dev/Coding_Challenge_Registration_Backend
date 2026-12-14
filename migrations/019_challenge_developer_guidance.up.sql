ALTER TABLE challenges
    ADD COLUMN IF NOT EXISTS judging_rubric JSONB NOT NULL DEFAULT '[]'::jsonb,
    ADD COLUMN IF NOT EXISTS sample_test_inputs JSONB NOT NULL DEFAULT '[]'::jsonb,
    ADD COLUMN IF NOT EXISTS submission_guide JSONB NOT NULL DEFAULT '{}'::jsonb;

UPDATE challenges
SET
    judging_rubric = CASE slug
        WHEN 'medicine' THEN '[
            {"criterion": "Atomic Concurrency & Stock Safety", "weight_percent": 30, "description": "Prevents double-booking on the last medicine pack, handles cancellation stock release, and issues unique pickup codes."},
            {"criterion": "Core Dispensary Workflow", "weight_percent": 30, "description": "Accurate matching across composition, strength, and form, cross-dispensary lookup, and pickup collection verification."},
            {"criterion": "Architecture & Reproducibility", "weight_percent": 20, "description": "Clean schema/transactions, clear README, seeded sample pharmacies, and working automated concurrency test evidence."},
            {"criterion": "Usability & Patient Impact", "weight_percent": 20, "description": "Fast pharmacist lookup UX, clear stock conflict messages, and measurable reduction in wasted patient travel."}
        ]'::jsonb
        WHEN 'water' THEN '[
            {"criterion": "Dynamic Allocation & Outage Recovery", "weight_percent": 30, "description": "Capacity-aware priority dispatch and automatic route/delivery reassignment when a tanker breaks down mid-plan."},
            {"criterion": "Ward Demand & Shortfall Visibility", "weight_percent": 30, "description": "Verified ward demand intake, priority scoring, and transparent tracking of fulfilled vs. waiting zones."},
            {"criterion": "Architecture & Reproducibility", "weight_percent": 20, "description": "Deterministic dispatch engine, clear setup notes, seeded fleet/ward fixtures, and verified reallocation tests."},
            {"criterion": "Usability & Civic Impact", "weight_percent": 20, "description": "Clear dispatcher dashboard enabling rapid decision-making during emergency shortages."}
        ]'::jsonb
        WHEN 'reading' THEN '[
            {"criterion": "Offline-First Reliability & Sync", "weight_percent": 30, "description": "Full local assessment and exercises without internet, queued progress logs, and conflict-free online synchronization."},
            {"criterion": "Adaptive Local-Language Pedagogy", "weight_percent": 30, "description": "Baseline reading assessment, accurate local-language phonics/word/sentence progression, and fresh-passage benchmarking."},
            {"criterion": "Architecture & Reproducibility", "weight_percent": 20, "description": "Clean local storage layer, reproducible setup notes, seeded learner passages, and pilot timing/accuracy logs."},
            {"criterion": "Child Usability & Literacy Impact", "weight_percent": 20, "description": "Low-friction child/teacher UI supporting independent practice in low-connectivity classrooms."}
        ]'::jsonb
        WHEN 'fraud' THEN '[
            {"criterion": "Speed & Structured Extraction Accuracy", "weight_percent": 30, "description": "Rapidly parses/captures transaction ref, amount, and timestamp under time pressure and exports ready-to-file reports."},
            {"criterion": "Official Guidance & Scope Compliance", "weight_percent": 30, "description": "Directs victims accurately to official channels (1930 / cybercrime.gov.in / bank) without claiming reversals or recovery."},
            {"criterion": "Architecture & Reproducibility", "weight_percent": 20, "description": "Clean validation, acknowledgement tracking, elapsed-time telemetry, and documented local setup + tests."},
            {"criterion": "Crisis Usability & Golden-Window Impact", "weight_percent": 20, "description": "Calm, step-by-step UX that minimizes panic and reporting preparation time for victims."}
        ]'::jsonb
        ELSE '[
            {"criterion": "Core Problem Execution", "weight_percent": 30, "description": "Completeness of required user flows and domain correctness."},
            {"criterion": "Edge-Case Reliability", "weight_percent": 30, "description": "Handles concurrency, offline states, failures, and verification accurately."},
            {"criterion": "Architecture & Reproducibility", "weight_percent": 20, "description": "Clean codebase, README setup within 5 minutes, seeded data, and test evidence."},
            {"criterion": "Usability & Social Impact", "weight_percent": 20, "description": "Intuitive UI and measurable real-world benefit for end users."}
        ]'::jsonb
    END,
    sample_test_inputs = CASE slug
        WHEN 'medicine' THEN '[
            {"label": "Dispensary Inventory Payload", "example": "{\"medicine\":\"Amoxicillin\",\"strength\":\"500mg\",\"form\":\"Capsule\",\"dispensary_a_qty\":0,\"dispensary_b_qty\":1}"},
            {"label": "Concurrency Verification Test", "example": "Send 2 simultaneous POST /reserve requests for last pack -> Expect 1 HTTP 201 (pickup_code) and 1 HTTP 409 Conflict"}
        ]'::jsonb
        WHEN 'water' THEN '[
            {"label": "Ward Demand & Fleet Payload", "example": "{\"ward_id\":\"W-14\",\"demand_litres\":12000,\"priority\":\"HIGH\",\"tankers\":[{\"id\":\"TK-01\",\"capacity\":6000,\"status\":\"ACTIVE\"},{\"id\":\"TK-02\",\"capacity\":6000,\"status\":\"ACTIVE\"}]}"},
            {"label": "Outage Reallocation Scenario", "example": "Set TK-02 = OUT_OF_SERVICE mid-plan -> Reassign deliveries within remaining fleet and display fulfilled vs. waiting wards"}
        ]'::jsonb
        WHEN 'reading' THEN '[
            {"label": "Learner Baseline Assessment", "example": "{\"learner_id\":\"STU-042\",\"language\":\"Hindi\",\"word_accuracy_pct\":88,\"wpm\":42,\"offline\":true}"},
            {"label": "Adaptive Progression Check", "example": "Verify recommendation switches from word drills to short sentence practice offline, then syncs queued records when online"}
        ]'::jsonb
        WHEN 'fraud' THEN '[
            {"label": "Unauthorised Debit SMS Sample", "example": "INR 14,500 debited via UPI Ref 419283746512 on 14-Dec-2026 10:12 IST at UNKNOWN_MERCHANT."},
            {"label": "Expected Structured Output", "example": "{\"txn_ref\":\"419283746512\",\"amount_inr\":14500,\"timestamp\":\"2026-12-14T10:12:00+05:30\",\"official_channel\":\"cybercrime.gov.in / 1930\",\"prep_time_sec\":18}"}
        ]'::jsonb
        ELSE '[]'::jsonb
    END,
    submission_guide = '{
        "round1_checklist": [
            "Clear 1-page problem scope, target users, and system architecture diagram",
            "Database/storage model and how critical edge cases (concurrency, offline, failure) are handled",
            "Brief walkthrough plan showing how your design satisfies the Judging Demo Scenario",
            "Public or link-viewable URL (Google Drive PDF, Docs/Slides, Canva, or Notion)"
        ],
        "round2_checklist": [
            "Public or judge-accessible GitHub repository with README setup runnable in under 5 minutes",
            "Seeded mock data / sample fixtures included so judges can test immediately",
            "Test Results section with passing unit/concurrency test output, curl logs, or screenshots of the demo scenario",
            "Unedited 3-minute walkthrough demo video showing working features and edge-case recovery"
        ],
        "tech_rules": "AI is optional — any programming language, framework, database, or cloud/local stack is allowed. Solutions must be reproducible locally or via a live URL using seeded mock data."
    }'::jsonb;
