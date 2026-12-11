package services

import (
	"bytes"
	"context"
	"encoding/csv"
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

	var args []interface{}
	var where []string
	argIdx := 1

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
		where = append(where, fmt.Sprintf("r.willing_to_pay = $%d", argIdx))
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

	whereClause := ""
	if len(where) > 0 {
		whereClause = "WHERE " + strings.Join(where, " AND ")
	}

	countQuery := fmt.Sprintf(`
		SELECT COUNT(*)
		FROM registrations r
		JOIN challenges c ON c.id = r.challenge_id
		%s
	`, whereClause)
	var total int
	if err := s.pool.QueryRow(ctx, countQuery, args...).Scan(&total); err != nil {
		return nil, 0, err
	}

	orderBy := "ORDER BY r.created_at DESC"
	switch f.Sort {
	case "intent_score_desc":
		orderBy = "ORDER BY r.intent_score DESC, r.created_at DESC"
	case "willingness":
		orderBy = "ORDER BY CASE r.willing_to_pay WHEN 'YES' THEN 0 WHEN 'PENDING' THEN 1 ELSE 2 END, r.intent_score DESC, r.created_at DESC"
	}

	offset := (f.Page - 1) * f.Limit
	query := fmt.Sprintf(`
		SELECT r.id, r.registration_code, c.slug, c.sector, r.registration_type, r.team_size,
		       COALESCE(r.team_name, ''), r.team_leader_email,
		       COALESCE(pl.full_name, ''), COALESCE(pl.state, ''), COALESCE(pl.participant_category, ''),
		       r.total_amount, r.gst_rate_percent, r.initial_base_fee_inr, r.initial_gst_inr, r.initial_fee_inr, r.selection_fee_inr,
		       r.registration_status, r.payment_status,
		       r.intent_score, r.payment_readiness, r.fee_commitment_accepted,
		       r.willing_to_pay, COALESCE(r.willingness_note, ''), r.willingness_requested_at, r.payment_unlocked, r.payment_due_at,
		       TO_CHAR(r.created_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"')
		FROM registrations r
		JOIN challenges c ON c.id = r.challenge_id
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

func (s *AdminService) ExportRegistrationsCSV(ctx context.Context, f RegistrationFilter) ([]byte, bool, error) {
	f.Page = 1
	f.Limit = 5000
	items, total, err := s.ListRegistrations(ctx, f)
	if err != nil {
		return nil, false, err
	}
	truncated := total > len(items)

	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	_ = w.Write([]string{
		"Registration ID", "Challenge", "Type", "Team Size", "Team Name",
		"Leader Name", "Leader Email", "Leader Category", "State",
		"Total Fee (INR)", "Initial Fee (INR)", "Intent Score", "Payment Readiness", "Willing To Pay",
		"Payment Unlocked", "Payment Due At", "Registration Status", "Payment Status", "Created At (UTC)",
	})
	for _, it := range items {
		dueStr := ""
		if it.PaymentDueAt != nil {
			dueStr = it.PaymentDueAt.UTC().Format(time.RFC3339)
		}
		_ = w.Write([]string{
			sanitizeCSVCell(it.RegistrationCode),
			sanitizeCSVCell(it.ChallengeSector),
			sanitizeCSVCell(it.RegistrationType),
			fmt.Sprintf("%d", it.TeamSize),
			sanitizeCSVCell(it.TeamName),
			sanitizeCSVCell(it.LeaderName),
			sanitizeCSVCell(it.TeamLeaderEmail),
			sanitizeCSVCell(it.LeaderCategory),
			sanitizeCSVCell(it.LeaderState),
			fmt.Sprintf("%d", it.TotalAmount),
			fmt.Sprintf("%d", it.InitialFeeINR),
			fmt.Sprintf("%d", it.IntentScore),
			sanitizeCSVCell(it.PaymentReadiness),
			sanitizeCSVCell(it.WillingToPay),
			fmt.Sprintf("%v", it.PaymentUnlocked),
			sanitizeCSVCell(dueStr),
			sanitizeCSVCell(it.RegistrationStatus),
			sanitizeCSVCell(it.PaymentStatus),
			sanitizeCSVCell(it.CreatedAt),
		})
	}
	w.Flush()
	return buf.Bytes(), truncated, w.Error()
}

type PaymentRecordView struct {
	models.Payment
	RegistrationCode string `json:"registration_code"`
	TeamLeaderEmail  string `json:"team_leader_email"`
	TeamName         string `json:"team_name"`
}

func (s *AdminService) ListPayments(ctx context.Context, status string, page, limit int) ([]PaymentRecordView, int, error) {
	if page < 1 {
		page = 1
	}
	if limit < 1 || limit > 100 {
		limit = 25
	}

	var args []interface{}
	where := ""
	if status != "" {
		where = "WHERE p.payment_status = $1"
		args = append(args, strings.ToUpper(status))
	}

	var total int
	if err := s.pool.QueryRow(ctx, "SELECT COUNT(*) FROM payments p "+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}

	offset := (page - 1) * limit
	argLimit := len(args) + 1
	argOffset := len(args) + 2
	args = append(args, limit, offset)

	query := fmt.Sprintf(`
		SELECT p.id, p.registration_id, p.order_id, COALESCE(p.transaction_id, ''), p.amount, p.currency,
		       p.provider, COALESCE(p.payment_stage, 'INITIAL'), p.payment_status, COALESCE(p.provider_reference, ''), COALESCE(p.provider_session_id, ''),
		       COALESCE(p.failure_reason, ''), p.verified_at, p.created_at, p.updated_at,
		       r.registration_code, r.team_leader_email, COALESCE(r.team_name, '')
		FROM payments p
		JOIN registrations r ON r.id = p.registration_id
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
			&pr.FailureReason, &pr.VerifiedAt, &pr.CreatedAt, &pr.UpdatedAt,
			&pr.RegistrationCode, &pr.TeamLeaderEmail, &pr.TeamName,
		); err != nil {
			return nil, 0, err
		}
		out = append(out, pr)
	}
	return out, total, rows.Err()
}

