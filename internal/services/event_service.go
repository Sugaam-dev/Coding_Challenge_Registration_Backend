package services

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pmrg/code-for-society/backend/internal/models"
)

var (
	ErrEventNotFound     = errors.New("event not found")
	ErrChallengeNotFound = errors.New("challenge not found")
)

type EventService struct {
	pool *pgxpool.Pool
}

func NewEventService(pool *pgxpool.Pool) *EventService {
	return &EventService{pool: pool}
}

func (s *EventService) GetPrimaryEvent(ctx context.Context) (*models.Event, error) {
	var e models.Event
	err := s.pool.QueryRow(ctx, `
		SELECT id, slug, name, organiser, tagline, description,
		       is_registration_open, registration_capacity, registration_deadline,
		       event_start_date, finale_date, finale_venue,
		       solo_fee_inr, team2_fee_inr, team4_fee_inr,
		       prize_pool_total_inr, prize_pool_confirmed,
		       prizes_json, faqs_json, contact_email, contact_phone,
		       social_links_json, announcement_banner, refund_policy,
		       terms_version, privacy_version, updated_at
		FROM events
		ORDER BY created_at ASC
		LIMIT 1
	`).Scan(
		&e.ID, &e.Slug, &e.Name, &e.Organiser, &e.Tagline, &e.Description,
		&e.IsRegistrationOpen, &e.RegistrationCapacity, &e.RegistrationDeadline,
		&e.EventStartDate, &e.FinaleDate, &e.FinaleVenue,
		&e.SoloFeeINR, &e.Team2FeeINR, &e.Team4FeeINR,
		&e.PrizePoolTotalINR, &e.PrizePoolConfirmed,
		&e.Prizes, &e.FAQs, &e.ContactEmail, &e.ContactPhone,
		&e.SocialLinks, &e.AnnouncementBanner, &e.RefundPolicy,
		&e.TermsVersion, &e.PrivacyVersion, &e.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrEventNotFound
		}
		return nil, err
	}
	return &e, nil
}

