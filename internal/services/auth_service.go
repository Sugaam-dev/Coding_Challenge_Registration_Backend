package services

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/mail"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pmrg/code-for-society/backend/internal/auth"
	"github.com/pmrg/code-for-society/backend/internal/config"
	"github.com/pmrg/code-for-society/backend/internal/database"
	"github.com/pmrg/code-for-society/backend/internal/models"
	"github.com/pmrg/code-for-society/backend/internal/notifications"
)

var (
	ErrInvalidEmail       = errors.New("invalid email address")
	ErrOTPCooldown        = errors.New("please wait before requesting another verification code")
	ErrOTPInvalid         = errors.New("invalid or expired verification code")
	ErrOTPMaxAttempts     = errors.New("maximum verification attempts exceeded; please request a new code")
	ErrInvalidCredentials     = errors.New("invalid email or password")
	ErrWeakPassword           = errors.New("password must be between 8 and 128 characters")
	ErrInvalidPhone           = errors.New("mobile number is required and must contain 8 to 15 digits")
	ErrInvalidFullName        = errors.New("full name must be between 2 and 150 characters")
	ErrEmailAlreadyRegistered = errors.New("an account with this email already exists; please sign in")
	ErrRefreshReuse           = errors.New("refresh token reuse detected; session family revoked")
	ErrRefreshInvalid     = errors.New("invalid or expired refresh token")
	ErrSessionNotFound    = errors.New("session not found")
	ErrAdminDisabled      = errors.New("admin account is disabled")
	ErrAccountLocked      = errors.New("too many failed login attempts; account is temporarily locked for 15 minutes")
)

type AuthTokens struct {
	AccessToken  string
	RefreshToken string
	SessionID    uuid.UUID
}

type SendOTPResult struct {
	DeliveryStatus string `json:"delivery_status"`
	CooldownSecs   int    `json:"cooldown_seconds"`
	DevOTP         string `json:"dev_otp,omitempty"`
}

type AuthService struct {
	pool   *pgxpool.Pool
	cache  database.CacheStore
	cfg    *config.Config
	notif  *notifications.Service
	audit  *AuditService
	logger *slog.Logger
}

func NewAuthService(pool *pgxpool.Pool, cache database.CacheStore, cfg *config.Config, notif *notifications.Service, audit *AuditService, logger *slog.Logger) *AuthService {
	return &AuthService{
		pool:   pool,
		cache:  cache,
		cfg:    cfg,
		notif:  notif,
		audit:  audit,
		logger: logger,
	}
}

func NormalizeEmail(raw string) (string, error) {
	trimmed := strings.ToLower(strings.TrimSpace(raw))
	if trimmed == "" || len(trimmed) > 254 {
		return "", ErrInvalidEmail
	}
	parsed, err := mail.ParseAddress(trimmed)
	if err != nil || strings.ToLower(parsed.Address) != trimmed {
		return "", ErrInvalidEmail
	}
	return trimmed, nil
}

// BootstrapAdmin creates an initial super_admin if admin_users is empty and env vars are provided.
func (s *AuthService) BootstrapAdmin(ctx context.Context) error {
	entries := s.cfg.BootstrapAdmins
	if len(entries) == 0 && s.cfg.BootstrapAdminEmail != "" && s.cfg.BootstrapAdminPassword != "" {
		entries = []config.BootstrapAdminEntry{{
			Email:    s.cfg.BootstrapAdminEmail,
			Password: s.cfg.BootstrapAdminPassword,
			Name:     s.cfg.BootstrapAdminName,
			Role:     string(models.RoleSuperAdmin),
		}}
	}
	if len(entries) == 0 {
		return nil
	}

	for _, entry := range entries {
		email, err := NormalizeEmail(entry.Email)
		if err != nil {
			s.logger.Warn("skipping invalid bootstrap admin email", "email", entry.Email, "error", err)
			continue
		}

		var exists bool
		if err := s.pool.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM admin_users WHERE LOWER(email) = LOWER($1))", email).Scan(&exists); err != nil {
			return err
		}
		if exists {
			continue
		}

		hash, err := auth.HashPassword(entry.Password)
		if err != nil {
			return err
		}
		name := strings.TrimSpace(entry.Name)
		if name == "" {
			name = "Super Admin"
		}
		role := strings.ToLower(strings.TrimSpace(entry.Role))
		switch models.AdminRole(role) {
		case models.RoleSuperAdmin, models.RoleEventManager, models.RoleFinanceManager, models.RoleReadOnlyAnalyst:
		default:
			role = string(models.RoleSuperAdmin)
		}

		_, err = s.pool.Exec(ctx, `
			INSERT INTO admin_users (email, full_name, password_hash, role, is_active)
			VALUES ($1, $2, $3, $4, TRUE)
			ON CONFLICT (email) DO NOTHING
		`, email, name, hash, role)
		if err != nil {
			return err
		}
		s.logger.Info("bootstrapped admin account from env", "email", email, "role", role)
	}
	return nil
}

func (s *AuthService) SendParticipantOTP(ctx context.Context, rawEmail, fullName, ip string) (*SendOTPResult, error) {
	return s.sendParticipantOTPInternal(ctx, rawEmail, fullName, ip, nil)
}

