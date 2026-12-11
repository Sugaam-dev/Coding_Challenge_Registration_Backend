package services

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pmrg/code-for-society/backend/internal/database"
	"github.com/pmrg/code-for-society/backend/internal/models"
)

var (
	ErrEventNotFound     = errors.New("event not found")
	ErrChallengeNotFound = errors.New("challenge not found")
	ErrCategoryNotFound  = errors.New("category not found")
	ErrInquiryNotFound   = errors.New("contact inquiry not found")
	ErrEventValidation   = errors.New("event configuration validation failed")
	slugCleanRe          = regexp.MustCompile(`[^a-z0-9-]+`)
)

const (
	cacheKeyPrimaryEvent = "cache:event:primary"
	cacheKeyChallenges   = "cache:event:challenges:"
	cacheKeyCategories   = "cache:event:categories:"
)

type EventService struct {
	pool  *pgxpool.Pool
	cache database.CacheStore
}

func NewEventService(pool *pgxpool.Pool, cache ...database.CacheStore) *EventService {
	var c database.CacheStore
	if len(cache) > 0 {
		c = cache[0]
	}
	return &EventService{pool: pool, cache: c}
}

func (s *EventService) invalidateEventCache(ctx context.Context, eventID uuid.UUID) {
	if s.cache == nil {
		return
	}
	_ = s.cache.Delete(ctx, cacheKeyPrimaryEvent)
	_ = s.cache.Delete(ctx, cacheKeyChallenges+eventID.String())
	_ = s.cache.Delete(ctx, cacheKeyCategories+eventID.String())
}

