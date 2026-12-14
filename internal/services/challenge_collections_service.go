package services

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/pmrg/code-for-society/backend/internal/models"
)

type ChallengePointInput struct {
	Content   string `json:"content"`
	SortOrder int    `json:"sort_order"`
}

type ChallengeRubricInput struct {
	Criterion     string `json:"criterion"`
	WeightPercent int    `json:"weight_percent"`
	Description   string `json:"description"`
	SortOrder     int    `json:"sort_order"`
}

type ChallengeSampleInputReq struct {
	Label     string `json:"label"`
	Example   string `json:"example"`
	SortOrder int    `json:"sort_order"`
}

type ChallengeChecklistInput struct {
	RoundNumber int    `json:"round_number"`
	Content     string `json:"content"`
	SortOrder   int    `json:"sort_order"`
}

type ChallengeGuidanceMetaInput struct {
	DemoScenarioTitle *string `json:"demo_scenario_title"`
	TechRules         *string `json:"tech_rules"`
}

type ChallengeCollectionsBundle struct {
	ChallengeID       uuid.UUID                         `json:"challenge_id"`
	Slug              string                            `json:"slug"`
	DemoScenarioTitle string                            `json:"demo_scenario_title"`
	TechRules         string                            `json:"tech_rules"`
	BuildItems        []models.ChallengePointItem       `json:"build_items"`
	Features          []models.ChallengePointItem       `json:"features"`
	Deliverables      []models.ChallengePointItem       `json:"deliverables"`
	DemoSteps         []models.ChallengePointItem       `json:"demo_steps"`
	Rubric            []models.ChallengeRubricItem      `json:"rubric"`
	SampleInputs      []models.ChallengeSampleInputItem `json:"sample_inputs"`
	Checklists        []models.ChallengeChecklistItem   `json:"checklists"`
}

func resolveChallengePointTable(kind string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "build-items":
		return "challenge_build_items", nil
	case "features":
		return "challenge_features", nil
	case "deliverables":
		return "challenge_deliverables", nil
	case "demo-steps":
		return "challenge_demo_steps", nil
	default:
		return "", errors.New("unsupported challenge collection kind")
	}
}

func (s *EventService) resolveChallengeIDs(ctx context.Context, slug string) (uuid.UUID, uuid.UUID, string, string, error) {
	var chID, evID uuid.UUID
	var demoTitle, techRules string
	err := s.pool.QueryRow(ctx, `
		SELECT id, event_id, COALESCE(demo_scenario_title, ''), COALESCE(tech_rules, '')
		FROM challenges
		WHERE slug = $1
	`, slug).Scan(&chID, &evID, &demoTitle, &techRules)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return uuid.Nil, uuid.Nil, "", "", ErrChallengeNotFound
		}
		return uuid.Nil, uuid.Nil, "", "", err
	}
	return chID, evID, demoTitle, techRules, nil
}

func (s *EventService) touchChallengeAndClearCache(ctx context.Context, chID, evID uuid.UUID) {
	_, _ = s.pool.Exec(ctx, `UPDATE challenges SET updated_at = NOW() WHERE id = $1`, chID)
	s.invalidateEventCache(ctx, evID)
}

// GetChallengeCollectionsBundle returns every normalized child collection for Admin editing.
func (s *EventService) GetChallengeCollectionsBundle(ctx context.Context, slug string) (*ChallengeCollectionsBundle, error) {
	chID, _, demoTitle, techRules, err := s.resolveChallengeIDs(ctx, slug)
	if err != nil {
		return nil, err
	}
	buildItems, err := s.ListChallengePointsByID(ctx, chID, "build-items")
	if err != nil {
		return nil, err
	}
	features, err := s.ListChallengePointsByID(ctx, chID, "features")
	if err != nil {
		return nil, err
	}
	deliverables, err := s.ListChallengePointsByID(ctx, chID, "deliverables")
	if err != nil {
		return nil, err
	}
	demoSteps, err := s.ListChallengePointsByID(ctx, chID, "demo-steps")
	if err != nil {
		return nil, err
	}
	rubric, err := s.ListChallengeRubricByID(ctx, chID)
	if err != nil {
		return nil, err
	}
	samples, err := s.ListChallengeSampleInputsByID(ctx, chID)
	if err != nil {
		return nil, err
	}
	checklists, err := s.ListChallengeChecklistsByID(ctx, chID)
	if err != nil {
		return nil, err
	}
	return &ChallengeCollectionsBundle{
		ChallengeID:       chID,
		Slug:              slug,
		DemoScenarioTitle: demoTitle,
		TechRules:         techRules,
		BuildItems:        buildItems,
		Features:          features,
		Deliverables:      deliverables,
		DemoSteps:         demoSteps,
		Rubric:            rubric,
		SampleInputs:      samples,
		Checklists:        checklists,
	}, nil
}

