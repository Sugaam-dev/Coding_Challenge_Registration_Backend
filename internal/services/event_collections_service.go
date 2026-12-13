package services

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/pmrg/code-for-society/backend/internal/models"
)

type EventFAQInput struct {
	Question  string `json:"q"`
	Answer    string `json:"a"`
	SortOrder int    `json:"sort_order"`
}

type EventTimelineInput struct {
	Stage       string `json:"stage"`
	Title       string `json:"title"`
	Window      string `json:"window"`
	Description string `json:"description"`
	DeadlineAt  string `json:"deadline_at"`
	SortOrder   int    `json:"sort_order"`
}

type EventPrizeInput struct {
	Rank      int    `json:"rank"`
	Title     string `json:"title"`
	AmountINR int    `json:"amount_inr"`
	Status    string `json:"status"`
	SortOrder int    `json:"sort_order"`
}

type EventTierInput struct {
	Code                string `json:"code"`
	Label               string `json:"label"`
	TeamSize            int    `json:"team_size"`
	InitialBaseFeeINR   int    `json:"initial_base_fee_inr"`
	SelectionBaseFeeINR int    `json:"selection_base_fee_inr"`
	Description         string `json:"description"`
	IsActive            *bool  `json:"is_active"`
	SortOrder           int    `json:"sort_order"`
}

// ---------- FAQs CRUD ----------

func (s *EventService) ListFAQs(ctx context.Context, eventID uuid.UUID) ([]models.EventFAQItem, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, event_id, question, answer, sort_order
		FROM event_faqs
		WHERE event_id = $1
		ORDER BY sort_order ASC, created_at ASC
	`, eventID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	list := make([]models.EventFAQItem, 0)
	for rows.Next() {
		var f models.EventFAQItem
		if err := rows.Scan(&f.ID, &f.EventID, &f.Question, &f.Answer, &f.SortOrder); err != nil {
			return nil, err
		}
		list = append(list, f)
	}
	return list, rows.Err()
}

func (s *EventService) CreateFAQ(ctx context.Context, eventID uuid.UUID, in EventFAQInput) (*models.EventFAQItem, *models.Event, error) {
	q := strings.TrimSpace(in.Question)
	a := strings.TrimSpace(in.Answer)
	if len(q) < 3 || len(q) > 500 || len(a) < 2 || len(a) > 3000 {
		return nil, nil, errors.New("FAQ question (3-500 chars) and answer (2-3000 chars) are required")
	}
	var item models.EventFAQItem
	err := s.pool.QueryRow(ctx, `
		INSERT INTO event_faqs (event_id, question, answer, sort_order)
		VALUES ($1, $2, $3, COALESCE(NULLIF($4, 0), (SELECT COALESCE(MAX(sort_order), -1) + 1 FROM event_faqs WHERE event_id = $1)))
		RETURNING id, event_id, question, answer, sort_order
	`, eventID, q, a, in.SortOrder).Scan(&item.ID, &item.EventID, &item.Question, &item.Answer, &item.SortOrder)
	if err != nil {
		return nil, nil, err
	}
	ev, err := s.syncFAQsJSON(ctx, eventID)
	return &item, ev, err
}

func (s *EventService) UpdateFAQ(ctx context.Context, eventID, faqID uuid.UUID, in EventFAQInput) (*models.EventFAQItem, *models.Event, error) {
	q := strings.TrimSpace(in.Question)
	a := strings.TrimSpace(in.Answer)
	if len(q) < 3 || len(q) > 500 || len(a) < 2 || len(a) > 3000 {
		return nil, nil, errors.New("FAQ question (3-500 chars) and answer (2-3000 chars) are required")
	}
	var item models.EventFAQItem
	err := s.pool.QueryRow(ctx, `
		UPDATE event_faqs
		SET question = $3, answer = $4, sort_order = $5, updated_at = NOW()
		WHERE id = $1 AND event_id = $2
		RETURNING id, event_id, question, answer, sort_order
	`, faqID, eventID, q, a, in.SortOrder).Scan(&item.ID, &item.EventID, &item.Question, &item.Answer, &item.SortOrder)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil, errors.New("FAQ item not found")
		}
		return nil, nil, err
	}
	ev, err := s.syncFAQsJSON(ctx, eventID)
	return &item, ev, err
}

func (s *EventService) DeleteFAQ(ctx context.Context, eventID, faqID uuid.UUID) (*models.Event, error) {
	tag, err := s.pool.Exec(ctx, `DELETE FROM event_faqs WHERE id = $1 AND event_id = $2`, faqID, eventID)
	if err != nil {
		return nil, err
	}
	if tag.RowsAffected() == 0 {
		return nil, errors.New("FAQ item not found")
	}
	return s.syncFAQsJSON(ctx, eventID)
}

func (s *EventService) syncFAQsJSON(ctx context.Context, eventID uuid.UUID) (*models.Event, error) {
	if _, err := s.pool.Exec(ctx, `UPDATE events SET updated_at = NOW() WHERE id = $1`, eventID); err != nil {
		return nil, err
	}
	s.invalidateEventCache(ctx, eventID)
	return s.GetPrimaryEvent(ctx)
}

// ---------- Timeline Stages CRUD ----------

func (s *EventService) ListTimelineStages(ctx context.Context, eventID uuid.UUID) ([]models.EventTimelineItem, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, event_id, stage, title, window_label, description, deadline_at, sort_order
		FROM event_timeline_stages
		WHERE event_id = $1
		ORDER BY sort_order ASC, created_at ASC
	`, eventID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	list := make([]models.EventTimelineItem, 0)
	for rows.Next() {
		var st models.EventTimelineItem
		if err := rows.Scan(&st.ID, &st.EventID, &st.Stage, &st.Title, &st.Window, &st.Description, &st.DeadlineAt, &st.SortOrder); err != nil {
			return nil, err
		}
		list = append(list, st)
	}
	return list, rows.Err()
}