func (s *EventService) GetPrimaryEvent(ctx context.Context) (*models.Event, error) {
	if s.cache != nil {
		if raw, hit, err := s.cache.Get(ctx, cacheKeyPrimaryEvent); err == nil && hit {
			var cached models.Event
			if json.Unmarshal([]byte(raw), &cached) == nil {
				return &cached, nil
			}
		}
	}
	var e models.Event
	err := s.pool.QueryRow(ctx, `
		SELECT id, slug, name, organiser, tagline, description,
		       is_registration_open, payment_approval_required, registration_capacity, registration_deadline,
		       event_start_date, finale_date, finale_venue,
		       solo_fee_inr, team2_fee_inr, team4_fee_inr, gst_rate_percent,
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
		&e.IsRegistrationOpen, &e.PaymentApprovalRequired, &e.RegistrationCapacity, &e.RegistrationDeadline,
		&e.EventStartDate, &e.FinaleDate, &e.FinaleVenue,
		&e.SoloFeeINR, &e.Team2FeeINR, &e.Team4FeeINR, &e.GSTRatePercent,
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
	if s.cache != nil {
		if b, mErr := json.Marshal(e); mErr == nil {
			_ = s.cache.Set(ctx, cacheKeyPrimaryEvent, string(b), 2*time.Minute)
		}
	}
	return &e, nil
}

// CalculateGST returns rounded GST and GST-inclusive total in INR for a given base fee and GST rate %.
func CalculateGST(baseINR, gstRate int) (gstINR, totalINR int) {
	if baseINR <= 0 {
		return 0, 0
	}
	if gstRate <= 0 {
		return 0, baseINR
	}
	gstINR = int(math.Round(float64(baseINR) * float64(gstRate) / 100.0))
	return gstINR, baseINR + gstINR
}

// SplitInclusiveGST extracts taxable base & GST components from an already GST-inclusive amount.
func SplitInclusiveGST(totalINR, gstRate int) (baseINR, gstINR int) {
	if totalINR <= 0 {
		return 0, 0
	}
	if gstRate <= 0 {
		return totalINR, 0
	}
	baseINR = int(math.Round(float64(totalINR) * 100.0 / float64(100+gstRate)))
	gstINR = totalINR - baseINR
	return baseINR, gstINR
}

// NormalizeTierWithGST computes authoritative GST & payable totals on a RegistrationTier from its Base Fee(s).
func NormalizeTierWithGST(t *models.RegistrationTier, gstRate int) {
	if t.InitialBaseFeeINR == 0 && t.SelectionBaseFeeINR == 0 && t.BaseFeeINR == 0 {
		if t.InitialFeeINR > 0 {
			t.InitialBaseFeeINR = t.InitialFeeINR
		} else if t.FeeINR > 0 {
			t.InitialBaseFeeINR = t.FeeINR
		}
		if t.SelectionFeeINR > 0 {
			t.SelectionBaseFeeINR = t.SelectionFeeINR
		}
	}
	t.InitialGSTINR, t.InitialFeeINR = CalculateGST(t.InitialBaseFeeINR, gstRate)
	t.SelectionGSTINR, t.SelectionFeeINR = CalculateGST(t.SelectionBaseFeeINR, gstRate)
	t.BaseFeeINR = t.InitialBaseFeeINR + t.SelectionBaseFeeINR
	t.GSTAmountINR = t.InitialGSTINR + t.SelectionGSTINR
	t.FeeINR = t.InitialFeeINR + t.SelectionFeeINR
}

// ResolveRegistrationTierBreakdown returns team_size, initial/selection base + GST + total INR, gstRate, and found.
func ResolveRegistrationTierBreakdown(ev *models.Event, regType string) (teamSize, initBase, initGST, initTotal, selBase, selGST, selTotal, gstRate int, ok bool) {
	if ev == nil {
		return 0, 0, 0, 0, 0, 0, 0, 0, false
	}
	gstRate = ev.GSTRatePercent
	if len(ev.RegistrationTiers) > 0 {
		var tiers []models.RegistrationTier
		if json.Unmarshal(ev.RegistrationTiers, &tiers) == nil && len(tiers) > 0 {
			for _, t := range tiers {
				if t.IsActive && strings.EqualFold(t.Code, regType) && t.TeamSize >= 1 {
					if t.InitialBaseFeeINR > 0 || t.SelectionBaseFeeINR > 0 || t.InitialGSTINR > 0 || t.SelectionGSTINR > 0 {
						return t.TeamSize, t.InitialBaseFeeINR, t.InitialGSTINR, t.InitialFeeINR, t.SelectionBaseFeeINR, t.SelectionGSTINR, t.SelectionFeeINR, gstRate, true
					}
					initF := t.InitialFeeINR
					selF := t.SelectionFeeINR
					if initF == 0 && selF == 0 && t.FeeINR > 0 {
						initF = t.FeeINR
					}
					if initF >= 0 && selF >= 0 {
						ib, ig := SplitInclusiveGST(initF, gstRate)
						sb, sg := SplitInclusiveGST(selF, gstRate)
						return t.TeamSize, ib, ig, initF, sb, sg, selF, gstRate, true
					}
				}
			}
		}
	}
	switch regType {
	case "solo":
		ib, ig := SplitInclusiveGST(ev.SoloFeeINR, gstRate)
		return 1, ib, ig, ev.SoloFeeINR, 0, 0, 0, gstRate, true
	case "team_2":
		ib, ig := SplitInclusiveGST(ev.Team2FeeINR, gstRate)
		return 2, ib, ig, ev.Team2FeeINR, 0, 0, 0, gstRate, true
	case "team_4":
		ib, ig := SplitInclusiveGST(ev.Team4FeeINR, gstRate)
		return 4, ib, ig, ev.Team4FeeINR, 0, 0, 0, gstRate, true
	default:
		return 0, 0, 0, 0, 0, 0, 0, gstRate, false
	}
}

// ResolveRegistrationTierFees returns team_size, initial_fee_inr, and selection_fee_inr for an active tier.
func ResolveRegistrationTierFees(ev *models.Event, regType string) (int, int, int, bool) {
	ts, _, _, initTotal, _, _, selTotal, _, ok := ResolveRegistrationTierBreakdown(ev, regType)
	return ts, initTotal, selTotal, ok
}

func ResolveRegistrationTier(ev *models.Event, regType string) (int, int, bool) {
	ts, initFee, selFee, ok := ResolveRegistrationTierFees(ev, regType)
	return ts, initFee + selFee, ok
}

func (s *EventService) ListChallenges(ctx context.Context, eventID uuid.UUID) ([]models.Challenge, error) {
	cKey := cacheKeyChallenges + eventID.String()
	if s.cache != nil {
		if raw, hit, err := s.cache.Get(ctx, cKey); err == nil && hit {
			var cached []models.Challenge
			if json.Unmarshal([]byte(raw), &cached) == nil {
				return cached, nil
			}
		}
	}

	rows, err := s.pool.Query(ctx, `
		SELECT c.id, c.event_id, c.category_id, COALESCE(cat.slug, ''), COALESCE(cat.name, c.sector),
		       c.slug, c.code, c.sector, c.title, c.short_summary, c.problem_statement,
		       c.what_to_build, c.expected_features, c.live_demo_scenario, c.expected_social_impact,
		       c.important_notes, c.deliverables, c.accent_color, c.sort_order, c.is_active
		FROM challenges c
		LEFT JOIN challenge_categories cat ON cat.id = c.category_id
		WHERE c.event_id = $1 AND c.is_active = TRUE
		ORDER BY c.sort_order ASC
	`, eventID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []models.Challenge
	for rows.Next() {
		var c models.Challenge
		if err := rows.Scan(
			&c.ID, &c.EventID, &c.CategoryID, &c.CategorySlug, &c.CategoryName,
			&c.Slug, &c.Code, &c.Sector, &c.Title, &c.ShortSummary, &c.ProblemStatement,
			&c.WhatToBuild, &c.ExpectedFeatures, &c.LiveDemoScenario, &c.ExpectedSocialImpact,
			&c.ImportantNotes, &c.Deliverables, &c.AccentColor, &c.SortOrder, &c.IsActive,
		); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	if s.cache != nil {
		if b, mErr := json.Marshal(out); mErr == nil {
			_ = s.cache.Set(ctx, cKey, string(b), 2*time.Minute)
		}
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
	Name                    *string          `json:"name"`
	Tagline                 *string          `json:"tagline"`
	Description             *string          `json:"description"`
	IsRegistrationOpen      *bool            `json:"is_registration_open"`
	PaymentApprovalRequired *bool            `json:"payment_approval_required"`
	RegistrationCapacity    *int             `json:"registration_capacity"`
	RegistrationDeadline *string          `json:"registration_deadline"`
	EventStartDate       *string          `json:"event_start_date"`
	FinaleDate           *string          `json:"finale_date"`
	FinaleVenue          *string          `json:"finale_venue"`
	SoloFeeINR           *int             `json:"solo_fee_inr"`
	Team2FeeINR          *int             `json:"team2_fee_inr"`
	Team4FeeINR          *int             `json:"team4_fee_inr"`
	GSTRatePercent       *int             `json:"gst_rate_percent"`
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

func validateOptionalISO8601(field string, val *string) error {
	if val == nil {
		return nil
	}
	trimmed := strings.TrimSpace(*val)
	if trimmed == "" {
		return nil
	}
	if _, err := time.Parse(time.RFC3339, trimmed); err == nil {
		return nil
	}
	if _, err := time.Parse("2006-01-02T15:04", trimmed); err == nil {
		return nil
	}
	return errors.New(ErrEventValidation.Error() + ": " + field + " must be a valid ISO-8601 date/time (e.g. 2026-12-15T10:00:00Z)")
}

func (s *EventService) UpdateEventConfig(ctx context.Context, eventID uuid.UUID, in UpdateEventConfigInput) (*models.Event, error) {
	if in.Name != nil {
		n := strings.TrimSpace(*in.Name)
		if len(n) < 3 || len(n) > 150 {
			return nil, errors.New(ErrEventValidation.Error() + ": event name must be 3 to 150 characters")
		}
		in.Name = &n
	}
	if in.Tagline != nil {
		t := strings.TrimSpace(*in.Tagline)
		if len(t) < 3 || len(t) > 200 {
			return nil, errors.New(ErrEventValidation.Error() + ": tagline must be 3 to 200 characters")
		}
		in.Tagline = &t
	}
	if in.AnnouncementBanner != nil && len(strings.TrimSpace(*in.AnnouncementBanner)) > 500 {
		return nil, errors.New(ErrEventValidation.Error() + ": announcement_banner cannot exceed 500 characters")
	}
	if in.FinaleVenue != nil && len(strings.TrimSpace(*in.FinaleVenue)) > 200 {
		return nil, errors.New(ErrEventValidation.Error() + ": finale_venue cannot exceed 200 characters")
	}
	if in.ContactEmail != nil && strings.TrimSpace(*in.ContactEmail) != "" {
		em, err := NormalizeEmail(*in.ContactEmail)
		if err != nil {
			return nil, errors.New(ErrEventValidation.Error() + ": contact_email must be a valid email address")
		}
		in.ContactEmail = &em
	}
	if in.ContactPhone != nil && strings.TrimSpace(*in.ContactPhone) != "" {
		ph := strings.TrimSpace(*in.ContactPhone)
		if len(ph) < 7 || len(ph) > 30 {
			return nil, errors.New(ErrEventValidation.Error() + ": contact_phone must be 7 to 30 characters")
		}
		in.ContactPhone = &ph
	}
	if err := validateOptionalISO8601("event_start_date", in.EventStartDate); err != nil {
		return nil, err
	}
	if err := validateOptionalISO8601("registration_deadline", in.RegistrationDeadline); err != nil {
		return nil, err
	}
	if err := validateOptionalISO8601("finale_date", in.FinaleDate); err != nil {
		return nil, err
	}
	if in.SoloFeeINR != nil && *in.SoloFeeINR < 0 {
		return nil, errors.New("solo_fee_inr cannot be negative")
	}
	if in.Team2FeeINR != nil && *in.Team2FeeINR < 0 {
		return nil, errors.New("team2_fee_inr cannot be negative")
	}
	if in.Team4FeeINR != nil && *in.Team4FeeINR < 0 {
		return nil, errors.New("team4_fee_inr cannot be negative")
	}
	if in.PrizePoolTotalINR != nil && *in.PrizePoolTotalINR < 0 {
		return nil, errors.New("prize_pool_total_inr cannot be negative")
	}
	if in.GSTRatePercent != nil && (*in.GSTRatePercent < 0 || *in.GSTRatePercent > 28) {
		return nil, errors.New("gst_rate_percent must be between 0 and 28")
	}
	if in.RegistrationCapacity != nil && *in.RegistrationCapacity <= 0 {
		return nil, errors.New("registration_capacity must be greater than 0")
	}
	if in.SocialLinks != nil {
		var links map[string]string
		if json.Unmarshal(*in.SocialLinks, &links) == nil {
			for k, u := range links {
				if !IsValidHTTPURL(u) {
					return nil, errors.New("social_links." + k + " must be a valid http(s) URL")
				}
			}
		}
	}

	effectiveGST := 18
	if in.GSTRatePercent != nil {
		effectiveGST = *in.GSTRatePercent
	} else {
		_ = s.pool.QueryRow(ctx, "SELECT gst_rate_percent FROM events WHERE id = $1", eventID).Scan(&effectiveGST)
	}

	// Keep legacy fee columns synchronized if dynamic registration_tiers are provided.
	if in.RegistrationTiers != nil {
		var tiers []models.RegistrationTier
		if err := json.Unmarshal(*in.RegistrationTiers, &tiers); err != nil {
			return nil, errors.New("invalid registration_tiers payload")
		}
		for i, t := range tiers {
			if strings.TrimSpace(t.Code) == "" || strings.TrimSpace(t.Label) == "" {
				return nil, errors.New("each registration tier requires code and label")
			}
			if t.TeamSize < 1 || t.TeamSize > 20 {
				return nil, errors.New("tier team_size must be between 1 and 20")
			}
			if t.InitialBaseFeeINR < 0 || t.SelectionBaseFeeINR < 0 || t.InitialFeeINR < 0 || t.SelectionFeeINR < 0 || t.FeeINR < 0 {
				return nil, errors.New("tier fees cannot be negative")
			}
			NormalizeTierWithGST(&tiers[i], effectiveGST)
			fee := tiers[i].FeeINR
			switch t.Code {
			case "solo":
				in.SoloFeeINR = &fee
			case "team_2":
				in.Team2FeeINR = &fee
			case "team_4":
				in.Team4FeeINR = &fee
			}
		}
		if normalized, mErr := json.Marshal(tiers); mErr == nil {
			raw := json.RawMessage(normalized)
			in.RegistrationTiers = &raw
		}
	}

	_, err := s.pool.Exec(ctx, `
		UPDATE events SET
			name = COALESCE($2, name),
			tagline = COALESCE($3, tagline),
			description = COALESCE($4, description),
			is_registration_open = COALESCE($5, is_registration_open),
			payment_approval_required = COALESCE($27, payment_approval_required),
			gst_rate_percent = COALESCE($28, gst_rate_percent),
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
		in.AnnouncementBanner, in.RefundPolicy, in.TermsVersion, in.PrivacyVersion, in.PaymentApprovalRequired, in.GSTRatePercent)
	if err != nil {
		return nil, err
	}
	s.invalidateEventCache(ctx, eventID)
	return s.GetPrimaryEvent(ctx)
}

