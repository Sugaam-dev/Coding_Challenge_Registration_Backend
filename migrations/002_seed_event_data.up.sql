-- 002_seed_event_data.up.sql
-- Seeds the configurable PMRG Code for Society Challenge event and its 4 real-world challenges.
-- Intentionally leaves unfinalised dates, venue, and official contact details NULL/configurable.

INSERT INTO events (
    id,
    slug,
    name,
    organiser,
    tagline,
    description,
    is_registration_open,
    solo_fee_inr,
    team2_fee_inr,
    team4_fee_inr,
    prize_pool_total_inr,
    prize_pool_confirmed,
    prizes_json,
    faqs_json,
    social_links_json,
    refund_policy
) VALUES (
    '11111111-1111-1111-1111-111111111111',
    'pmrg-code-for-society',
    'PMRG Code for Society Challenge',
    'PMRG Solutions',
    '30 Days. Real Problems. Meaningful Innovation.',
    'An All-India Innovation Challenge where technology meets real-world impact. Participants receive real-world societal challenges and have 30 days to develop practical technology-based solutions.',
    TRUE,
    999,
    1499,
    1999,
    100000,
    FALSE,
    '[
      {"rank": 1, "title": "First Place", "amount_inr": 50000, "status": "proposed"},
      {"rank": 2, "title": "Second Place", "amount_inr": 25000, "status": "proposed"},
      {"rank": 3, "title": "Third Place", "amount_inr": 15000, "status": "proposed"},
      {"rank": 4, "title": "Community Impact Award", "amount_inr": 10000, "status": "proposed"}
    ]'::jsonb,
    '[
      {"q": "Who can participate?", "a": "Registration is open across India to diploma students, undergraduate and postgraduate students, recent graduates, working professionals, freelancers, independent developers, and technology enthusiasts."},
      {"q": "Can working professionals participate?", "a": "Yes. Working professionals, freelancers, and independent developers are warmly welcome to participate either individually or as part of a team."},
      {"q": "Can students from different colleges form a team?", "a": "Yes. Teams do not need to belong to the same college or organisation, and mixed teams of students and working professionals are allowed."},
      {"q": "Can I participate individually?", "a": "Yes. You can register as a Solo participant (1 member) for ₹999."},
      {"q": "Can I register with two or four members?", "a": "Yes. We offer Team of Two (2 members, ₹1,499) and Team of Four (4 members, ₹1,999). All team members must work on the same selected challenge."},
      {"q": "Is AI compulsory?", "a": "No. AI is completely optional. You may use conventional software engineering, web or mobile development, cloud technologies, AI/ML, or any appropriate stack."},
      {"q": "Can I change my challenge?", "a": "Before completing payment, you can freely change your selected challenge in the registration draft. Once registration is confirmed, challenge changes require an authorised review."},
      {"q": "What happens after registration?", "a": "Once payment is verified, you receive a unique Registration ID, downloadable confirmation PDF, and access to the Participant Dashboard with timeline updates and challenge resources."},
      {"q": "What is the refund policy?", "a": "The official refund and cancellation policy is maintained by PMRG Solutions and will be published here once finalised."},
      {"q": "What are the deliverables?", "a": "Round 1 requires a one-page problem pitch proposal. Shortlisted Round 2 teams submit a working prototype, setup notes, test results, and a three-minute demo video. Round 3 finalists present a five-minute live demo."},
      {"q": "Is physical attendance mandatory?", "a": "Rounds 1 and 2 are conducted virtually. Round 3 (Finale and Awards) is planned as an in-person event; final venue and attendance guidance will be announced by PMRG Solutions."},
      {"q": "How will winners be selected?", "a": "Entries are evaluated on problem understanding, practical execution, reliability during live demonstration, usability, and measurable societal impact."}
    ]'::jsonb,
    '{}'::jsonb,
    'Official refund policy details will be published here once finalised by PMRG Solutions.'
) ON CONFLICT (slug) DO NOTHING;

