package services

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/pmrg/code-for-society/backend/internal/auth"
	"github.com/pmrg/code-for-society/backend/internal/models"
)

var (
	ErrUserNotFound       = errors.New("user not found")
	ErrAdminNotFound      = errors.New("admin user not found")
	ErrCannotDeleteSelf   = errors.New("you cannot delete your own currently logged-in admin account")
	ErrLastSuperAdmin     = errors.New("cannot delete the last active super_admin account")
	ErrAdminEmailExists   = errors.New("an admin account with this email already exists")
	ErrInvalidAdminRole   = errors.New("invalid admin role")
	ErrCannotModifySelf   = errors.New("you cannot deactivate or demote your own currently logged-in admin account")
)

type AdminUserAccountSummary struct {
	ID                     uuid.UUID `json:"id"`
	Email                  string    `json:"email"`
	FullName               string    `json:"full_name"`
	Phone                  string    `json:"phone"`
	EmailVerified          bool      `json:"email_verified"`
	CreatedAt              time.Time `json:"created_at"`
	RegistrationsCount     int       `json:"registrations_count"`
	PaidRegistrationsCount int       `json:"paid_registrations_count"`
	TotalPaidINR           int       `json:"total_paid_inr"`
	SubmissionsCount       int       `json:"submissions_count"`
	LatestRegCode          string    `json:"latest_registration_code,omitempty"`
	LatestRegStatus        string    `json:"latest_registration_status,omitempty"`
	LatestPaymentStatus    string    `json:"latest_payment_status,omitempty"`
}

type UserRegistrationPreview struct {
	ID                 uuid.UUID `json:"id"`
	RegistrationCode   string    `json:"registration_code"`
	ChallengeSlug      string    `json:"challenge_slug"`
	RegistrationType   string    `json:"registration_type"`
	TeamName           string    `json:"team_name"`
	RegistrationStatus string    `json:"registration_status"`
	PaymentStatus      string    `json:"payment_status"`
	TotalAmount        int       `json:"total_amount"`
	SubmissionsCount   int       `json:"submissions_count"`
}

type AdminUserFullDetail struct {
	User                AdminUserAccountSummary    `json:"user"`
	Email               string                     `json:"email"`
	FullName            string                     `json:"full_name"`
	Phone               string                     `json:"phone"`
	EmailVerified       bool                       `json:"email_verified"`
	FailedLoginAttempts int                        `json:"failed_login_attempts"`
	LockedUntil         *time.Time                 `json:"locked_until,omitempty"`
	UpdatedAt           time.Time                  `json:"updated_at"`
	RegistrationsLed    []UserRegistrationPreview  `json:"registrations_led"`
	ParticipantProfiles []UserParticipantRecord    `json:"participant_profiles"`
	Payments            []UserPaymentRecord        `json:"payments"`
	Submissions         []UserSubmissionRecord     `json:"submissions"`
	Sessions            []UserSessionRecord        `json:"sessions"`
}

type UserParticipantRecord struct {
	ID                  uuid.UUID `json:"id"`
	RegistrationID      uuid.UUID `json:"registration_id"`
	RegistrationCode    string    `json:"registration_code"`
	RegistrationType    string    `json:"registration_type"`
	TeamName            string    `json:"team_name"`
	RegistrationStatus  string    `json:"registration_status"`
	IsTeamLeader        bool      `json:"is_team_leader"`
	FullName            string    `json:"full_name"`
	Email               string    `json:"email"`
	Phone               string    `json:"phone"`
	ParticipantCategory string    `json:"participant_category"`
	CollegeName         string    `json:"college_name,omitempty"`
	Degree              string    `json:"degree,omitempty"`
	Branch              string    `json:"branch,omitempty"`
	CurrentYearOfStudy  string    `json:"current_year_of_study,omitempty"`
	GraduationYear      *int      `json:"graduation_year,omitempty"`
	CollegeCity         string    `json:"college_city,omitempty"`
	CollegeState        string    `json:"college_state,omitempty"`
	Organisation        string    `json:"organisation,omitempty"`
	Designation         string    `json:"designation,omitempty"`
	ExperienceYears     *float64  `json:"experience_years,omitempty"`
	IndustryDomain      string    `json:"industry_domain,omitempty"`
	CurrentOccupation   string    `json:"current_occupation,omitempty"`
	PrimarySkills       []string  `json:"primary_skills,omitempty"`
	TechnicalBackground string    `json:"technical_background,omitempty"`
	PortfolioURL        string    `json:"portfolio_url,omitempty"`
	GitHubURL           string    `json:"github_url,omitempty"`
	LinkedInURL         string    `json:"linkedin_url,omitempty"`
	City                string    `json:"city"`
	State               string    `json:"state"`
	Country             string    `json:"country"`
	CreatedAt           time.Time `json:"created_at"`
}