// UpdateEventTiers updates registration tiers & split-fee pricing with automatic backend GST calculation.
func (s *EventService) UpdateEventTiers(ctx context.Context, eventID uuid.UUID, tiers []models.RegistrationTier, gstRateOpt ...*int) (*models.Event, error) {
	if len(tiers) == 0 {
		return nil, errors.New("at least one registration tier is required")
	}
	effectiveGST := 18
	var explicitGST *int
	if len(gstRateOpt) > 0 && gstRateOpt[0] != nil {
		if *gstRateOpt[0] < 0 || *gstRateOpt[0] > 28 {
			return nil, errors.New("gst_rate_percent must be between 0 and 28")
		}
		effectiveGST = *gstRateOpt[0]
		explicitGST = gstRateOpt[0]
	} else {
		_ = s.pool.QueryRow(ctx, "SELECT gst_rate_percent FROM events WHERE id = $1", eventID).Scan(&effectiveGST)
	}

	seen := make(map[string]struct{}, len(tiers))
	var soloFee, team2Fee, team4Fee *int
	for i := range tiers {
		tiers[i].Code = strings.ToLower(strings.TrimSpace(tiers[i].Code))
		tiers[i].Label = strings.TrimSpace(tiers[i].Label)
		if tiers[i].Code == "" || tiers[i].Label == "" {
			return nil, errors.New("each registration tier requires code and label")
		}
		if _, dup := seen[tiers[i].Code]; dup {
			return nil, errors.New("duplicate tier code: " + tiers[i].Code)
		}
		seen[tiers[i].Code] = struct{}{}
		if tiers[i].TeamSize <= 0 {
			return nil, errors.New("tier team_size must be at least 1")
		}
		if tiers[i].InitialBaseFeeINR < 0 || tiers[i].SelectionBaseFeeINR < 0 || tiers[i].InitialFeeINR < 0 || tiers[i].SelectionFeeINR < 0 || tiers[i].FeeINR < 0 {
			return nil, errors.New("tier fees cannot be negative")
		}
		NormalizeTierWithGST(&tiers[i], effectiveGST)
		fee := tiers[i].FeeINR
		switch tiers[i].Code {
		case "solo":
			soloFee = &fee
		case "team_2":
			team2Fee = &fee
		case "team_4":
			team4Fee = &fee
		}
	}
	raw, err := json.Marshal(tiers)
	if err != nil {
		return nil, err
	}
	_, err = s.pool.Exec(ctx, `
		UPDATE events SET
			gst_rate_percent = COALESCE($6, gst_rate_percent),
			registration_tiers_json = $2,
			solo_fee_inr = COALESCE($3, solo_fee_inr),
			team2_fee_inr = COALESCE($4, team2_fee_inr),
			team4_fee_inr = COALESCE($5, team4_fee_inr),
			updated_at = NOW()
		WHERE id = $1
	`, eventID, string(raw), soloFee, team2Fee, team4Fee, explicitGST)
	if err != nil {
		return nil, err
	}
	s.invalidateEventCache(ctx, eventID)
	return s.GetPrimaryEvent(ctx)
}