func (s *AuthService) sendParticipantOTPInternal(ctx context.Context, rawEmail, fullName, ip string, pending *pendingRegistration) (*SendOTPResult, error) {
	email, err := NormalizeEmail(rawEmail)
	if err != nil {
		return nil, err
	}

	// Enforce per-email resend cooldown using Redis/memory store.
	cooldownKey := "otp:cooldown:" + email
	if _, exists, _ := s.cache.Get(ctx, cooldownKey); exists {
		return nil, ErrOTPCooldown
	}

	otp, err := auth.GenerateOTP()
	if err != nil {
		return nil, fmt.Errorf("generate otp: %w", err)
	}
	otpHash := auth.HashToken(email + ":" + otp)
	expiresAt := time.Now().UTC().Add(time.Duration(s.cfg.OTPTTLMinutes) * time.Minute)

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Persist pending pre-verification signup details in normalized pending_signups table.
	if pending != nil && pending.PasswordHash != "" {
		if _, err := tx.Exec(ctx, `
			INSERT INTO pending_signups (email, full_name, phone, password_hash, expires_at)
			VALUES ($1, $2, $3, $4, $5)
			ON CONFLICT (email) DO UPDATE SET
				full_name = EXCLUDED.full_name,
				phone = EXCLUDED.phone,
				password_hash = EXCLUDED.password_hash,
				expires_at = EXCLUDED.expires_at,
				updated_at = NOW()
		`, email, pending.FullName, pending.Phone, pending.PasswordHash, expiresAt); err != nil {
			return nil, err
		}
	}

	// Invalidate previous unconsumed OTPs for this email & purpose so only latest is active.
	_, err = tx.Exec(ctx, `
		UPDATE otp_verifications
		SET consumed_at = NOW()
		WHERE LOWER(email) = $1 AND purpose = 'participant_login' AND consumed_at IS NULL
	`, email)
	if err != nil {
		return nil, err
	}

	_, err = tx.Exec(ctx, `
		INSERT INTO otp_verifications (email, purpose, otp_hash, max_attempts, expires_at, ip_address)
		VALUES ($1, 'participant_login', $2, $3, $4, $5)
	`, email, otpHash, s.cfg.OTPMaxAttempts, expiresAt, ip)
	if err != nil {
		return nil, err
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}

	_ = s.cache.Set(ctx, cooldownKey, "1", time.Duration(s.cfg.OTPResendCooldownSecs)*time.Second)

	sendRes := s.notif.SendTemplate(ctx, email, fullName, notifications.TplOTPVerification, map[string]string{
		"otp":         otp,
		"ttl_minutes": fmt.Sprintf("%d", s.cfg.OTPTTLMinutes),
	})

	res := &SendOTPResult{
		DeliveryStatus: sendRes.DeliveryStatus,
		CooldownSecs:   s.cfg.OTPResendCooldownSecs,
	}
	if s.cfg.EmailProvider == "console" {
		s.logger.Info("console_otp_generated", "email", email, "otp", otp)
		if s.cfg.AppEnv == "development" {
			res.DevOTP = otp
		}
	}
	return res, nil
}