func (s *EventService) ListChallenges(ctx context.Context, eventID uuid.UUID) ([]models.Challenge, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, event_id, slug, code, sector, title, short_summary, problem_statement,
		       what_to_build, expected_features, live_demo_scenario, expected_social_impact,
		       important_notes, deliverables, accent_color, sort_order, is_active
		FROM challenges
		WHERE event_id = $1 AND is_active = TRUE
		ORDER BY sort_order ASC
	`, eventID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []models.Challenge
	for rows.Next() {
		var c models.Challenge
		if err := rows.Scan(
			&c.ID, &c.EventID, &c.Slug, &c.Code, &c.Sector, &c.Title, &c.ShortSummary, &c.ProblemStatement,
			&c.WhatToBuild, &c.ExpectedFeatures, &c.LiveDemoScenario, &c.ExpectedSocialImpact,
			&c.ImportantNotes, &c.Deliverables, &c.AccentColor, &c.SortOrder, &c.IsActive,
		); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, nil
}

func (s *EventService) GetChallengeBySlug(ctx context.Context, slug string) (*models.Challenge, error) {
	var c models.Challenge
	err := s.pool.QueryRow(ctx, `
		SELECT id, event_id, slug, code, sector, title, short_summary, problem_statement,
		       what_to_build, expected_features, live_demo_scenario, expected_social_impact,
		       important_notes, deliverables, accent_color, sort_order, is_active
		FROM challenges
		WHERE slug = $1 AND is_active = TRUE
	`, slug).Scan(
		&c.ID, &c.EventID, &c.Slug, &c.Code, &c.Sector, &c.Title, &c.ShortSummary, &c.ProblemStatement,
		&c.WhatToBuild, &c.ExpectedFeatures, &c.LiveDemoScenario, &c.ExpectedSocialImpact,
		&c.ImportantNotes, &c.Deliverables, &c.AccentColor, &c.SortOrder, &c.IsActive,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrChallengeNotFound
		}
		return nil, err
	}
	return &c, nil
}

type UpdateEventConfigInput struct {
	Name                 *string          `json:"name"`
	Description          *string          `json:"description"`
	IsRegistrationOpen   *bool            `json:"is_registration_open"`
	RegistrationCapacity *int             `json:"registration_capacity"`
	RegistrationDeadline *string          `json:"registration_deadline"`
	EventStartDate       *string          `json:"event_start_date"`
	FinaleDate           *string          `json:"finale_date"`
	FinaleVenue          *string          `json:"finale_venue"`
	SoloFeeINR           *int             `json:"solo_fee_inr"`
	Team2FeeINR          *int             `json:"team2_fee_inr"`
	Team4FeeINR          *int             `json:"team4_fee_inr"`
	PrizePoolTotalINR    *int             `json:"prize_pool_total_inr"`
	PrizePoolConfirmed   *bool            `json:"prize_pool_confirmed"`
	Prizes               *json.RawMessage `json:"prizes"`
	FAQs                 *json.RawMessage `json:"faqs"`
	ContactEmail         *string          `json:"contact_email"`
	ContactPhone         *string          `json:"contact_phone"`
	SocialLinks          *json.RawMessage `json:"social_links"`
	AnnouncementBanner   *string          `json:"announcement_banner"`
	RefundPolicy         *string          `json:"refund_policy"`
}

func (s *EventService) UpdateEventConfig(ctx context.Context, eventID uuid.UUID, in UpdateEventConfigInput) (*models.Event, error) {
	_, err := s.pool.Exec(ctx, `
		UPDATE events SET
			name = COALESCE($2, name),
			description = COALESCE($3, description),
			is_registration_open = COALESCE($4, is_registration_open),
			registration_capacity = COALESCE($5, registration_capacity),
			registration_deadline = CASE WHEN $6::text IS NULL THEN registration_deadline WHEN $6::text = '' THEN NULL ELSE $6::timestamptz END,
			event_start_date = CASE WHEN $7::text IS NULL THEN event_start_date WHEN $7::text = '' THEN NULL ELSE $7::timestamptz END,
			finale_date = CASE WHEN $8::text IS NULL THEN finale_date WHEN $8::text = '' THEN NULL ELSE $8::timestamptz END,
			finale_venue = COALESCE($9, finale_venue),
			solo_fee_inr = COALESCE($10, solo_fee_inr),
			team2_fee_inr = COALESCE($11, team2_fee_inr),
			team4_fee_inr = COALESCE($12, team4_fee_inr),
			prize_pool_total_inr = COALESCE($13, prize_pool_total_inr),
			prize_pool_confirmed = COALESCE($14, prize_pool_confirmed),
			prizes_json = COALESCE($15, prizes_json),
			faqs_json = COALESCE($16, faqs_json),
			contact_email = COALESCE($17, contact_email),
			contact_phone = COALESCE($18, contact_phone),
			social_links_json = COALESCE($19, social_links_json),
			announcement_banner = COALESCE($20, announcement_banner),
			refund_policy = COALESCE($21, refund_policy),
			updated_at = NOW()
		WHERE id = $1
	`, eventID, in.Name, in.Description, in.IsRegistrationOpen, in.RegistrationCapacity,
		in.RegistrationDeadline, in.EventStartDate, in.FinaleDate, in.FinaleVenue,
		in.SoloFeeINR, in.Team2FeeINR, in.Team4FeeINR,
		in.PrizePoolTotalINR, in.PrizePoolConfirmed,
		in.Prizes, in.FAQs, in.ContactEmail, in.ContactPhone, in.SocialLinks,
		in.AnnouncementBanner, in.RefundPolicy)
	if err != nil {
		return nil, err
	}
	return s.GetPrimaryEvent(ctx)
}

func (s *EventService) UpdateChallenge(ctx context.Context, slug string, title, shortSummary, problemStatement, socialImpact *string) (*models.Challenge, error) {
	_, err := s.pool.Exec(ctx, `
		UPDATE challenges SET
			title = COALESCE($2, title),
			short_summary = COALESCE($3, short_summary),
			problem_statement = COALESCE($4, problem_statement),
			expected_social_impact = COALESCE($5, expected_social_impact),
			updated_at = NOW()
		WHERE slug = $1
	`, slug, title, shortSummary, problemStatement, socialImpact)
	if err != nil {
		return nil, err
	}
	return s.GetChallengeBySlug(ctx, slug)
}

func (s *EventService) SaveContactInquiry(ctx context.Context, name, email, subject, message string) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO contact_inquiries (name, email, subject, message)
		VALUES ($1, $2, $3, $4)
	`, name, email, subject, message)
	return err
}