// UpdateEventPrizes updates only prizes and prize pool totals for an event.
func (s *EventService) UpdateEventPrizes(ctx context.Context, eventID uuid.UUID, prizes []models.EventPrize, totalINR *int, confirmed *bool) (*models.Event, error) {
	sum := 0
	for i := range prizes {
		prizes[i].Title = strings.TrimSpace(prizes[i].Title)
		if prizes[i].Title == "" {
			return nil, errors.New("each prize requires a title")
		}
		if prizes[i].AmountINR < 0 {
			return nil, errors.New("prize amount cannot be negative")
		}
		sum += prizes[i].AmountINR
	}
	if totalINR != nil && *totalINR < 0 {
		return nil, errors.New("prize_pool_total_inr cannot be negative")
	}
	if totalINR == nil && len(prizes) > 0 {
		totalINR = &sum
	}
	raw, err := json.Marshal(prizes)
	if err != nil {
		return nil, err
	}
	_, err = s.pool.Exec(ctx, `
		UPDATE events SET
			prizes_json = $2,
			prize_pool_total_inr = COALESCE($3, prize_pool_total_inr),
			prize_pool_confirmed = COALESCE($4, prize_pool_confirmed),
			updated_at = NOW()
		WHERE id = $1
	`, eventID, string(raw), totalINR, confirmed)
	if err != nil {
		return nil, err
	}
	s.invalidateEventCache(ctx, eventID)
	return s.GetPrimaryEvent(ctx)
}