// hydrateChallenge builds JSON fields directly from normalized child tables for public/admin Challenge responses.
func (s *EventService) hydrateChallenge(ctx context.Context, c *models.Challenge, demoTitle, techRules string) {
	if c == nil {
		return
	}
	toStrings := func(items []models.ChallengePointItem) []string {
		out := make([]string, 0, len(items))
		for _, it := range items {
			out = append(out, it.Content)
		}
		return out
	}

	if items, err := s.ListChallengePointsByID(ctx, c.ID, "build-items"); err == nil {
		if b, mErr := json.Marshal(toStrings(items)); mErr == nil {
			c.WhatToBuild = b
		}
	}
	if items, err := s.ListChallengePointsByID(ctx, c.ID, "features"); err == nil {
		if b, mErr := json.Marshal(toStrings(items)); mErr == nil {
			c.ExpectedFeatures = b
		}
	}
	if items, err := s.ListChallengePointsByID(ctx, c.ID, "deliverables"); err == nil {
		if b, mErr := json.Marshal(toStrings(items)); mErr == nil {
			c.Deliverables = b
		}
	}
	if steps, err := s.ListChallengePointsByID(ctx, c.ID, "demo-steps"); err == nil {
		demoObj := map[string]interface{}{
			"title": strings.TrimSpace(demoTitle),
			"steps": toStrings(steps),
		}
		if b, mErr := json.Marshal(demoObj); mErr == nil {
			c.LiveDemoScenario = b
		}
	}
	if rubric, err := s.ListChallengeRubricByID(ctx, c.ID); err == nil {
		type rubricPublic struct {
			Criterion     string `json:"criterion"`
			WeightPercent int    `json:"weight_percent"`
			Description   string `json:"description"`
		}
		pub := make([]rubricPublic, 0, len(rubric))
		for _, r := range rubric {
			pub = append(pub, rubricPublic{Criterion: r.Criterion, WeightPercent: r.WeightPercent, Description: r.Description})
		}
		if b, mErr := json.Marshal(pub); mErr == nil {
			c.JudgingRubric = b
		}
	}
	if samples, err := s.ListChallengeSampleInputsByID(ctx, c.ID); err == nil {
		type samplePublic struct {
			Label   string `json:"label"`
			Example string `json:"example"`
		}
		pub := make([]samplePublic, 0, len(samples))
		for _, sm := range samples {
			pub = append(pub, samplePublic{Label: sm.Label, Example: sm.Example})
		}
		if b, mErr := json.Marshal(pub); mErr == nil {
			c.SampleTestInputs = b
		}
	}
	if checklists, err := s.ListChallengeChecklistsByID(ctx, c.ID); err == nil {
		r1 := make([]string, 0)
		r2 := make([]string, 0)
		for _, ck := range checklists {
			if ck.RoundNumber == 2 {
				r2 = append(r2, ck.Content)
			} else {
				r1 = append(r1, ck.Content)
			}
		}
		guideObj := map[string]interface{}{
			"round1_checklist": r1,
			"round2_checklist": r2,
			"tech_rules":       strings.TrimSpace(techRules),
		}
		if b, mErr := json.Marshal(guideObj); mErr == nil {
			c.SubmissionGuide = b
		}
	}
}

func (s *EventService) UpdateChallengeGuidanceMeta(ctx context.Context, slug string, in ChallengeGuidanceMetaInput) (string, string, error) {
	chID, evID, _, _, err := s.resolveChallengeIDs(ctx, slug)
	if err != nil {
		return "", "", err
	}
	var demoTitle, techRules string
	err = s.pool.QueryRow(ctx, `
		UPDATE challenges
		SET demo_scenario_title = CASE WHEN $2::text IS NULL THEN demo_scenario_title ELSE LEFT(TRIM($2::text), 200) END,
		    tech_rules = CASE WHEN $3::text IS NULL THEN tech_rules ELSE TRIM($3::text) END,
		    updated_at = NOW()
		WHERE id = $1
		RETURNING demo_scenario_title, tech_rules
	`, chID, in.DemoScenarioTitle, in.TechRules).Scan(&demoTitle, &techRules)
	if err != nil {
		return "", "", err
	}
	s.invalidateEventCache(ctx, evID)
	return demoTitle, techRules, nil
}

// ---------- Point Collections CRUD (build-items, features, deliverables, demo-steps) ----------

