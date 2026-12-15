package services

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pmrg/code-for-society/backend/internal/database"
)

var ErrInvalidOverviewMetric = errors.New("unknown overview metric")

const cacheKeyAnalyticsOverview = "cache:analytics:overview"

type AnalyticsService struct {
	pool       *pgxpool.Pool
	cache      database.CacheStore
	overviewMu sync.Mutex
}

func NewAnalyticsService(pool *pgxpool.Pool, cache ...database.CacheStore) *AnalyticsService {
	var c database.CacheStore
	if len(cache) > 0 {
		c = cache[0]
	}
	return &AnalyticsService{pool: pool, cache: c}
}

func (s *AnalyticsService) TrackEvent(ctx context.Context, eventName, fingerprint, pagePath, challengeSlug, regType string, meta map[string]interface{}) error {
	allowed := map[string]bool{
		"page_view":              true,
		"registration_visit":     true,
		"registration_started":   true,
		"registration_completed": true,
		"challenge_viewed":       true,
	}
	if !allowed[eventName] {
		return nil
	}
	metaBytes, _ := json.Marshal(meta)
	if len(metaBytes) == 0 || string(metaBytes) == "null" {
		metaBytes = []byte("{}")
	}
	_, err := s.pool.Exec(ctx, `
		INSERT INTO analytics_events (event_name, session_fingerprint, page_path, challenge_slug, registration_type, metadata)
		VALUES ($1, $2, $3, $4, $5, $6)
	`, eventName, fingerprint, pagePath, challengeSlug, regType, string(metaBytes))
	return err
}

type OverviewStats struct {
	TotalUsers                 int               `json:"total_users"`
	UsersWithoutRegistration   int               `json:"users_without_registration"`
	TotalRegistrations         int               `json:"total_registrations"`
	ConfirmedRegistrations     int                 `json:"confirmed_registrations"`
	PendingRegistrations       int                 `json:"pending_registrations"`
	UnderReviewCount           int                 `json:"under_review_count"`
	PaymentEligibleCount       int                 `json:"payment_eligible_count"`
	PaymentExpiredCount        int                 `json:"payment_expired_count"`
	WaitlistedCount            int                 `json:"waitlisted_count"`
	RejectedCount              int                 `json:"rejected_count"`
	WillingYesCount            int                 `json:"willing_yes_count"`
	WillingNoCount             int                 `json:"willing_no_count"`
	WillingPendingCount        int                 `json:"willing_pending_count"`
	ProjectedInitialRevenueINR int64               `json:"projected_initial_revenue_inr"`
	FailedPayments             int                 `json:"failed_payments"`
	SoloRegistrations          int                 `json:"solo_registrations"`
	Team2Registrations         int                 `json:"team2_registrations"`
	Team4Registrations         int                 `json:"team4_registrations"`
	VerifiedRevenueINR         int64               `json:"verified_revenue_inr"`
	StudentRegistrations       int                 `json:"student_registrations"`
	WorkingProfessionals       int                 `json:"working_professionals"`
	FreelancerCount            int                 `json:"freelancer_registrations"`
	RecentGraduateCount        int                 `json:"recent_graduate_registrations"`
	OtherCategoryCount         int                 `json:"other_registrations"`
	ChallengeDistribution      []LabelCount        `json:"challenge_distribution"`
	StateDistribution          []LabelCount        `json:"state_distribution"`
	DailyTrends                []DailyTrendPoint   `json:"daily_trends"`
	Funnel                 FunnelMetrics       `json:"funnel"`
}

type LabelCount struct {
	Label string `json:"label"`
	Count int    `json:"count"`
}

type DailyTrendPoint struct {
	Date      string `json:"date"`
	Total     int    `json:"total"`
	Confirmed int    `json:"confirmed"`
}

type FunnelMetrics struct {
	WebsiteVisitors       int     `json:"website_visitors"`
	RegistrationVisits    int     `json:"registration_visits"`
	RegistrationStarted   int     `json:"registration_started"`
	RegistrationCompleted int     `json:"registration_completed"`
	AbandonedDrafts       int     `json:"abandoned_drafts"`
	PaymentSuccessCount   int     `json:"payment_success_count"`
	PaymentFailureCount   int     `json:"payment_failure_count"`
	PaymentSuccessRate    float64 `json:"payment_success_rate"`
	PaymentFailureRate    float64 `json:"payment_failure_rate"`
	ConversionRate        float64 `json:"conversion_rate"`
}

func (s *AnalyticsService) InvalidateOverviewCache(ctx context.Context) {
	if s.cache != nil {
		_ = s.cache.Delete(ctx, cacheKeyAnalyticsOverview)
	}
}