func (s *AuthService) VerifyParticipantOTP(ctx context.Context, rawEmail, otpCode, fullName, phone, ip, ua string) (*models.User, *AuthTokens, error) {
	email, err := NormalizeEmail(rawEmail)
	if err != nil {
		return nil, nil, err
	}
	otpCode = strings.TrimSpace(otpCode)
	if len(otpCode) != 6 {
		return nil, nil, ErrOTPInvalid
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var otpID uuid.UUID
	var expectedHash string
	var attempts, maxAttempts int
	var expiresAt time.Time
	err = tx.QueryRow(ctx, `
		SELECT id, otp_hash, attempts, max_attempts, expires_at
		FROM otp_verifications
		WHERE LOWER(email) = $1 AND purpose = 'participant_login' AND consumed_at IS NULL
		ORDER BY created_at DESC
		LIMIT 1
		FOR UPDATE
	`, email).Scan(&otpID, &expectedHash, &attempts, &maxAttempts, &expiresAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil, ErrOTPInvalid
		}
		return nil, nil, err
	}

	if time.Now().UTC().After(expiresAt) {
		_, _ = tx.Exec(ctx, "UPDATE otp_verifications SET consumed_at = NOW() WHERE id = $1", otpID)
		_ = tx.Commit(ctx)
		return nil, nil, ErrOTPInvalid
	}
	if attempts >= maxAttempts {
		return nil, nil, ErrOTPMaxAttempts
	}

	providedHash := auth.HashToken(email + ":" + otpCode)
	if providedHash != expectedHash {
		_, err = tx.Exec(ctx, "UPDATE otp_verifications SET attempts = attempts + 1 WHERE id = $1", otpID)
		if err != nil {
			return nil, nil, err
		}
		if err := tx.Commit(ctx); err != nil {
			return nil, nil, err
		}
		if attempts+1 >= maxAttempts {
			return nil, nil, ErrOTPMaxAttempts
		}
		return nil, nil, ErrOTPInvalid
	}

	// Consume OTP atomically (single-use).
	_, err = tx.Exec(ctx, "UPDATE otp_verifications SET consumed_at = NOW() WHERE id = $1", otpID)
	if err != nil {
		return nil, nil, err
	}

	var pendingPasswordHash, dbPendName, dbPendPhone string
	if pErr := tx.QueryRow(ctx, `
		DELETE FROM pending_signups
		WHERE email = $1 AND expires_at > NOW()
		RETURNING password_hash, full_name, phone
	`, email).Scan(&pendingPasswordHash, &dbPendName, &dbPendPhone); pErr != nil && !errors.Is(pErr, pgx.ErrNoRows) {
		return nil, nil, pErr
	}
	effName := strings.TrimSpace(fullName)
	effPhone := strings.TrimSpace(phone)
	if effName == "" && dbPendName != "" {
		effName = dbPendName
	}
	if effPhone == "" && dbPendPhone != "" {
		effPhone = dbPendPhone
	}
	if pendingPasswordHash == "" {
		if rawPending, ok, cacheErr := s.cache.Get(ctx, "pending_reg:"+email); cacheErr == nil && ok && rawPending != "" {
			var pending pendingRegistration
			if jsonErr := json.Unmarshal([]byte(rawPending), &pending); jsonErr == nil {
				pendingPasswordHash = pending.PasswordHash
				if effName == "" {
					effName = pending.FullName
				}
				if effPhone == "" {
					effPhone = pending.Phone
				}
			}
		}
	}

	// If a team member was pre-added by a Team Leader in participants, carry over their name & phone automatically.
	if effName == "" || effPhone == "" {
		var pName, pPhone string
		if pErr := tx.QueryRow(ctx, `
			SELECT COALESCE(full_name, ''), COALESCE(phone, '')
			FROM participants
			WHERE LOWER(email) = $1
			ORDER BY created_at DESC
			LIMIT 1
		`, email).Scan(&pName, &pPhone); pErr == nil {
			if effName == "" && strings.TrimSpace(pName) != "" {
				effName = strings.TrimSpace(pName)
			}
			if effPhone == "" && strings.TrimSpace(pPhone) != "" {
				effPhone = strings.TrimSpace(pPhone)
			}
		}
	}

	var user models.User
	var dbName, dbPhone *string
	err = tx.QueryRow(ctx, `
		INSERT INTO users (email, full_name, phone, password_hash, email_verified)
		VALUES ($1, NULLIF($2, ''), NULLIF($3, ''), NULLIF($4, ''), TRUE)
		ON CONFLICT (email) DO UPDATE SET
			email_verified = TRUE,
			password_hash = COALESCE(NULLIF(EXCLUDED.password_hash, ''), users.password_hash),
			full_name = COALESCE(NULLIF(EXCLUDED.full_name, ''), users.full_name),
			phone = COALESCE(NULLIF(EXCLUDED.phone, ''), users.phone),
			updated_at = NOW()
		RETURNING id, email, full_name, phone, email_verified, created_at, updated_at
	`, email, effName, effPhone, pendingPasswordHash).Scan(
		&user.ID, &user.Email, &dbName, &dbPhone, &user.EmailVerified, &user.CreatedAt, &user.UpdatedAt,
	)
	if err != nil {
		return nil, nil, err
	}
	if dbName != nil {
		user.FullName = *dbName
	}
	if dbPhone != nil {
		user.Phone = *dbPhone
	}

	tokens, err := s.createParticipantSessionTx(ctx, tx, user.ID, user.Email, uuid.New(), ip, ua)
	if err != nil {
		return nil, nil, err
	}

	// Link any team participant records with this verified email to the user account FK.
	_, _ = tx.Exec(ctx, `
		UPDATE participants SET user_id = $1, updated_at = NOW()
		WHERE user_id IS NULL AND LOWER(email) = LOWER($2)
	`, user.ID, email)

	if err := tx.Commit(ctx); err != nil {
		return nil, nil, err
	}
	if pendingPasswordHash != "" {
		_ = s.cache.Delete(ctx, "pending_reg:"+email)
	}

	s.audit.Log(ctx, "user", &user.ID, user.Email, "participant_otp_login", "user_session", tokens.SessionID.String(), map[string]string{"method": "email_otp"}, ip, ua)
	return &user, tokens, nil
}

type pendingRegistration struct {
	PasswordHash string `json:"password_hash"`
	FullName     string `json:"full_name"`
	Phone        string `json:"phone"`
}

// RegisterParticipantWithPassword validates the signup payload, caches the pending Argon2id hash, and sends a verification OTP.
// The account is only finalized and logged in once VerifyParticipantOTP succeeds.
func (s *AuthService) RegisterParticipantWithPassword(ctx context.Context, rawEmail, password, fullName, phone, ip string) (*SendOTPResult, error) {
	email, err := NormalizeEmail(rawEmail)
	if err != nil {
		return nil, ErrInvalidEmail
	}
	trimmedName := strings.TrimSpace(fullName)
	if len(trimmedName) < 2 || len(trimmedName) > 150 {
		return nil, ErrInvalidFullName
	}
	trimmedPhone := strings.TrimSpace(phone)
	if trimmedPhone == "" || !isValidPhone(trimmedPhone) {
		return nil, ErrInvalidPhone
	}
	if len(password) < 8 || len(password) > 128 {
		return nil, ErrWeakPassword
	}

	var existingHash *string
	err = s.pool.QueryRow(ctx, "SELECT password_hash FROM users WHERE LOWER(email) = $1", email).Scan(&existingHash)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	if err == nil && existingHash != nil && *existingHash != "" {
		return nil, ErrEmailAlreadyRegistered
	}

	pwHash, err := auth.HashPassword(password)
	if err != nil {
		return nil, err
	}
	pendingObj := pendingRegistration{
		PasswordHash: pwHash,
		FullName:     trimmedName,
		Phone:        trimmedPhone,
	}
	if pendingBytes, mErr := json.Marshal(pendingObj); mErr == nil {
		ttl := time.Duration(s.cfg.OTPTTLMinutes) * time.Minute
		if ttl <= 0 {
			ttl = 10 * time.Minute
		}
		_ = s.cache.Set(ctx, "pending_reg:"+email, string(pendingBytes), ttl)
	}

	return s.sendParticipantOTPInternal(ctx, email, trimmedName, ip, &pendingObj)
}