func (s *EventService) ListChallengePoints(ctx context.Context, slug, kind string) ([]models.ChallengePointItem, error) {
	chID, _, _, _, err := s.resolveChallengeIDs(ctx, slug)
	if err != nil {
		return nil, err
	}
	return s.ListChallengePointsByID(ctx, chID, kind)
}

func (s *EventService) ListChallengePointsByID(ctx context.Context, chID uuid.UUID, kind string) ([]models.ChallengePointItem, error) {
	tbl, err := resolveChallengePointTable(kind)
	if err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, fmt.Sprintf(`
		SELECT id, challenge_id, content, sort_order
		FROM %s
		WHERE challenge_id = $1
		ORDER BY sort_order ASC, created_at ASC
	`, tbl), chID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	list := make([]models.ChallengePointItem, 0)
	for rows.Next() {
		var item models.ChallengePointItem
		if err := rows.Scan(&item.ID, &item.ChallengeID, &item.Content, &item.SortOrder); err != nil {
			return nil, err
		}
		list = append(list, item)
	}
	return list, rows.Err()
}

func (s *EventService) CreateChallengePoint(ctx context.Context, slug, kind string, in ChallengePointInput) (*models.ChallengePointItem, error) {
	tbl, err := resolveChallengePointTable(kind)
	if err != nil {
		return nil, err
	}
	chID, evID, _, _, err := s.resolveChallengeIDs(ctx, slug)
	if err != nil {
		return nil, err
	}
	content := strings.TrimSpace(in.Content)
	if len(content) < 2 || len(content) > 1000 {
		return nil, errors.New("point content must be between 2 and 1000 characters")
	}
	var item models.ChallengePointItem
	err = s.pool.QueryRow(ctx, fmt.Sprintf(`
		INSERT INTO %s (challenge_id, content, sort_order)
		VALUES ($1, $2, COALESCE(NULLIF($3, 0), (SELECT COALESCE(MAX(sort_order), -1) + 1 FROM %s WHERE challenge_id = $1)))
		RETURNING id, challenge_id, content, sort_order
	`, tbl, tbl), chID, content, in.SortOrder).Scan(&item.ID, &item.ChallengeID, &item.Content, &item.SortOrder)
	if err != nil {
		return nil, err
	}
	s.touchChallengeAndClearCache(ctx, chID, evID)
	return &item, nil
}

func (s *EventService) UpdateChallengePoint(ctx context.Context, slug, kind string, itemID uuid.UUID, in ChallengePointInput) (*models.ChallengePointItem, error) {
	tbl, err := resolveChallengePointTable(kind)
	if err != nil {
		return nil, err
	}
	chID, evID, _, _, err := s.resolveChallengeIDs(ctx, slug)
	if err != nil {
		return nil, err
	}
	content := strings.TrimSpace(in.Content)
	if len(content) < 2 || len(content) > 1000 {
		return nil, errors.New("point content must be between 2 and 1000 characters")
	}
	var item models.ChallengePointItem
	err = s.pool.QueryRow(ctx, fmt.Sprintf(`
		UPDATE %s
		SET content = $3, sort_order = $4, updated_at = NOW()
		WHERE id = $1 AND challenge_id = $2
		RETURNING id, challenge_id, content, sort_order
	`, tbl), itemID, chID, content, in.SortOrder).Scan(&item.ID, &item.ChallengeID, &item.Content, &item.SortOrder)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, errors.New("item not found")
		}
		return nil, err
	}
	s.touchChallengeAndClearCache(ctx, chID, evID)
	return &item, nil
}

func (s *EventService) DeleteChallengePoint(ctx context.Context, slug, kind string, itemID uuid.UUID) error {
	tbl, err := resolveChallengePointTable(kind)
	if err != nil {
		return err
	}
	chID, evID, _, _, err := s.resolveChallengeIDs(ctx, slug)
	if err != nil {
		return err
	}
	tag, err := s.pool.Exec(ctx, fmt.Sprintf(`DELETE FROM %s WHERE id = $1 AND challenge_id = $2`, tbl), itemID, chID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return errors.New("item not found")
	}
	s.touchChallengeAndClearCache(ctx, chID, evID)
	return nil
}

// ---------- Rubric Criteria CRUD ----------

func (s *EventService) ListChallengeRubric(ctx context.Context, slug string) ([]models.ChallengeRubricItem, error) {
	chID, _, _, _, err := s.resolveChallengeIDs(ctx, slug)
	if err != nil {
		return nil, err
	}
	return s.ListChallengeRubricByID(ctx, chID)
}

