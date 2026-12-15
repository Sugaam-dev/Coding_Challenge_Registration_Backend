package services

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pmrg/code-for-society/backend/internal/config"
	"github.com/pmrg/code-for-society/backend/internal/database"
	"github.com/pmrg/code-for-society/backend/internal/models"
	"github.com/pmrg/code-for-society/backend/internal/notifications"
	"github.com/pmrg/code-for-society/backend/internal/realtime"
)

type AdminService struct {
	pool   *pgxpool.Pool
	regSvc *RegistrationService
	cfg    *config.Config
	notif  *notifications.Service
	audit  *AuditService
	cache  database.CacheStore
}

func NewAdminService(pool *pgxpool.Pool, regSvc *RegistrationService, deps ...interface{}) *AdminService {
	s := &AdminService{pool: pool, regSvc: regSvc}
	for _, d := range deps {
		switch v := d.(type) {
		case *config.Config:
			s.cfg = v
		case *notifications.Service:
			s.notif = v
		case *AuditService:
			s.audit = v
		case database.CacheStore:
			s.cache = v
		}
	}
	return s
}

type RegistrationFilter struct {
	Search              string
	ChallengeSlug       string
	State               string
	RegistrationType    string
	ParticipantCategory string
	PaymentStatus       string
	RegistrationStatus  string
	WillingToPay        string
	Sort                string
	Page                int
	Limit               int
}

type RegistrationSummary struct {
	ID                    uuid.UUID  `json:"id"`
	RegistrationCode      string     `json:"registration_code"`
	ChallengeSlug         string     `json:"challenge_slug"`
	ChallengeSector       string     `json:"challenge_sector"`
	RegistrationType      string     `json:"registration_type"`
	TeamSize              int        `json:"team_size"`
	TeamName              string     `json:"team_name"`
	TeamLeaderEmail       string     `json:"team_leader_email"`
	LeaderName            string     `json:"leader_name"`
	LeaderState           string     `json:"leader_state"`
	LeaderCategory        string     `json:"leader_category"`
	TotalAmount            int        `json:"total_amount"`
	GSTRatePercent         int        `json:"gst_rate_percent"`
	InitialBaseFeeINR      int        `json:"initial_base_fee_inr"`
	InitialGSTINR          int        `json:"initial_gst_inr"`
	InitialFeeINR          int        `json:"initial_fee_inr"`
	SelectionFeeINR        int        `json:"selection_fee_inr"`
	RegistrationStatus     string     `json:"registration_status"`
	PaymentStatus          string     `json:"payment_status"`
	IntentScore            int        `json:"intent_score"`
	PaymentReadiness       string     `json:"payment_readiness"`
	FeeCommitmentAccepted  bool       `json:"fee_commitment_accepted"`
	WillingToPay           string     `json:"willing_to_pay"`
	WillingnessNote        string     `json:"willingness_note"`
	WillingnessRequestedAt *time.Time `json:"willingness_requested_at,omitempty"`
	PaymentUnlocked        bool       `json:"payment_unlocked"`
	PaymentDueAt           *time.Time `json:"payment_due_at,omitempty"`
	CreatedAt              string     `json:"created_at"`
}

func buildRegistrationFilterQuery(f RegistrationFilter) (whereClause, orderBy string, args []interface{}, argIdx int) {
	var where []string
	argIdx = 1

	if q := strings.TrimSpace(f.Search); q != "" {
		where = append(where, fmt.Sprintf(`(
			r.registration_code ILIKE $%d OR
			r.team_leader_email ILIKE $%d OR
			COALESCE(r.team_name, '') ILIKE $%d OR
			EXISTS (SELECT 1 FROM participants p2 WHERE p2.registration_id = r.id AND (p2.full_name ILIKE $%d OR p2.email ILIKE $%d))
		)`, argIdx, argIdx, argIdx, argIdx, argIdx))
		args = append(args, "%"+q+"%")
		argIdx++
	}
	if f.ChallengeSlug != "" {
		where = append(where, fmt.Sprintf("c.slug = $%d", argIdx))
		args = append(args, f.ChallengeSlug)
		argIdx++
	}
	if f.RegistrationType != "" {
		where = append(where, fmt.Sprintf("r.registration_type = $%d", argIdx))
		args = append(args, f.RegistrationType)
		argIdx++
	}
	if f.PaymentStatus != "" {
		where = append(where, fmt.Sprintf("r.payment_status = $%d", argIdx))
		args = append(args, strings.ToUpper(f.PaymentStatus))
		argIdx++
	}
	if f.RegistrationStatus != "" {
		where = append(where, fmt.Sprintf("r.registration_status = $%d", argIdx))
		args = append(args, strings.ToUpper(f.RegistrationStatus))
		argIdx++
	}
	if f.WillingToPay != "" {
		where = append(where, fmt.Sprintf("COALESCE(rr.willing_to_pay, 'PENDING') = $%d", argIdx))
		args = append(args, strings.ToUpper(f.WillingToPay))
		argIdx++
	}
	if f.State != "" {
		where = append(where, fmt.Sprintf("EXISTS (SELECT 1 FROM participants ps WHERE ps.registration_id = r.id AND LOWER(ps.state) = LOWER($%d))", argIdx))
		args = append(args, f.State)
		argIdx++
	}
	if f.ParticipantCategory != "" {
		where = append(where, fmt.Sprintf("EXISTS (SELECT 1 FROM participants pc WHERE pc.registration_id = r.id AND pc.participant_category = $%d)", argIdx))
		args = append(args, f.ParticipantCategory)
		argIdx++
	}

	if len(where) > 0 {
		whereClause = "WHERE " + strings.Join(where, " AND ")
	}

	orderBy = "ORDER BY r.created_at DESC"
	switch f.Sort {
	case "intent_score_desc":
		orderBy = "ORDER BY COALESCE(rr.intent_score, 0) DESC, r.created_at DESC"
	case "willingness":
		orderBy = "ORDER BY CASE COALESCE(rr.willing_to_pay, 'PENDING') WHEN 'YES' THEN 0 WHEN 'PENDING' THEN 1 ELSE 2 END, COALESCE(rr.intent_score, 0) DESC, r.created_at DESC"
	}
	return whereClause, orderBy, args, argIdx
}