// UpdateEventTimeline updates only the round timeline stages for an event.
func (s *EventService) UpdateEventTimeline(ctx context.Context, eventID uuid.UUID, timeline []models.TimelineStage) (*models.Event, error) {
	for i := range timeline {
		timeline[i].Stage = strings.TrimSpace(timeline[i].Stage)
		timeline[i].Title = strings.TrimSpace(timeline[i].Title)
		if timeline[i].Stage == "" || timeline[i].Title == "" {
			return nil, errors.New("each timeline stage requires stage and title")
		}
	}
	raw, err := json.Marshal(timeline)
	if err != nil {
		return nil, err
	}
	_, err = s.pool.Exec(ctx, `
		UPDATE events SET
			timeline_json = $2,
			updated_at = NOW()
		WHERE id = $1
	`, eventID, string(raw))
	if err != nil {
		return nil, err
	}
	s.invalidateEventCache(ctx, eventID)
	return s.GetPrimaryEvent(ctx)
}

type CategoryUpsertInput struct {
	Slug        string `json:"slug"`
	Name        string `json:"name"`
	Description string `json:"description"`
	AccentColor string `json:"accent_color"`
	SortOrder   int    `json:"sort_order"`
	IsActive    *bool  `json:"is_active"`
}

func (s *EventService) ListCategories(ctx context.Context, eventID uuid.UUID, includeInactive bool) ([]models.ChallengeCategory, error) {
	if !includeInactive && s.cache != nil {
		if raw, hit, err := s.cache.Get(ctx, cacheKeyCategories+eventID.String()); err == nil && hit {
			var cached []models.ChallengeCategory
			if json.Unmarshal([]byte(raw), &cached) == nil {
				return cached, nil
			}
		}
	}
	query := `
		SELECT id, event_id, slug, name, description, accent_color, sort_order, is_active
		FROM challenge_categories
		WHERE event_id = $1
	`
	if !includeInactive {
		query += " AND is_active = TRUE"
	}
	query += " ORDER BY sort_order ASC, created_at ASC"

	rows, err := s.pool.Query(ctx, query, eventID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []models.ChallengeCategory
	for rows.Next() {
		var cat models.ChallengeCategory
		if err := rows.Scan(&cat.ID, &cat.EventID, &cat.Slug, &cat.Name, &cat.Description, &cat.AccentColor, &cat.SortOrder, &cat.IsActive); err != nil {
			return nil, err
		}
		out = append(out, cat)
	}
	if !includeInactive && s.cache != nil {
		if b, err := json.Marshal(out); err == nil {
			_ = s.cache.Set(ctx, cacheKeyCategories+eventID.String(), string(b), 2*time.Minute)
		}
	}
	return out, nil
}

func (s *EventService) CreateCategory(ctx context.Context, eventID uuid.UUID, in CategoryUpsertInput) (*models.ChallengeCategory, error) {
	name := strings.TrimSpace(in.Name)
	slug := sanitizeSlug(in.Slug)
	if slug == "" {
		slug = sanitizeSlug(name)
	}
	if slug == "" || name == "" {
		return nil, errors.New("category name and slug are required")
	}
	accent := strings.TrimSpace(in.AccentColor)
	if accent == "" {
		accent = "#00D4FF"
	}
	sortOrder := in.SortOrder
	if sortOrder <= 0 {
		sortOrder = 10
	}
	isActive := true
	if in.IsActive != nil {
		isActive = *in.IsActive
	}

	var cat models.ChallengeCategory
	err := s.pool.QueryRow(ctx, `
		INSERT INTO challenge_categories (event_id, slug, name, description, accent_color, sort_order, is_active)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		RETURNING id, event_id, slug, name, description, accent_color, sort_order, is_active
	`, eventID, slug, name, strings.TrimSpace(in.Description), accent, sortOrder, isActive).Scan(
		&cat.ID, &cat.EventID, &cat.Slug, &cat.Name, &cat.Description, &cat.AccentColor, &cat.SortOrder, &cat.IsActive,
	)
	if err != nil {
		return nil, err
	}
	s.invalidateEventCache(ctx, eventID)
	return &cat, nil
}

func (s *EventService) UpdateCategory(ctx context.Context, slug string, in CategoryUpsertInput) (*models.ChallengeCategory, error) {
	var cat models.ChallengeCategory
	err := s.pool.QueryRow(ctx, `
		UPDATE challenge_categories SET
			name = COALESCE(NULLIF($2, ''), name),
			description = COALESCE($3, description),
			accent_color = COALESCE(NULLIF($4, ''), accent_color),
			sort_order = CASE WHEN $5 > 0 THEN $5 ELSE sort_order END,
			is_active = COALESCE($6, is_active),
			updated_at = NOW()
		WHERE slug = $1
		RETURNING id, event_id, slug, name, description, accent_color, sort_order, is_active
	`, slug, strings.TrimSpace(in.Name), strings.TrimSpace(in.Description), strings.TrimSpace(in.AccentColor), in.SortOrder, in.IsActive).Scan(
		&cat.ID, &cat.EventID, &cat.Slug, &cat.Name, &cat.Description, &cat.AccentColor, &cat.SortOrder, &cat.IsActive,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrCategoryNotFound
		}
		return nil, err
	}
	s.invalidateEventCache(ctx, cat.EventID)
	return &cat, nil
}