func (s *EventService) ListChallengeRubricByID(ctx context.Context, chID uuid.UUID) ([]models.ChallengeRubricItem, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, challenge_id, criterion, weight_percent, description, sort_order
		FROM challenge_rubric_criteria
		WHERE challenge_id = $1
		ORDER BY sort_order ASC, created_at ASC
	`, chID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	list := make([]models.ChallengeRubricItem, 0)
	for rows.Next() {
		var r models.ChallengeRubricItem
		if err := rows.Scan(&r.ID, &r.ChallengeID, &r.Criterion, &r.WeightPercent, &r.Description, &r.SortOrder); err != nil {
			return nil, err
		}
		list = append(list, r)
	}
	return list, rows.Err()
}

func (s *EventService) CreateChallengeRubricCriterion(ctx context.Context, slug string, in ChallengeRubricInput) (*models.ChallengeRubricItem, error) {
	chID, evID, _, _, err := s.resolveChallengeIDs(ctx, slug)
	if err != nil {
		return nil, err
	}
	crit := strings.TrimSpace(in.Criterion)
	desc := strings.TrimSpace(in.Description)
	if len(crit) < 2 || len(crit) > 200 {
		return nil, errors.New("criterion name must be between 2 and 200 characters")
	}
	if in.WeightPercent < 0 || in.WeightPercent > 100 {
		return nil, errors.New("weight_percent must be between 0 and 100")
	}
	var item models.ChallengeRubricItem
	err = s.pool.QueryRow(ctx, `
		INSERT INTO challenge_rubric_criteria (challenge_id, criterion, weight_percent, description, sort_order)
		VALUES ($1, $2, $3, $4, COALESCE(NULLIF($5, 0), (SELECT COALESCE(MAX(sort_order), -1) + 1 FROM challenge_rubric_criteria WHERE challenge_id = $1)))
		RETURNING id, challenge_id, criterion, weight_percent, description, sort_order
	`, chID, crit, in.WeightPercent, desc, in.SortOrder).Scan(&item.ID, &item.ChallengeID, &item.Criterion, &item.WeightPercent, &item.Description, &item.SortOrder)
	if err != nil {
		return nil, err
	}
	s.touchChallengeAndClearCache(ctx, chID, evID)
	return &item, nil
}

func (s *EventService) UpdateChallengeRubricCriterion(ctx context.Context, slug string, itemID uuid.UUID, in ChallengeRubricInput) (*models.ChallengeRubricItem, error) {
	chID, evID, _, _, err := s.resolveChallengeIDs(ctx, slug)
	if err != nil {
		return nil, err
	}
	crit := strings.TrimSpace(in.Criterion)
	desc := strings.TrimSpace(in.Description)
	if len(crit) < 2 || len(crit) > 200 {
		return nil, errors.New("criterion name must be between 2 and 200 characters")
	}
	if in.WeightPercent < 0 || in.WeightPercent > 100 {
		return nil, errors.New("weight_percent must be between 0 and 100")
	}
	var item models.ChallengeRubricItem
	err = s.pool.QueryRow(ctx, `
		UPDATE challenge_rubric_criteria
		SET criterion = $3, weight_percent = $4, description = $5, sort_order = $6, updated_at = NOW()
		WHERE id = $1 AND challenge_id = $2
		RETURNING id, challenge_id, criterion, weight_percent, description, sort_order
	`, itemID, chID, crit, in.WeightPercent, desc, in.SortOrder).Scan(&item.ID, &item.ChallengeID, &item.Criterion, &item.WeightPercent, &item.Description, &item.SortOrder)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, errors.New("rubric criterion not found")
		}
		return nil, err
	}
	s.touchChallengeAndClearCache(ctx, chID, evID)
	return &item, nil
}

func (s *EventService) DeleteChallengeRubricCriterion(ctx context.Context, slug string, itemID uuid.UUID) error {
	chID, evID, _, _, err := s.resolveChallengeIDs(ctx, slug)
	if err != nil {
		return err
	}
	tag, err := s.pool.Exec(ctx, `DELETE FROM challenge_rubric_criteria WHERE id = $1 AND challenge_id = $2`, itemID, chID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return errors.New("rubric criterion not found")
	}
	s.touchChallengeAndClearCache(ctx, chID, evID)
	return nil
}

// ---------- Sample Test Inputs CRUD ----------

func (s *EventService) ListChallengeSampleInputs(ctx context.Context, slug string) ([]models.ChallengeSampleInputItem, error) {
	chID, _, _, _, err := s.resolveChallengeIDs(ctx, slug)
	if err != nil {
		return nil, err
	}
	return s.ListChallengeSampleInputsByID(ctx, chID)
}

func (s *EventService) ListChallengeSampleInputsByID(ctx context.Context, chID uuid.UUID) ([]models.ChallengeSampleInputItem, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, challenge_id, label, example, sort_order
		FROM challenge_sample_inputs
		WHERE challenge_id = $1
		ORDER BY sort_order ASC, created_at ASC
	`, chID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	list := make([]models.ChallengeSampleInputItem, 0)
	for rows.Next() {
		var sm models.ChallengeSampleInputItem
		if err := rows.Scan(&sm.ID, &sm.ChallengeID, &sm.Label, &sm.Example, &sm.SortOrder); err != nil {
			return nil, err
		}
		list = append(list, sm)
	}
	return list, rows.Err()
}