INSERT INTO challenges (
    event_id, slug, code, sector, title, short_summary, problem_statement,
    what_to_build, expected_features, live_demo_scenario, expected_social_impact,
    important_notes, deliverables, accent_color, sort_order
) VALUES
(
    '11111111-1111-1111-1111-111111111111',
    'medicine',
    'CHALLENGE 01',
    'MEDICINE',
    'Help a Patient Collect a Prescribed Medicine After a Stock-Out',
    'Connect dispensaries to verify exact medicine availability, reserve the last pack atomically, issue a pickup code, and record patient collection.',
    'Patients sometimes visit multiple dispensaries to find prescribed medicines. When one dispensary runs out of stock, patients need a reliable way to locate the exact medicine elsewhere.',
    '["Connect two dispensaries so a pharmacist can confirm the exact medicine", "Check real-time stock availability across connected dispensaries", "Reserve the medicine atomically with a unique pickup code", "Record successful collection by the patient"]'::jsonb,
    '["Exact medicine matching (composition, strength, form)", "Atomic stock reservation preventing double-booking", "Reservation cancellation and instant stock release", "Pickup code verification and collection recording"]'::jsonb,
    '{"title": "Concurrent Reservation & Recovery Demo", "steps": ["Send two requests for the last available medicine pack.", "Accept one reservation and return a pickup code.", "Prevent a second reservation for the same stock.", "Allow cancellation of the first reservation.", "Record collection by the next patient."]}'::jsonb,
    'Reduces wasted travel time for patients, prevents dangerous treatment delays after stock-outs, and eliminates phantom inventory disappointments at local dispensaries.',
    NULL,
    '["One-page Round 1 proposal", "Working dual-dispensary prototype with concurrency-safe reservation", "Setup notes & test results", "Three-minute demo video"]'::jsonb,
    '#00D4FF',
    1
),
(
    '11111111-1111-1111-1111-111111111111',
    'water',
    'CHALLENGE 02',
    'WATER',
    'Allocate Tankers During a Water Shortage',
    'Build a ward dispatcher allocation engine that distributes limited tanker capacity by verified demand and priority, and dynamically reassigns deliveries on breakdown.',
    'During water shortages, local authorities need to distribute limited tanker capacity across multiple areas based on verified demand and local priorities.',
    '["A water tanker allocation system for ward dispatchers", "Collect verified water demand from affected zones", "Track fleet tanker capacities and availability", "Prioritise locations and generate a delivery plan", "Reassign deliveries automatically when a tanker becomes unavailable"]'::jsonb,
    '["Verified ward demand intake with priority scoring", "Capacity-aware tanker dispatch planner", "Real-time tanker out-of-service handling", "Clear visibility of fulfilled vs. waiting areas"]'::jsonb,
    '{"title": "Tanker Outage & Reallocation Demo", "steps": ["Take one active tanker out of service mid-plan.", "Automatically reassign deliveries within the remaining available capacity.", "Clearly display which areas are reassigned and which areas are still waiting."]}'::jsonb,
    'Improves transparency and fairness in emergency water distribution, ensuring vulnerable wards receive timely supply despite fleet disruptions.',
    NULL,
    '["One-page Round 1 proposal", "Working tanker dispatch & reallocation prototype", "Setup notes & test results", "Three-minute demo video"]'::jsonb,
    '#4263FF',
    2
),
(
    '11111111-1111-1111-1111-111111111111',
    'reading',
    'CHALLENGE 03',
    'READING',
    'Help Children Catch Up on Reading',
    'Create an offline-capable reading assessment and adaptive practice application in one local language that tracks learner progress over time.',
    'Children with different reading abilities require appropriate learning activities and continuous progress tracking.',
    '["An offline-capable reading assessment and practice application in one local language", "Assess baseline reading ability", "Record learner performance locally and sync when online", "Recommend suitable exercises", "Adapt learning activities dynamically based on performance"]'::jsonb,
    '["Offline-first storage for low-connectivity environments", "Local-language phonics, word, and sentence exercises", "Adaptive progression from word practice to sentence practice", "Fresh-passage progress benchmarking"]'::jsonb,
    '{"title": "Adaptive Progression & Pilot Measurement Demo", "steps": ["Enter a new assessment result for a fictional learner.", "Demonstrate how the next recommended activity transitions from word practice to sentence practice.", "Measure reading progress using a fresh passage during a simulated pilot."]}'::jsonb,
    'Empowers teachers, volunteers, and parents to deliver personalised foundational literacy support in local languages without requiring constant internet access.',
    NULL,
    '["One-page Round 1 proposal", "Offline-capable local-language reading app prototype", "Setup notes & pilot test results", "Three-minute demo video"]'::jsonb,
    '#8B5CF6',
    3
),
(
    '11111111-1111-1111-1111-111111111111',
    'fraud',
    'CHALLENGE 04',
    'FRAUD',
    'Help a Victim Report an Unauthorised Payment Quickly',
    'Build a structured incident reporting assistant that extracts debit details, prepares an accurate report fast, guides victims to official channels, and records acknowledgement.',
    'People who experience unauthorised digital transactions often struggle to prepare the information needed to report the incident.',
    '["A guided reporting assistant for unauthorised payment victims", "Collect transaction reference, amount, and transaction timestamp", "Prepare a structured, ready-to-submit incident report", "Guide the user clearly to the official reporting channel", "Record a simulated acknowledgement and track preparation time"]'::jsonb,
    '["Rapid extraction/entry of transaction reference, amount, and time", "Standardised structured incident report export", "Direct guidance to official cybercrime/bank reporting channels", "Simulated acknowledgement logging and elapsed-time measurement"]'::jsonb,
    '{"title": "Rapid Incident Report Demo", "steps": ["Start with a fictional unauthorised debit alert.", "Generate a complete structured incident report.", "Record a simulated acknowledgement.", "Measure and display the total time required to prepare the complete report."]}'::jsonb,
    'Cuts down critical minutes during the golden window after digital fraud, helping victims submit accurate evidence to official authorities without confusion.',
    'Important: Do not claim that the system can reverse transactions or guarantee financial recovery. Always direct users to official reporting channels.',
    '["One-page Round 1 proposal", "Working fraud reporting assistant prototype", "Setup notes & timing test results", "Three-minute demo video"]'::jsonb,
    '#10B981',
    4
) ON CONFLICT (slug) DO NOTHING;