func (s *AnalyticsService) GetOverview(ctx context.Context) (*OverviewStats, error) {
	if s.cache != nil {
		if raw, hit, err := s.cache.Get(ctx, cacheKeyAnalyticsOverview); err == nil && hit {
			var cached OverviewStats
			if json.Unmarshal([]byte(raw), &cached) == nil {
				return &cached, nil
			}
		}
	}
	s.overviewMu.Lock()
	defer s.overviewMu.Unlock()
	if s.cache != nil {
		if raw, hit, err := s.cache.Get(ctx, cacheKeyAnalyticsOverview); err == nil && hit {
			var cached OverviewStats
			if json.Unmarshal([]byte(raw), &cached) == nil {
				return &cached, nil
			}
		}
	}
	stats := &OverviewStats{}

	_ = s.pool.QueryRow(ctx, `
		SELECT
			COUNT(*),
			COUNT(*) FILTER (WHERE NOT EXISTS (
				SELECT 1 FROM registrations r
				WHERE r.team_leader_user_id = u.id
				   OR EXISTS (
					   SELECT 1 FROM participants p
					   WHERE p.registration_id = r.id
					     AND (p.user_id = u.id OR LOWER(p.email) = LOWER(u.email))
				   )
			))
		FROM users u
	`).Scan(&stats.TotalUsers, &stats.UsersWithoutRegistration)

	err := s.pool.QueryRow(ctx, `
		SELECT
			COUNT(*),
			COUNT(*) FILTER (WHERE r.registration_status = 'CONFIRMED'),
			COUNT(*) FILTER (WHERE r.registration_status IN ('UNDER_REVIEW', 'PAYMENT_ELIGIBLE', 'PENDING_PAYMENT', 'PAYMENT_PROCESSING', 'DRAFT')),
			COUNT(*) FILTER (WHERE r.registration_status = 'UNDER_REVIEW'),
			COUNT(*) FILTER (WHERE r.registration_status = 'PAYMENT_ELIGIBLE'),
			COUNT(*) FILTER (WHERE r.registration_status = 'PAYMENT_EXPIRED'),
			COUNT(*) FILTER (WHERE r.registration_status = 'WAITLISTED'),
			COUNT(*) FILTER (WHERE r.registration_status = 'REJECTED'),
			COUNT(*) FILTER (WHERE COALESCE(rr.willing_to_pay, 'PENDING') = 'YES' AND r.registration_status != 'REJECTED'),
			COUNT(*) FILTER (WHERE COALESCE(rr.willing_to_pay, 'PENDING') = 'NO' AND r.registration_status != 'REJECTED'),
			COUNT(*) FILTER (WHERE COALESCE(rr.willing_to_pay, 'PENDING') = 'PENDING' AND r.registration_status IN ('UNDER_REVIEW', 'WAITLISTED')),
			COALESCE(SUM(CASE WHEN r.initial_fee_inr > 0 THEN r.initial_fee_inr ELSE r.total_amount END) FILTER (WHERE COALESCE(rr.willing_to_pay, 'PENDING') = 'YES' AND r.payment_status != 'SUCCESS' AND r.registration_status NOT IN ('REJECTED', 'PAYMENT_EXPIRED')), 0),
			COUNT(*) FILTER (WHERE r.registration_type = 'solo'),
			COUNT(*) FILTER (WHERE r.registration_type = 'team_2'),
			COUNT(*) FILTER (WHERE r.registration_type = 'team_4')
		FROM registrations r
		LEFT JOIN registration_reviews rr ON rr.registration_id = r.id
	`).Scan(
		&stats.TotalRegistrations,
		&stats.ConfirmedRegistrations,
		&stats.PendingRegistrations,
		&stats.UnderReviewCount,
		&stats.PaymentEligibleCount,
		&stats.PaymentExpiredCount,
		&stats.WaitlistedCount,
		&stats.RejectedCount,
		&stats.WillingYesCount,
		&stats.WillingNoCount,
		&stats.WillingPendingCount,
		&stats.ProjectedInitialRevenueINR,
		&stats.SoloRegistrations,
		&stats.Team2Registrations,
		&stats.Team4Registrations,
	)
	if err != nil {
		return nil, err
	}

	_ = s.pool.QueryRow(ctx, `
		SELECT
			COALESCE(SUM(amount) FILTER (WHERE payment_status = 'SUCCESS'), 0),
			COUNT(*) FILTER (WHERE payment_status = 'FAILED'),
			COUNT(*) FILTER (WHERE payment_status = 'SUCCESS')
		FROM payments
	`).Scan(&stats.VerifiedRevenueINR, &stats.FailedPayments, &stats.Funnel.PaymentSuccessCount)

	stats.Funnel.PaymentFailureCount = stats.FailedPayments
	totalPayAttempts := stats.Funnel.PaymentSuccessCount + stats.Funnel.PaymentFailureCount
	if totalPayAttempts > 0 {
		stats.Funnel.PaymentSuccessRate = float64(stats.Funnel.PaymentSuccessCount) * 100 / float64(totalPayAttempts)
		stats.Funnel.PaymentFailureRate = float64(stats.Funnel.PaymentFailureCount) * 100 / float64(totalPayAttempts)
	}

	// Participant category counts
	_ = s.pool.QueryRow(ctx, `
		SELECT
			COUNT(*) FILTER (WHERE participant_category = 'college_student'),
			COUNT(*) FILTER (WHERE participant_category = 'working_professional'),
			COUNT(*) FILTER (WHERE participant_category = 'freelancer'),
			COUNT(*) FILTER (WHERE participant_category = 'recent_graduate'),
			COUNT(*) FILTER (WHERE participant_category = 'other')
		FROM participants
	`).Scan(&stats.StudentRegistrations, &stats.WorkingProfessionals, &stats.FreelancerCount, &stats.RecentGraduateCount, &stats.OtherCategoryCount)

	// Challenge distribution
	cRows, err := s.pool.Query(ctx, `
		SELECT c.sector, COUNT(r.id)
		FROM challenges c
		LEFT JOIN registrations r ON r.challenge_id = c.id
		GROUP BY c.sector, c.sort_order
		ORDER BY c.sort_order ASC
	`)
	if err == nil {
		defer cRows.Close()
		for cRows.Next() {
			var lc LabelCount
			if err := cRows.Scan(&lc.Label, &lc.Count); err == nil {
				stats.ChallengeDistribution = append(stats.ChallengeDistribution, lc)
			}
		}
	}

	// State-wise distribution
	sRows, err := s.pool.Query(ctx, `
		SELECT state, COUNT(*)
		FROM participants
		GROUP BY state
		ORDER BY COUNT(*) DESC
		LIMIT 20
	`)
	if err == nil {
		defer sRows.Close()
		for sRows.Next() {
			var lc LabelCount
			if err := sRows.Scan(&lc.Label, &lc.Count); err == nil {
				stats.StateDistribution = append(stats.StateDistribution, lc)
			}
		}
	}

	// Daily registration trends (last 30 days)
	dRows, err := s.pool.Query(ctx, `
		SELECT TO_CHAR(created_at AT TIME ZONE 'UTC', 'YYYY-MM-DD') AS day,
		       COUNT(*) AS total,
		       COUNT(*) FILTER (WHERE registration_status = 'CONFIRMED') AS confirmed
		FROM registrations
		WHERE created_at >= NOW() - INTERVAL '30 days'
		GROUP BY day
		ORDER BY day ASC
	`)
	if err == nil {
		defer dRows.Close()
		for dRows.Next() {
			var dt DailyTrendPoint
			if err := dRows.Scan(&dt.Date, &dt.Total, &dt.Confirmed); err == nil {
				stats.DailyTrends = append(stats.DailyTrends, dt)
			}
		}
	}

	// Funnel metrics
	_ = s.pool.QueryRow(ctx, `
		SELECT
			COUNT(DISTINCT COALESCE(NULLIF(session_fingerprint, ''), id::text)) FILTER (WHERE event_name = 'page_view'),
			COUNT(DISTINCT COALESCE(NULLIF(session_fingerprint, ''), id::text)) FILTER (WHERE event_name = 'registration_visit'),
			COUNT(*) FILTER (WHERE event_name = 'registration_started'),
			COUNT(*) FILTER (WHERE event_name = 'registration_completed')
		FROM analytics_events
		WHERE created_at >= $1
	`, time.Now().UTC().AddDate(0, -3, 0)).Scan(
		&stats.Funnel.WebsiteVisitors,
		&stats.Funnel.RegistrationVisits,
		&stats.Funnel.RegistrationStarted,
		&stats.Funnel.RegistrationCompleted,
	)

	_ = s.pool.QueryRow(ctx, `
		SELECT COUNT(*) FROM registration_drafts WHERE status IN ('ACTIVE', 'EXPIRED') AND linked_registration_id IS NULL
	`).Scan(&stats.Funnel.AbandonedDrafts)

	if stats.Funnel.RegistrationVisits > 0 {
		stats.Funnel.ConversionRate = float64(stats.ConfirmedRegistrations) * 100 / float64(stats.Funnel.RegistrationVisits)
		if stats.Funnel.ConversionRate > 100 {
			stats.Funnel.ConversionRate = 100
		}
	}

	if s.cache != nil {
		if b, err := json.Marshal(stats); err == nil {
			_ = s.cache.Set(ctx, cacheKeyAnalyticsOverview, string(b), 5*time.Second)
		}
	}

	return stats, nil
}