func (s *AdminService) ListRegistrations(ctx context.Context, f RegistrationFilter) ([]RegistrationSummary, int, error) {
	if s.regSvc != nil {
		_, _ = s.regSvc.ExpireOverduePaymentWindowsThrottled(ctx)
	}
	if f.Page < 1 {
		f.Page = 1
	}
	if f.Limit < 1 || f.Limit > 100 {
		f.Limit = 25
	}

	whereClause, orderBy, args, argIdx := buildRegistrationFilterQuery(f)

	countQuery := fmt.Sprintf(`
		SELECT COUNT(*)
		FROM registrations r
		JOIN challenges c ON c.id = r.challenge_id
		LEFT JOIN registration_reviews rr ON rr.registration_id = r.id
		%s
	`, whereClause)
	var total int
	if err := s.pool.QueryRow(ctx, countQuery, args...).Scan(&total); err != nil {
		return nil, 0, err
	}

	offset := (f.Page - 1) * f.Limit
	query := fmt.Sprintf(`
		SELECT r.id, r.registration_code, c.slug, c.sector, r.registration_type, r.team_size,
		       COALESCE(r.team_name, ''), r.team_leader_email,
		       COALESCE(pl.full_name, ''), COALESCE(pl.state, ''), COALESCE(pl.participant_category, ''),
		       r.total_amount, r.gst_rate_percent, r.initial_base_fee_inr, r.initial_gst_inr, r.initial_fee_inr, r.selection_fee_inr,
		       r.registration_status, r.payment_status,
		       COALESCE(rr.intent_score, 0), COALESCE(rr.payment_readiness, 'SELF_OR_TEAM'), COALESCE(rr.fee_commitment_accepted, FALSE),
		       COALESCE(rr.willing_to_pay, 'PENDING'), COALESCE(rr.willingness_note, ''), rr.willingness_requested_at, COALESCE(rr.payment_unlocked, FALSE), rr.payment_due_at,
		       TO_CHAR(r.created_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"')
		FROM registrations r
		JOIN challenges c ON c.id = r.challenge_id
		LEFT JOIN registration_reviews rr ON rr.registration_id = r.id
		LEFT JOIN participants pl ON pl.registration_id = r.id AND pl.is_team_leader = TRUE
		%s
		%s
		LIMIT $%d OFFSET $%d
	`, whereClause, orderBy, argIdx, argIdx+1)
	args = append(args, f.Limit, offset)

	rows, err := s.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	var list []RegistrationSummary
	for rows.Next() {
		var item RegistrationSummary
		if err := rows.Scan(
			&item.ID, &item.RegistrationCode, &item.ChallengeSlug, &item.ChallengeSector,
			&item.RegistrationType, &item.TeamSize, &item.TeamName, &item.TeamLeaderEmail,
			&item.LeaderName, &item.LeaderState, &item.LeaderCategory,
			&item.TotalAmount, &item.GSTRatePercent, &item.InitialBaseFeeINR, &item.InitialGSTINR, &item.InitialFeeINR, &item.SelectionFeeINR,
			&item.RegistrationStatus, &item.PaymentStatus,
			&item.IntentScore, &item.PaymentReadiness, &item.FeeCommitmentAccepted,
			&item.WillingToPay, &item.WillingnessNote, &item.WillingnessRequestedAt, &item.PaymentUnlocked, &item.PaymentDueAt,
			&item.CreatedAt,
		); err != nil {
			return nil, 0, err
		}
		list = append(list, item)
	}
	return list, total, rows.Err()
}

// sanitizeCSVCell neutralizes spreadsheet formula injection (=, +, -, @, tab, CR).
func sanitizeCSVCell(v string) string {
	if v == "" {
		return v
	}
	switch v[0] {
	case '=', '+', '-', '@', '\t', '\r':
		return "'" + v
	}
	return v
}

func joinJSONStringArray(raw []byte) string {
	if len(raw) == 0 {
		return ""
	}
	var items []string
	if err := json.Unmarshal(raw, &items); err != nil {
		return ""
	}
	return strings.Join(items, ", ")
}

type csvExportRow struct {
	id                    uuid.UUID
	registrationCode      string
	challengeSector       string
	registrationType      string
	teamSize              int
	teamName              string
	leaderEmail           string
	totalAmount           int
	gstRatePercent        int
	initialBaseFeeINR     int
	initialGSTINR         int
	initialFeeINR         int
	selectionFeeINR       int
	intentScore           int
	paymentReadiness      string
	feeCommitmentAccepted bool
	willingToPay          string
	willingnessNote       string
	paymentUnlocked       bool
	paymentDueAt          *time.Time
	registrationStatus    string
	paymentStatus         string
	selectionStatus       string
	adminDecisionNote     string
	consentAccurate       bool
	consentRules          bool
	consentTerms          bool
	consentPrivacy        bool
	consentVersion        string
	consentAcceptedAt     *time.Time
	confirmedAt           *time.Time
	createdAt             string
	primaryLanguages      []byte
	technicalSkills       []byte
	techStack             []byte
	teamGitHubURL         string
	teamLinkedInURL       string
	solutionApproach      string
	latestOrderID         string
	latestTransactionID   string
	latestProvider        string
	latestPaymentAmount   int
}

type csvParticipant struct {
	fullName           string
	email              string
	phone              string
	category           string
	city               string
	state              string
	country            string
	isLeader           bool
	collegeName        string
	degree             string
	branch             string
	currentYearOfStudy string
	graduationYear     *int
	collegeCity        string
	collegeState       string
	organisation       string
	designation        string
	experienceYears    *float64
	industryDomain     string
	currentOccupation  string
}

