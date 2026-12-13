package handlers

import (
	"errors"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/pmrg/code-for-society/backend/internal/auth"
	"github.com/pmrg/code-for-society/backend/internal/config"
	"github.com/pmrg/code-for-society/backend/internal/httputil"
	"github.com/pmrg/code-for-society/backend/internal/middleware"
	"github.com/pmrg/code-for-society/backend/internal/services"
)

type AuthHandler struct {
	authSvc *services.AuthService
	cfg     *config.Config
}

func NewAuthHandler(authSvc *services.AuthService, cfg *config.Config) *AuthHandler {
	return &AuthHandler{authSvc: authSvc, cfg: cfg}
}

func (h *AuthHandler) GetCSRF(w http.ResponseWriter, r *http.Request) {
	token, err := auth.IssueCSRFCookie(w, h.cfg)
	if err != nil {
		httputil.Error(w, http.StatusInternalServerError, "CSRF_ERROR", "Failed to issue CSRF token.")
		return
	}
	httputil.JSON(w, http.StatusOK, map[string]string{"csrf_token": token})
}

type sendOTPRequest struct {
	Email    string `json:"email"`
	FullName string `json:"full_name"`
}

type participantRegisterRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
	FullName string `json:"full_name"`
	Phone    string `json:"phone"`
}

func (h *AuthHandler) Register(w http.ResponseWriter, r *http.Request) {
	var req participantRegisterRequest
	if err := httputil.DecodeJSONLenient(r, &req); err != nil {
		httputil.Error(w, http.StatusBadRequest, "INVALID_JSON", "Invalid request body.")
		return
	}
	if req.Password == "" {
		res, err := h.authSvc.SendParticipantOTP(r.Context(), req.Email, req.FullName, httputil.ClientIP(r))
		if err != nil {
			switch {
			case errors.Is(err, services.ErrInvalidEmail):
				httputil.Error(w, http.StatusBadRequest, "INVALID_EMAIL", "Please provide a valid email address.")
			case errors.Is(err, services.ErrOTPCooldown):
				httputil.Error(w, http.StatusTooManyRequests, "OTP_COOLDOWN", err.Error())
			default:
				httputil.Error(w, http.StatusInternalServerError, "OTP_ERROR", "Unable to process verification request.")
			}
			return
		}
		_ = auth.SetOTPContextCookie(w, h.cfg, req.Email, "register")
		httputil.JSON(w, http.StatusOK, map[string]interface{}{
			"message":          "Verification code prepared for the provided email address.",
			"masked_email":     auth.MaskEmail(req.Email),
			"delivery_status":  res.DeliveryStatus,
			"cooldown_seconds": res.CooldownSecs,
			"dev_otp":          res.DevOTP,
		})
		return
	}

	res, err := h.authSvc.RegisterParticipantWithPassword(r.Context(), req.Email, req.Password, req.FullName, req.Phone, httputil.ClientIP(r))
	if err != nil {
		switch {
		case errors.Is(err, services.ErrInvalidEmail):
			httputil.Error(w, http.StatusBadRequest, "INVALID_EMAIL", "Please provide a valid email address.")
		case errors.Is(err, services.ErrInvalidFullName):
			httputil.Error(w, http.StatusBadRequest, "INVALID_FULL_NAME", err.Error())
		case errors.Is(err, services.ErrInvalidPhone):
			httputil.Error(w, http.StatusBadRequest, "INVALID_PHONE", err.Error())
		case errors.Is(err, services.ErrWeakPassword):
			httputil.Error(w, http.StatusBadRequest, "WEAK_PASSWORD", err.Error())
		case errors.Is(err, services.ErrEmailAlreadyRegistered):
			httputil.Error(w, http.StatusConflict, "EMAIL_EXISTS", err.Error())
		case errors.Is(err, services.ErrOTPCooldown):
			httputil.Error(w, http.StatusTooManyRequests, "OTP_COOLDOWN", err.Error())
		default:
			httputil.Error(w, http.StatusInternalServerError, "REGISTER_ERROR", "Unable to create account.")
		}
		return
	}
	_ = auth.SetOTPContextCookie(w, h.cfg, req.Email, "register")
	httputil.JSON(w, http.StatusOK, map[string]interface{}{
		"verification_required": true,
		"message":               "Verification code sent to your email. Verify OTP to complete account registration.",
		"masked_email":          auth.MaskEmail(req.Email),
		"delivery_status":       res.DeliveryStatus,
		"cooldown_seconds":      res.CooldownSecs,
		"dev_otp":               res.DevOTP,
	})
}