func (s *EventService) CreateTimelineStage(ctx context.Context, eventID uuid.UUID, in EventTimelineInput) (*models.EventTimelineItem, *models.Event, error) {
	st := strings.TrimSpace(in.Stage)
	ti := strings.TrimSpace(in.Title)
	if len(st) < 2 || len(st) > 80 || len(ti) < 2 || len(ti) > 150 {
		return nil, nil, errors.New("timeline stage (2-80 chars) and title (2-150 chars) are required")
	}
	var item models.EventTimelineItem
	err := s.pool.QueryRow(ctx, `
		INSERT INTO event_timeline_stages (event_id, stage, title, window_label, description, deadline_at, sort_order)
		VALUES ($1, $2, $3, $4, $5, $6, COALESCE(NULLIF($7, 0), (SELECT COALESCE(MAX(sort_order), -1) + 1 FROM event_timeline_stages WHERE event_id = $1)))
		RETURNING id, event_id, stage, title, window_label, description, deadline_at, sort_order
	`, eventID, st, ti, strings.TrimSpace(in.Window), strings.TrimSpace(in.Description), strings.TrimSpace(in.DeadlineAt), in.SortOrder).Scan(
		&item.ID, &item.EventID, &item.Stage, &item.Title, &item.Window, &item.Description, &item.DeadlineAt, &item.SortOrder,
	)
	if err != nil {
		return nil, nil, err
	}
	ev, err := s.syncTimelineJSON(ctx, eventID)
	return &item, ev, err
}

func (s *EventService) UpdateTimelineStage(ctx context.Context, eventID, stageID uuid.UUID, in EventTimelineInput) (*models.EventTimelineItem, *models.Event, error) {
	st := strings.TrimSpace(in.Stage)
	ti := strings.TrimSpace(in.Title)
	if len(st) < 2 || len(st) > 80 || len(ti) < 2 || len(ti) > 150 {
		return nil, nil, errors.New("timeline stage (2-80 chars) and title (2-150 chars) are required")
	}
	var item models.EventTimelineItem
	err := s.pool.QueryRow(ctx, `
		UPDATE event_timeline_stages
		SET stage = $3, title = $4, window_label = $5, description = $6, deadline_at = $7, sort_order = $8, updated_at = NOW()
		WHERE id = $1 AND event_id = $2
		RETURNING id, event_id, stage, title, window_label, description, deadline_at, sort_order
	`, stageID, eventID, st, ti, strings.TrimSpace(in.Window), strings.TrimSpace(in.Description), strings.TrimSpace(in.DeadlineAt), in.SortOrder).Scan(
		&item.ID, &item.EventID, &item.Stage, &item.Title, &item.Window, &item.Description, &item.DeadlineAt, &item.SortOrder,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil, errors.New("timeline stage not found")
		}
		return nil, nil, err
	}
	ev, err := s.syncTimelineJSON(ctx, eventID)
	return &item, ev, err
}