func (s *AdminService) ExportRegistrationsCSV(ctx context.Context, f RegistrationFilter) ([]byte, bool, error) {
	if s.regSvc != nil {
		_, _ = s.regSvc.ExpireOverduePaymentWindowsThrottled(ctx)
	}
	const maxExportRows = 5000
	whereClause, orderBy, args, argIdx := buildRegistrationFilterQuery(f)

	var total int
	countQuery := fmt.Sprintf(`
		SELECT COUNT(*)
		FROM registrations r
		JOIN challenges c ON c.id = r.challenge_id
		LEFT JOIN registration_reviews rr ON rr.registration_id = r.id
		%s
	`, whereClause)
	if err := s.pool.QueryRow(ctx, countQuery, args...).Scan(&total); err != nil {
		return nil, false, err
	}

	query := fmt.Sprintf(`
		SELECT r.id, r.registration_code, c.sector, r.registration_type, r.team_size,
		       COALESCE(r.team_name, ''), r.team_leader_email,
		       r.total_amount, r.gst_rate_percent, r.initial_base_fee_inr, r.initial_gst_inr, r.initial_fee_inr, r.selection_fee_inr,
		       COALESCE(rr.intent_score, 0), COALESCE(rr.payment_readiness, 'SELF_OR_TEAM'), COALESCE(rr.fee_commitment_accepted, FALSE),
		       COALESCE(rr.willing_to_pay, 'PENDING'), COALESCE(rr.willingness_note, ''),
		       COALESCE(rr.payment_unlocked, FALSE), rr.payment_due_at,
		       r.registration_status, r.payment_status, r.selection_status, COALESCE(rr.admin_decision_note, ''),
		       COALESCE(rc.consent_accurate, FALSE), COALESCE(rc.consent_rules, FALSE), COALESCE(rc.consent_terms, FALSE), COALESCE(rc.consent_privacy, FALSE),
		       COALESCE(rc.consent_version, ''), rc.consent_accepted_at, r.confirmed_at,
		       TO_CHAR(r.created_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"'),
		       COALESCE(t.primary_languages, '[]'::jsonb), COALESCE(t.technical_skills, '[]'::jsonb), COALESCE(t.tech_stack, '[]'::jsonb),
		       COALESCE(t.github_url, ''), COALESCE(t.linkedin_url, ''), COALESCE(rp.solution_approach, ''),
		       COALESCE(lp.order_id, ''), COALESCE(lp.transaction_id, ''), COALESCE(lp.provider, ''), COALESCE(lp.amount, 0)
		FROM registrations r
		JOIN challenges c ON c.id = r.challenge_id
		LEFT JOIN registration_reviews rr ON rr.registration_id = r.id
		LEFT JOIN registration_consents rc ON rc.registration_id = r.id
		LEFT JOIN registration_proposals rp ON rp.registration_id = r.id
		LEFT JOIN teams t ON t.id = r.team_id
		LEFT JOIN LATERAL (
			SELECT p.order_id, COALESCE(p.transaction_id, '') AS transaction_id, p.provider, p.amount
			FROM payments p
			WHERE p.registration_id = r.id
			ORDER BY CASE WHEN p.payment_status = 'SUCCESS' THEN 0 ELSE 1 END, p.created_at DESC
			LIMIT 1
		) lp ON TRUE
		%s
		%s
		LIMIT $%d
	`, whereClause, orderBy, argIdx)
	args = append(args, maxExportRows)

	rows, err := s.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()

	var exportRows []csvExportRow
	var regIDs []uuid.UUID
	for rows.Next() {
		var row csvExportRow
		if err := rows.Scan(
			&row.id, &row.registrationCode, &row.challengeSector, &row.registrationType, &row.teamSize,
			&row.teamName, &row.leaderEmail,
			&row.totalAmount, &row.gstRatePercent, &row.initialBaseFeeINR, &row.initialGSTINR, &row.initialFeeINR, &row.selectionFeeINR,
			&row.intentScore, &row.paymentReadiness, &row.feeCommitmentAccepted,
			&row.willingToPay, &row.willingnessNote,
			&row.paymentUnlocked, &row.paymentDueAt,
			&row.registrationStatus, &row.paymentStatus, &row.selectionStatus, &row.adminDecisionNote,
			&row.consentAccurate, &row.consentRules, &row.consentTerms, &row.consentPrivacy,
			&row.consentVersion, &row.consentAcceptedAt, &row.confirmedAt,
			&row.createdAt,
			&row.primaryLanguages, &row.technicalSkills, &row.techStack,
			&row.teamGitHubURL, &row.teamLinkedInURL, &row.solutionApproach,
			&row.latestOrderID, &row.latestTransactionID, &row.latestProvider, &row.latestPaymentAmount,
		); err != nil {
			return nil, false, err
		}
		exportRows = append(exportRows, row)
		regIDs = append(regIDs, row.id)
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}

	truncated := total > len(exportRows)

	leaders := make(map[uuid.UUID]csvParticipant)
	membersByReg := make(map[uuid.UUID][]csvParticipant)
	if len(regIDs) > 0 {
		pRows, pErr := s.pool.Query(ctx, `
			SELECT p.registration_id, p.full_name, p.email, COALESCE(p.phone, ''), p.participant_category,
			       COALESCE(p.city, ''), COALESCE(p.state, ''), COALESCE(p.country, ''), p.is_team_leader,
			       COALESCE(pa.college_name, ''), COALESCE(pa.degree, ''), COALESCE(pa.branch, ''),
			       COALESCE(pa.current_year_of_study, ''), pa.graduation_year, COALESCE(pa.college_city, ''), COALESCE(pa.college_state, ''),
			       COALESCE(pp.organisation, ''), COALESCE(pp.designation, ''), pp.experience_years,
			       COALESCE(pp.industry_domain, ''), COALESCE(pp.current_occupation, '')
			FROM participants p
			LEFT JOIN participant_academic_profiles pa ON pa.participant_id = p.id
			LEFT JOIN participant_professional_profiles pp ON pp.participant_id = p.id
			WHERE p.registration_id = ANY($1::uuid[])
			ORDER BY p.is_team_leader DESC, p.created_at ASC
		`, regIDs)
		if pErr != nil {
			return nil, false, pErr
		}
		defer pRows.Close()
		for pRows.Next() {
			var rid uuid.UUID
			var pt csvParticipant
			if err := pRows.Scan(
				&rid, &pt.fullName, &pt.email, &pt.phone, &pt.category,
				&pt.city, &pt.state, &pt.country, &pt.isLeader,
				&pt.collegeName, &pt.degree, &pt.branch,
				&pt.currentYearOfStudy, &pt.graduationYear, &pt.collegeCity, &pt.collegeState,
				&pt.organisation, &pt.designation, &pt.experienceYears,
				&pt.industryDomain, &pt.currentOccupation,
			); err != nil {
				return nil, false, err
			}
			if pt.isLeader {
				leaders[rid] = pt
			} else {
				membersByReg[rid] = append(membersByReg[rid], pt)
			}
		}
		if err := pRows.Err(); err != nil {
			return nil, false, err
		}
	}

	type csvSub struct {
		status      string
		score       *int
		pitchURL    string
		repoURL     string
		demoURL     string
		liveURL     string
		submittedAt time.Time
	}
	r1Subs := make(map[uuid.UUID]csvSub)
	r2Subs := make(map[uuid.UUID]csvSub)
	if len(regIDs) > 0 {
		sRows, sErr := s.pool.Query(ctx, `
			SELECT registration_id, round_number, review_status, score,
			       COALESCE(pitch_url, ''), COALESCE(repo_url, ''), COALESCE(demo_video_url, ''), COALESCE(live_url, ''),
			       submitted_at
			FROM submissions
			WHERE registration_id = ANY($1::uuid[])
		`, regIDs)
		if sErr == nil {
			defer sRows.Close()
			for sRows.Next() {
				var rid uuid.UUID
				var rnd int
				var cs csvSub
				if sRows.Scan(&rid, &rnd, &cs.status, &cs.score, &cs.pitchURL, &cs.repoURL, &cs.demoURL, &cs.liveURL, &cs.submittedAt) == nil {
					if rnd == 1 {
						r1Subs[rid] = cs
					} else if rnd == 2 {
						r2Subs[rid] = cs
					}
				}
			}
		}
	}

	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	_ = w.Write([]string{
		"Registration ID", "Challenge", "Type", "Participant / Team Size", "Team / Entry Name",
		"Participant / Leader Name", "Participant / Leader Email", "Participant / Leader Phone", "Category",
		"City", "State", "Country",
		"College / University", "Degree", "Branch", "Study Year", "Graduation Year", "College City", "College State",
		"Organisation", "Designation", "Experience (Yrs)", "Industry Domain", "Occupation",
		"Additional Team Members Details",
		"Primary Languages", "Technical Skills", "Tech Stack", "GitHub URL", "LinkedIn URL", "Initial Solution Approach",
		"Total Fee (INR)", "GST Rate (%)", "Initial Base Fee (INR)", "Initial GST (INR)", "Initial Fee (INR)", "Selection Fee (INR)",
		"Intent Score", "Payment Readiness", "Fee Commitment Accepted",
		"Payment Unlocked", "Payment Due At (UTC)",
		"Latest Order ID", "Latest Transaction ID", "Latest Payment Provider", "Latest Payment Amount (INR)",
		"Registration Status", "Payment Status", "Selection Status", "Admin Decision Note",
		"Round 1 Status", "Round 1 Score", "Round 1 Pitch URL", "Round 1 Submitted At (UTC)",
		"Round 2 Status", "Round 2 Score", "Round 2 Repo URL", "Round 2 Demo Video URL", "Round 2 Live URL", "Round 2 Submitted At (UTC)",
		"Consent Accurate", "Consent Rules", "Consent Terms", "Consent Privacy", "Consent Version", "Consent Accepted At (UTC)",
		"Confirmed At (UTC)", "Created At (UTC)",
	})

	fmtTime := func(t *time.Time) string {
		if t == nil {
			return ""
		}
		return t.UTC().Format(time.RFC3339)
	}

	for _, it := range exportRows {
		leader := leaders[it.id]
		gradYearStr := ""
		if leader.graduationYear != nil {
			gradYearStr = fmt.Sprintf("%d", *leader.graduationYear)
		}
		expYearsStr := ""
		if leader.experienceYears != nil {
			expYearsStr = fmt.Sprintf("%.1f", *leader.experienceYears)
		}

		var memberSummaries []string
		for _, m := range membersByReg[it.id] {
			affiliation := m.collegeName
			if affiliation == "" {
				affiliation = m.organisation
			}
			if affiliation == "" {
				affiliation = m.currentOccupation
			}
			memberSummaries = append(memberSummaries, fmt.Sprintf("%s <%s> | %s | %s | %s | %s, %s",
				m.fullName, m.email, m.phone, m.category, affiliation, m.city, m.state))
		}

		displayTeamName := it.teamName
		if strings.EqualFold(it.registrationType, "solo") && (displayTeamName == "" || strings.EqualFold(displayTeamName, leader.fullName)) {
			displayTeamName = "Individual (Solo)"
		}

		r1, hasR1 := r1Subs[it.id]
		r2, hasR2 := r2Subs[it.id]
		fmtScore := func(sc *int) string {
			if sc == nil {
				return ""
			}
			return fmt.Sprintf("%d", *sc)
		}
		fmtSubTime := func(ok bool, t time.Time) string {
			if !ok || t.IsZero() {
				return ""
			}
			return t.UTC().Format(time.RFC3339)
		}

		_ = w.Write([]string{
			sanitizeCSVCell(it.registrationCode),
			sanitizeCSVCell(it.challengeSector),
			sanitizeCSVCell(it.registrationType),
			fmt.Sprintf("%d", it.teamSize),
			sanitizeCSVCell(displayTeamName),
			sanitizeCSVCell(leader.fullName),
			sanitizeCSVCell(it.leaderEmail),
			sanitizeCSVCell(leader.phone),
			sanitizeCSVCell(leader.category),
			sanitizeCSVCell(leader.city),
			sanitizeCSVCell(leader.state),
			sanitizeCSVCell(leader.country),
			sanitizeCSVCell(leader.collegeName),
			sanitizeCSVCell(leader.degree),
			sanitizeCSVCell(leader.branch),
			sanitizeCSVCell(leader.currentYearOfStudy),
			gradYearStr,
			sanitizeCSVCell(leader.collegeCity),
			sanitizeCSVCell(leader.collegeState),
			sanitizeCSVCell(leader.organisation),
			sanitizeCSVCell(leader.designation),
			expYearsStr,
			sanitizeCSVCell(leader.industryDomain),
			sanitizeCSVCell(leader.currentOccupation),
			sanitizeCSVCell(strings.Join(memberSummaries, "; ")),
			sanitizeCSVCell(joinJSONStringArray(it.primaryLanguages)),
			sanitizeCSVCell(joinJSONStringArray(it.technicalSkills)),
			sanitizeCSVCell(joinJSONStringArray(it.techStack)),
			sanitizeCSVCell(it.teamGitHubURL),
			sanitizeCSVCell(it.teamLinkedInURL),
			sanitizeCSVCell(it.solutionApproach),
			fmt.Sprintf("%d", it.totalAmount),
			fmt.Sprintf("%d", it.gstRatePercent),
			fmt.Sprintf("%d", it.initialBaseFeeINR),
			fmt.Sprintf("%d", it.initialGSTINR),
			fmt.Sprintf("%d", it.initialFeeINR),
			fmt.Sprintf("%d", it.selectionFeeINR),
			fmt.Sprintf("%d", it.intentScore),
			sanitizeCSVCell(it.paymentReadiness),
			fmt.Sprintf("%v", it.feeCommitmentAccepted),
			fmt.Sprintf("%v", it.paymentUnlocked),
			sanitizeCSVCell(fmtTime(it.paymentDueAt)),
			sanitizeCSVCell(it.latestOrderID),
			sanitizeCSVCell(it.latestTransactionID),
			sanitizeCSVCell(it.latestProvider),
			fmt.Sprintf("%d", it.latestPaymentAmount),
			sanitizeCSVCell(it.registrationStatus),
			sanitizeCSVCell(it.paymentStatus),
			sanitizeCSVCell(it.selectionStatus),
			sanitizeCSVCell(it.adminDecisionNote),
			sanitizeCSVCell(r1.status),
			fmtScore(r1.score),
			sanitizeCSVCell(r1.pitchURL),
			fmtSubTime(hasR1, r1.submittedAt),
			sanitizeCSVCell(r2.status),
			fmtScore(r2.score),
			sanitizeCSVCell(r2.repoURL),
			sanitizeCSVCell(r2.demoURL),
			sanitizeCSVCell(r2.liveURL),
			fmtSubTime(hasR2, r2.submittedAt),
			fmt.Sprintf("%v", it.consentAccurate),
			fmt.Sprintf("%v", it.consentRules),
			fmt.Sprintf("%v", it.consentTerms),
			fmt.Sprintf("%v", it.consentPrivacy),
			sanitizeCSVCell(it.consentVersion),
			sanitizeCSVCell(fmtTime(it.consentAcceptedAt)),
			sanitizeCSVCell(fmtTime(it.confirmedAt)),
			sanitizeCSVCell(it.createdAt),
		})
	}
	w.Flush()
	return buf.Bytes(), truncated, w.Error()
}