type OverviewDetailFilter struct {
	Metric    string
	Subfilter string
	Sector    string
	Search    string
	Page      int
	Limit     int
}

type OverviewDetailResponse struct {
	Metric     string                   `json:"metric"`
	Title      string                   `json:"title"`
	Subtitle   string                   `json:"subtitle"`
	RecordKind string                   `json:"record_kind"`
	Summary    []LabelCount             `json:"summary"`
	Subfilters []LabelCount             `json:"subfilters"`
	Items      []map[string]interface{} `json:"items"`
	Total      int                      `json:"total"`
	Page       int                      `json:"page"`
	Limit      int                      `json:"limit"`
}

func (s *AnalyticsService) GetOverviewDetails(ctx context.Context, f OverviewDetailFilter) (*OverviewDetailResponse, error) {
	if f.Page < 1 {
		f.Page = 1
	}
	if f.Limit < 1 || f.Limit > 100 {
		f.Limit = 25
	}
	metric := strings.ToLower(strings.TrimSpace(f.Metric))
	sub := strings.ToLower(strings.TrimSpace(f.Subfilter))
	q := strings.TrimSpace(f.Search)
	sec := strings.TrimSpace(f.Sector)

	switch metric {
	case "registered-users":
		return s.queryOverviewUsers(ctx, metric, sub, q, f.Page, f.Limit)
	case "total-registrations", "confirmed-registrations", "pending-registrations",
		"tier-breakdown", "willing-yes", "projected-revenue", "under-review",
		"payment-windows", "challenge-distribution":
		return s.queryOverviewRegistrations(ctx, metric, sub, sec, q, f.Page, f.Limit)
	case "college-students", "professionals-freelancers":
		return s.queryOverviewParticipants(ctx, metric, sub, q, f.Page, f.Limit)
	case "verified-revenue", "payment-health":
		return s.queryOverviewPayments(ctx, metric, sub, q, f.Page, f.Limit)
	case "conversion-funnel", "abandoned-drafts":
		return s.queryOverviewDraftsAndFunnel(ctx, metric, sub, q, f.Page, f.Limit)
	default:
		return nil, ErrInvalidOverviewMetric
	}
}