func (s *AdminService) ListAuditLogs(ctx context.Context, limit int) ([]models.AuditLog, error) {
	if limit < 1 || limit > 200 {
		limit = 50
	}
	rows, err := s.pool.Query(ctx, `
		SELECT id, actor_type, actor_id, COALESCE(actor_email, ''), action, resource_type,
		       COALESCE(resource_id, ''), details, COALESCE(ip_address, ''), created_at
		FROM audit_logs
		ORDER BY created_at DESC
		LIMIT $1
	`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var logs []models.AuditLog
	for rows.Next() {
		var l models.AuditLog
		if err := rows.Scan(&l.ID, &l.ActorType, &l.ActorID, &l.ActorEmail, &l.Action, &l.ResourceType,
			&l.ResourceID, &l.Details, &l.IPAddress, &l.CreatedAt); err != nil {
			return nil, err
		}
		logs = append(logs, l)
	}
	return logs, nil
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
		_, err = tx.Exec(ctx, `
			UPDATE registrations
			SET payment_unlocked = TRUE,
			    payment_unlocked_at = COALESCE(payment_unlocked_at, NOW()),
			    payment_unlocked_by = $2,
			    payment_due_at = $3,
			    registration_status = 'PAYMENT_ELIGIBLE',
			    admin_decision_note = COALESCE(NULLIF($4, ''), admin_decision_note),
			    updated_at = NOW()
			WHERE id = $1
		`, regID, adminID, dueAt, note)
		historyReason = fmt.Sprintf("Payment window set until %s", dueAt.UTC().Format("02 Jan 2006 15:04 UTC"))
		if note != "" {
			historyReason += " — " + note
		}
	case "revoke_payment":
		toStatus = "UNDER_REVIEW"
		_, err = tx.Exec(ctx, `
			UPDATE registrations
			SET payment_unlocked = FALSE,
			    payment_due_at = NULL,
			    registration_status = 'UNDER_REVIEW',
			    admin_decision_note = COALESCE(NULLIF($2, ''), admin_decision_note),
			    updated_at = NOW()
			WHERE id = $1
		`, regID, note)
		if historyReason == "" {
			historyReason = "Admin revoked payment window back to Under Review"
		}
	case "waitlist":
		toStatus = "WAITLISTED"
		_, err = tx.Exec(ctx, `
			UPDATE registrations
			SET payment_unlocked = FALSE,
			    payment_due_at = NULL,
			    registration_status = 'WAITLISTED',
			    admin_decision_note = COALESCE(NULLIF($2, ''), admin_decision_note),
			    updated_at = NOW()
			WHERE id = $1
		`, regID, note)
		if historyReason == "" {
			historyReason = "Moved to waitlist by admin"
		}
	case "reject":
		toStatus = "REJECTED"
		_, err = tx.Exec(ctx, `
			UPDATE registrations
			SET payment_unlocked = FALSE,
			    payment_due_at = NULL,
			    registration_status = 'REJECTED',
			    admin_decision_note = COALESCE(NULLIF($2, ''), admin_decision_note),
			    updated_at = NOW()
			WHERE id = $1
		`, regID, note)
		if historyReason == "" {
			historyReason = "Application rejected by admin"
		}
	case "request_willingness":
		_, err = tx.Exec(ctx, `
			UPDATE registrations
			SET willingness_requested_at = NOW(),
			    admin_decision_note = COALESCE(NULLIF($2, ''), admin_decision_note),
			    updated_at = NOW()
			WHERE id = $1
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
		sendToSquad := func(key notifications.TemplateKey, payload map[string]string) {
			if len(reg.Participants) > 0 {
				for _, m := range reg.Participants {
					s.notif.SendTemplate(ctx, m.Email, m.FullName, key, payload)
				}
			} else {
				s.notif.SendTemplate(ctx, leaderEmail, displayTeam, key, payload)
			}
		}

		switch action {
		case "enable_payment", "extend_deadline":
			ist := dueAt.In(time.FixedZone("IST", 5*3600+30*60)).Format("02 Jan 2006, 03:04 PM IST")
			sendToSquad(notifications.TplPaymentUnlocked, map[string]string{
				"registration_code": regCode,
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
			s.notif.SendTemplate(ctx, leaderEmail, displayTeam, notifications.TplPaymentWillingnessCheck, map[string]string{
				"registration_code": regCode,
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
			case "enable_payment", "extend_deadline", "waitlist", "reject":
				cnt := len(reg.Participants)
				if cnt == 0 {
					cnt = 1
				}
				res.EmailsQueued += cnt
			case "request_willingness":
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