func (h *AuthHandler) SendOTP(w http.ResponseWriter, r *http.Request) {
	var req sendOTPRequest
	if err := httputil.DecodeJSONLenient(r, &req); err != nil {
		httputil.Error(w, http.StatusBadRequest, "INVALID_JSON", "Invalid request body.")
		return
	}
	email := req.Email
	purpose := "login"
	if otpCtx, ok := auth.ReadOTPContextCookie(r, h.cfg); ok {
		if strings.TrimSpace(email) == "" {
			email = otpCtx.Email
			purpose = otpCtx.Purpose
		} else if strings.ToLower(strings.TrimSpace(email)) == otpCtx.Email {
			purpose = otpCtx.Purpose
		}
	}
	res, err := h.authSvc.SendParticipantOTP(r.Context(), email, req.FullName, httputil.ClientIP(r))
	if err != nil {
		switch {
		case errors.Is(err, services.ErrInvalidEmail):
			httputil.Error(w, http.StatusBadRequest, "INVALID_EMAIL", "Please provide a valid email address.")
		case errors.Is(err, services.ErrOTPCooldown):
			httputil.Error(w, http.StatusTooManyRequests, "OTP_COOLDOWN", err.Error())
		default:
			httputil.Error(w, http.StatusInternalServerError, "OTP_ERROR", "Unable to process verification request.")
		}
		return
	}
	_ = auth.SetOTPContextCookie(w, h.cfg, email, purpose)
	httputil.JSON(w, http.StatusOK, map[string]interface{}{
		"message":          "Verification code prepared for the provided email address.",
		"masked_email":     auth.MaskEmail(email),
		"delivery_status":  res.DeliveryStatus,
		"cooldown_seconds": res.CooldownSecs,
		"dev_otp":          res.DevOTP,
	})
}

func (h *AuthHandler) GetOTPStatus(w http.ResponseWriter, r *http.Request) {
	otpCtx, ok := auth.ReadOTPContextCookie(r, h.cfg)
	if !ok {
		httputil.JSON(w, http.StatusOK, map[string]interface{}{
			"pending": false,
		})
		return
	}
	httputil.JSON(w, http.StatusOK, map[string]interface{}{
		"pending":      true,
		"purpose":      otpCtx.Purpose,
		"masked_email": auth.MaskEmail(otpCtx.Email),
		"expires_at":   otpCtx.ExpiresAt,
	})
}

func (h *AuthHandler) CancelOTP(w http.ResponseWriter, r *http.Request) {
	auth.ClearOTPContextCookie(w, h.cfg)
	httputil.JSON(w, http.StatusOK, map[string]interface{}{
		"cleared": true,
	})
}

type verifyOTPRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
	OTP      string `json:"otp"`
	FullName string `json:"full_name"`
	Phone    string `json:"phone"`
}

func (h *AuthHandler) VerifyOTP(w http.ResponseWriter, r *http.Request) {
	var req verifyOTPRequest
	if err := httputil.DecodeJSON(r, &req); err != nil {
		httputil.Error(w, http.StatusBadRequest, "INVALID_JSON", "Invalid request body.")
		return
	}
	verifyEmail := req.Email
	if otpCtx, ok := auth.ReadOTPContextCookie(r, h.cfg); ok {
		if strings.TrimSpace(verifyEmail) != "" && strings.ToLower(strings.TrimSpace(verifyEmail)) != otpCtx.Email {
			httputil.Error(w, http.StatusBadRequest, "EMAIL_MISMATCH", "Verification email does not match the active verification session.")
			return
		}
		verifyEmail = otpCtx.Email
	}
	user, tokens, err := h.authSvc.VerifyParticipantOTP(r.Context(), verifyEmail, req.OTP, req.FullName, req.Phone, httputil.ClientIP(r), r.UserAgent())
	if err != nil {
		switch {
		case errors.Is(err, services.ErrInvalidEmail):
			httputil.Error(w, http.StatusBadRequest, "INVALID_EMAIL", "Please provide a valid email address.")
		case errors.Is(err, services.ErrOTPMaxAttempts):
			httputil.Error(w, http.StatusTooManyRequests, "OTP_MAX_ATTEMPTS", err.Error())
		case errors.Is(err, services.ErrOTPInvalid):
			httputil.Error(w, http.StatusUnauthorized, "OTP_INVALID", err.Error())
		default:
			httputil.Error(w, http.StatusInternalServerError, "VERIFY_ERROR", "Verification failed.")
		}
		return
	}
	auth.ClearOTPContextCookie(w, h.cfg)
	auth.SetAuthCookies(w, h.cfg, auth.ActorParticipant, tokens.AccessToken, tokens.RefreshToken)
	_, _ = auth.IssueCSRFCookie(w, h.cfg)
	httputil.JSON(w, http.StatusOK, map[string]interface{}{
		"user":       user,
		"session_id": tokens.SessionID,
	})
}