type UserPaymentRecord struct {
	ID               uuid.UUID  `json:"id"`
	RegistrationCode string     `json:"registration_code"`
	OrderID          string     `json:"order_id"`
	TransactionID    string     `json:"transaction_id,omitempty"`
	Amount           int        `json:"amount"`
	Currency         string     `json:"currency"`
	Provider         string     `json:"provider"`
	PaymentStage     string     `json:"payment_stage"`
	PaymentStatus    string     `json:"payment_status"`
	VerifiedAt       *time.Time `json:"verified_at,omitempty"`
	CreatedAt        time.Time  `json:"created_at"`
}

type UserSubmissionRecord struct {
	ID               uuid.UUID `json:"id"`
	RegistrationCode string    `json:"registration_code"`
	RoundNumber      int       `json:"round_number"`
	Title            string    `json:"title"`
	ReviewStatus     string    `json:"review_status"`
	Score            *int      `json:"score,omitempty"`
	SubmittedAt      time.Time `json:"submitted_at"`
}

type UserSessionRecord struct {
	ID            uuid.UUID  `json:"id"`
	IPAddress     string     `json:"ip_address"`
	UserAgent     string     `json:"user_agent"`
	CreatedAt     time.Time  `json:"created_at"`
	LastActivity  time.Time  `json:"last_activity"`
	ExpiresAt     time.Time  `json:"expires_at"`
	RevokedAt     *time.Time `json:"revoked_at,omitempty"`
	RevokedReason string     `json:"revoked_reason,omitempty"`
}

type UserDeletePreview struct {
	User                AdminUserAccountSummary   `json:"user"`
	Registrations       []UserRegistrationPreview `json:"registrations"`
	MemberOfCount       int                       `json:"member_of_count"`
	ActiveSessionsCount int                       `json:"active_sessions_count"`
	Warnings            []string                  `json:"warnings"`
}

type AdminAccountSummary struct {
	ID                     uuid.UUID        `json:"id"`
	Email                  string           `json:"email"`
	FullName               string           `json:"full_name"`
	Role                   models.AdminRole `json:"role"`
	IsActive               bool             `json:"is_active"`
	MFAEnabled             bool             `json:"mfa_enabled"`
	LastLoginAt            *time.Time       `json:"last_login_at,omitempty"`
	CreatedAt              time.Time        `json:"created_at"`
	AuditLogsCount         int              `json:"audit_logs_count"`
	ReviewedSubCount       int              `json:"reviewed_submissions_count"`
	UnlockedPayCount       int              `json:"unlocked_payments_count"`
	ActiveSessionsCount    int              `json:"active_sessions_count"`
	IsCurrentAdmin         bool             `json:"is_current_admin"`
}

type AdminDeletePreview struct {
	Admin       AdminAccountSummary `json:"admin"`
	CanDelete   bool                `json:"can_delete"`
	BlockReason string              `json:"block_reason,omitempty"`
	Warnings    []string            `json:"warnings"`
}