// RequestPasswordReset sends a 6-digit OTP to an existing participant's email for password reset.
// Does not create a new user account if the email is not registered.
func (s *AuthService) RequestPasswordReset(ctx context.Context, rawEmail, ip string) (*SendOTPResult, bool, error) {
	email, err := NormalizeEmail(rawEmail)
	if err != nil {
		return nil, false, ErrInvalidEmail
	}
	var existingID uuid.UUID
	var dbName *string
	err = s.pool.QueryRow(ctx, "SELECT id, full_name FROM users WHERE LOWER(email) = $1", email).Scan(&existingID, &dbName)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return &SendOTPResult{DeliveryStatus: "QUEUED", CooldownSecs: s.cfg.OTPResendCooldownSecs}, false, nil
		}
		return nil, false, err
	}
	name := ""
	if dbName != nil {
		name = *dbName
	}
	res, err := s.sendParticipantOTPInternal(ctx, email, name, ip, nil)
	if err != nil {
		return nil, true, err
	}
	return res, true, nil
}

// ResetParticipantPassword verifies the OTP, sets a new Argon2id password hash, revokes older sessions,
// and signs the participant in with a fresh session.
func (s *AuthService) ResetParticipantPassword(ctx context.Context, rawEmail, otpCode, newPassword, ip, ua string) (*models.User, *AuthTokens, error) {
	email, err := NormalizeEmail(rawEmail)
	if err != nil {
		return nil, nil, ErrInvalidEmail
	}
	if len(newPassword) < 8 || len(newPassword) > 128 {
		return nil, nil, ErrWeakPassword
	}
	otpCode = strings.TrimSpace(otpCode)
	if len(otpCode) != 6 {
		return nil, nil, ErrOTPInvalid
	}

	pwHash, err := auth.HashPassword(newPassword)
	if err != nil {
		return nil, nil, err
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var otpID uuid.UUID
	var expectedHash string
	var attempts, maxAttempts int
	var expiresAt time.Time
	err = tx.QueryRow(ctx, `
		SELECT id, otp_hash, attempts, max_attempts, expires_at
		FROM otp_verifications
		WHERE LOWER(email) = $1 AND purpose = 'participant_login' AND consumed_at IS NULL
		ORDER BY created_at DESC
		LIMIT 1
		FOR UPDATE
	`, email).Scan(&otpID, &expectedHash, &attempts, &maxAttempts, &expiresAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil, ErrOTPInvalid
		}
		return nil, nil, err
	}
	if time.Now().UTC().After(expiresAt) {
		_, _ = tx.Exec(ctx, "UPDATE otp_verifications SET consumed_at = NOW() WHERE id = $1", otpID)
		_ = tx.Commit(ctx)
		return nil, nil, ErrOTPInvalid
	}
	if attempts >= maxAttempts {
		return nil, nil, ErrOTPMaxAttempts
	}

	providedHash := auth.HashToken(email + ":" + otpCode)
	if providedHash != expectedHash {
		_, _ = tx.Exec(ctx, "UPDATE otp_verifications SET attempts = attempts + 1 WHERE id = $1", otpID)
		_ = tx.Commit(ctx)
		if attempts+1 >= maxAttempts {
			return nil, nil, ErrOTPMaxAttempts
		}
		return nil, nil, ErrOTPInvalid
	}

	_, err = tx.Exec(ctx, "UPDATE otp_verifications SET consumed_at = NOW() WHERE id = $1", otpID)
	if err != nil {
		return nil, nil, err
	}

	var user models.User
	var dbName, dbPhone *string
	err = tx.QueryRow(ctx, `
		UPDATE users
		SET password_hash = $2,
			email_verified = TRUE,
			updated_at = NOW()
		WHERE LOWER(email) = $1
		RETURNING id, email, full_name, phone, email_verified, created_at, updated_at
	`, email, pwHash).Scan(
		&user.ID, &user.Email, &dbName, &dbPhone, &user.EmailVerified, &user.CreatedAt, &user.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil, ErrInvalidCredentials
		}
		return nil, nil, err
	}
	if dbName != nil {
		user.FullName = *dbName
	}
	if dbPhone != nil {
		user.Phone = *dbPhone
	}

	// Revoke old sessions on password reset before issuing fresh session.
	_, _ = tx.Exec(ctx, "UPDATE user_sessions SET revoked_at = NOW() WHERE user_id = $1 AND revoked_at IS NULL", user.ID)

	tokens, err := s.createParticipantSessionTx(ctx, tx, user.ID, user.Email, uuid.New(), ip, ua)
	if err != nil {
		return nil, nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, nil, err
	}

	s.audit.Log(ctx, "user", &user.ID, user.Email, "participant_password_reset", "user", user.ID.String(), map[string]string{"method": "email_otp"}, ip, ua)
	if s.notif != nil {
		_ = s.notif.SendTemplate(ctx, user.Email, user.FullName, notifications.TplPasswordChanged, nil)
	}
	return &user, tokens, nil
}