type PaymentRecordView struct {
	models.Payment
	RegistrationCode string    `json:"registration_code"`
	TeamLeaderEmail  string    `json:"team_leader_email"`
	TeamName         string    `json:"team_name"`
	ChallengeID      uuid.UUID `json:"challenge_id"`
	ChallengeSlug    string    `json:"challenge_slug"`
	ChallengeSector  string    `json:"challenge_sector"`
	ChallengeTitle   string    `json:"challenge_title"`
}

func (s *AdminService) ListPayments(ctx context.Context, status, challengeSlug, paymentStage, search string, page, limit int) ([]PaymentRecordView, int, error) {
	if page < 1 {
		page = 1
	}
	if limit < 1 || limit > 100 {
		limit = 25
	}

	var args []interface{}
	var conds []string
	if strings.TrimSpace(status) != "" {
		args = append(args, strings.ToUpper(strings.TrimSpace(status)))
		conds = append(conds, fmt.Sprintf("p.payment_status = $%d", len(args)))
	}
	if strings.TrimSpace(challengeSlug) != "" {
		args = append(args, strings.ToLower(strings.TrimSpace(challengeSlug)))
		conds = append(conds, fmt.Sprintf("LOWER(c.slug) = $%d", len(args)))
	}
	if strings.TrimSpace(paymentStage) != "" {
		args = append(args, strings.ToUpper(strings.TrimSpace(paymentStage)))
		conds = append(conds, fmt.Sprintf("COALESCE(p.payment_stage, 'INITIAL') = $%d", len(args)))
	}
	if strings.TrimSpace(search) != "" {
		args = append(args, "%"+strings.TrimSpace(search)+"%")
		n := len(args)
		conds = append(conds, fmt.Sprintf(`(
			p.order_id ILIKE $%d OR
			COALESCE(p.transaction_id, '') ILIKE $%d OR
			r.registration_code ILIKE $%d OR
			r.team_leader_email ILIKE $%d OR
			COALESCE(r.team_name, '') ILIKE $%d OR
			COALESCE(c.title, '') ILIKE $%d
		)`, n, n, n, n, n, n))
	}
	where := ""
	if len(conds) > 0 {
		where = "WHERE " + strings.Join(conds, " AND ")
	}

	var total int
	countQuery := `
		SELECT COUNT(*)
		FROM payments p
		JOIN registrations r ON r.id = p.registration_id
		LEFT JOIN challenges c ON c.id = r.challenge_id
	` + where
	if err := s.pool.QueryRow(ctx, countQuery, args...).Scan(&total); err != nil {
		return nil, 0, err
	}

	offset := (page - 1) * limit
	argLimit := len(args) + 1
	argOffset := len(args) + 2
	args = append(args, limit, offset)

	query := fmt.Sprintf(`
		SELECT p.id, p.registration_id, p.order_id, COALESCE(p.transaction_id, ''), p.amount, p.currency,
		       p.provider, COALESCE(p.payment_stage, 'INITIAL'), p.payment_status, COALESCE(p.provider_reference, ''), COALESCE(p.provider_session_id, ''),
		       COALESCE(p.failure_reason, ''),
		       COALESCE((SELECT pr.refund_id FROM payment_refunds pr WHERE pr.payment_id = p.id ORDER BY pr.created_at DESC LIMIT 1), ''),
		       COALESCE((SELECT SUM(pr.amount) FROM payment_refunds pr WHERE pr.payment_id = p.id AND pr.refund_status IN ('PENDING', 'SUCCESS')), 0),
		       (SELECT MAX(pr.refunded_at) FROM payment_refunds pr WHERE pr.payment_id = p.id AND pr.refund_status = 'SUCCESS'),
		       p.verified_at, p.created_at, p.updated_at,
		       r.registration_code, r.team_leader_email, COALESCE(r.team_name, ''),
		       r.challenge_id, COALESCE(c.slug, ''), COALESCE(c.sector, ''), COALESCE(c.title, '')
		FROM payments p
		JOIN registrations r ON r.id = p.registration_id
		LEFT JOIN challenges c ON c.id = r.challenge_id
		%s
		ORDER BY p.created_at DESC
		LIMIT $%d OFFSET $%d
	`, where, argLimit, argOffset)

	rows, err := s.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	var out []PaymentRecordView
	for rows.Next() {
		var pr PaymentRecordView
		if err := rows.Scan(
			&pr.ID, &pr.RegistrationID, &pr.OrderID, &pr.TransactionID, &pr.Amount, &pr.Currency,
			&pr.Provider, &pr.PaymentStage, &pr.PaymentStatus, &pr.ProviderReference, &pr.ProviderSessionID,
			&pr.FailureReason, &pr.RefundID, &pr.RefundAmount, &pr.RefundedAt, &pr.VerifiedAt, &pr.CreatedAt, &pr.UpdatedAt,
			&pr.RegistrationCode, &pr.TeamLeaderEmail, &pr.TeamName,
			&pr.ChallengeID, &pr.ChallengeSlug, &pr.ChallengeSector, &pr.ChallengeTitle,
		); err != nil {
			return nil, 0, err
		}
		out = append(out, pr)
	}
	return out, total, rows.Err()
}

