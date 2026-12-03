package services

import (
	"bytes"
	"context"
	"encoding/csv"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pmrg/code-for-society/backend/internal/models"
)

type AdminService struct {
	pool   *pgxpool.Pool
	regSvc *RegistrationService
}

func NewAdminService(pool *pgxpool.Pool, regSvc *RegistrationService) *AdminService {
	return &AdminService{pool: pool, regSvc: regSvc}
}

type RegistrationFilter struct {
	Search              string
	ChallengeSlug       string
	State               string
	RegistrationType    string
	ParticipantCategory string
	PaymentStatus       string
	Page                int
	Limit               int
}

type RegistrationSummary struct {
	ID                 uuid.UUID `json:"id"`
	RegistrationCode   string    `json:"registration_code"`
	ChallengeSlug      string    `json:"challenge_slug"`
	ChallengeSector    string    `json:"challenge_sector"`
	RegistrationType   string    `json:"registration_type"`
	TeamSize           int       `json:"team_size"`
	TeamName           string    `json:"team_name"`
	TeamLeaderEmail    string    `json:"team_leader_email"`
	LeaderName         string    `json:"leader_name"`
	LeaderState        string    `json:"leader_state"`
	LeaderCategory     string    `json:"leader_category"`
	TotalAmount        int       `json:"total_amount"`
	RegistrationStatus string    `json:"registration_status"`
	PaymentStatus      string    `json:"payment_status"`
	CreatedAt          string    `json:"created_at"`
}

func (s *AdminService) ListRegistrations(ctx context.Context, f RegistrationFilter) ([]RegistrationSummary, int, error) {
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

	offset := (f.Page - 1) * f.Limit
	query := fmt.Sprintf(`
		SELECT r.id, r.registration_code, c.slug, c.sector, r.registration_type, r.team_size,
		       COALESCE(r.team_name, ''), r.team_leader_email,
		       COALESCE(pl.full_name, ''), COALESCE(pl.state, ''), COALESCE(pl.participant_category, ''),
		       r.total_amount, r.registration_status, r.payment_status,
		       TO_CHAR(r.created_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"')
		FROM registrations r
		JOIN challenges c ON c.id = r.challenge_id
		LEFT JOIN participants pl ON pl.registration_id = r.id AND pl.is_team_leader = TRUE
		%s
		ORDER BY r.created_at DESC
		LIMIT $%d OFFSET $%d
	`, whereClause, argIdx, argIdx+1)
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
			&item.TotalAmount, &item.RegistrationStatus, &item.PaymentStatus, &item.CreatedAt,
		); err != nil {
			return nil, 0, err
		}
		list = append(list, item)
	}
	return list, total, nil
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

func (s *AdminService) ExportRegistrationsCSV(ctx context.Context, f RegistrationFilter) ([]byte, error) {
	f.Page = 1
	f.Limit = 5000
	items, _, err := s.ListRegistrations(ctx, f)
	if err != nil {
		return nil, err
	}

	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	_ = w.Write([]string{
		"Registration ID", "Challenge", "Type", "Team Size", "Team Name",
		"Leader Name", "Leader Email", "Leader Category", "State",
		"Total Fee (INR)", "Registration Status", "Payment Status", "Created At (UTC)",
	})
	for _, it := range items {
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
			sanitizeCSVCell(it.RegistrationStatus),
			sanitizeCSVCell(it.PaymentStatus),
			sanitizeCSVCell(it.CreatedAt),
		})
	}
	w.Flush()
	return buf.Bytes(), w.Error()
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
		       p.provider, p.payment_status, COALESCE(p.provider_reference, ''), COALESCE(p.provider_session_id, ''),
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
			&pr.Provider, &pr.PaymentStatus, &pr.ProviderReference, &pr.ProviderSessionID,
			&pr.FailureReason, &pr.VerifiedAt, &pr.CreatedAt, &pr.UpdatedAt,
			&pr.RegistrationCode, &pr.TeamLeaderEmail, &pr.TeamName,
		); err != nil {
			return nil, 0, err
		}
		out = append(out, pr)
	}
	return out, total, nil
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