// LoginParticipantWithPassword authenticates a participant using email and password.
func (s *AuthService) LoginParticipantWithPassword(ctx context.Context, rawEmail, password, ip, ua string) (*models.User, *AuthTokens, error) {
	email, err := NormalizeEmail(rawEmail)
	if err != nil || password == "" {
		return nil, nil, ErrInvalidCredentials
	}

	var user models.User
	var dbName, dbPhone, pwHash *string
	var failedAttempts int
	var lockedUntil *time.Time
	err = s.pool.QueryRow(ctx, `
		SELECT id, email, full_name, phone, email_verified, password_hash, failed_login_attempts, locked_until, created_at, updated_at
		FROM users
		WHERE LOWER(email) = $1
	`, email).Scan(
		&user.ID, &user.Email, &dbName, &dbPhone, &user.EmailVerified, &pwHash, &failedAttempts, &lockedUntil, &user.CreatedAt, &user.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil, ErrInvalidCredentials
		}
		return nil, nil, err
	}
	if lockedUntil != nil && time.Now().UTC().Before(*lockedUntil) {
		return nil, nil, ErrAccountLocked
	}
	if pwHash == nil || *pwHash == "" {
		return nil, nil, ErrInvalidCredentials
	}
	ok, err := auth.VerifyPassword(password, *pwHash)
	if err != nil || !ok {
		_, _ = s.pool.Exec(ctx, `
			UPDATE users
			SET failed_login_attempts = CASE WHEN locked_until IS NOT NULL AND locked_until < NOW() THEN 1 ELSE failed_login_attempts + 1 END,
			    locked_until = CASE WHEN (CASE WHEN locked_until IS NOT NULL AND locked_until < NOW() THEN 1 ELSE failed_login_attempts + 1 END) >= 5 THEN NOW() + INTERVAL '15 minutes' ELSE NULL END,
			    updated_at = NOW()
			WHERE id = $1
		`, user.ID)
		s.audit.Log(ctx, "user", &user.ID, user.Email, "participant_login_failed", "user", user.ID.String(), map[string]string{"reason": "bad_password"}, ip, ua)
		if failedAttempts+1 >= 5 {
			return nil, nil, ErrAccountLocked
		}
		return nil, nil, ErrInvalidCredentials
	}
	if failedAttempts > 0 || lockedUntil != nil {
		_, _ = s.pool.Exec(ctx, `UPDATE users SET failed_login_attempts = 0, locked_until = NULL, updated_at = NOW() WHERE id = $1`, user.ID)
	}
	if dbName != nil {
		user.FullName = *dbName
	}
	if dbPhone != nil {
		user.Phone = *dbPhone
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	tokens, err := s.createParticipantSessionTx(ctx, tx, user.ID, user.Email, uuid.New(), ip, ua)
	if err != nil {
		return nil, nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, nil, err
	}

	s.audit.Log(ctx, "user", &user.ID, user.Email, "participant_password_login", "user_session", tokens.SessionID.String(), map[string]string{"method": "email_password"}, ip, ua)
	return &user, tokens, nil
}

func (s *AuthService) createParticipantSessionTx(ctx context.Context, tx pgx.Tx, userID uuid.UUID, email string, familyID uuid.UUID, ip, ua string) (*AuthTokens, error) {
	refreshRaw, err := auth.GenerateSecureToken(32)
	if err != nil {
		return nil, err
	}
	refreshHash := auth.HashToken(refreshRaw)
	sessionID := uuid.New()
	expiresAt := time.Now().UTC().Add(s.cfg.RefreshTokenTTL)

	_, err = tx.Exec(ctx, `
		INSERT INTO user_sessions (id, user_id, refresh_token_hash, session_family_id, user_agent, ip_address, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
	`, sessionID, userID, refreshHash, familyID, ua, ip, expiresAt)
	if err != nil {
		return nil, err
	}

	accessToken, err := auth.IssueAccessToken(s.cfg.JWTAccessSecret, s.cfg.JWTAccessTTL, userID, email, auth.ActorParticipant, "participant", sessionID)
	if err != nil {
		return nil, err
	}

	return &AuthTokens{
		AccessToken:  accessToken,
		RefreshToken: refreshRaw,
		SessionID:    sessionID,
	}, nil
}