func (s *EventService) CreateChallengeSampleInput(ctx context.Context, slug string, in ChallengeSampleInputReq) (*models.ChallengeSampleInputItem, error) {
	chID, evID, _, _, err := s.resolveChallengeIDs(ctx, slug)
	if err != nil {
		return nil, err
	}
	label := strings.TrimSpace(in.Label)
	ex := strings.TrimSpace(in.Example)
	if len(label) < 2 || len(label) > 200 || len(ex) < 2 || len(ex) > 4000 {
		return nil, errors.New("sample label (2-200 chars) and example (2-4000 chars) are required")
	}
	var item models.ChallengeSampleInputItem
	err = s.pool.QueryRow(ctx, `
		INSERT INTO challenge_sample_inputs (challenge_id, label, example, sort_order)
		VALUES ($1, $2, $3, COALESCE(NULLIF($4, 0), (SELECT COALESCE(MAX(sort_order), -1) + 1 FROM challenge_sample_inputs WHERE challenge_id = $1)))
		RETURNING id, challenge_id, label, example, sort_order
	`, chID, label, ex, in.SortOrder).Scan(&item.ID, &item.ChallengeID, &item.Label, &item.Example, &item.SortOrder)
	if err != nil {
		return nil, err
	}
	s.touchChallengeAndClearCache(ctx, chID, evID)
	return &item, nil
}

func (s *EventService) UpdateChallengeSampleInput(ctx context.Context, slug string, itemID uuid.UUID, in ChallengeSampleInputReq) (*models.ChallengeSampleInputItem, error) {
	chID, evID, _, _, err := s.resolveChallengeIDs(ctx, slug)
	if err != nil {
		return nil, err
	}
	label := strings.TrimSpace(in.Label)
	ex := strings.TrimSpace(in.Example)
	if len(label) < 2 || len(label) > 200 || len(ex) < 2 || len(ex) > 4000 {
		return nil, errors.New("sample label (2-200 chars) and example (2-4000 chars) are required")
	}
	var item models.ChallengeSampleInputItem
	err = s.pool.QueryRow(ctx, `
		UPDATE challenge_sample_inputs
		SET label = $3, example = $4, sort_order = $5, updated_at = NOW()
		WHERE id = $1 AND challenge_id = $2
		RETURNING id, challenge_id, label, example, sort_order
	`, itemID, chID, label, ex, in.SortOrder).Scan(&item.ID, &item.ChallengeID, &item.Label, &item.Example, &item.SortOrder)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, errors.New("sample input not found")
		}
		return nil, err
	}
	s.touchChallengeAndClearCache(ctx, chID, evID)
	return &item, nil
}

func (s *EventService) DeleteChallengeSampleInput(ctx context.Context, slug string, itemID uuid.UUID) error {
	chID, evID, _, _, err := s.resolveChallengeIDs(ctx, slug)
	if err != nil {
		return err
	}
	tag, err := s.pool.Exec(ctx, `DELETE FROM challenge_sample_inputs WHERE id = $1 AND challenge_id = $2`, itemID, chID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return errors.New("sample input not found")
	}
	s.touchChallengeAndClearCache(ctx, chID, evID)
	return nil
}

// ---------- Submission Checklists CRUD (Round 1 & Round 2) ----------

func (s *EventService) ListChallengeChecklists(ctx context.Context, slug string) ([]models.ChallengeChecklistItem, error) {
	chID, _, _, _, err := s.resolveChallengeIDs(ctx, slug)
	if err != nil {
		return nil, err
	}
	return s.ListChallengeChecklistsByID(ctx, chID)
}