func (s *AdminService) ListUsers(ctx context.Context, search string, page, limit int) ([]AdminUserAccountSummary, int, error) {
	if page <= 0 {
		page = 1
	}
	if limit <= 0 || limit > 100 {
		limit = 25
	}
	offset := (page - 1) * limit
	q := strings.TrimSpace(search)

	where := ""
	args := []interface{}{}
	if q != "" {
		where = `WHERE (LOWER(u.email) LIKE $1 OR LOWER(COALESCE(u.full_name, '')) LIKE $1 OR COALESCE(u.phone, '') LIKE $1)`
		args = append(args, "%"+strings.ToLower(q)+"%")
	}

	var total int
	countSQL := fmt.Sprintf(`SELECT COUNT(*) FROM users u %s`, where)
	if err := s.pool.QueryRow(ctx, countSQL, args...).Scan(&total); err != nil {
		return nil, 0, err
	}

	limitIdx := len(args) + 1
	offsetIdx := len(args) + 2
	args = append(args, limit, offset)

	querySQL := fmt.Sprintf(`
		SELECT
			u.id,
			u.email,
			COALESCE(u.full_name, ''),
			COALESCE(u.phone, ''),
			u.email_verified,
			u.created_at,
			COALESCE(reg_stats.reg_count, 0),
			COALESCE(reg_stats.paid_count, 0),
			COALESCE(pay_stats.total_paid, 0),
			COALESCE(sub_stats.sub_count, 0),
			COALESCE(latest_reg.registration_code, ''),
			COALESCE(latest_reg.registration_status, ''),
			COALESCE(latest_reg.payment_status, '')
		FROM users u
		LEFT JOIN LATERAL (
			SELECT
				COUNT(*) AS reg_count,
				COUNT(*) FILTER (WHERE UPPER(r.payment_status) IN ('SUCCESS', 'PAID')) AS paid_count
			FROM registrations r
			WHERE r.team_leader_user_id = u.id
			   OR EXISTS (
				   SELECT 1 FROM participants p
				   WHERE p.registration_id = r.id
				     AND (p.user_id = u.id OR LOWER(p.email) = LOWER(u.email))
			   )
		) reg_stats ON TRUE
		LEFT JOIN LATERAL (
			SELECT COALESCE(SUM(p.amount), 0) AS total_paid
			FROM payments p
			JOIN registrations r ON r.id = p.registration_id
			WHERE r.team_leader_user_id = u.id AND p.payment_status = 'SUCCESS'
		) pay_stats ON TRUE
		LEFT JOIN LATERAL (
			SELECT COUNT(*) AS sub_count
			FROM submissions s
			JOIN registrations r ON r.id = s.registration_id
			WHERE r.team_leader_user_id = u.id
			   OR EXISTS (
				   SELECT 1 FROM participants p
				   WHERE p.registration_id = r.id
				     AND (p.user_id = u.id OR LOWER(p.email) = LOWER(u.email))
			   )
		) sub_stats ON TRUE
		LEFT JOIN LATERAL (
			SELECT r.registration_code, r.registration_status, r.payment_status
			FROM registrations r
			WHERE r.team_leader_user_id = u.id
			   OR EXISTS (
				   SELECT 1 FROM participants p
				   WHERE p.registration_id = r.id
				     AND (p.user_id = u.id OR LOWER(p.email) = LOWER(u.email))
			   )
			ORDER BY r.created_at DESC
			LIMIT 1
		) latest_reg ON TRUE
		%s
		ORDER BY u.created_at DESC
		LIMIT $%d OFFSET $%d
	`, where, limitIdx, offsetIdx)

	rows, err := s.pool.Query(ctx, querySQL, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	items := []AdminUserAccountSummary{}
	for rows.Next() {
		var u AdminUserAccountSummary
		if err := rows.Scan(
			&u.ID,
			&u.Email,
			&u.FullName,
			&u.Phone,
			&u.EmailVerified,
			&u.CreatedAt,
			&u.RegistrationsCount,
			&u.PaidRegistrationsCount,
			&u.TotalPaidINR,
			&u.SubmissionsCount,
			&u.LatestRegCode,
			&u.LatestRegStatus,
			&u.LatestPaymentStatus,
		); err != nil {
			return nil, 0, err
		}
		items = append(items, u)
	}
	return items, total, rows.Err()
}

func (s *AdminService) GetUserDeletePreview(ctx context.Context, userID uuid.UUID) (*UserDeletePreview, error) {
	var u AdminUserAccountSummary
	err := s.pool.QueryRow(ctx, `
		SELECT
			id,
			email,
			COALESCE(full_name, ''),
			COALESCE(phone, ''),
			email_verified,
			created_at
		FROM users
		WHERE id = $1
	`, userID).Scan(&u.ID, &u.Email, &u.FullName, &u.Phone, &u.EmailVerified, &u.CreatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrUserNotFound
		}
		return nil, err
	}

	regRows, err := s.pool.Query(ctx, `
		SELECT
			r.id,
			r.registration_code,
			c.slug,
			r.registration_type,
			COALESCE(r.team_name, ''),
			r.registration_status,
			r.payment_status,
			r.total_amount,
			(SELECT COUNT(*) FROM submissions s WHERE s.registration_id = r.id) AS sub_count
		FROM registrations r
		JOIN challenges c ON c.id = r.challenge_id
		WHERE r.team_leader_user_id = $1
		ORDER BY r.created_at DESC
	`, userID)
	if err != nil {
		return nil, err
	}
	defer regRows.Close()

	regs := []UserRegistrationPreview{}
	for regRows.Next() {
		var r UserRegistrationPreview
		if err := regRows.Scan(
			&r.ID,
			&r.RegistrationCode,
			&r.ChallengeSlug,
			&r.RegistrationType,
			&r.TeamName,
			&r.RegistrationStatus,
			&r.PaymentStatus,
			&r.TotalAmount,
			&r.SubmissionsCount,
		); err != nil {
			return nil, err
		}
		regs = append(regs, r)
		u.RegistrationsCount++
		if strings.EqualFold(r.PaymentStatus, "SUCCESS") || strings.EqualFold(r.PaymentStatus, "PAID") {
			u.PaidRegistrationsCount++
		}
		u.SubmissionsCount += r.SubmissionsCount
	}
	if err := regRows.Err(); err != nil {
		return nil, err
	}

	_ = s.pool.QueryRow(ctx, `
		SELECT COALESCE(SUM(p.amount), 0)
		FROM payments p
		JOIN registrations r ON r.id = p.registration_id
		WHERE r.team_leader_user_id = $1 AND p.payment_status = 'SUCCESS'
	`, userID).Scan(&u.TotalPaidINR)

	var memberOfCount, activeSessions int
	_ = s.pool.QueryRow(ctx, `SELECT COUNT(*) FROM team_members WHERE user_id = $1`, userID).Scan(&memberOfCount)
	_ = s.pool.QueryRow(ctx, `
		SELECT COUNT(*) FROM user_sessions
		WHERE user_id = $1 AND revoked_at IS NULL AND expires_at > NOW()
	`, userID).Scan(&activeSessions)

	warnings := []string{}
	if u.EmailVerified {
		warnings = append(warnings, "Email is verified.")
	} else {
		warnings = append(warnings, "Email is not verified yet.")
	}
	if u.PaidRegistrationsCount > 0 || u.TotalPaidINR > 0 {
		warnings = append(warnings, fmt.Sprintf("This user has %d paid registration(s) (₹%d total paid). Deleting will also remove those registration, payment, and invoice records.", u.PaidRegistrationsCount, u.TotalPaidINR))
	}
	if u.RegistrationsCount > 0 {
		warnings = append(warnings, fmt.Sprintf("Leads %d registration(s) — all associated team member rows and challenge records for those registrations will be permanently deleted.", u.RegistrationsCount))
	}
	if u.SubmissionsCount > 0 {
		warnings = append(warnings, fmt.Sprintf("Has %d project submission(s) that will be permanently deleted.", u.SubmissionsCount))
	}
	if memberOfCount > 0 {
		warnings = append(warnings, fmt.Sprintf("Listed as a team member in %d registration(s) (link will be cleared).", memberOfCount))
	}
	if activeSessions > 0 {
		warnings = append(warnings, fmt.Sprintf("Currently has %d active login session(s) that will be terminated immediately.", activeSessions))
	}

	return &UserDeletePreview{
		User:                u,
		Registrations:       regs,
		MemberOfCount:       memberOfCount,
		ActiveSessionsCount: activeSessions,
		Warnings:            warnings,
	}, nil
}