// RefreshParticipantSession rotates the refresh token atomically and detects token reuse.
func (s *AuthService) RefreshParticipantSession(ctx context.Context, refreshRaw, ip, ua string) (*models.User, *AuthTokens, error) {
	if refreshRaw == "" {
		return nil, nil, ErrRefreshInvalid
	}
	tokenHash := auth.HashToken(refreshRaw)

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var sessID, userID, familyID uuid.UUID
	var expiresAt time.Time
	var revokedAt *time.Time
	var email string
	var fullName, phone *string
	var emailVerified bool
	var createdAt, updatedAt time.Time

	err = tx.QueryRow(ctx, `
		SELECT s.id, s.user_id, s.session_family_id, s.expires_at, s.revoked_at,
		       u.email, u.full_name, u.phone, u.email_verified, u.created_at, u.updated_at
		FROM user_sessions s
		JOIN users u ON u.id = s.user_id
		WHERE s.refresh_token_hash = $1
		FOR UPDATE OF s
	`, tokenHash).Scan(&sessID, &userID, &familyID, &expiresAt, &revokedAt,
		&email, &fullName, &phone, &emailVerified, &createdAt, &updatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil, ErrRefreshInvalid
		}
		return nil, nil, err
	}

	// Token Reuse Detection: if a revoked token is presented again, revoke the whole family!
	if revokedAt != nil {
		_, _ = tx.Exec(ctx, `
			UPDATE user_sessions
			SET revoked_at = COALESCE(revoked_at, NOW()),
			    revoked_reason = COALESCE(revoked_reason, 'refresh_token_reuse_detected')
			WHERE session_family_id = $1
		`, familyID)
		_ = tx.Commit(ctx)
		s.audit.Log(ctx, "user", &userID, email, "refresh_token_reuse_detected", "session_family", familyID.String(), map[string]string{"session_id": sessID.String()}, ip, ua)
		return nil, nil, ErrRefreshReuse
	}

	if time.Now().UTC().After(expiresAt) {
		_, _ = tx.Exec(ctx, `UPDATE user_sessions SET revoked_at = NOW(), revoked_reason = 'expired' WHERE id = $1`, sessID)
		_ = tx.Commit(ctx)
		return nil, nil, ErrRefreshInvalid
	}

	// Revoke current token and issue rotated replacement in the same family.
	_, err = tx.Exec(ctx, `
		UPDATE user_sessions
		SET revoked_at = NOW(), revoked_reason = 'rotated', last_activity = NOW()
		WHERE id = $1
	`, sessID)
	if err != nil {
		return nil, nil, err
	}

	tokens, err := s.createParticipantSessionTx(ctx, tx, userID, email, familyID, ip, ua)
	if err != nil {
		return nil, nil, err
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, nil, err
	}

	user := &models.User{
		ID:            userID,
		Email:         email,
		EmailVerified: emailVerified,
		CreatedAt:     createdAt,
		UpdatedAt:     updatedAt,
	}
	if fullName != nil {
		user.FullName = *fullName
	}
	if phone != nil {
		user.Phone = *phone
	}
	return user, tokens, nil
}

func (s *AuthService) IsParticipantSessionActive(ctx context.Context, sessionID uuid.UUID) (bool, error) {
	cacheKey := "sess:p:" + sessionID.String()
	if val, hit, err := s.cache.Get(ctx, cacheKey); err == nil && hit {
		return val == "1", nil
	}

	var active bool
	err := s.pool.QueryRow(ctx, `
		SELECT EXISTS(
			SELECT 1 FROM user_sessions
			WHERE id = $1 AND revoked_at IS NULL AND expires_at > NOW()
		)
	`, sessionID).Scan(&active)
	if err == nil && active {
		_ = s.cache.Set(ctx, cacheKey, "1", 30*time.Second)
	}
	return active, err
}

func (s *AuthService) GetParticipantByID(ctx context.Context, userID uuid.UUID) (*models.User, error) {
	var u models.User
	var fn, ph *string
	err := s.pool.QueryRow(ctx, `
		SELECT id, email, full_name, phone, email_verified, created_at, updated_at
		FROM users WHERE id = $1
	`, userID).Scan(&u.ID, &u.Email, &fn, &ph, &u.EmailVerified, &u.CreatedAt, &u.UpdatedAt)
	if err != nil {
		return nil, err
	}
	if fn != nil {
		u.FullName = *fn
	}
	if ph != nil {
		u.Phone = *ph
	}
	return &u, nil
}

func (s *AuthService) UpdateParticipantProfile(ctx context.Context, userID uuid.UUID, fullName, phone string) (*models.User, error) {
	name := strings.TrimSpace(fullName)
	if len(name) < 2 || len(name) > 150 {
		return nil, ErrInvalidFullName
	}
	ph := strings.TrimSpace(phone)
	if ph == "" || !isValidPhone(ph) {
		return nil, ErrInvalidPhone
	}
	var u models.User
	var fnOut, phOut *string
	err := s.pool.QueryRow(ctx, `
		UPDATE users SET full_name = $2, phone = $3, updated_at = NOW()
		WHERE id = $1
		RETURNING id, email, full_name, phone, email_verified, created_at, updated_at
	`, userID, name, ph).Scan(&u.ID, &u.Email, &fnOut, &phOut, &u.EmailVerified, &u.CreatedAt, &u.UpdatedAt)
	if err != nil {
		return nil, err
	}
	if fnOut != nil {
		u.FullName = *fnOut
	}
	if phOut != nil {
		u.Phone = *phOut
	}
	return &u, nil
}