func (s *AnalyticsService) queryOverviewUsers(ctx context.Context, metric, sub, search string, page, limit int) (*OverviewDetailResponse, error) {
	res := &OverviewDetailResponse{
		Metric:     metric,
		Title:      "Registered User Accounts",
		Subtitle:   "Every verified participant account created via Password Signup or Email OTP — including users who have not yet submitted a challenge entry.",
		RecordKind: "users",
		Page:       page,
		Limit:      limit,
	}

	const userHasRegSQL = `EXISTS (
		SELECT 1 FROM registrations r
		WHERE r.team_leader_user_id = u.id
		   OR EXISTS (
			   SELECT 1 FROM participants p
			   WHERE p.registration_id = r.id
			     AND (p.user_id = u.id OR LOWER(p.email) = LOWER(u.email))
		   )
	)`
	var allUsers, pendingEntryUsers, verifiedUsers int
	_ = s.pool.QueryRow(ctx, `
		SELECT
			COUNT(*),
			COUNT(*) FILTER (WHERE NOT `+userHasRegSQL+`),
			COUNT(*) FILTER (WHERE u.email_verified = TRUE)
		FROM users u
	`).Scan(&allUsers, &pendingEntryUsers, &verifiedUsers)

	res.Summary = []LabelCount{
		{Label: "Total Accounts", Count: allUsers},
		{Label: "Email Verified", Count: verifiedUsers},
		{Label: "With Registrations", Count: allUsers - pendingEntryUsers},
		{Label: "No Challenge Entry Yet", Count: pendingEntryUsers},
	}
	res.Subfilters = []LabelCount{
		{Label: "all", Count: allUsers},
		{Label: "with_reg", Count: allUsers - pendingEntryUsers},
		{Label: "without_reg", Count: pendingEntryUsers},
	}

	var conds []string
	var args []interface{}
	if sub == "with_reg" {
		conds = append(conds, userHasRegSQL)
	} else if sub == "without_reg" {
		conds = append(conds, "NOT "+userHasRegSQL)
	}
	if search != "" {
		args = append(args, "%"+strings.ToLower(search)+"%")
		n := len(args)
		conds = append(conds, fmt.Sprintf("(LOWER(u.email) LIKE $%d OR LOWER(COALESCE(u.full_name, '')) LIKE $%d OR COALESCE(u.phone, '') LIKE $%d)", n, n, n))
	}
	where := ""
	if len(conds) > 0 {
		where = "WHERE " + strings.Join(conds, " AND ")
	}
	if err := s.pool.QueryRow(ctx, "SELECT COUNT(*) FROM users u "+where, args...).Scan(&res.Total); err != nil {
		return nil, err
	}

	const memberMatchSQL = `(r.team_leader_user_id = u.id OR EXISTS (SELECT 1 FROM participants p WHERE p.registration_id = r.id AND (p.user_id = u.id OR LOWER(p.email) = LOWER(u.email))))`
	offset := (page - 1) * limit
	args = append(args, limit, offset)
	rows, err := s.pool.Query(ctx, fmt.Sprintf(`
		SELECT
			u.id, u.email, COALESCE(u.full_name, ''), COALESCE(u.phone, ''), u.email_verified, u.created_at,
			(SELECT COUNT(*) FROM registrations r WHERE `+memberMatchSQL+`) AS reg_count,
			(SELECT COUNT(*) FROM registrations r WHERE `+memberMatchSQL+` AND UPPER(r.payment_status) IN ('SUCCESS', 'PAID')) AS paid_count,
			COALESCE((SELECT r.registration_code FROM registrations r WHERE `+memberMatchSQL+` ORDER BY r.created_at DESC LIMIT 1), ''),
			COALESCE((SELECT r.registration_status FROM registrations r WHERE `+memberMatchSQL+` ORDER BY r.created_at DESC LIMIT 1), '')
		FROM users u
		%s
		ORDER BY u.created_at DESC
		LIMIT $%d OFFSET $%d
	`, where, len(args)-1, len(args)), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	res.Items = make([]map[string]interface{}, 0)
	for rows.Next() {
		var id uuid.UUID
		var email, fullName, phone, latestCode, latestStatus string
		var verified bool
		var createdAt time.Time
		var regCount, paidCount int
		if err := rows.Scan(&id, &email, &fullName, &phone, &verified, &createdAt, &regCount, &paidCount, &latestCode, &latestStatus); err != nil {
			return nil, err
		}
		res.Items = append(res.Items, map[string]interface{}{
			"id":                  id.String(),
			"email":               email,
			"full_name":           fullName,
			"phone":               phone,
			"email_verified":      verified,
			"created_at":          createdAt,
			"registrations_count": regCount,
			"paid_count":          paidCount,
			"latest_code":         latestCode,
			"latest_status":       latestStatus,
		})
	}
	return res, rows.Err()
}

func (s *AnalyticsService) queryOverviewRegistrations(ctx context.Context, metric, sub, sector, search string, page, limit int) (*OverviewDetailResponse, error) {
	res := &OverviewDetailResponse{
		Metric:     metric,
		RecordKind: "registrations",
		Page:       page,
		Limit:      limit,
	}

	var conds []string
	var args []interface{}

	switch metric {
	case "total-registrations":
		res.Title = "All Challenge Registrations"
		res.Subtitle = "Complete registration ledger across all participation tiers, statuses, and challenge tracks."
	case "confirmed-registrations":
		res.Title = "Confirmed Registrations"
		res.Subtitle = "Verified paid or free-tier entries officially confirmed for competition rounds."
		conds = append(conds, "r.registration_status = 'CONFIRMED'")
	case "pending-registrations":
		res.Title = "Pending & In-Progress Registrations"
		res.Subtitle = "Entries currently under review, unlocked for payment, processing, or draft."
		conds = append(conds, "r.registration_status IN ('UNDER_REVIEW', 'PAYMENT_ELIGIBLE', 'PENDING_PAYMENT', 'PAYMENT_PROCESSING', 'DRAFT')")
	case "tier-breakdown":
		res.Title = "Cohort Breakdown (Solo / Team 2 / Team 4)"
		res.Subtitle = "Filter registrations by squad format."
		res.Subfilters = []LabelCount{{Label: "all"}, {Label: "solo"}, {Label: "team_2"}, {Label: "team_4"}}
		if sub == "solo" || sub == "team_2" || sub == "team_4" {
			args = append(args, sub)
			conds = append(conds, fmt.Sprintf("r.registration_type = $%d", len(args)))
		}
	case "willing-yes":
		res.Title = "Payment Willingness & Seat Priority"
		res.Subtitle = "Participant fee confirmation status ahead of Payment Gate activation."
		res.Subfilters = []LabelCount{{Label: "yes"}, {Label: "pending"}, {Label: "no"}, {Label: "all"}}
		if sub == "" {
			sub = "yes"
		}
		if sub == "yes" || sub == "no" || sub == "pending" {
			args = append(args, strings.ToUpper(sub))
			conds = append(conds, fmt.Sprintf("COALESCE(rr.willing_to_pay, 'PENDING') = $%d AND r.registration_status != 'REJECTED'", len(args)))
		} else {
			conds = append(conds, "r.registration_status != 'REJECTED'")
		}
	case "projected-revenue":
		res.Title = "Projected Unpaid Initial Revenue"
		res.Subtitle = "Confirmed-willing teams whose initial fee has not yet settled — ready to unlock."
		conds = append(conds, "COALESCE(rr.willing_to_pay, 'PENDING') = 'YES' AND r.payment_status != 'SUCCESS' AND r.registration_status NOT IN ('REJECTED', 'PAYMENT_EXPIRED')")
	case "under-review":
		res.Title = "Review Queue (Under Review / Waitlisted / Rejected)"
		res.Subtitle = "Applications awaiting screening or placed on waitlist/not selected."
		res.Subfilters = []LabelCount{{Label: "under_review"}, {Label: "waitlisted"}, {Label: "rejected"}, {Label: "all"}}
		if sub == "" {
			sub = "under_review"
		}
		switch sub {
		case "under_review":
			conds = append(conds, "r.registration_status = 'UNDER_REVIEW'")
		case "waitlisted":
			conds = append(conds, "r.registration_status = 'WAITLISTED'")
		case "rejected":
			conds = append(conds, "r.registration_status = 'REJECTED'")
		default:
			conds = append(conds, "r.registration_status IN ('UNDER_REVIEW', 'WAITLISTED', 'REJECTED')")
		}
	case "payment-windows":
		res.Title = "Unlocked vs Expired Payment Windows"
		res.Subtitle = "Teams currently inside an active payment deadline or whose payment window closed."
		res.Subfilters = []LabelCount{{Label: "eligible"}, {Label: "expired"}, {Label: "all"}}
		if sub == "eligible" {
			conds = append(conds, "r.registration_status = 'PAYMENT_ELIGIBLE'")
		} else if sub == "expired" {
			conds = append(conds, "r.registration_status = 'PAYMENT_EXPIRED'")
		} else {
			conds = append(conds, "r.registration_status IN ('PAYMENT_ELIGIBLE', 'PAYMENT_EXPIRED')")
		}
	case "challenge-distribution":
		res.Title = "Challenge-Wise Registration Distribution"
		res.Subtitle = "Entries grouped and filterable by Challenge Sector."
		if sector != "" {
			args = append(args, strings.ToLower(sector))
			conds = append(conds, fmt.Sprintf("LOWER(c.sector) = $%d", len(args)))
		}
		cRows, cErr := s.pool.Query(ctx, `
			SELECT LOWER(c.sector), COUNT(r.id)
			FROM challenges c
			LEFT JOIN registrations r ON r.challenge_id = c.id
			GROUP BY c.sector, c.sort_order
			ORDER BY c.sort_order ASC
		`)
		if cErr == nil {
			defer cRows.Close()
			res.Subfilters = append(res.Subfilters, LabelCount{Label: "all"})
			for cRows.Next() {
				var lc LabelCount
				if cRows.Scan(&lc.Label, &lc.Count) == nil {
					res.Subfilters = append(res.Subfilters, lc)
				}
			}
		}
		if sub != "" && sub != "all" && sector == "" {
			args = append(args, strings.ToLower(sub))
			conds = append(conds, fmt.Sprintf("LOWER(c.sector) = $%d", len(args)))
		}
	}

	if search != "" {
		args = append(args, "%"+strings.ToLower(search)+"%")
		n := len(args)
		conds = append(conds, fmt.Sprintf(`(
			LOWER(r.registration_code) LIKE $%d OR
			LOWER(r.team_leader_email) LIKE $%d OR
			LOWER(COALESCE(r.team_name, '')) LIKE $%d OR
			LOWER(COALESCE(c.title, '')) LIKE $%d
		)`, n, n, n, n))
	}

	where := ""
	if len(conds) > 0 {
		where = "WHERE " + strings.Join(conds, " AND ")
	}

	var sumFee int64
	if err := s.pool.QueryRow(ctx, `
		SELECT COUNT(*), COALESCE(SUM(CASE WHEN r.initial_fee_inr > 0 THEN r.initial_fee_inr ELSE r.total_amount END), 0)
		FROM registrations r
		JOIN challenges c ON c.id = r.challenge_id
		LEFT JOIN registration_reviews rr ON rr.registration_id = r.id
	`+where, args...).Scan(&res.Total, &sumFee); err != nil {
		return nil, err
	}
	res.Summary = []LabelCount{
		{Label: "Matching Entries", Count: res.Total},
		{Label: "Combined Initial Fee INR", Count: int(sumFee)},
	}

	offset := (page - 1) * limit
	args = append(args, limit, offset)
	rows, err := s.pool.Query(ctx, fmt.Sprintf(`
		SELECT r.id, r.registration_code, c.sector, c.title, r.registration_type, r.team_size,
		       COALESCE(r.team_name, ''), r.team_leader_email, r.registration_status, r.payment_status,
		       CASE WHEN r.initial_fee_inr > 0 THEN r.initial_fee_inr ELSE r.total_amount END,
		       COALESCE(rr.willing_to_pay, 'PENDING'), COALESCE(rr.payment_unlocked, FALSE),
		       rr.payment_due_at, r.created_at
		FROM registrations r
		JOIN challenges c ON c.id = r.challenge_id
		LEFT JOIN registration_reviews rr ON rr.registration_id = r.id
		%s
		ORDER BY r.created_at DESC
		LIMIT $%d OFFSET $%d
	`, where, len(args)-1, len(args)), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	res.Items = make([]map[string]interface{}, 0)
	for rows.Next() {
		var id uuid.UUID
		var code, chSector, chTitle, regType, teamName, email, regStatus, payStatus, willing string
		var teamSize, feeINR int
		var unlocked bool
		var dueAt *time.Time
		var createdAt time.Time
		if err := rows.Scan(&id, &code, &chSector, &chTitle, &regType, &teamSize, &teamName, &email, &regStatus, &payStatus, &feeINR, &willing, &unlocked, &dueAt, &createdAt); err != nil {
			return nil, err
		}
		res.Items = append(res.Items, map[string]interface{}{
			"id":                  id.String(),
			"registration_code":   code,
			"challenge_sector":    chSector,
			"challenge_title":     chTitle,
			"registration_type":   regType,
			"team_size":           teamSize,
			"team_name":           teamName,
			"team_leader_email":   email,
			"registration_status": regStatus,
			"payment_status":      payStatus,
			"fee_inr":             feeINR,
			"willing_to_pay":      willing,
			"payment_unlocked":    unlocked,
			"payment_due_at":      dueAt,
			"created_at":          createdAt,
		})
	}
	return res, rows.Err()
}

func (s *AnalyticsService) queryOverviewParticipants(ctx context.Context, metric, sub, search string, page, limit int) (*OverviewDetailResponse, error) {
	res := &OverviewDetailResponse{
		Metric:     metric,
		RecordKind: "participants",
		Page:       page,
		Limit:      limit,
	}
	var conds []string
	var args []interface{}
	if metric == "college-students" {
		res.Title = "College Students Directory"
		res.Subtitle = "All registered student participants with college, degree, branch, and location details."
		conds = append(conds, "p.participant_category = 'college_student'")
	} else {
		res.Title = "Working Professionals & Freelancers"
		res.Subtitle = "Industry engineers, founders, and freelancers participating across challenge tracks."
		res.Subfilters = []LabelCount{{Label: "all"}, {Label: "working_professional"}, {Label: "freelancer"}}
		if sub == "working_professional" || sub == "freelancer" {
			args = append(args, sub)
			conds = append(conds, fmt.Sprintf("p.participant_category = $%d", len(args)))
		} else {
			conds = append(conds, "p.participant_category IN ('working_professional', 'freelancer')")
		}
	}
	if search != "" {
		args = append(args, "%"+strings.ToLower(search)+"%")
		n := len(args)
		conds = append(conds, fmt.Sprintf(`(
			LOWER(p.full_name) LIKE $%d OR LOWER(p.email) LIKE $%d OR
			LOWER(COALESCE(pa.college_name, '')) LIKE $%d OR
			LOWER(COALESCE(pp.organisation, '')) LIKE $%d OR
			LOWER(r.registration_code) LIKE $%d
		)`, n, n, n, n, n))
	}
	where := "WHERE " + strings.Join(conds, " AND ")

	if err := s.pool.QueryRow(ctx, `
		SELECT COUNT(*)
		FROM participants p
		JOIN registrations r ON r.id = p.registration_id
		LEFT JOIN participant_academic_profiles pa ON pa.participant_id = p.id
		LEFT JOIN participant_professional_profiles pp ON pp.participant_id = p.id
	`+where, args...).Scan(&res.Total); err != nil {
		return nil, err
	}
	res.Summary = []LabelCount{{Label: "Total Participants", Count: res.Total}}

	offset := (page - 1) * limit
	args = append(args, limit, offset)
	rows, err := s.pool.Query(ctx, fmt.Sprintf(`
		SELECT p.id, p.full_name, p.email, p.phone, p.participant_category, p.is_team_leader,
		       COALESCE(pa.college_name, ''), COALESCE(pa.degree, ''), COALESCE(pa.branch, ''), COALESCE(pa.college_state, ''),
		       COALESCE(pp.organisation, ''), COALESCE(pp.designation, ''), COALESCE(pp.industry_domain, ''),
		       p.city, p.state, r.id, r.registration_code, r.registration_status, c.sector, c.title
		FROM participants p
		JOIN registrations r ON r.id = p.registration_id
		JOIN challenges c ON c.id = r.challenge_id
		LEFT JOIN participant_academic_profiles pa ON pa.participant_id = p.id
		LEFT JOIN participant_professional_profiles pp ON pp.participant_id = p.id
		%s
		ORDER BY p.created_at DESC
		LIMIT $%d OFFSET $%d
	`, where, len(args)-1, len(args)), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	res.Items = make([]map[string]interface{}, 0)
	for rows.Next() {
		var pid, regID uuid.UUID
		var fullName, email, phone, cat, college, degree, branch, collegeState, org, desig, domain, city, state, regCode, regStatus, chSector, chTitle string
		var isLeader bool
		if err := rows.Scan(&pid, &fullName, &email, &phone, &cat, &isLeader, &college, &degree, &branch, &collegeState, &org, &desig, &domain, &city, &state, &regID, &regCode, &regStatus, &chSector, &chTitle); err != nil {
			return nil, err
		}
		res.Items = append(res.Items, map[string]interface{}{
			"id":                   pid.String(),
			"registration_id":      regID.String(),
			"full_name":            fullName,
			"email":                email,
			"phone":                phone,
			"participant_category": cat,
			"is_team_leader":       isLeader,
			"college_name":         college,
			"degree":               degree,
			"branch":               branch,
			"college_state":        collegeState,
			"organisation":         org,
			"designation":          desig,
			"industry_domain":      domain,
			"city":                 city,
			"state":                state,
			"registration_code":    regCode,
			"registration_status":  regStatus,
			"challenge_sector":     chSector,
			"challenge_title":      chTitle,
		})
	}
	return res, rows.Err()
}

func (s *AnalyticsService) queryOverviewPayments(ctx context.Context, metric, sub, search string, page, limit int) (*OverviewDetailResponse, error) {
	res := &OverviewDetailResponse{
		Metric:     metric,
		RecordKind: "payments",
		Page:       page,
		Limit:      limit,
	}
	var conds []string
	var args []interface{}
	if metric == "verified-revenue" {
		res.Title = "Verified Revenue & Confirmed Payments"
		res.Subtitle = "Problem-wise settled payment orders contributing to verified revenue."
		conds = append(conds, "p.payment_status = 'SUCCESS'")
	} else {
		res.Title = "Payment Attempts & Gateway Health"
		res.Subtitle = "Breakdown of succeeded, failed, pending, and refunded gateway orders."
		res.Subfilters = []LabelCount{{Label: "all"}, {Label: "SUCCESS"}, {Label: "FAILED"}, {Label: "PENDING"}, {Label: "REFUNDED"}}
		if sub != "" && sub != "all" {
			args = append(args, strings.ToUpper(sub))
			conds = append(conds, fmt.Sprintf("p.payment_status = $%d", len(args)))
		}
	}
	if search != "" {
		args = append(args, "%"+strings.ToLower(search)+"%")
		n := len(args)
		conds = append(conds, fmt.Sprintf(`(
			LOWER(p.order_id) LIKE $%d OR LOWER(COALESCE(p.transaction_id, '')) LIKE $%d OR
			LOWER(r.registration_code) LIKE $%d OR LOWER(r.team_leader_email) LIKE $%d OR
			LOWER(COALESCE(c.title, '')) LIKE $%d
		)`, n, n, n, n, n))
	}
	where := ""
	if len(conds) > 0 {
		where = "WHERE " + strings.Join(conds, " AND ")
	}

	var totalINR int64
	if err := s.pool.QueryRow(ctx, `
		SELECT COUNT(*), COALESCE(SUM(p.amount) FILTER (WHERE p.payment_status = 'SUCCESS'), 0)
		FROM payments p
		JOIN registrations r ON r.id = p.registration_id
		LEFT JOIN challenges c ON c.id = r.challenge_id
	`+where, args...).Scan(&res.Total, &totalINR); err != nil {
		return nil, err
	}
	res.Summary = []LabelCount{
		{Label: "Orders", Count: res.Total},
		{Label: "Verified Total INR", Count: int(totalINR)},
	}

	offset := (page - 1) * limit
	args = append(args, limit, offset)
	rows, err := s.pool.Query(ctx, fmt.Sprintf(`
		SELECT p.id, p.order_id, COALESCE(p.transaction_id, ''), p.amount, p.provider,
		       COALESCE(p.payment_stage, 'INITIAL'), p.payment_status, COALESCE(p.failure_reason, ''),
		       p.verified_at, p.created_at, r.id, r.registration_code, r.team_leader_email,
		       COALESCE(r.team_name, ''), COALESCE(c.sector, ''), COALESCE(c.title, '')
		FROM payments p
		JOIN registrations r ON r.id = p.registration_id
		LEFT JOIN challenges c ON c.id = r.challenge_id
		%s
		ORDER BY p.created_at DESC
		LIMIT $%d OFFSET $%d
	`, where, len(args)-1, len(args)), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	res.Items = make([]map[string]interface{}, 0)
	for rows.Next() {
		var pid, regID uuid.UUID
		var orderID, txID, provider, stage, status, failReason, regCode, email, teamName, chSector, chTitle string
		var amount int
		var verifiedAt *time.Time
		var createdAt time.Time
		if err := rows.Scan(&pid, &orderID, &txID, &amount, &provider, &stage, &status, &failReason, &verifiedAt, &createdAt, &regID, &regCode, &email, &teamName, &chSector, &chTitle); err != nil {
			return nil, err
		}
		res.Items = append(res.Items, map[string]interface{}{
			"id":                pid.String(),
			"registration_id":   regID.String(),
			"order_id":          orderID,
			"transaction_id":    txID,
			"amount":            amount,
			"provider":          provider,
			"payment_stage":     stage,
			"payment_status":    status,
			"failure_reason":    failReason,
			"verified_at":       verifiedAt,
			"created_at":        createdAt,
			"registration_code": regCode,
			"team_leader_email": email,
			"team_name":         teamName,
			"challenge_sector":  chSector,
			"challenge_title":   chTitle,
		})
	}
	return res, rows.Err()
}

func (s *AnalyticsService) queryOverviewDraftsAndFunnel(ctx context.Context, metric, sub, search string, page, limit int) (*OverviewDetailResponse, error) {
	ov, err := s.GetOverview(ctx)
	if err != nil {
		return nil, err
	}
	res := &OverviewDetailResponse{
		Metric:     metric,
		RecordKind: "drafts",
		Page:       page,
		Limit:      limit,
		Summary: []LabelCount{
			{Label: "Website Visitors", Count: ov.Funnel.WebsiteVisitors},
			{Label: "Registration Visits", Count: ov.Funnel.RegistrationVisits},
			{Label: "Started", Count: ov.Funnel.RegistrationStarted},
			{Label: "Confirmed", Count: ov.ConfirmedRegistrations},
			{Label: "Abandoned Drafts", Count: ov.Funnel.AbandonedDrafts},
		},
	}
	if metric == "conversion-funnel" {
		res.Title = "Conversion Rate & Funnel Breakdown"
		res.Subtitle = fmt.Sprintf("Overall Confirmed-to-Visit Conversion: %.1f%% — inspecting incomplete registration drafts below.", ov.Funnel.ConversionRate)
	} else {
		res.Title = "Abandoned & Unfinished Drafts"
		res.Subtitle = "Saved multi-step registration drafts that have not been linked to a submitted registration yet."
	}

	conds := []string{"d.status IN ('ACTIVE', 'EXPIRED') AND d.linked_registration_id IS NULL"}
	var args []interface{}
	if sub == "active" || sub == "expired" {
		args = append(args, strings.ToUpper(sub))
		conds = append(conds, fmt.Sprintf("d.status = $%d", len(args)))
	}
	res.Subfilters = []LabelCount{{Label: "all"}, {Label: "active"}, {Label: "expired"}}
	if search != "" {
		args = append(args, "%"+strings.ToLower(search)+"%")
		n := len(args)
		conds = append(conds, fmt.Sprintf("(LOWER(d.email) LIKE $%d OR LOWER(COALESCE(c.title, '')) LIKE $%d)", n, n))
	}
	where := "WHERE " + strings.Join(conds, " AND ")

	if err := s.pool.QueryRow(ctx, `
		SELECT COUNT(*) FROM registration_drafts d LEFT JOIN challenges c ON c.id = d.challenge_id `+where, args...,
	).Scan(&res.Total); err != nil {
		return nil, err
	}

	offset := (page - 1) * limit
	args = append(args, limit, offset)
	rows, err := s.pool.Query(ctx, fmt.Sprintf(`
		SELECT d.id, d.email, d.current_step, COALESCE(d.registration_type, ''), d.status,
		       COALESCE(c.sector, ''), COALESCE(c.title, ''), d.expires_at, d.updated_at
		FROM registration_drafts d
		LEFT JOIN challenges c ON c.id = d.challenge_id
		%s
		ORDER BY d.updated_at DESC
		LIMIT $%d OFFSET $%d
	`, where, len(args)-1, len(args)), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	res.Items = make([]map[string]interface{}, 0)
	for rows.Next() {
		var id uuid.UUID
		var email, regType, status, chSector, chTitle string
		var step int
		var expiresAt, updatedAt time.Time
		if err := rows.Scan(&id, &email, &step, &regType, &status, &chSector, &chTitle, &expiresAt, &updatedAt); err != nil {
			return nil, err
		}
		res.Items = append(res.Items, map[string]interface{}{
			"id":                id.String(),
			"email":             email,
			"current_step":      step,
			"registration_type": regType,
			"status":            status,
			"challenge_sector":  chSector,
			"challenge_title":   chTitle,
			"expires_at":        expiresAt,
			"updated_at":        updatedAt,
		})
	}
	return res, rows.Err()
}