func (s *EventService) DeleteTimelineStage(ctx context.Context, eventID, stageID uuid.UUID) (*models.Event, error) {
	tag, err := s.pool.Exec(ctx, `DELETE FROM event_timeline_stages WHERE id = $1 AND event_id = $2`, stageID, eventID)
	if err != nil {
		return nil, err
	}
	if tag.RowsAffected() == 0 {
		return nil, errors.New("timeline stage not found")
	}
	return s.syncTimelineJSON(ctx, eventID)
}

func (s *EventService) syncTimelineJSON(ctx context.Context, eventID uuid.UUID) (*models.Event, error) {
	if _, err := s.pool.Exec(ctx, `UPDATE events SET updated_at = NOW() WHERE id = $1`, eventID); err != nil {
		return nil, err
	}
	s.invalidateEventCache(ctx, eventID)
	return s.GetPrimaryEvent(ctx)
}

// ---------- Prizes CRUD ----------

func (s *EventService) ListPrizes(ctx context.Context, eventID uuid.UUID) ([]models.EventPrizeItem, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, event_id, rank, title, amount_inr, status, sort_order
		FROM event_prizes
		WHERE event_id = $1
		ORDER BY sort_order ASC, rank ASC, created_at ASC
	`, eventID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	list := make([]models.EventPrizeItem, 0)
	for rows.Next() {
		var p models.EventPrizeItem
		if err := rows.Scan(&p.ID, &p.EventID, &p.Rank, &p.Title, &p.AmountINR, &p.Status, &p.SortOrder); err != nil {
			return nil, err
		}
		list = append(list, p)
	}
	return list, rows.Err()
}

func (s *EventService) CreatePrize(ctx context.Context, eventID uuid.UUID, in EventPrizeInput) (*models.EventPrizeItem, *models.Event, error) {
	ti := strings.TrimSpace(in.Title)
	if len(ti) < 2 || len(ti) > 150 || in.AmountINR < 0 {
		return nil, nil, errors.New("prize title (2-150 chars) and non-negative amount_inr are required")
	}
	st := strings.ToLower(strings.TrimSpace(in.Status))
	if st != "confirmed" && st != "proposed" {
		st = "proposed"
	}
	rank := in.Rank
	if rank <= 0 {
		rank = 1
	}
	var item models.EventPrizeItem
	err := s.pool.QueryRow(ctx, `
		INSERT INTO event_prizes (event_id, rank, title, amount_inr, status, sort_order)
		VALUES ($1, $2, $3, $4, $5, COALESCE(NULLIF($6, 0), (SELECT COALESCE(MAX(sort_order), -1) + 1 FROM event_prizes WHERE event_id = $1)))
		RETURNING id, event_id, rank, title, amount_inr, status, sort_order
	`, eventID, rank, ti, in.AmountINR, st, in.SortOrder).Scan(&item.ID, &item.EventID, &item.Rank, &item.Title, &item.AmountINR, &item.Status, &item.SortOrder)
	if err != nil {
		return nil, nil, err
	}
	ev, err := s.syncPrizesJSON(ctx, eventID)
	return &item, ev, err
}

func (s *EventService) UpdatePrize(ctx context.Context, eventID, prizeID uuid.UUID, in EventPrizeInput) (*models.EventPrizeItem, *models.Event, error) {
	ti := strings.TrimSpace(in.Title)
	if len(ti) < 2 || len(ti) > 150 || in.AmountINR < 0 {
		return nil, nil, errors.New("prize title (2-150 chars) and non-negative amount_inr are required")
	}
	st := strings.ToLower(strings.TrimSpace(in.Status))
	if st != "confirmed" && st != "proposed" {
		st = "proposed"
	}
	rank := in.Rank
	if rank <= 0 {
		rank = 1
	}
	var item models.EventPrizeItem
	err := s.pool.QueryRow(ctx, `
		UPDATE event_prizes
		SET rank = $3, title = $4, amount_inr = $5, status = $6, sort_order = $7, updated_at = NOW()
		WHERE id = $1 AND event_id = $2
		RETURNING id, event_id, rank, title, amount_inr, status, sort_order
	`, prizeID, eventID, rank, ti, in.AmountINR, st, in.SortOrder).Scan(&item.ID, &item.EventID, &item.Rank, &item.Title, &item.AmountINR, &item.Status, &item.SortOrder)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil, errors.New("prize item not found")
		}
		return nil, nil, err
	}
	ev, err := s.syncPrizesJSON(ctx, eventID)
	return &item, ev, err
}

func (s *EventService) DeletePrize(ctx context.Context, eventID, prizeID uuid.UUID) (*models.Event, error) {
	tag, err := s.pool.Exec(ctx, `DELETE FROM event_prizes WHERE id = $1 AND event_id = $2`, prizeID, eventID)
	if err != nil {
		return nil, err
	}
	if tag.RowsAffected() == 0 {
		return nil, errors.New("prize item not found")
	}
	return s.syncPrizesJSON(ctx, eventID)
}

func (s *EventService) syncPrizesJSON(ctx context.Context, eventID uuid.UUID) (*models.Event, error) {
	items, err := s.ListPrizes(ctx, eventID)
	if err != nil {
		return nil, err
	}
	sum := 0
	for _, it := range items {
		sum += it.AmountINR
	}
	if _, err := s.pool.Exec(ctx, `
		UPDATE events SET prize_pool_total_inr = $2, updated_at = NOW() WHERE id = $1
	`, eventID, sum); err != nil {
		return nil, err
	}
	s.invalidateEventCache(ctx, eventID)
	return s.GetPrimaryEvent(ctx)
}

// ---------- Registration Pricing Tiers CRUD ----------

func (s *EventService) ListTiers(ctx context.Context, eventID uuid.UUID) ([]models.EventTierItem, error) {
	gstRate := 18
	_ = s.pool.QueryRow(ctx, `SELECT gst_rate_percent FROM events WHERE id = $1`, eventID).Scan(&gstRate)

	rows, err := s.pool.Query(ctx, `
		SELECT id, event_id, code, label, team_size, initial_base_fee_inr, selection_base_fee_inr, description, is_active, sort_order
		FROM event_registration_tiers
		WHERE event_id = $1
		ORDER BY sort_order ASC, created_at ASC
	`, eventID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	list := make([]models.EventTierItem, 0)
	for rows.Next() {
		var t models.EventTierItem
		if err := rows.Scan(
			&t.ID, &t.EventID, &t.Code, &t.Label, &t.TeamSize,
			&t.InitialBaseFeeINR, &t.SelectionBaseFeeINR, &t.Description, &t.IsActive, &t.SortOrder,
		); err != nil {
			return nil, err
		}
		tmp := models.RegistrationTier{
			InitialBaseFeeINR:   t.InitialBaseFeeINR,
			SelectionBaseFeeINR: t.SelectionBaseFeeINR,
		}
		NormalizeTierWithGST(&tmp, gstRate)
		t.InitialGSTINR = tmp.InitialGSTINR
		t.InitialFeeINR = tmp.InitialFeeINR
		t.SelectionGSTINR = tmp.SelectionGSTINR
		t.SelectionFeeINR = tmp.SelectionFeeINR
		t.FeeINR = tmp.FeeINR
		list = append(list, t)
	}
	return list, rows.Err()
}

func (s *EventService) CreateTier(ctx context.Context, eventID uuid.UUID, in EventTierInput) (*models.EventTierItem, *models.Event, error) {
	code := strings.ToLower(slugCleanRe.ReplaceAllString(strings.ReplaceAll(strings.TrimSpace(in.Code), " ", "_"), ""))
	label := strings.TrimSpace(in.Label)
	if code == "" || label == "" {
		return nil, nil, errors.New("tier code and label are required")
	}
	if in.TeamSize < 1 || in.TeamSize > 20 {
		return nil, nil, errors.New("tier team_size must be between 1 and 20")
	}
	if in.InitialBaseFeeINR < 0 || in.SelectionBaseFeeINR < 0 {
		return nil, nil, errors.New("tier fees cannot be negative")
	}
	isActive := true
	if in.IsActive != nil {
		isActive = *in.IsActive
	}
	var id uuid.UUID
	err := s.pool.QueryRow(ctx, `
		INSERT INTO event_registration_tiers (
			event_id, code, label, team_size, initial_base_fee_inr, selection_base_fee_inr, description, is_active, sort_order
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, COALESCE(NULLIF($9, 0), (SELECT COALESCE(MAX(sort_order), -1) + 1 FROM event_registration_tiers WHERE event_id = $1)))
		RETURNING id
	`, eventID, code, label, in.TeamSize, in.InitialBaseFeeINR, in.SelectionBaseFeeINR, strings.TrimSpace(in.Description), isActive, in.SortOrder).Scan(&id)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "duplicate key") {
			return nil, nil, fmt.Errorf("tier code %q already exists", code)
		}
		return nil, nil, err
	}
	ev, syncErr := s.syncTiersJSON(ctx, eventID)
	if syncErr != nil {
		return nil, nil, syncErr
	}
	tiers, _ := s.ListTiers(ctx, eventID)
	for i := range tiers {
		if tiers[i].ID == id {
			return &tiers[i], ev, nil
		}
	}
	return nil, ev, nil
}

func (s *EventService) UpdateTier(ctx context.Context, eventID, tierID uuid.UUID, in EventTierInput) (*models.EventTierItem, *models.Event, error) {
	code := strings.ToLower(slugCleanRe.ReplaceAllString(strings.ReplaceAll(strings.TrimSpace(in.Code), " ", "_"), ""))
	label := strings.TrimSpace(in.Label)
	if code == "" || label == "" {
		return nil, nil, errors.New("tier code and label are required")
	}
	if in.TeamSize < 1 || in.TeamSize > 20 {
		return nil, nil, errors.New("tier team_size must be between 1 and 20")
	}
	if in.InitialBaseFeeINR < 0 || in.SelectionBaseFeeINR < 0 {
		return nil, nil, errors.New("tier fees cannot be negative")
	}
	isActive := true
	if in.IsActive != nil {
		isActive = *in.IsActive
	}
	tag, err := s.pool.Exec(ctx, `
		UPDATE event_registration_tiers
		SET code = $3, label = $4, team_size = $5, initial_base_fee_inr = $6, selection_base_fee_inr = $7,
		    description = $8, is_active = $9, sort_order = $10, updated_at = NOW()
		WHERE id = $1 AND event_id = $2
	`, tierID, eventID, code, label, in.TeamSize, in.InitialBaseFeeINR, in.SelectionBaseFeeINR, strings.TrimSpace(in.Description), isActive, in.SortOrder)
	if err != nil {
		return nil, nil, err
	}
	if tag.RowsAffected() == 0 {
		return nil, nil, errors.New("pricing tier not found")
	}
	ev, syncErr := s.syncTiersJSON(ctx, eventID)
	if syncErr != nil {
		return nil, nil, syncErr
	}
	tiers, _ := s.ListTiers(ctx, eventID)
	for i := range tiers {
		if tiers[i].ID == tierID {
			return &tiers[i], ev, nil
		}
	}
	return nil, ev, nil
}

func (s *EventService) DeleteTier(ctx context.Context, eventID, tierID uuid.UUID) (*models.Event, error) {
	var count int
	_ = s.pool.QueryRow(ctx, `SELECT COUNT(*) FROM event_registration_tiers WHERE event_id = $1`, eventID).Scan(&count)
	if count <= 1 {
		return nil, errors.New("cannot delete the last remaining registration tier")
	}
	tag, err := s.pool.Exec(ctx, `DELETE FROM event_registration_tiers WHERE id = $1 AND event_id = $2`, tierID, eventID)
	if err != nil {
		return nil, err
	}
	if tag.RowsAffected() == 0 {
		return nil, errors.New("pricing tier not found")
	}
	return s.syncTiersJSON(ctx, eventID)
}

func (s *EventService) syncTiersJSON(ctx context.Context, eventID uuid.UUID) (*models.Event, error) {
	if _, err := s.pool.Exec(ctx, `UPDATE events SET updated_at = NOW() WHERE id = $1`, eventID); err != nil {
		return nil, err
	}
	s.invalidateEventCache(ctx, eventID)
	return s.GetPrimaryEvent(ctx)
}