func (s *AuthService) ListParticipantSessions(ctx context.Context, userID uuid.UUID, currentSessionID uuid.UUID) ([]models.SessionInfo, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, COALESCE(user_agent, ''), COALESCE(ip_address, ''), created_at, last_activity, expires_at, revoked_at
		FROM user_sessions
		WHERE user_id = $1 AND revoked_at IS NULL AND expires_at > NOW()
		ORDER BY last_activity DESC
	`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var sessions []models.SessionInfo
	for rows.Next() {
		var si models.SessionInfo
		if err := rows.Scan(&si.ID, &si.UserAgent, &si.IPAddress, &si.CreatedAt, &si.LastActivity, &si.ExpiresAt, &si.RevokedAt); err != nil {
			return nil, err
		}
		si.IsCurrent = si.ID == currentSessionID
		sessions = append(sessions, si)
	}
	return sessions, nil
}

func (s *AuthService) RevokeParticipantSession(ctx context.Context, userID, sessionID uuid.UUID) error {
	tag, err := s.pool.Exec(ctx, `
		UPDATE user_sessions
		SET revoked_at = NOW(), revoked_reason = 'user_logout'
		WHERE id = $1 AND user_id = $2 AND revoked_at IS NULL
	`, sessionID, userID)
	if err != nil {
		return err
	}
	_ = s.cache.Delete(ctx, "sess:p:"+sessionID.String())
	if tag.RowsAffected() == 0 {
		return ErrSessionNotFound
	}
	return nil
}

func (s *AuthService) RevokeAllParticipantSessions(ctx context.Context, userID uuid.UUID) error {
	rows, err := s.pool.Query(ctx, `
		UPDATE user_sessions
		SET revoked_at = NOW(), revoked_reason = 'user_logout_all'
		WHERE user_id = $1 AND revoked_at IS NULL
		RETURNING id
	`, userID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var sid uuid.UUID
		if rows.Scan(&sid) == nil {
			_ = s.cache.Delete(ctx, "sess:p:"+sid.String())
		}
	}
	return rows.Err()
}

// --- Admin Authentication (Separate from Participant Login) ---

func (s *AuthService) AdminLogin(ctx context.Context, rawEmail, password, ip, ua string) (*models.AdminUser, *AuthTokens, error) {
	email, err := NormalizeEmail(rawEmail)
	if err != nil {
		return nil, nil, ErrInvalidCredentials
	}

	var admin models.AdminUser
	var failedAttempts int
	var lockedUntil *time.Time
	err = s.pool.QueryRow(ctx, `
		SELECT id, email, full_name, password_hash, role, is_active, mfa_enabled, failed_login_attempts, locked_until, last_login_at, created_at, updated_at
		FROM admin_users
		WHERE LOWER(email) = $1
	`, email).Scan(
		&admin.ID, &admin.Email, &admin.FullName, &admin.PasswordHash,
		&admin.Role, &admin.IsActive, &admin.MFAEnabled, &failedAttempts, &lockedUntil, &admin.LastLoginAt, &admin.CreatedAt, &admin.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil, ErrInvalidCredentials
		}
		return nil, nil, err
	}
	if !admin.IsActive {
		return nil, nil, ErrAdminDisabled
	}
	if lockedUntil != nil && time.Now().UTC().Before(*lockedUntil) {
		return nil, nil, ErrAccountLocked
	}

	ok, err := auth.VerifyPassword(password, admin.PasswordHash)
	if err != nil || !ok {
		_, _ = s.pool.Exec(ctx, `
			UPDATE admin_users
			SET failed_login_attempts = CASE WHEN locked_until IS NOT NULL AND locked_until < NOW() THEN 1 ELSE failed_login_attempts + 1 END,
			    locked_until = CASE WHEN (CASE WHEN locked_until IS NOT NULL AND locked_until < NOW() THEN 1 ELSE failed_login_attempts + 1 END) >= 5 THEN NOW() + INTERVAL '15 minutes' ELSE NULL END,
			    updated_at = NOW()
			WHERE id = $1
		`, admin.ID)
		s.audit.Log(ctx, "admin", &admin.ID, admin.Email, "admin_login_failed", "admin_user", admin.ID.String(), map[string]string{"reason": "bad_password"}, ip, ua)
		if failedAttempts+1 >= 5 {
			return nil, nil, ErrAccountLocked
		}
		return nil, nil, ErrInvalidCredentials
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	_, err = tx.Exec(ctx, "UPDATE admin_users SET failed_login_attempts = 0, locked_until = NULL, last_login_at = NOW(), updated_at = NOW() WHERE id = $1", admin.ID)
	if err != nil {
		return nil, nil, err
	}

	tokens, err := s.createAdminSessionTx(ctx, tx, admin.ID, admin.Email, string(admin.Role), uuid.New(), ip, ua)
	if err != nil {
		return nil, nil, err
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, nil, err
	}

	s.audit.Log(ctx, "admin", &admin.ID, admin.Email, "admin_login_success", "admin_session", tokens.SessionID.String(), map[string]string{"role": string(admin.Role)}, ip, ua)
	return &admin, tokens, nil
}

func (s *AuthService) createAdminSessionTx(ctx context.Context, tx pgx.Tx, adminID uuid.UUID, email, role string, familyID uuid.UUID, ip, ua string) (*AuthTokens, error) {
	refreshRaw, err := auth.GenerateSecureToken(32)
	if err != nil {
		return nil, err
	}
	refreshHash := auth.HashToken(refreshRaw)
	sessionID := uuid.New()
	expiresAt := time.Now().UTC().Add(s.cfg.RefreshTokenTTL)

	_, err = tx.Exec(ctx, `
		INSERT INTO admin_sessions (id, admin_user_id, refresh_token_hash, session_family_id, user_agent, ip_address, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
	`, sessionID, adminID, refreshHash, familyID, ua, ip, expiresAt)
	if err != nil {
		return nil, err
	}

	accessToken, err := auth.IssueAccessToken(s.cfg.JWTAccessSecret, s.cfg.JWTAccessTTL, adminID, email, auth.ActorAdmin, role, sessionID)
	if err != nil {
		return nil, err
	}

	return &AuthTokens{
		AccessToken:  accessToken,
		RefreshToken: refreshRaw,
		SessionID:    sessionID,
	}, nil
}

func (s *AuthService) RefreshAdminSession(ctx context.Context, refreshRaw, ip, ua string) (*models.AdminUser, *AuthTokens, error) {
	if refreshRaw == "" {
		return nil, nil, ErrRefreshInvalid
	}
	tokenHash := auth.HashToken(refreshRaw)

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var sessID, familyID uuid.UUID
	var expiresAt time.Time
	var revokedAt *time.Time
	var admin models.AdminUser

	err = tx.QueryRow(ctx, `
		SELECT s.id, s.session_family_id, s.expires_at, s.revoked_at,
		       a.id, a.email, a.full_name, a.role, a.is_active, a.mfa_enabled, a.last_login_at, a.created_at, a.updated_at
		FROM admin_sessions s
		JOIN admin_users a ON a.id = s.admin_user_id
		WHERE s.refresh_token_hash = $1
		FOR UPDATE OF s
	`, tokenHash).Scan(
		&sessID, &familyID, &expiresAt, &revokedAt,
		&admin.ID, &admin.Email, &admin.FullName, &admin.Role, &admin.IsActive, &admin.MFAEnabled, &admin.LastLoginAt, &admin.CreatedAt, &admin.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil, ErrRefreshInvalid
		}
		return nil, nil, err
	}

	if revokedAt != nil {
		_, _ = tx.Exec(ctx, `
			UPDATE admin_sessions
			SET revoked_at = COALESCE(revoked_at, NOW()),
			    revoked_reason = COALESCE(revoked_reason, 'refresh_token_reuse_detected')
			WHERE session_family_id = $1
		`, familyID)
		_ = tx.Commit(ctx)
		s.audit.Log(ctx, "admin", &admin.ID, admin.Email, "admin_refresh_token_reuse_detected", "admin_session_family", familyID.String(), nil, ip, ua)
		return nil, nil, ErrRefreshReuse
	}

	if !admin.IsActive {
		return nil, nil, ErrAdminDisabled
	}

	if time.Now().UTC().After(expiresAt) {
		_, _ = tx.Exec(ctx, `UPDATE admin_sessions SET revoked_at = NOW(), revoked_reason = 'expired' WHERE id = $1`, sessID)
		_ = tx.Commit(ctx)
		return nil, nil, ErrRefreshInvalid
	}

	_, err = tx.Exec(ctx, `UPDATE admin_sessions SET revoked_at = NOW(), revoked_reason = 'rotated', last_activity = NOW() WHERE id = $1`, sessID)
	if err != nil {
		return nil, nil, err
	}

	tokens, err := s.createAdminSessionTx(ctx, tx, admin.ID, admin.Email, string(admin.Role), familyID, ip, ua)
	if err != nil {
		return nil, nil, err
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, nil, err
	}
	return &admin, tokens, nil
}

func (s *AuthService) IsAdminSessionActive(ctx context.Context, sessionID uuid.UUID) (bool, error) {
	cacheKey := "sess:a:" + sessionID.String()
	if val, hit, err := s.cache.Get(ctx, cacheKey); err == nil && hit {
		return val == "1", nil
	}

	var active bool
	err := s.pool.QueryRow(ctx, `
		SELECT EXISTS(
			SELECT 1 FROM admin_sessions s
			JOIN admin_users a ON a.id = s.admin_user_id
			WHERE s.id = $1 AND s.revoked_at IS NULL AND s.expires_at > NOW() AND a.is_active = TRUE
		)
	`, sessionID).Scan(&active)
	if err == nil && active {
		_ = s.cache.Set(ctx, cacheKey, "1", 30*time.Second)
	}
	return active, err
}

func (s *AuthService) GetAdminByID(ctx context.Context, adminID uuid.UUID) (*models.AdminUser, error) {
	var a models.AdminUser
	err := s.pool.QueryRow(ctx, `
		SELECT id, email, full_name, role, is_active, mfa_enabled, last_login_at, created_at, updated_at
		FROM admin_users WHERE id = $1
	`, adminID).Scan(&a.ID, &a.Email, &a.FullName, &a.Role, &a.IsActive, &a.MFAEnabled, &a.LastLoginAt, &a.CreatedAt, &a.UpdatedAt)
	if err != nil {
		return nil, err
	}
	return &a, nil
}

func (s *AuthService) RevokeAdminSession(ctx context.Context, adminID, sessionID uuid.UUID) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE admin_sessions
		SET revoked_at = NOW(), revoked_reason = 'admin_logout'
		WHERE id = $1 AND admin_user_id = $2 AND revoked_at IS NULL
	`, sessionID, adminID)
	_ = s.cache.Delete(ctx, "sess:a:"+sessionID.String())
	return err
}
