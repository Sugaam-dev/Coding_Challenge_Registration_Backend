package services

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pmrg/code-for-society/backend/internal/database"
)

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
	TotalRegistrations         int                 `json:"total_registrations"`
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