func (s *EventService) ListChallengeChecklistsByID(ctx context.Context, chID uuid.UUID) ([]models.ChallengeChecklistItem, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, challenge_id, round_number, content, sort_order
		FROM challenge_checklist_items
		WHERE challenge_id = $1
		ORDER BY round_number ASC, sort_order ASC, created_at ASC
	`, chID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	list := make([]models.ChallengeChecklistItem, 0)
	for rows.Next() {
		var ck models.ChallengeChecklistItem
		if err := rows.Scan(&ck.ID, &ck.ChallengeID, &ck.RoundNumber, &ck.Content, &ck.SortOrder); err != nil {
			return nil, err
		}
		list = append(list, ck)
	}
	return list, rows.Err()
}

func (s *EventService) CreateChallengeChecklistItem(ctx context.Context, slug string, in ChallengeChecklistInput) (*models.ChallengeChecklistItem, error) {
	chID, evID, _, _, err := s.resolveChallengeIDs(ctx, slug)
	if err != nil {
		return nil, err
	}
	if in.RoundNumber != 1 && in.RoundNumber != 2 {
		return nil, errors.New("round_number must be 1 or 2")
	}
	content := strings.TrimSpace(in.Content)
	if len(content) < 2 || len(content) > 1000 {
		return nil, errors.New("checklist item must be between 2 and 1000 characters")
	}
	var item models.ChallengeChecklistItem
	err = s.pool.QueryRow(ctx, `
		INSERT INTO challenge_checklist_items (challenge_id, round_number, content, sort_order)
		VALUES ($1, $2, $3, COALESCE(NULLIF($4, 0), (SELECT COALESCE(MAX(sort_order), -1) + 1 FROM challenge_checklist_items WHERE challenge_id = $1 AND round_number = $2)))
		RETURNING id, challenge_id, round_number, content, sort_order
	`, chID, in.RoundNumber, content, in.SortOrder).Scan(&item.ID, &item.ChallengeID, &item.RoundNumber, &item.Content, &item.SortOrder)
	if err != nil {
		return nil, err
	}
	s.touchChallengeAndClearCache(ctx, chID, evID)
	return &item, nil
}

func (s *EventService) UpdateChallengeChecklistItem(ctx context.Context, slug string, itemID uuid.UUID, in ChallengeChecklistInput) (*models.ChallengeChecklistItem, error) {
	chID, evID, _, _, err := s.resolveChallengeIDs(ctx, slug)
	if err != nil {
		return nil, err
	}
	if in.RoundNumber != 1 && in.RoundNumber != 2 {
		return nil, errors.New("round_number must be 1 or 2")
	}
	content := strings.TrimSpace(in.Content)
	if len(content) < 2 || len(content) > 1000 {
		return nil, errors.New("checklist item must be between 2 and 1000 characters")
	}
	var item models.ChallengeChecklistItem
	err = s.pool.QueryRow(ctx, `
		UPDATE challenge_checklist_items
		SET round_number = $3, content = $4, sort_order = $5, updated_at = NOW()
		WHERE id = $1 AND challenge_id = $2
		RETURNING id, challenge_id, round_number, content, sort_order
	`, itemID, chID, in.RoundNumber, content, in.SortOrder).Scan(&item.ID, &item.ChallengeID, &item.RoundNumber, &item.Content, &item.SortOrder)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, errors.New("checklist item not found")
		}
		return nil, err
	}
	s.touchChallengeAndClearCache(ctx, chID, evID)
	return &item, nil
}

func (s *EventService) DeleteChallengeChecklistItem(ctx context.Context, slug string, itemID uuid.UUID) error {
	chID, evID, _, _, err := s.resolveChallengeIDs(ctx, slug)
	if err != nil {
		return err
	}
	tag, err := s.pool.Exec(ctx, `DELETE FROM challenge_checklist_items WHERE id = $1 AND challenge_id = $2`, itemID, chID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return errors.New("checklist item not found")
	}
	s.touchChallengeAndClearCache(ctx, chID, evID)
	return nil
}

// ---------- Section-Level Atomic Save (1 API & Save per Section) ----------

type ChallengeDemoScenarioSectionInput struct {
	DemoScenarioTitle string   `json:"demo_scenario_title"`
	Steps             []string `json:"steps"`
}

type ChallengeSubmissionGuideSectionInput struct {
	TechRules        string   `json:"tech_rules"`
	Round1Checklist  []string `json:"round1_checklist"`
	Round2Checklist  []string `json:"round2_checklist"`
}

func (s *EventService) ReplaceChallengePoints(ctx context.Context, slug, kind string, items []string) ([]models.ChallengePointItem, error) {
	tbl, err := resolveChallengePointTable(kind)
	if err != nil {
		return nil, err
	}
	chID, evID, _, _, err := s.resolveChallengeIDs(ctx, slug)
	if err != nil {
		return nil, err
	}

	cleaned := make([]string, 0, len(items))
	for _, raw := range items {
		c := strings.TrimSpace(raw)
		if c == "" {
			continue
		}
		if len(c) < 2 || len(c) > 1000 {
			return nil, errors.New("each point must be between 2 and 1000 characters")
		}
		cleaned = append(cleaned, c)
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, fmt.Sprintf(`DELETE FROM %s WHERE challenge_id = $1`, tbl), chID); err != nil {
		return nil, err
	}
	out := make([]models.ChallengePointItem, 0, len(cleaned))
	for idx, content := range cleaned {
		var row models.ChallengePointItem
		err := tx.QueryRow(ctx, fmt.Sprintf(`
			INSERT INTO %s (challenge_id, content, sort_order)
			VALUES ($1, $2, $3)
			RETURNING id, challenge_id, content, sort_order
		`, tbl), chID, content, idx).Scan(&row.ID, &row.ChallengeID, &row.Content, &row.SortOrder)
		if err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	if _, err := tx.Exec(ctx, `UPDATE challenges SET updated_at = NOW() WHERE id = $1`, chID); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	s.invalidateEventCache(ctx, evID)
	return out, nil
}

func (s *EventService) SaveChallengeDemoScenarioSection(ctx context.Context, slug string, in ChallengeDemoScenarioSectionInput) (string, []models.ChallengePointItem, error) {
	chID, evID, _, _, err := s.resolveChallengeIDs(ctx, slug)
	if err != nil {
		return "", nil, err
	}
	title := strings.TrimSpace(in.DemoScenarioTitle)
	if len(title) > 200 {
		title = title[:200]
	}
	cleaned := make([]string, 0, len(in.Steps))
	for _, raw := range in.Steps {
		c := strings.TrimSpace(raw)
		if c == "" {
			continue
		}
		if len(c) < 2 || len(c) > 1000 {
			return "", nil, errors.New("each demo step must be between 2 and 1000 characters")
		}
		cleaned = append(cleaned, c)
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return "", nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `UPDATE challenges SET demo_scenario_title = $2, updated_at = NOW() WHERE id = $1`, chID, title); err != nil {
		return "", nil, err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM challenge_demo_steps WHERE challenge_id = $1`, chID); err != nil {
		return "", nil, err
	}
	out := make([]models.ChallengePointItem, 0, len(cleaned))
	for idx, content := range cleaned {
		var row models.ChallengePointItem
		if err := tx.QueryRow(ctx, `
			INSERT INTO challenge_demo_steps (challenge_id, content, sort_order)
			VALUES ($1, $2, $3)
			RETURNING id, challenge_id, content, sort_order
		`, chID, content, idx).Scan(&row.ID, &row.ChallengeID, &row.Content, &row.SortOrder); err != nil {
			return "", nil, err
		}
		out = append(out, row)
	}
	if err := tx.Commit(ctx); err != nil {
		return "", nil, err
	}
	s.invalidateEventCache(ctx, evID)
	return title, out, nil
}