func (s *EventService) DeleteCategory(ctx context.Context, slug string) error {
	var eventID uuid.UUID
	err := s.pool.QueryRow(ctx, `DELETE FROM challenge_categories WHERE slug = $1 RETURNING event_id`, slug).Scan(&eventID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrCategoryNotFound
		}
		return err
	}
	s.invalidateEventCache(ctx, eventID)
	return nil
}

type ChallengeUpsertInput struct {
	CategoryID           *uuid.UUID      `json:"category_id"`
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
		SELECT c.id, c.event_id, c.category_id, COALESCE(cat.slug, ''), COALESCE(cat.name, c.sector),
		       c.slug, c.code, c.sector, c.title, c.short_summary, c.problem_statement,
		       c.what_to_build, c.expected_features, c.live_demo_scenario, c.expected_social_impact,
		       c.important_notes, c.deliverables, c.accent_color, c.sort_order, c.is_active
		FROM challenges c
		LEFT JOIN challenge_categories cat ON cat.id = c.category_id
		WHERE c.event_id = $1
		ORDER BY c.sort_order ASC, c.created_at ASC
	`, eventID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []models.Challenge
	for rows.Next() {
		var c models.Challenge
		if err := rows.Scan(
			&c.ID, &c.EventID, &c.CategoryID, &c.CategorySlug, &c.CategoryName,
			&c.Slug, &c.Code, &c.Sector, &c.Title, &c.ShortSummary, &c.ProblemStatement,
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
			event_id, category_id, slug, code, sector, title, short_summary, problem_statement,
			what_to_build, expected_features, live_demo_scenario, expected_social_impact,
			important_notes, deliverables, accent_color, sort_order, is_active
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17)
		RETURNING id, event_id, category_id, slug, code, sector, title, short_summary, problem_statement,
		          what_to_build, expected_features, live_demo_scenario, expected_social_impact,
		          important_notes, deliverables, accent_color, sort_order, is_active
	`, eventID, in.CategoryID, slug, strings.TrimSpace(in.Code), strings.ToUpper(strings.TrimSpace(in.Sector)),
		strings.TrimSpace(in.Title), strings.TrimSpace(in.ShortSummary), strings.TrimSpace(in.ProblemStatement),
		defaultJSONBytes(in.WhatToBuild, "[]"), defaultJSONBytes(in.ExpectedFeatures, "[]"),
		defaultJSONBytes(in.LiveDemoScenario, "{}"), strings.TrimSpace(in.ExpectedSocialImpact),
		in.ImportantNotes, defaultJSONBytes(in.Deliverables, "[]"), accent, sortOrder, isActive,
	).Scan(
		&c.ID, &c.EventID, &c.CategoryID, &c.Slug, &c.Code, &c.Sector, &c.Title, &c.ShortSummary, &c.ProblemStatement,
		&c.WhatToBuild, &c.ExpectedFeatures, &c.LiveDemoScenario, &c.ExpectedSocialImpact,
		&c.ImportantNotes, &c.Deliverables, &c.AccentColor, &c.SortOrder, &c.IsActive,
	)
	if err != nil {
		return nil, err
	}
	s.invalidateEventCache(ctx, eventID)
	return &c, nil
}