func (h *AuthHandler) ForgotPassword(w http.ResponseWriter, r *http.Request) {
	var req sendOTPRequest
	if err := httputil.DecodeJSONLenient(r, &req); err != nil {
		httputil.Error(w, http.StatusBadRequest, "INVALID_JSON", "Invalid request body.")
		return
	}
	res, _, err := h.authSvc.RequestPasswordReset(r.Context(), req.Email, httputil.ClientIP(r))
	if err != nil {
		switch {
		case errors.Is(err, services.ErrInvalidEmail):
			httputil.Error(w, http.StatusBadRequest, "INVALID_EMAIL", "Please provide a valid email address.")
		case errors.Is(err, services.ErrOTPCooldown):
			httputil.Error(w, http.StatusTooManyRequests, "OTP_COOLDOWN", err.Error())
		default:
			httputil.Error(w, http.StatusInternalServerError, "RESET_ERROR", "Unable to process password reset request.")
		}
		return
	}
	_ = auth.SetOTPContextCookie(w, h.cfg, req.Email, "reset")
	httputil.JSON(w, http.StatusOK, map[string]interface{}{
		"verification_required": true,
		"message":               "If an account exists for that email, a 6-digit reset code has been sent.",
		"masked_email":          auth.MaskEmail(req.Email),
		"delivery_status":       res.DeliveryStatus,
		"cooldown_seconds":      res.CooldownSecs,
		"dev_otp":               res.DevOTP,
	})
}

func (h *AuthHandler) ResetPassword(w http.ResponseWriter, r *http.Request) {
	var req verifyOTPRequest
	if err := httputil.DecodeJSONLenient(r, &req); err != nil {
		httputil.Error(w, http.StatusBadRequest, "INVALID_JSON", "Invalid request body.")
		return
	}
	verifyEmail := req.Email
	if otpCtx, ok := auth.ReadOTPContextCookie(r, h.cfg); ok {
		if strings.TrimSpace(verifyEmail) != "" && strings.ToLower(strings.TrimSpace(verifyEmail)) != otpCtx.Email {
			httputil.Error(w, http.StatusBadRequest, "EMAIL_MISMATCH", "Verification email does not match the active reset session.")
			return
		}
		verifyEmail = otpCtx.Email
	}
	user, tokens, err := h.authSvc.ResetParticipantPassword(r.Context(), verifyEmail, req.OTP, req.Password, httputil.ClientIP(r), r.UserAgent())
	if err != nil {
		switch {
		case errors.Is(err, services.ErrInvalidEmail):
			httputil.Error(w, http.StatusBadRequest, "INVALID_EMAIL", "Please provide a valid email address.")
		case errors.Is(err, services.ErrWeakPassword):
			httputil.Error(w, http.StatusBadRequest, "WEAK_PASSWORD", err.Error())
		case errors.Is(err, services.ErrOTPMaxAttempts):
			httputil.Error(w, http.StatusTooManyRequests, "OTP_MAX_ATTEMPTS", err.Error())
		case errors.Is(err, services.ErrOTPInvalid):
			httputil.Error(w, http.StatusUnauthorized, "OTP_INVALID", err.Error())
		case errors.Is(err, services.ErrInvalidCredentials):
			httputil.Error(w, http.StatusBadRequest, "ACCOUNT_NOT_FOUND", "No registered account found for this email.")
		default:
			httputil.Error(w, http.StatusInternalServerError, "RESET_ERROR", "Unable to reset password.")
		}
		return
	}
	auth.ClearOTPContextCookie(w, h.cfg)
	auth.SetAuthCookies(w, h.cfg, auth.ActorParticipant, tokens.AccessToken, tokens.RefreshToken)
	_, _ = auth.IssueCSRFCookie(w, h.cfg)
	httputil.JSON(w, http.StatusOK, map[string]interface{}{
		"user":       user,
		"session_id": tokens.SessionID,
	})
}

