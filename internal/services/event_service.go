package services

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pmrg/code-for-society/backend/internal/models"
)

var (
	ErrEventNotFound     = errors.New("event not found")
	ErrChallengeNotFound = errors.New("challenge not found")
	ErrInquiryNotFound   = errors.New("contact inquiry not found")
	slugCleanRe          = regexp.MustCompile(`[^a-z0-9-]+`)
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
		       registration_tiers_json, timeline_json,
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
		&e.RegistrationTiers, &e.Timeline,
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

// ResolveRegistrationTier returns team_size and fee_inr for any active dynamic registration tier.
func ResolveRegistrationTier(ev *models.Event, regType string) (int, int, bool) {
	if ev == nil {
		return 0, 0, false
	}
	if len(ev.RegistrationTiers) > 0 {
		var tiers []models.RegistrationTier
		if json.Unmarshal(ev.RegistrationTiers, &tiers) == nil && len(tiers) > 0 {
			for _, t := range tiers {
				if t.IsActive && strings.EqualFold(t.Code, regType) && t.TeamSize >= 1 && t.FeeINR >= 0 {
					return t.TeamSize, t.FeeINR, true
				}
			}
		}
	}
	switch regType {
	case "solo":
		return 1, ev.SoloFeeINR, true
	case "team_2":
		return 2, ev.Team2FeeINR, true
	case "team_4":
		return 4, ev.Team4FeeINR, true
	default:
		return 0, 0, false
	}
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
	Tagline              *string          `json:"tagline"`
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
	RegistrationTiers    *json.RawMessage `json:"registration_tiers"`
	Timeline             *json.RawMessage `json:"timeline"`
	PrizePoolTotalINR    *int             `json:"prize_pool_total_inr"`
	PrizePoolConfirmed   *bool            `json:"prize_pool_confirmed"`
	Prizes               *json.RawMessage `json:"prizes"`
	FAQs                 *json.RawMessage `json:"faqs"`
	ContactEmail         *string          `json:"contact_email"`
	ContactPhone         *string          `json:"contact_phone"`
	SocialLinks          *json.RawMessage `json:"social_links"`
	AnnouncementBanner   *string          `json:"announcement_banner"`
	RefundPolicy         *string          `json:"refund_policy"`
	TermsVersion         *string          `json:"terms_version"`
	PrivacyVersion       *string          `json:"privacy_version"`
}

func (s *EventService) UpdateEventConfig(ctx context.Context, eventID uuid.UUID, in UpdateEventConfigInput) (*models.Event, error) {
	// Keep legacy fee columns synchronized if dynamic registration_tiers are provided.
	if in.RegistrationTiers != nil {
		var tiers []models.RegistrationTier
		if json.Unmarshal(*in.RegistrationTiers, &tiers) == nil {
			for _, t := range tiers {
				fee := t.FeeINR
				switch t.Code {
				case "solo":
					in.SoloFeeINR = &fee
				case "team_2":
					in.Team2FeeINR = &fee
				case "team_4":
					in.Team4FeeINR = &fee
				}
			}
		}
	}

	_, err := s.pool.Exec(ctx, `
		UPDATE events SET
			name = COALESCE($2, name),
			tagline = COALESCE($3, tagline),
			description = COALESCE($4, description),
			is_registration_open = COALESCE($5, is_registration_open),
			registration_capacity = COALESCE($6, registration_capacity),
			registration_deadline = CASE WHEN $7::text IS NULL THEN registration_deadline WHEN $7::text = '' THEN NULL ELSE $7::timestamptz END,
			event_start_date = CASE WHEN $8::text IS NULL THEN event_start_date WHEN $8::text = '' THEN NULL ELSE $8::timestamptz END,
			finale_date = CASE WHEN $9::text IS NULL THEN finale_date WHEN $9::text = '' THEN NULL ELSE $9::timestamptz END,
			finale_venue = COALESCE($10, finale_venue),
			solo_fee_inr = COALESCE($11, solo_fee_inr),
			team2_fee_inr = COALESCE($12, team2_fee_inr),
			team4_fee_inr = COALESCE($13, team4_fee_inr),
			registration_tiers_json = COALESCE($14, registration_tiers_json),
			timeline_json = COALESCE($15, timeline_json),
			prize_pool_total_inr = COALESCE($16, prize_pool_total_inr),
			prize_pool_confirmed = COALESCE($17, prize_pool_confirmed),
			prizes_json = COALESCE($18, prizes_json),
			faqs_json = COALESCE($19, faqs_json),
			contact_email = COALESCE($20, contact_email),
			contact_phone = COALESCE($21, contact_phone),
			social_links_json = COALESCE($22, social_links_json),
			announcement_banner = COALESCE($23, announcement_banner),
			refund_policy = COALESCE($24, refund_policy),
			terms_version = COALESCE($25, terms_version),
			privacy_version = COALESCE($26, privacy_version),
			updated_at = NOW()
		WHERE id = $1
	`, eventID, in.Name, in.Tagline, in.Description, in.IsRegistrationOpen, in.RegistrationCapacity,
		in.RegistrationDeadline, in.EventStartDate, in.FinaleDate, in.FinaleVenue,
		in.SoloFeeINR, in.Team2FeeINR, in.Team4FeeINR, in.RegistrationTiers, in.Timeline,
		in.PrizePoolTotalINR, in.PrizePoolConfirmed,
		in.Prizes, in.FAQs, in.ContactEmail, in.ContactPhone, in.SocialLinks,
		in.AnnouncementBanner, in.RefundPolicy, in.TermsVersion, in.PrivacyVersion)
	if err != nil {
		return nil, err
	}
	return s.GetPrimaryEvent(ctx)
}

type ChallengeUpsertInput struct {
	Slug                 string          `json:"slug"`
	Code                 string          `json:"code"`
	Sector               string          `json:"sector"`
	Title                string          `json:"title"`
	ShortSummary         string          `json:"short_summary"`
	ProblemStatement     string          `json:"problem_statement"`
	WhatToBuild          json.RawMessage `json:"what_to_build"`
	ExpectedFeatures     json.RawMessage `json:"expected_features"`
	LiveDemoScenario     json.RawMessage `json:"live_demo_scenario"`
	ExpectedSocialImpact string          `json:"expected_social_impact"`
	ImportantNotes       *string         `json:"important_notes"`
	Deliverables         json.RawMessage `json:"deliverables"`
	AccentColor          string          `json:"accent_color"`
	SortOrder            int             `json:"sort_order"`
	IsActive             *bool           `json:"is_active"`
}

func (s *EventService) ListAllChallengesAdmin(ctx context.Context, eventID uuid.UUID) ([]models.Challenge, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, event_id, slug, code, sector, title, short_summary, problem_statement,
		       what_to_build, expected_features, live_demo_scenario, expected_social_impact,
		       important_notes, deliverables, accent_color, sort_order, is_active
		FROM challenges
		WHERE event_id = $1
		ORDER BY sort_order ASC, created_at ASC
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

func sanitizeSlug(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = strings.ReplaceAll(s, " ", "-")
	s = slugCleanRe.ReplaceAllString(s, "-")
	return strings.Trim(s, "-")
}

func defaultJSONBytes(b json.RawMessage, fallback string) json.RawMessage {
	if len(b) == 0 {
		return json.RawMessage(fallback)
	}
	return b
}

func (s *EventService) CreateChallenge(ctx context.Context, eventID uuid.UUID, in ChallengeUpsertInput) (*models.Challenge, error) {
	slug := sanitizeSlug(in.Slug)
	if slug == "" {
		slug = sanitizeSlug(in.Sector)
	}
	if slug == "" || strings.TrimSpace(in.Title) == "" {
		return nil, errors.New("slug/sector and title are required")
	}
	isActive := true
	if in.IsActive != nil {
		isActive = *in.IsActive
	}
	accent := strings.TrimSpace(in.AccentColor)
	if accent == "" {
		accent = "#00D4FF"
	}
	sortOrder := in.SortOrder
	if sortOrder <= 0 {
		sortOrder = 10
	}

	var c models.Challenge
	err := s.pool.QueryRow(ctx, `
		INSERT INTO challenges (
			event_id, slug, code, sector, title, short_summary, problem_statement,
			what_to_build, expected_features, live_demo_scenario, expected_social_impact,
			important_notes, deliverables, accent_color, sort_order, is_active
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16)
		RETURNING id, event_id, slug, code, sector, title, short_summary, problem_statement,
		          what_to_build, expected_features, live_demo_scenario, expected_social_impact,
		          important_notes, deliverables, accent_color, sort_order, is_active
	`, eventID, slug, strings.TrimSpace(in.Code), strings.ToUpper(strings.TrimSpace(in.Sector)),
		strings.TrimSpace(in.Title), strings.TrimSpace(in.ShortSummary), strings.TrimSpace(in.ProblemStatement),
		defaultJSONBytes(in.WhatToBuild, "[]"), defaultJSONBytes(in.ExpectedFeatures, "[]"),
		defaultJSONBytes(in.LiveDemoScenario, "{}"), strings.TrimSpace(in.ExpectedSocialImpact),
		in.ImportantNotes, defaultJSONBytes(in.Deliverables, "[]"), accent, sortOrder, isActive,
	).Scan(
		&c.ID, &c.EventID, &c.Slug, &c.Code, &c.Sector, &c.Title, &c.ShortSummary, &c.ProblemStatement,
		&c.WhatToBuild, &c.ExpectedFeatures, &c.LiveDemoScenario, &c.ExpectedSocialImpact,
		&c.ImportantNotes, &c.Deliverables, &c.AccentColor, &c.SortOrder, &c.IsActive,
	)
	if err != nil {
		return nil, err
	}
	return &c, nil
}

func (s *EventService) UpdateChallengeFull(ctx context.Context, slug string, in ChallengeUpsertInput) (*models.Challenge, error) {
	var c models.Challenge
	err := s.pool.QueryRow(ctx, `
		UPDATE challenges SET
			code = COALESCE(NULLIF($2, ''), code),
			sector = COALESCE(NULLIF($3, ''), sector),
			title = COALESCE(NULLIF($4, ''), title),
			short_summary = COALESCE(NULLIF($5, ''), short_summary),
			problem_statement = COALESCE(NULLIF($6, ''), problem_statement),
			what_to_build = COALESCE($7, what_to_build),
			expected_features = COALESCE($8, expected_features),
			live_demo_scenario = COALESCE($9, live_demo_scenario),
			expected_social_impact = COALESCE(NULLIF($10, ''), expected_social_impact),
			important_notes = COALESCE($11, important_notes),
			deliverables = COALESCE($12, deliverables),
			accent_color = COALESCE(NULLIF($13, ''), accent_color),
			sort_order = CASE WHEN $14 > 0 THEN $14 ELSE sort_order END,
			is_active = COALESCE($15, is_active),
			updated_at = NOW()
		WHERE slug = $1
		RETURNING id, event_id, slug, code, sector, title, short_summary, problem_statement,
		          what_to_build, expected_features, live_demo_scenario, expected_social_impact,
		          important_notes, deliverables, accent_color, sort_order, is_active
	`, slug, strings.TrimSpace(in.Code), strings.ToUpper(strings.TrimSpace(in.Sector)),
		strings.TrimSpace(in.Title), strings.TrimSpace(in.ShortSummary), strings.TrimSpace(in.ProblemStatement),
		nullIfEmptyJSON(in.WhatToBuild), nullIfEmptyJSON(in.ExpectedFeatures), nullIfEmptyJSON(in.LiveDemoScenario),
		strings.TrimSpace(in.ExpectedSocialImpact), in.ImportantNotes, nullIfEmptyJSON(in.Deliverables),
		strings.TrimSpace(in.AccentColor), in.SortOrder, in.IsActive,
	).Scan(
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

func nullIfEmptyJSON(b json.RawMessage) *json.RawMessage {
	if len(b) == 0 {
		return nil
	}
	return &b
}

// DeleteChallenge removes an unused challenge or deactivates it if registrations reference it.
func (s *EventService) DeleteChallenge(ctx context.Context, slug string) (bool, error) {
	var count int
	err := s.pool.QueryRow(ctx, `
		SELECT COUNT(*) FROM registrations r
		JOIN challenges c ON c.id = r.challenge_id
		WHERE c.slug = $1
	`, slug).Scan(&count)
	if err != nil {
		return false, err
	}
	if count > 0 {
		tag, err := s.pool.Exec(ctx, `UPDATE challenges SET is_active = FALSE, updated_at = NOW() WHERE slug = $1`, slug)
		if err != nil {
			return false, err
		}
		if tag.RowsAffected() == 0 {
			return false, ErrChallengeNotFound
		}
		return false, nil
	}
	tag, err := s.pool.Exec(ctx, `DELETE FROM challenges WHERE slug = $1`, slug)
	if err != nil {
		return false, err
	}
	if tag.RowsAffected() == 0 {
		return false, ErrChallengeNotFound
	}
	return true, nil
}

func (s *EventService) SaveContactInquiry(ctx context.Context, name, email, subject, message string) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO contact_inquiries (name, email, subject, message)
		VALUES ($1, $2, $3, $4)
	`, name, email, subject, message)
	return err
}

func (s *EventService) ListContactInquiries(ctx context.Context, status string, limit int) ([]models.ContactInquiry, error) {
	if limit < 1 || limit > 200 {
		limit = 50
	}
	var rows pgx.Rows
	var err error
	if strings.TrimSpace(status) != "" {
		rows, err = s.pool.Query(ctx, `
			SELECT id, name, email, subject, message, status, COALESCE(admin_notes, ''), created_at, updated_at
			FROM contact_inquiries
			WHERE status = $1
			ORDER BY created_at DESC
			LIMIT $2
		`, strings.ToUpper(strings.TrimSpace(status)), limit)
	} else {
		rows, err = s.pool.Query(ctx, `
			SELECT id, name, email, subject, message, status, COALESCE(admin_notes, ''), created_at, updated_at
			FROM contact_inquiries
			ORDER BY created_at DESC
			LIMIT $1
		`, limit)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []models.ContactInquiry
	for rows.Next() {
		var item models.ContactInquiry
		if err := rows.Scan(&item.ID, &item.Name, &item.Email, &item.Subject, &item.Message, &item.Status, &item.AdminNotes, &item.CreatedAt, &item.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, nil
}

func (s *EventService) UpdateContactInquiryStatus(ctx context.Context, id uuid.UUID, status, adminNotes string) (*models.ContactInquiry, error) {
	norm := strings.ToUpper(strings.TrimSpace(status))
	if norm != "NEW" && norm != "IN_PROGRESS" && norm != "RESOLVED" {
		return nil, errors.New("status must be NEW, IN_PROGRESS, or RESOLVED")
	}
	var item models.ContactInquiry
	err := s.pool.QueryRow(ctx, `
		UPDATE contact_inquiries SET
			status = $2,
			admin_notes = COALESCE(NULLIF($3, ''), admin_notes),
			updated_at = NOW()
		WHERE id = $1
		RETURNING id, name, email, subject, message, status, COALESCE(admin_notes, ''), created_at, updated_at
	`, id, norm, strings.TrimSpace(adminNotes)).Scan(
		&item.ID, &item.Name, &item.Email, &item.Subject, &item.Message, &item.Status, &item.AdminNotes, &item.CreatedAt, &item.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrInquiryNotFound
		}
		return nil, err
	}
	return &item, nil
}

func (s *EventService) ListNotificationsAdmin(ctx context.Context, limit int) ([]models.NotificationRecord, error) {
	if limit < 1 || limit > 200 {
		limit = 50
	}
	rows, err := s.pool.Query(ctx, `
		SELECT id, recipient_email, COALESCE(recipient_name, ''), template_key, subject, provider, delivery_status, COALESCE(error_message, ''), created_at, sent_at
		FROM notifications
		ORDER BY created_at DESC
		LIMIT $1
	`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []models.NotificationRecord
	for rows.Next() {
		var n models.NotificationRecord
		if err := rows.Scan(&n.ID, &n.RecipientEmail, &n.RecipientName, &n.TemplateKey, &n.Subject, &n.Provider, &n.DeliveryStatus, &n.ErrorMessage, &n.CreatedAt, &n.SentAt); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, nil
}