func (s *EventService) UpdateChallengeFull(ctx context.Context, slug string, in ChallengeUpsertInput) (*models.Challenge, error) {
	var c models.Challenge
	err := s.pool.QueryRow(ctx, `
		UPDATE challenges SET
			category_id = COALESCE($2, category_id),
			code = COALESCE(NULLIF($3, ''), code),
			sector = COALESCE(NULLIF($4, ''), sector),
			title = COALESCE(NULLIF($5, ''), title),
			short_summary = COALESCE(NULLIF($6, ''), short_summary),
			problem_statement = COALESCE(NULLIF($7, ''), problem_statement),
			what_to_build = COALESCE($8, what_to_build),
			expected_features = COALESCE($9, expected_features),
			live_demo_scenario = COALESCE($10, live_demo_scenario),
			expected_social_impact = COALESCE(NULLIF($11, ''), expected_social_impact),
			important_notes = COALESCE($12, important_notes),
			deliverables = COALESCE($13, deliverables),
			accent_color = COALESCE(NULLIF($14, ''), accent_color),
			sort_order = CASE WHEN $15 > 0 THEN $15 ELSE sort_order END,
			is_active = COALESCE($16, is_active),
			updated_at = NOW()
		WHERE slug = $1
		RETURNING id, event_id, category_id, slug, code, sector, title, short_summary, problem_statement,
		          what_to_build, expected_features, live_demo_scenario, expected_social_impact,
		          important_notes, deliverables, accent_color, sort_order, is_active
	`, slug, in.CategoryID, strings.TrimSpace(in.Code), strings.ToUpper(strings.TrimSpace(in.Sector)),
		strings.TrimSpace(in.Title), strings.TrimSpace(in.ShortSummary), strings.TrimSpace(in.ProblemStatement),
		nullIfEmptyJSON(in.WhatToBuild), nullIfEmptyJSON(in.ExpectedFeatures), nullIfEmptyJSON(in.LiveDemoScenario),
		strings.TrimSpace(in.ExpectedSocialImpact), in.ImportantNotes, nullIfEmptyJSON(in.Deliverables),
		strings.TrimSpace(in.AccentColor), in.SortOrder, in.IsActive,
	).Scan(
		&c.ID, &c.EventID, &c.CategoryID, &c.Slug, &c.Code, &c.Sector, &c.Title, &c.ShortSummary, &c.ProblemStatement,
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