func (s *EventService) ReplaceChallengeRubric(ctx context.Context, slug string, items []ChallengeRubricInput) ([]models.ChallengeRubricItem, error) {
	chID, evID, _, _, err := s.resolveChallengeIDs(ctx, slug)
	if err != nil {
		return nil, err
	}
	cleaned := make([]ChallengeRubricInput, 0, len(items))
	for _, raw := range items {
		crit := strings.TrimSpace(raw.Criterion)
		desc := strings.TrimSpace(raw.Description)
		if crit == "" && desc == "" {
			continue
		}
		if len(crit) < 2 || len(crit) > 200 {
			return nil, errors.New("each criterion name must be between 2 and 200 characters")
		}
		if raw.WeightPercent < 0 || raw.WeightPercent > 100 {
			return nil, errors.New("each weight_percent must be between 0 and 100")
		}
		cleaned = append(cleaned, ChallengeRubricInput{
			Criterion:     crit,
			WeightPercent: raw.WeightPercent,
			Description:   desc,
		})
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `DELETE FROM challenge_rubric_criteria WHERE challenge_id = $1`, chID); err != nil {
		return nil, err
	}
	out := make([]models.ChallengeRubricItem, 0, len(cleaned))
	for idx, it := range cleaned {
		var row models.ChallengeRubricItem
		if err := tx.QueryRow(ctx, `
			INSERT INTO challenge_rubric_criteria (challenge_id, criterion, weight_percent, description, sort_order)
			VALUES ($1, $2, $3, $4, $5)
			RETURNING id, challenge_id, criterion, weight_percent, description, sort_order
		`, chID, it.Criterion, it.WeightPercent, it.Description, idx).Scan(
			&row.ID, &row.ChallengeID, &row.Criterion, &row.WeightPercent, &row.Description, &row.SortOrder,
		); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	if _, err := tx.Exec(ctx, `UPDATE challenges SET updated_at = NOW() WHERE id = $1`, chID); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	s.invalidateEventCache(ctx, evID)
	return out, nil
}

func (s *EventService) ReplaceChallengeSampleInputs(ctx context.Context, slug string, items []ChallengeSampleInputReq) ([]models.ChallengeSampleInputItem, error) {
	chID, evID, _, _, err := s.resolveChallengeIDs(ctx, slug)
	if err != nil {
		return nil, err
	}
	cleaned := make([]ChallengeSampleInputReq, 0, len(items))
	for _, raw := range items {
		lbl := strings.TrimSpace(raw.Label)
		ex := strings.TrimSpace(raw.Example)
		if lbl == "" && ex == "" {
			continue
		}
		if len(lbl) < 2 || len(lbl) > 200 || len(ex) < 2 || len(ex) > 4000 {
			return nil, errors.New("each sample label (2-200 chars) and example (2-4000 chars) are required")
		}
		cleaned = append(cleaned, ChallengeSampleInputReq{Label: lbl, Example: ex})
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `DELETE FROM challenge_sample_inputs WHERE challenge_id = $1`, chID); err != nil {
		return nil, err
	}
	out := make([]models.ChallengeSampleInputItem, 0, len(cleaned))
	for idx, it := range cleaned {
		var row models.ChallengeSampleInputItem
		if err := tx.QueryRow(ctx, `
			INSERT INTO challenge_sample_inputs (challenge_id, label, example, sort_order)
			VALUES ($1, $2, $3, $4)
			RETURNING id, challenge_id, label, example, sort_order
		`, chID, it.Label, it.Example, idx).Scan(
			&row.ID, &row.ChallengeID, &row.Label, &row.Example, &row.SortOrder,
		); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	if _, err := tx.Exec(ctx, `UPDATE challenges SET updated_at = NOW() WHERE id = $1`, chID); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	s.invalidateEventCache(ctx, evID)
	return out, nil
}

func (s *EventService) SaveChallengeSubmissionGuideSection(ctx context.Context, slug string, in ChallengeSubmissionGuideSectionInput) (string, []models.ChallengeChecklistItem, error) {
	chID, evID, _, _, err := s.resolveChallengeIDs(ctx, slug)
	if err != nil {
		return "", nil, err
	}
	techRules := strings.TrimSpace(in.TechRules)
	cleanRound := func(list []string, round int) ([]string, error) {
		res := make([]string, 0, len(list))
		for _, raw := range list {
			c := strings.TrimSpace(raw)
			if c == "" {
				continue
			}
			if len(c) < 2 || len(c) > 1000 {
				return nil, fmt.Errorf("each Round %d checklist item must be between 2 and 1000 characters", round)
			}
			res = append(res, c)
		}
		return res, nil
	}
	r1, err := cleanRound(in.Round1Checklist, 1)
	if err != nil {
		return "", nil, err
	}
	r2, err := cleanRound(in.Round2Checklist, 2)
	if err != nil {
		return "", nil, err
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return "", nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `UPDATE challenges SET tech_rules = $2, updated_at = NOW() WHERE id = $1`, chID, techRules); err != nil {
		return "", nil, err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM challenge_checklist_items WHERE challenge_id = $1`, chID); err != nil {
		return "", nil, err
	}
	out := make([]models.ChallengeChecklistItem, 0, len(r1)+len(r2))
	insertList := func(round int, list []string) error {
		for idx, content := range list {
			var row models.ChallengeChecklistItem
			if err := tx.QueryRow(ctx, `
				INSERT INTO challenge_checklist_items (challenge_id, round_number, content, sort_order)
				VALUES ($1, $2, $3, $4)
				RETURNING id, challenge_id, round_number, content, sort_order
			`, chID, round, content, idx).Scan(
				&row.ID, &row.ChallengeID, &row.RoundNumber, &row.Content, &row.SortOrder,
			); err != nil {
				return err
			}
			out = append(out, row)
		}
		return nil
	}
	if err := insertList(1, r1); err != nil {
		return "", nil, err
	}
	if err := insertList(2, r2); err != nil {
		return "", nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return "", nil, err
	}
	s.invalidateEventCache(ctx, evID)
	return techRules, out, nil
}