// ParticipantLogin authenticates with email + password when password is provided, or falls back to OTP flow.
func (h *AuthHandler) ParticipantLogin(w http.ResponseWriter, r *http.Request) {
	var req verifyOTPRequest
	if err := httputil.DecodeJSONLenient(r, &req); err != nil {
		httputil.Error(w, http.StatusBadRequest, "INVALID_JSON", "Invalid request body.")
		return
	}
	if req.Password != "" {
		user, tokens, err := h.authSvc.LoginParticipantWithPassword(r.Context(), req.Email, req.Password, httputil.ClientIP(r), r.UserAgent())
		if err != nil {
			if errors.Is(err, services.ErrAccountLocked) {
				httputil.Error(w, http.StatusTooManyRequests, "ACCOUNT_LOCKED", err.Error())
				return
			}
			httputil.Error(w, http.StatusUnauthorized, "INVALID_CREDENTIALS", err.Error())
			return
		}
		auth.SetAuthCookies(w, h.cfg, auth.ActorParticipant, tokens.AccessToken, tokens.RefreshToken)
		_, _ = auth.IssueCSRFCookie(w, h.cfg)
		httputil.JSON(w, http.StatusOK, map[string]interface{}{
			"user":       user,
			"session_id": tokens.SessionID,
		})
		return
	}
	if req.OTP == "" {
		res, err := h.authSvc.SendParticipantOTP(r.Context(), req.Email, req.FullName, httputil.ClientIP(r))
		if err != nil {
			httputil.Error(w, http.StatusBadRequest, "LOGIN_ERROR", err.Error())
			return
		}
		httputil.JSON(w, http.StatusOK, map[string]interface{}{
			"otp_required":     true,
			"delivery_status":  res.DeliveryStatus,
			"cooldown_seconds": res.CooldownSecs,
			"dev_otp":          res.DevOTP,
		})
		return
	}
	user, tokens, err := h.authSvc.VerifyParticipantOTP(r.Context(), req.Email, req.OTP, req.FullName, req.Phone, httputil.ClientIP(r), r.UserAgent())
	if err != nil {
		httputil.Error(w, http.StatusUnauthorized, "OTP_INVALID", err.Error())
		return
	}
	auth.SetAuthCookies(w, h.cfg, auth.ActorParticipant, tokens.AccessToken, tokens.RefreshToken)
	_, _ = auth.IssueCSRFCookie(w, h.cfg)
	httputil.JSON(w, http.StatusOK, map[string]interface{}{
		"user":       user,
		"session_id": tokens.SessionID,
	})
}

func (h *AuthHandler) Refresh(w http.ResponseWriter, r *http.Request) {
	cookie, err := r.Cookie(auth.CookieParticipantRefresh)
	if err != nil || cookie.Value == "" {
		httputil.Error(w, http.StatusUnauthorized, "NO_REFRESH_TOKEN", "Refresh token missing.")
		return
	}
	user, tokens, err := h.authSvc.RefreshParticipantSession(r.Context(), cookie.Value, httputil.ClientIP(r), r.UserAgent())
	if err != nil {
		if errors.Is(err, services.ErrRefreshReuse) {
			auth.ClearAuthCookies(w, h.cfg, auth.ActorParticipant)
			httputil.Error(w, http.StatusUnauthorized, "TOKEN_REUSE_DETECTED", "Security notice: session revoked due to token reuse.")
			return
		}
		if errors.Is(err, services.ErrRefreshInvalid) {
			auth.ClearAuthCookies(w, h.cfg, auth.ActorParticipant)
			httputil.Error(w, http.StatusUnauthorized, "REFRESH_FAILED", "Session expired. Please sign in again.")
			return
		}
		httputil.Error(w, http.StatusServiceUnavailable, "REFRESH_UNAVAILABLE", "Temporary error refreshing session. Please retry.")
		return
	}
	auth.SetAuthCookies(w, h.cfg, auth.ActorParticipant, tokens.AccessToken, tokens.RefreshToken)
	_, _ = auth.IssueCSRFCookie(w, h.cfg)
	httputil.JSON(w, http.StatusOK, map[string]interface{}{
		"user":       user,
		"session_id": tokens.SessionID,
	})
}

func (h *AuthHandler) Logout(w http.ResponseWriter, r *http.Request) {
	if claims, ok := middleware.GetClaims(r.Context()); ok {
		uid, err1 := uuid.Parse(claims.UserID)
		sid, err2 := uuid.Parse(claims.SessionID)
		if err1 == nil && err2 == nil {
			_ = h.authSvc.RevokeParticipantSession(r.Context(), uid, sid)
		}
	}
	auth.ClearAuthCookies(w, h.cfg, auth.ActorParticipant)
	httputil.JSON(w, http.StatusOK, map[string]string{"message": "Logged out successfully."})
}