func (s *AdminService) DeleteUserForce(ctx context.Context, userID, adminID uuid.UUID, adminEmail, ip, ua string) (*UserDeletePreview, error) {
	preview, err := s.GetUserDeletePreview(ctx, userID)
	if err != nil {
		return nil, err
	}

	// Collect active session IDs so we can evict them from cache after commit.
	sessionIDs := []uuid.UUID{}
	if rows, err := s.pool.Query(ctx, `SELECT id FROM user_sessions WHERE user_id = $1`, userID); err == nil {
		for rows.Next() {
			var sid uuid.UUID
			if scanErr := rows.Scan(&sid); scanErr == nil {
				sessionIDs = append(sessionIDs, sid)
			}
		}
		rows.Close()
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)

	// Delete registrations led by this user first (ON DELETE RESTRICT on team_leader_user_id).
	// Dependent team_members, payments, submissions, and invoices cascade from registrations.
	if _, err := tx.Exec(ctx, `DELETE FROM registrations WHERE team_leader_user_id = $1`, userID); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM otp_verifications WHERE LOWER(email) = LOWER($1)`, preview.User.Email); err != nil {
		return nil, err
	}
	tag, err := tx.Exec(ctx, `DELETE FROM users WHERE id = $1`, userID)
	if err != nil {
		return nil, err
	}
	if tag.RowsAffected() == 0 {
		return nil, ErrUserNotFound
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}

	if s.cache != nil {
		for _, sid := range sessionIDs {
			_ = s.cache.Delete(ctx, "sess:p:"+sid.String())
		}
	}

	if s.audit != nil {
		s.audit.Log(ctx, "admin", &adminID, adminEmail, "admin_user_force_deleted", "user", userID.String(), map[string]interface{}{
			"deleted_email":          preview.User.Email,
			"deleted_name":           preview.User.FullName,
			"registrations_deleted":  preview.User.RegistrationsCount,
			"paid_registrations":     preview.User.PaidRegistrationsCount,
			"total_paid_inr":         preview.User.TotalPaidINR,
			"submissions_deleted":    preview.User.SubmissionsCount,
		}, ip, ua)
	}

	return preview, nil
}

func (s *AdminService) ListAdmins(ctx context.Context, currentAdminID uuid.UUID) ([]AdminAccountSummary, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT
			a.id,
			a.email,
			a.full_name,
			a.role,
			a.is_active,
			a.mfa_enabled,
			a.last_login_at,
			a.created_at,
			(SELECT COUNT(*) FROM audit_logs al WHERE al.actor_type = 'admin' AND al.actor_id = a.id) AS audit_count,
			(SELECT COUNT(*) FROM submissions sub WHERE sub.reviewed_by = a.id) AS reviewed_count,
			(SELECT COUNT(*) FROM registration_reviews rr WHERE rr.payment_unlocked_by = a.id) AS unlocked_count,
			(SELECT COUNT(*) FROM admin_sessions s WHERE s.admin_user_id = a.id AND s.revoked_at IS NULL AND s.expires_at > NOW()) AS active_sessions
		FROM admin_users a
		ORDER BY
			CASE a.role
				WHEN 'super_admin' THEN 1
				WHEN 'event_manager' THEN 2
				WHEN 'finance_manager' THEN 3
				ELSE 4
			END,
			a.created_at ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	admins := []AdminAccountSummary{}
	for rows.Next() {
		var a AdminAccountSummary
		if err := rows.Scan(
			&a.ID,
			&a.Email,
			&a.FullName,
			&a.Role,
			&a.IsActive,
			&a.MFAEnabled,
			&a.LastLoginAt,
			&a.CreatedAt,
			&a.AuditLogsCount,
			&a.ReviewedSubCount,
			&a.UnlockedPayCount,
			&a.ActiveSessionsCount,
		); err != nil {
			return nil, err
		}
		a.IsCurrentAdmin = (a.ID == currentAdminID)
		admins = append(admins, a)
	}
	return admins, rows.Err()
}

func (s *AdminService) GetAdminDeletePreview(ctx context.Context, targetAdminID, actorAdminID uuid.UUID) (*AdminDeletePreview, error) {
	var a AdminAccountSummary
	err := s.pool.QueryRow(ctx, `
		SELECT
			a.id,
			a.email,
			a.full_name,
			a.role,
			a.is_active,
			a.mfa_enabled,
			a.last_login_at,
			a.created_at,
			(SELECT COUNT(*) FROM audit_logs al WHERE al.actor_type = 'admin' AND al.actor_id = a.id),
			(SELECT COUNT(*) FROM submissions sub WHERE sub.reviewed_by = a.id),
			(SELECT COUNT(*) FROM registration_reviews rr WHERE rr.payment_unlocked_by = a.id),
			(SELECT COUNT(*) FROM admin_sessions s WHERE s.admin_user_id = a.id AND s.revoked_at IS NULL AND s.expires_at > NOW())
		FROM admin_users a
		WHERE a.id = $1
	`, targetAdminID).Scan(
		&a.ID,
		&a.Email,
		&a.FullName,
		&a.Role,
		&a.IsActive,
		&a.MFAEnabled,
		&a.LastLoginAt,
		&a.CreatedAt,
		&a.AuditLogsCount,
		&a.ReviewedSubCount,
		&a.UnlockedPayCount,
		&a.ActiveSessionsCount,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrAdminNotFound
		}
		return nil, err
	}
	a.IsCurrentAdmin = (a.ID == actorAdminID)

	canDelete := true
	blockReason := ""
	warnings := []string{}

	if a.ID == actorAdminID {
		canDelete = false
		blockReason = ErrCannotDeleteSelf.Error()
	} else if a.Role == models.RoleSuperAdmin && a.IsActive {
		var activeSuperAdmins int
		_ = s.pool.QueryRow(ctx, `SELECT COUNT(*) FROM admin_users WHERE role = 'super_admin' AND is_active = TRUE`).Scan(&activeSuperAdmins)
		if activeSuperAdmins <= 1 {
			canDelete = false
			blockReason = ErrLastSuperAdmin.Error()
		}
	}

	warnings = append(warnings, fmt.Sprintf("Role: %s (Active: %v).", a.Role, a.IsActive))
	if a.AuditLogsCount > 0 {
		warnings = append(warnings, fmt.Sprintf("Has %d audit log entries (historical audit log rows will remain preserved).", a.AuditLogsCount))
	}
	if a.ReviewedSubCount > 0 {
		warnings = append(warnings, fmt.Sprintf("Reviewed %d submission(s) (reviewer reference will be cleared to NULL).", a.ReviewedSubCount))
	}
	if a.UnlockedPayCount > 0 {
		warnings = append(warnings, fmt.Sprintf("Unlocked payment for %d registration(s) (unlocker reference will be cleared to NULL).", a.UnlockedPayCount))
	}
	if a.ActiveSessionsCount > 0 {
		warnings = append(warnings, fmt.Sprintf("Has %d active admin session(s) that will be terminated immediately.", a.ActiveSessionsCount))
	}

	return &AdminDeletePreview{
		Admin:       a,
		CanDelete:   canDelete,
		BlockReason: blockReason,
		Warnings:    warnings,
	}, nil
}

func (s *AdminService) DeleteAdminForce(ctx context.Context, targetAdminID, actorAdminID uuid.UUID, actorEmail, ip, ua string) (*AdminDeletePreview, error) {
	preview, err := s.GetAdminDeletePreview(ctx, targetAdminID, actorAdminID)
	if err != nil {
		return nil, err
	}
	if !preview.CanDelete {
		if preview.Admin.ID == actorAdminID {
			return nil, ErrCannotDeleteSelf
		}
		return nil, ErrLastSuperAdmin
	}

	sessionIDs := []uuid.UUID{}
	if rows, err := s.pool.Query(ctx, `SELECT id FROM admin_sessions WHERE admin_user_id = $1`, targetAdminID); err == nil {
		for rows.Next() {
			var sid uuid.UUID
			if scanErr := rows.Scan(&sid); scanErr == nil {
				sessionIDs = append(sessionIDs, sid)
			}
		}
		rows.Close()
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)

	if _, err := tx.Exec(ctx, `DELETE FROM otp_verifications WHERE LOWER(email) = LOWER($1) AND purpose = 'admin_mfa'`, preview.Admin.Email); err != nil {
		return nil, err
	}
	tag, err := tx.Exec(ctx, `DELETE FROM admin_users WHERE id = $1`, targetAdminID)
	if err != nil {
		return nil, err
	}
	if tag.RowsAffected() == 0 {
		return nil, ErrAdminNotFound
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}

	if s.cache != nil {
		for _, sid := range sessionIDs {
			_ = s.cache.Delete(ctx, "sess:a:"+sid.String())
		}
	}

	if s.audit != nil {
		s.audit.Log(ctx, "admin", &actorAdminID, actorEmail, "admin_account_deleted", "admin_user", targetAdminID.String(), map[string]interface{}{
			"deleted_email": preview.Admin.Email,
			"deleted_name":  preview.Admin.FullName,
			"deleted_role":  preview.Admin.Role,
		}, ip, ua)
	}

	return preview, nil
}

type CreateAdminInput struct {
	Email    string `json:"email"`
	FullName string `json:"full_name"`
	Password string `json:"password"`
	Role     string `json:"role"`
}

type UpdateAdminInput struct {
	FullName *string `json:"full_name"`
	Role     *string `json:"role"`
	IsActive *bool   `json:"is_active"`
}

func isValidAdminRole(r string) (models.AdminRole, bool) {
	switch models.AdminRole(strings.TrimSpace(r)) {
	case models.RoleSuperAdmin, models.RoleEventManager, models.RoleFinanceManager, models.RoleReadOnlyAnalyst:
		return models.AdminRole(strings.TrimSpace(r)), true
	default:
		return "", false
	}
}

func (s *AdminService) CreateAdminAccount(ctx context.Context, in CreateAdminInput, actorID uuid.UUID, actorEmail, ip, ua string) (*AdminAccountSummary, error) {
	email, err := NormalizeEmail(in.Email)
	if err != nil {
		return nil, ErrInvalidEmail
	}
	name := strings.TrimSpace(in.FullName)
	if len(name) < 2 || len(name) > 150 {
		return nil, ErrInvalidFullName
	}
	role, ok := isValidAdminRole(in.Role)
	if !ok {
		return nil, ErrInvalidAdminRole
	}
	if len(in.Password) < 8 || len(in.Password) > 128 {
		return nil, ErrWeakPassword
	}
	hash, err := auth.HashPassword(in.Password)
	if err != nil {
		return nil, err
	}

	var exists bool
	if err := s.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM admin_users WHERE LOWER(email) = LOWER($1))`, email).Scan(&exists); err == nil && exists {
		return nil, ErrAdminEmailExists
	}

	var out AdminAccountSummary
	err = s.pool.QueryRow(ctx, `
		INSERT INTO admin_users (email, full_name, password_hash, role, is_active)
		VALUES ($1, $2, $3, $4, TRUE)
		RETURNING id, email, full_name, role, is_active, mfa_enabled, last_login_at, created_at
	`, email, name, hash, string(role)).Scan(
		&out.ID, &out.Email, &out.FullName, &out.Role, &out.IsActive, &out.MFAEnabled, &out.LastLoginAt, &out.CreatedAt,
	)
	if err != nil {
		return nil, err
	}

	if s.audit != nil {
		s.audit.Log(ctx, "admin", &actorID, actorEmail, "admin_account_created", "admin_user", out.ID.String(), map[string]interface{}{
			"email": out.Email,
			"name":  out.FullName,
			"role":  out.Role,
		}, ip, ua)
	}
	return &out, nil
}