func (s *AdminService) ListAuditLogs(ctx context.Context, page, limit int) ([]models.AuditLog, int, error) {
	if page < 1 {
		page = 1
	}
	if limit < 1 || limit > 100 {
		limit = 25
	}
	offset := (page - 1) * limit

	var total int
	if err := s.pool.QueryRow(ctx, `SELECT COUNT(*) FROM audit_logs`).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := s.pool.Query(ctx, `
		SELECT id, actor_type, actor_id, COALESCE(actor_email, ''), action, resource_type,
		       COALESCE(resource_id, ''), details, COALESCE(ip_address, ''), created_at
		FROM audit_logs
		ORDER BY created_at DESC
		LIMIT $1 OFFSET $2
	`, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	var logs []models.AuditLog
	for rows.Next() {
		var l models.AuditLog
		if err := rows.Scan(&l.ID, &l.ActorType, &l.ActorID, &l.ActorEmail, &l.Action, &l.ResourceType,
			&l.ResourceID, &l.Details, &l.IPAddress, &l.CreatedAt); err != nil {
			return nil, 0, err
		}
		logs = append(logs, l)
	}
	return logs, total, nil
}

type PaymentAccessInput struct {
	Action       string  `json:"action"` // enable_payment | extend_deadline | request_willingness | revoke_payment | waitlist | reject
	PaymentDueAt *string `json:"payment_due_at,omitempty"`
	DueInHours   *int    `json:"due_in_hours,omitempty"`
	Note         string  `json:"note,omitempty"`
	SendEmail    *bool   `json:"send_email,omitempty"`
}

type BulkPaymentAccessInput struct {
	RegistrationIDs []uuid.UUID `json:"registration_ids"`
	PaymentAccessInput
}

type BulkPaymentAccessSkipped struct {
	ID     uuid.UUID `json:"id"`
	Reason string    `json:"reason"`
}

const MaxBulkRegistrationsPerBatch = 100

type BulkPaymentAccessResult struct {
	Succeeded    []uuid.UUID                `json:"succeeded"`
	Skipped      []BulkPaymentAccessSkipped `json:"skipped"`
	EmailsQueued int                        `json:"emails_queued"`
	BatchLimit   int                        `json:"batch_limit"`
}

func parseAdminDeadline(dueAtStr *string, dueInHours *int) (*time.Time, error) {
	now := time.Now().UTC()
	if dueAtStr != nil && strings.TrimSpace(*dueAtStr) != "" {
		raw := strings.TrimSpace(*dueAtStr)
		layouts := []string{time.RFC3339Nano, time.RFC3339, "2006-01-02T15:04", "2006-01-02 15:04:05"}
		var parsed time.Time
		var err error
		for _, layout := range layouts {
			parsed, err = time.Parse(layout, raw)
			if err == nil {
				break
			}
		}
		if err != nil {
			return nil, errors.New("invalid payment_due_at format; use RFC3339 timestamp")
		}
		u := parsed.UTC()
		if !u.After(now) {
			return nil, errors.New("payment_due_at must be in the future")
		}
		return &u, nil
	}
	if dueInHours != nil {
		if *dueInHours <= 0 || *dueInHours > 720 {
			return nil, errors.New("due_in_hours must be between 1 and 720")
		}
		t := now.Add(time.Duration(*dueInHours) * time.Hour)
		return &t, nil
	}
	t := now.Add(72 * time.Hour)
	return &t, nil
}

func (s *AdminService) AdminUpdatePaymentAccess(ctx context.Context, regID uuid.UUID, in PaymentAccessInput, adminID uuid.UUID, adminEmail, ip, ua string) (*models.Registration, error) {
	action := strings.ToLower(strings.TrimSpace(in.Action))
	switch action {
	case "enable_payment", "extend_deadline", "request_willingness", "revoke_payment", "waitlist", "reject":
	default:
		return nil, errors.New("invalid action: expected enable_payment, extend_deadline, request_willingness, revoke_payment, waitlist, or reject")
	}

	var dueAt *time.Time
	if action == "enable_payment" || action == "extend_deadline" {
		var err error
		dueAt, err = parseAdminDeadline(in.PaymentDueAt, in.DueInHours)
		if err != nil {
			return nil, err
		}
	}

	note := strings.TrimSpace(in.Note)
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var regCode, regStatus, payStatus, leaderEmail, teamName string
	var initialFee, totalAmount int
	err = tx.QueryRow(ctx, `
		SELECT registration_code, registration_status, payment_status, team_leader_email,
		       COALESCE(team_name, ''), initial_fee_inr, total_amount
		FROM registrations
		WHERE id = $1
		FOR UPDATE
	`, regID).Scan(&regCode, &regStatus, &payStatus, &leaderEmail, &teamName, &initialFee, &totalAmount)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrRegistrationNotFound
		}
		return nil, err
	}

	if action != "request_willingness" && (regStatus == "CONFIRMED" || payStatus == "SUCCESS") {
		return nil, errors.New("registration is already confirmed and paid")
	}
	if action == "request_willingness" && (regStatus == "CONFIRMED" || payStatus == "SUCCESS" || regStatus == "REJECTED") {
		return nil, errors.New("willingness check only applies to unpaid active registrations")
	}

	toStatus := regStatus
	historyReason := note
	switch action {
	case "enable_payment", "extend_deadline":
		toStatus = "PAYMENT_ELIGIBLE"
		if _, err = tx.Exec(ctx, `
			UPDATE registrations SET registration_status = 'PAYMENT_ELIGIBLE', updated_at = NOW() WHERE id = $1
		`, regID); err != nil {
			return nil, err
		}
		_, err = tx.Exec(ctx, `
			INSERT INTO registration_reviews (
				registration_id, payment_unlocked, payment_unlocked_at, payment_unlocked_by, payment_due_at, admin_decision_note
			) VALUES ($1, TRUE, NOW(), $2, $3, NULLIF($4, ''))
			ON CONFLICT (registration_id) DO UPDATE SET
				payment_unlocked = TRUE,
				payment_unlocked_at = COALESCE(registration_reviews.payment_unlocked_at, NOW()),
				payment_unlocked_by = $2,
				payment_due_at = $3,
				admin_decision_note = COALESCE(NULLIF($4, ''), registration_reviews.admin_decision_note),
				updated_at = NOW()
		`, regID, adminID, dueAt, note)
		historyReason = fmt.Sprintf("Payment window set until %s", dueAt.UTC().Format("02 Jan 2006 15:04 UTC"))
		if note != "" {
			historyReason += " — " + note
		}
	case "revoke_payment":
		toStatus = "UNDER_REVIEW"
		if _, err = tx.Exec(ctx, `
			UPDATE registrations SET registration_status = 'UNDER_REVIEW', updated_at = NOW() WHERE id = $1
		`, regID); err != nil {
			return nil, err
		}
		_, err = tx.Exec(ctx, `
			INSERT INTO registration_reviews (registration_id, payment_unlocked, payment_due_at, admin_decision_note)
			VALUES ($1, FALSE, NULL, NULLIF($2, ''))
			ON CONFLICT (registration_id) DO UPDATE SET
				payment_unlocked = FALSE,
				payment_due_at = NULL,
				admin_decision_note = COALESCE(NULLIF($2, ''), registration_reviews.admin_decision_note),
				updated_at = NOW()
		`, regID, note)
		if historyReason == "" {
			historyReason = "Admin revoked payment window back to Under Review"
		}
	case "waitlist":
		toStatus = "WAITLISTED"
		if _, err = tx.Exec(ctx, `
			UPDATE registrations SET registration_status = 'WAITLISTED', updated_at = NOW() WHERE id = $1
		`, regID); err != nil {
			return nil, err
		}
		_, err = tx.Exec(ctx, `
			INSERT INTO registration_reviews (registration_id, payment_unlocked, payment_due_at, admin_decision_note)
			VALUES ($1, FALSE, NULL, NULLIF($2, ''))
			ON CONFLICT (registration_id) DO UPDATE SET
				payment_unlocked = FALSE,
				payment_due_at = NULL,
				admin_decision_note = COALESCE(NULLIF($2, ''), registration_reviews.admin_decision_note),
				updated_at = NOW()
		`, regID, note)
		if historyReason == "" {
			historyReason = "Moved to waitlist by admin"
		}
	case "reject":
		toStatus = "REJECTED"
		if _, err = tx.Exec(ctx, `
			UPDATE registrations SET registration_status = 'REJECTED', updated_at = NOW() WHERE id = $1
		`, regID); err != nil {
			return nil, err
		}
		_, err = tx.Exec(ctx, `
			INSERT INTO registration_reviews (registration_id, payment_unlocked, payment_due_at, admin_decision_note)
			VALUES ($1, FALSE, NULL, NULLIF($2, ''))
			ON CONFLICT (registration_id) DO UPDATE SET
				payment_unlocked = FALSE,
				payment_due_at = NULL,
				admin_decision_note = COALESCE(NULLIF($2, ''), registration_reviews.admin_decision_note),
				updated_at = NOW()
		`, regID, note)
		if historyReason == "" {
			historyReason = "Application rejected by admin"
		}
	case "request_willingness":
		_, err = tx.Exec(ctx, `
			INSERT INTO registration_reviews (registration_id, willingness_requested_at, admin_decision_note)
			VALUES ($1, NOW(), NULLIF($2, ''))
			ON CONFLICT (registration_id) DO UPDATE SET
				willingness_requested_at = NOW(),
				admin_decision_note = COALESCE(NULLIF($2, ''), registration_reviews.admin_decision_note),
				updated_at = NOW()
		`, regID, note)
	}
	if err != nil {
		return nil, err
	}

	if toStatus != regStatus || action == "enable_payment" || action == "extend_deadline" {
		_, err = tx.Exec(ctx, `
			INSERT INTO registration_status_history (registration_id, from_status, to_status, changed_by_type, changed_by_id, reason)
			VALUES ($1, $2, $3, 'admin', $4, $5)
		`, regID, regStatus, toStatus, adminID, historyReason)
		if err != nil {
			return nil, err
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}

	reg, err := s.regSvc.GetRegistrationByID(ctx, regID)
	if err != nil {
		return nil, err
	}

	shouldEmail := in.SendEmail == nil || *in.SendEmail
	if shouldEmail && s.notif != nil {
		feeAmount := initialFee
		if feeAmount <= 0 {
			feeAmount = totalAmount
		}
		baseURL := "http://localhost:3000"
		if s.cfg != nil && strings.TrimSpace(s.cfg.FrontendURL) != "" {
			baseURL = strings.TrimRight(s.cfg.FrontendURL, "/")
		}
		dashURL := baseURL + "/dashboard"
		displayTeam := teamName
		if displayTeam == "" {
			displayTeam = regCode
		}
		primaryName := displayTeam
		for _, m := range reg.Participants {
			if m.IsTeamLeader && strings.TrimSpace(m.FullName) != "" {
				primaryName = strings.TrimSpace(m.FullName)
				break
			}
		}
		if primaryName == displayTeam && len(reg.Participants) > 0 && strings.TrimSpace(reg.Participants[0].FullName) != "" {
			primaryName = strings.TrimSpace(reg.Participants[0].FullName)
		}
		sendToSquad := func(key notifications.TemplateKey, payload map[string]string) {
			if payload == nil {
				payload = map[string]string{}
			}
			payload["registration_type"] = reg.RegistrationType
			if len(reg.Participants) > 0 {
				for _, m := range reg.Participants {
					s.notif.SendTemplate(ctx, m.Email, m.FullName, key, payload)
				}
			} else {
				s.notif.SendTemplate(ctx, leaderEmail, primaryName, key, payload)
			}
		}

		switch action {
		case "enable_payment", "extend_deadline":
			ist := dueAt.In(time.FixedZone("IST", 5*3600+30*60)).Format("02 Jan 2006, 03:04 PM IST")
			// Only the Team Leader (or Solo applicant) can initiate payment — avoid emailing 3 non-paying members during bulk unlocks.
			s.notif.SendTemplate(ctx, leaderEmail, primaryName, notifications.TplPaymentUnlocked, map[string]string{
				"registration_code": regCode,
				"registration_type": reg.RegistrationType,
				"team_name":         displayTeam,
				"initial_fee":       fmt.Sprintf("%d", feeAmount),
				"base_fee":          fmt.Sprintf("%d", reg.InitialBaseFeeINR),
				"gst_rate":          fmt.Sprintf("%d", reg.GSTRatePercent),
				"gst_amount":        fmt.Sprintf("%d", reg.InitialGSTINR),
				"due_at":            ist,
				"note":              note,
				"dashboard_url":     dashURL,
			})
		case "waitlist":
			sendToSquad(notifications.TplApplicationWaitlisted, map[string]string{
				"registration_code": regCode,
				"team_name":         displayTeam,
				"note":              note,
			})
		case "reject":
			sendToSquad(notifications.TplApplicationRejected, map[string]string{
				"registration_code": regCode,
				"team_name":         displayTeam,
				"note":              note,
			})
		case "request_willingness":
			s.notif.SendTemplate(ctx, leaderEmail, primaryName, notifications.TplPaymentWillingnessCheck, map[string]string{
				"registration_code": regCode,
				"registration_type": reg.RegistrationType,
				"team_name":         displayTeam,
				"initial_fee":       fmt.Sprintf("%d", feeAmount),
				"selection_fee":     fmt.Sprintf("%d", reg.SelectionFeeINR),
				"base_fee":          fmt.Sprintf("%d", reg.InitialBaseFeeINR),
				"gst_rate":          fmt.Sprintf("%d", reg.GSTRatePercent),
				"gst_amount":        fmt.Sprintf("%d", reg.InitialGSTINR),
				"note":              note,
				"dashboard_url":     dashURL,
			})
		}
	}

	if s.audit != nil {
		s.audit.Log(ctx, "admin", &adminID, adminEmail, "admin_payment_access_"+action, "registration", regCode, map[string]interface{}{
			"registration_id": regID.String(),
			"action":          action,
			"from_status":     regStatus,
			"to_status":       toStatus,
			"payment_due_at":  dueAt,
			"note":            note,
		}, ip, ua)
	}

	realtime.Publish(ctx, s.cache, realtime.ChannelAdmin, "registrations_updated", map[string]interface{}{"registration_id": regID.String()})
	if reg != nil {
		seenRT := make(map[string]struct{})
		if reg.TeamLeaderEmail != "" {
			norm := strings.ToLower(strings.TrimSpace(reg.TeamLeaderEmail))
			seenRT[norm] = struct{}{}
			realtime.Publish(ctx, s.cache, realtime.UserChannel(norm), "registration_updated", map[string]interface{}{"registration_id": regID.String()})
		}
		for _, m := range reg.Participants {
			norm := strings.ToLower(strings.TrimSpace(m.Email))
			if norm == "" {
				continue
			}
			if _, ok := seenRT[norm]; ok {
				continue
			}
			seenRT[norm] = struct{}{}
			realtime.Publish(ctx, s.cache, realtime.UserChannel(norm), "registration_updated", map[string]interface{}{"registration_id": regID.String()})
		}
	}

	return reg, nil
}