func (h *AuthHandler) LogoutAll(w http.ResponseWriter, r *http.Request) {
	claims, ok := middleware.GetClaims(r.Context())
	if !ok {
		httputil.Error(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required.")
		return
	}
	uid, err := uuid.Parse(claims.UserID)
	if err != nil {
		httputil.Error(w, http.StatusBadRequest, "INVALID_USER", "Invalid user context.")
		return
	}
	if err := h.authSvc.RevokeAllParticipantSessions(r.Context(), uid); err != nil {
		httputil.Error(w, http.StatusInternalServerError, "LOGOUT_ERROR", "Failed to revoke all sessions.")
		return
	}
	auth.ClearAuthCookies(w, h.cfg, auth.ActorParticipant)
	httputil.JSON(w, http.StatusOK, map[string]string{"message": "All sessions logged out."})
}

func (h *AuthHandler) Me(w http.ResponseWriter, r *http.Request) {
	claims, ok := middleware.GetClaims(r.Context())
	if !ok {
		httputil.Error(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required.")
		return
	}
	uid, err := uuid.Parse(claims.UserID)
	if err != nil {
		httputil.Error(w, http.StatusUnauthorized, "INVALID_USER", "Invalid user.")
		return
	}
	user, err := h.authSvc.GetParticipantByID(r.Context(), uid)
	if err != nil {
		httputil.Error(w, http.StatusNotFound, "USER_NOT_FOUND", "User not found.")
		return
	}
	httputil.JSON(w, http.StatusOK, map[string]interface{}{
		"user":       user,
		"session_id": claims.SessionID,
	})
}

type updateProfileReq struct {
	FullName string `json:"full_name"`
	Phone    string `json:"phone"`
}

func (h *AuthHandler) UpdateMe(w http.ResponseWriter, r *http.Request) {
	claims, ok := middleware.GetClaims(r.Context())
	if !ok {
		httputil.Error(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required.")
		return
	}
	uid, err := uuid.Parse(claims.UserID)
	if err != nil {
		httputil.Error(w, http.StatusUnauthorized, "INVALID_USER", "Invalid user.")
		return
	}
	var req updateProfileReq
	if err := httputil.DecodeJSON(r, &req); err != nil {
		httputil.WriteDecodeError(w, err, "Invalid profile payload.")
		return
	}
	user, err := h.authSvc.UpdateParticipantProfile(r.Context(), uid, req.FullName, req.Phone)
	if err != nil {
		httputil.Error(w, http.StatusBadRequest, "PROFILE_UPDATE_ERROR", httputil.SafePublicError(err, "Failed to update profile."))
		return
	}
	httputil.JSON(w, http.StatusOK, map[string]interface{}{"user": user})
}

func (h *AuthHandler) ListSessions(w http.ResponseWriter, r *http.Request) {
	claims, ok := middleware.GetClaims(r.Context())
	if !ok {
		httputil.Error(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required.")
		return
	}
	uid, _ := uuid.Parse(claims.UserID)
	sid, _ := uuid.Parse(claims.SessionID)
	sessions, err := h.authSvc.ListParticipantSessions(r.Context(), uid, sid)
	if err != nil {
		httputil.Error(w, http.StatusInternalServerError, "SESSION_LIST_ERROR", "Failed to list sessions.")
		return
	}
	httputil.JSON(w, http.StatusOK, map[string]interface{}{"sessions": sessions})
}

func (h *AuthHandler) DeleteSession(w http.ResponseWriter, r *http.Request) {
	claims, ok := middleware.GetClaims(r.Context())
	if !ok {
		httputil.Error(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required.")
		return
	}
	uid, _ := uuid.Parse(claims.UserID)
	targetSID, err := uuid.Parse(chi.URLParam(r, "session_id"))
	if err != nil {
		httputil.Error(w, http.StatusBadRequest, "INVALID_SESSION_ID", "Invalid session ID.")
		return
	}
	if err := h.authSvc.RevokeParticipantSession(r.Context(), uid, targetSID); err != nil {
		if errors.Is(err, services.ErrSessionNotFound) {
			httputil.Error(w, http.StatusNotFound, "SESSION_NOT_FOUND", "Session not found.")
			return
		}
		httputil.Error(w, http.StatusInternalServerError, "REVOKE_ERROR", "Failed to revoke session.")
		return
	}
	if claims.SessionID == targetSID.String() {
		auth.ClearAuthCookies(w, h.cfg, auth.ActorParticipant)
	}
	httputil.JSON(w, http.StatusOK, map[string]string{"message": "Session revoked."})
}

// --- Admin Auth Handlers ---

type adminLoginRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

func (h *AuthHandler) AdminLogin(w http.ResponseWriter, r *http.Request) {
	var req adminLoginRequest
	if err := httputil.DecodeJSON(r, &req); err != nil {
		httputil.WriteDecodeError(w, err, "Invalid request body.")
		return
	}
	admin, tokens, err := h.authSvc.AdminLogin(r.Context(), req.Email, req.Password, httputil.ClientIP(r), r.UserAgent())
	if err != nil {
		if errors.Is(err, services.ErrAdminDisabled) {
			httputil.Error(w, http.StatusForbidden, "ADMIN_DISABLED", "Admin account is disabled.")
			return
		}
		if errors.Is(err, services.ErrAccountLocked) {
			httputil.Error(w, http.StatusTooManyRequests, "ACCOUNT_LOCKED", err.Error())
			return
		}
		httputil.Error(w, http.StatusUnauthorized, "INVALID_CREDENTIALS", "Invalid admin credentials.")
		return
	}
	auth.SetAuthCookies(w, h.cfg, auth.ActorAdmin, tokens.AccessToken, tokens.RefreshToken)
	_, _ = auth.IssueCSRFCookie(w, h.cfg)
	httputil.JSON(w, http.StatusOK, map[string]interface{}{
		"admin":      admin,
		"session_id": tokens.SessionID,
	})
}

func (h *AuthHandler) AdminRefresh(w http.ResponseWriter, r *http.Request) {
	cookie, err := r.Cookie(auth.CookieAdminRefresh)
	if err != nil || cookie.Value == "" {
		httputil.Error(w, http.StatusUnauthorized, "NO_ADMIN_REFRESH", "Admin refresh token missing.")
		return
	}
	admin, tokens, err := h.authSvc.RefreshAdminSession(r.Context(), cookie.Value, httputil.ClientIP(r), r.UserAgent())
	if err != nil {
		if errors.Is(err, services.ErrRefreshReuse) || errors.Is(err, services.ErrRefreshInvalid) || errors.Is(err, services.ErrAdminDisabled) {
			auth.ClearAuthCookies(w, h.cfg, auth.ActorAdmin)
			httputil.Error(w, http.StatusUnauthorized, "ADMIN_REFRESH_FAILED", "Admin session expired.")
			return
		}
		httputil.Error(w, http.StatusServiceUnavailable, "ADMIN_REFRESH_UNAVAILABLE", "Temporary error refreshing admin session. Please retry.")
		return
	}
	auth.SetAuthCookies(w, h.cfg, auth.ActorAdmin, tokens.AccessToken, tokens.RefreshToken)
	_, _ = auth.IssueCSRFCookie(w, h.cfg)
	httputil.JSON(w, http.StatusOK, map[string]interface{}{
		"admin":      admin,
		"session_id": tokens.SessionID,
	})
}

func (h *AuthHandler) AdminLogout(w http.ResponseWriter, r *http.Request) {
	if claims, ok := middleware.GetClaims(r.Context()); ok {
		aid, err1 := uuid.Parse(claims.UserID)
		sid, err2 := uuid.Parse(claims.SessionID)
		if err1 == nil && err2 == nil {
			_ = h.authSvc.RevokeAdminSession(r.Context(), aid, sid)
		}
	}
	auth.ClearAuthCookies(w, h.cfg, auth.ActorAdmin)
	httputil.JSON(w, http.StatusOK, map[string]string{"message": "Admin logged out."})
}

func (h *AuthHandler) AdminMe(w http.ResponseWriter, r *http.Request) {
	claims, ok := middleware.GetClaims(r.Context())
	if !ok {
		httputil.Error(w, http.StatusUnauthorized, "ADMIN_UNAUTHORIZED", "Admin authentication required.")
		return
	}
	aid, _ := uuid.Parse(claims.UserID)
	admin, err := h.authSvc.GetAdminByID(r.Context(), aid)
	if err != nil {
		httputil.Error(w, http.StatusNotFound, "ADMIN_NOT_FOUND", "Admin not found.")
		return
	}
	httputil.JSON(w, http.StatusOK, map[string]interface{}{
		"admin":      admin,
		"session_id": claims.SessionID,
	})
}