func (s *AdminService) UpdateAdminAccount(ctx context.Context, targetID uuid.UUID, in UpdateAdminInput, actorID uuid.UUID, actorEmail, ip, ua string) (*AdminAccountSummary, error) {
	var cur AdminAccountSummary
	err := s.pool.QueryRow(ctx, `
		SELECT id, email, full_name, role, is_active, mfa_enabled, last_login_at, created_at
		FROM admin_users WHERE id = $1
	`, targetID).Scan(&cur.ID, &cur.Email, &cur.FullName, &cur.Role, &cur.IsActive, &cur.MFAEnabled, &cur.LastLoginAt, &cur.CreatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrAdminNotFound
		}
		return nil, err
	}

	nextName := cur.FullName
	if in.FullName != nil {
		trimmed := strings.TrimSpace(*in.FullName)
		if len(trimmed) < 2 || len(trimmed) > 150 {
			return nil, ErrInvalidFullName
		}
		nextName = trimmed
	}

	nextRole := cur.Role
	if in.Role != nil {
		r, ok := isValidAdminRole(*in.Role)
		if !ok {
			return nil, ErrInvalidAdminRole
		}
		nextRole = r
	}

	nextActive := cur.IsActive
	if in.IsActive != nil {
		nextActive = *in.IsActive
	}

	if targetID == actorID && (!nextActive || nextRole != cur.Role) {
		return nil, ErrCannotModifySelf
	}

	if cur.Role == models.RoleSuperAdmin && cur.IsActive && (nextRole != models.RoleSuperAdmin || !nextActive) {
		var activeSuperAdmins int
		_ = s.pool.QueryRow(ctx, `SELECT COUNT(*) FROM admin_users WHERE role = 'super_admin' AND is_active = TRUE`).Scan(&activeSuperAdmins)
		if activeSuperAdmins <= 1 {
			return nil, ErrLastSuperAdmin
		}
	}

	var updated AdminAccountSummary
	err = s.pool.QueryRow(ctx, `
		UPDATE admin_users SET full_name = $2, role = $3, is_active = $4, updated_at = NOW()
		WHERE id = $1
		RETURNING id, email, full_name, role, is_active, mfa_enabled, last_login_at, created_at
	`, targetID, nextName, string(nextRole), nextActive).Scan(
		&updated.ID, &updated.Email, &updated.FullName, &updated.Role, &updated.IsActive, &updated.MFAEnabled, &updated.LastLoginAt, &updated.CreatedAt,
	)
	if err != nil {
		return nil, err
	}
	updated.IsCurrentAdmin = (updated.ID == actorID)

	// Revoke all sessions immediately if deactivated or role changed
	if !nextActive || nextRole != cur.Role {
		if rows, qErr := s.pool.Query(ctx, `UPDATE admin_sessions SET revoked_at = NOW(), revoked_reason = 'admin_updated' WHERE admin_user_id = $1 AND revoked_at IS NULL RETURNING id`, targetID); qErr == nil {
			for rows.Next() {
				var sid uuid.UUID
				if rows.Scan(&sid) == nil && s.cache != nil {
					_ = s.cache.Delete(ctx, "sess:a:"+sid.String())
				}
			}
			rows.Close()
		}
	}

	if s.audit != nil {
		s.audit.Log(ctx, "admin", &actorID, actorEmail, "admin_account_updated", "admin_user", targetID.String(), map[string]interface{}{
			"email":     updated.Email,
			"role":      updated.Role,
			"is_active": updated.IsActive,
		}, ip, ua)
	}
	return &updated, nil
}