func (s *AdminService) AdminBulkUpdatePaymentAccess(ctx context.Context, in BulkPaymentAccessInput, adminID uuid.UUID, adminEmail, ip, ua string) (*BulkPaymentAccessResult, error) {
	if len(in.RegistrationIDs) == 0 {
		return nil, errors.New("select at least one registration")
	}
	if len(in.RegistrationIDs) > MaxBulkRegistrationsPerBatch {
		return nil, fmt.Errorf("bulk batch limit is %d registrations per request to protect email quotas and server timeouts; please process in batches of %d", MaxBulkRegistrationsPerBatch, MaxBulkRegistrationsPerBatch)
	}

	// Validate action/deadline up-front once before looping
	action := strings.ToLower(strings.TrimSpace(in.Action))
	switch action {
	case "enable_payment", "extend_deadline", "request_willingness", "revoke_payment", "waitlist", "reject":
	default:
		return nil, errors.New("invalid action")
	}
	if action == "enable_payment" || action == "extend_deadline" {
		if _, err := parseAdminDeadline(in.PaymentDueAt, in.DueInHours); err != nil {
			return nil, err
		}
	}

	res := &BulkPaymentAccessResult{
		Succeeded:  []uuid.UUID{},
		Skipped:    []BulkPaymentAccessSkipped{},
		BatchLimit: MaxBulkRegistrationsPerBatch,
	}
	shouldEmail := in.SendEmail == nil || *in.SendEmail
	seen := make(map[uuid.UUID]bool, len(in.RegistrationIDs))
	for _, id := range in.RegistrationIDs {
		if id == uuid.Nil || seen[id] {
			continue
		}
		seen[id] = true
		reg, err := s.AdminUpdatePaymentAccess(ctx, id, in.PaymentAccessInput, adminID, adminEmail, ip, ua)
		if err != nil {
			res.Skipped = append(res.Skipped, BulkPaymentAccessSkipped{ID: id, Reason: err.Error()})
			continue
		}
		res.Succeeded = append(res.Succeeded, id)
		if shouldEmail && reg != nil {
			switch action {
			case "waitlist", "reject":
				cnt := len(reg.Participants)
				if cnt == 0 {
					cnt = 1
				}
				res.EmailsQueued += cnt
			case "enable_payment", "extend_deadline", "request_willingness":
				res.EmailsQueued++
			}
		}
	}

	if s.audit != nil {
		s.audit.Log(ctx, "admin", &adminID, adminEmail, "admin_bulk_payment_access_"+action, "registrations", fmt.Sprintf("%d_selected", len(seen)), map[string]interface{}{
			"action":          action,
			"succeeded_count": len(res.Succeeded),
			"skipped_count":   len(res.Skipped),
			"emails_queued":   res.EmailsQueued,
			"payment_due_at":  in.PaymentDueAt,
			"due_in_hours":    in.DueInHours,
		}, ip, ua)
	}

	return res, nil
}