// GetUserFullDetail returns every non-secret detail about a participant user: account security state,
// led registrations, candidate profile records across all teams, payments, submissions, and device sessions.
func (s *AdminService) GetUserFullDetail(ctx context.Context, userID uuid.UUID) (*AdminUserFullDetail, error) {
	preview, err := s.GetUserDeletePreview(ctx, userID)
	if err != nil {
		return nil, err
	}

	var failedAttempts int
	var lockedUntil *time.Time
	var updatedAt time.Time
	if err := s.pool.QueryRow(ctx, `
		SELECT failed_login_attempts, locked_until, updated_at
		FROM users
		WHERE id = $1
	`, userID).Scan(&failedAttempts, &lockedUntil, &updatedAt); err != nil {
		return nil, err
	}

	detail := &AdminUserFullDetail{
		User:                preview.User,
		Email:               preview.User.Email,
		FullName:            preview.User.FullName,
		Phone:               preview.User.Phone,
		EmailVerified:       preview.User.EmailVerified,
		FailedLoginAttempts: failedAttempts,
		LockedUntil:         lockedUntil,
		UpdatedAt:           updatedAt,
		RegistrationsLed:    preview.Registrations,
		ParticipantProfiles: []UserParticipantRecord{},
		Payments:            []UserPaymentRecord{},
		Submissions:         []UserSubmissionRecord{},
		Sessions:            []UserSessionRecord{},
	}

	pRows, err := s.pool.Query(ctx, `
		SELECT
			p.id, p.registration_id, r.registration_code, r.registration_type,
			COALESCE(r.team_name, ''), r.registration_status, p.is_team_leader,
			p.full_name, p.email, p.phone, p.participant_category,
			COALESCE(pa.college_name, ''), COALESCE(pa.degree, ''), COALESCE(pa.branch, ''),
			COALESCE(pa.current_year_of_study, ''), pa.graduation_year,
			COALESCE(pa.college_city, ''), COALESCE(pa.college_state, ''),
			COALESCE(pp.organisation, ''), COALESCE(pp.designation, ''), pp.experience_years,
			COALESCE(pp.industry_domain, ''), COALESCE(pp.current_occupation, ''),
			COALESCE(p.primary_skills::text, '[]'), COALESCE(p.technical_background, ''),
			COALESCE(p.portfolio_url, ''), COALESCE(p.github_url, ''), COALESCE(p.linkedin_url, ''),
			p.city, p.state, p.country, p.created_at
		FROM participants p
		JOIN registrations r ON r.id = p.registration_id
		LEFT JOIN participant_academic_profiles pa ON pa.participant_id = p.id
		LEFT JOIN participant_professional_profiles pp ON pp.participant_id = p.id
		WHERE p.user_id = $1 OR LOWER(p.email) = LOWER($2)
		ORDER BY p.created_at DESC
	`, userID, detail.Email)
	if err == nil {
		for pRows.Next() {
			var rec UserParticipantRecord
			var skillsJSON string
			if scanErr := pRows.Scan(
				&rec.ID, &rec.RegistrationID, &rec.RegistrationCode, &rec.RegistrationType,
				&rec.TeamName, &rec.RegistrationStatus, &rec.IsTeamLeader,
				&rec.FullName, &rec.Email, &rec.Phone, &rec.ParticipantCategory,
				&rec.CollegeName, &rec.Degree, &rec.Branch,
				&rec.CurrentYearOfStudy, &rec.GraduationYear,
				&rec.CollegeCity, &rec.CollegeState,
				&rec.Organisation, &rec.Designation, &rec.ExperienceYears,
				&rec.IndustryDomain, &rec.CurrentOccupation,
				&skillsJSON, &rec.TechnicalBackground,
				&rec.PortfolioURL, &rec.GitHubURL, &rec.LinkedInURL,
				&rec.City, &rec.State, &rec.Country, &rec.CreatedAt,
			); scanErr == nil {
				rec.PrimarySkills = splitSkillJSON(skillsJSON)
				detail.ParticipantProfiles = append(detail.ParticipantProfiles, rec)
			}
		}
		pRows.Close()
	}

	payRows, err := s.pool.Query(ctx, `
		SELECT p.id, r.registration_code, p.order_id, COALESCE(p.transaction_id, ''),
		       p.amount, p.currency, p.provider, p.payment_stage, p.payment_status,
		       p.verified_at, p.created_at
		FROM payments p
		JOIN registrations r ON r.id = p.registration_id
		WHERE r.team_leader_user_id = $1
		ORDER BY p.created_at DESC
	`, userID)
	if err == nil {
		for payRows.Next() {
			var py UserPaymentRecord
			if scanErr := payRows.Scan(
				&py.ID, &py.RegistrationCode, &py.OrderID, &py.TransactionID,
				&py.Amount, &py.Currency, &py.Provider, &py.PaymentStage, &py.PaymentStatus,
				&py.VerifiedAt, &py.CreatedAt,
			); scanErr == nil {
				detail.Payments = append(detail.Payments, py)
			}
		}
		payRows.Close()
	}

	subRows, err := s.pool.Query(ctx, `
		SELECT s.id, r.registration_code, s.round_number, s.title, s.review_status, s.score, s.submitted_at
		FROM submissions s
		JOIN registrations r ON r.id = s.registration_id
		WHERE r.team_leader_user_id = $1
		ORDER BY s.submitted_at DESC
	`, userID)
	if err == nil {
		for subRows.Next() {
			var sb UserSubmissionRecord
			if scanErr := subRows.Scan(
				&sb.ID, &sb.RegistrationCode, &sb.RoundNumber, &sb.Title, &sb.ReviewStatus, &sb.Score, &sb.SubmittedAt,
			); scanErr == nil {
				detail.Submissions = append(detail.Submissions, sb)
			}
		}
		subRows.Close()
	}

	sessRows, err := s.pool.Query(ctx, `
		SELECT id, COALESCE(ip_address, ''), COALESCE(user_agent, ''),
		       created_at, last_activity, expires_at, revoked_at, COALESCE(revoked_reason, '')
		FROM user_sessions
		WHERE user_id = $1
		ORDER BY last_activity DESC
		LIMIT 20
	`, userID)
	if err == nil {
		for sessRows.Next() {
			var ss UserSessionRecord
			if scanErr := sessRows.Scan(
				&ss.ID, &ss.IPAddress, &ss.UserAgent,
				&ss.CreatedAt, &ss.LastActivity, &ss.ExpiresAt, &ss.RevokedAt, &ss.RevokedReason,
			); scanErr == nil {
				detail.Sessions = append(detail.Sessions, ss)
			}
		}
		sessRows.Close()
	}

	return detail, nil
}

func splitSkillJSON(raw string) []string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "[]" || trimmed == "null" {
		return nil
	}
	trimmed = strings.TrimPrefix(trimmed, "[")
	trimmed = strings.TrimSuffix(trimmed, "]")
	if strings.TrimSpace(trimmed) == "" {
		return nil
	}
	parts := strings.Split(trimmed, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		clean := strings.Trim(strings.TrimSpace(p), `"`)
		if clean != "" {
			out = append(out, clean)
		}
	}
	return out
}
