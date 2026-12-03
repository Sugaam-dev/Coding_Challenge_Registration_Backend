package auth

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/pmrg/code-for-society/backend/internal/config"
)

const (
	CookieParticipantAccess  = "pmrg_access_token"
	CookieParticipantRefresh = "pmrg_refresh_token"
	CookieAdminAccess        = "pmrg_admin_access_token"
	CookieAdminRefresh       = "pmrg_admin_refresh_token"
	CookieCSRF               = "pmrg_csrf_token"
	CookieOTPContext         = "pmrg_otp_ctx"
)

type OTPContext struct {
	Email     string `json:"email"`
	Purpose   string `json:"purpose"` // "register" or "login"
	ExpiresAt int64  `json:"exp"`
}

func parseSameSite(v string) http.SameSite {
	switch strings.ToLower(v) {
	case "strict":
		return http.SameSiteStrictMode
	case "none":
		return http.SameSiteNoneMode
	default:
		return http.SameSiteLaxMode
	}
}

func SetAuthCookies(w http.ResponseWriter, cfg *config.Config, actor ActorType, accessToken, refreshToken string) {
	accessName := CookieParticipantAccess
	refreshName := CookieParticipantRefresh
	if actor == ActorAdmin {
		accessName = CookieAdminAccess
		refreshName = CookieAdminRefresh
	}

	sameSite := parseSameSite(cfg.CookieSameSite)

	http.SetCookie(w, &http.Cookie{
		Name:     accessName,
		Value:    accessToken,
		Path:     "/",
		Domain:   cfg.CookieDomain,
		MaxAge:   int(cfg.JWTAccessTTL.Seconds()),
		Expires:  time.Now().UTC().Add(cfg.JWTAccessTTL),
		HttpOnly: true,
		Secure:   cfg.CookieSecure,
		SameSite: sameSite,
	})

	http.SetCookie(w, &http.Cookie{
		Name:     refreshName,
		Value:    refreshToken,
		Path:     "/api/v1",
		Domain:   cfg.CookieDomain,
		MaxAge:   int(cfg.RefreshTokenTTL.Seconds()),
		Expires:  time.Now().UTC().Add(cfg.RefreshTokenTTL),
		HttpOnly: true,
		Secure:   cfg.CookieSecure,
		SameSite: sameSite,
	})
}

func ClearAuthCookies(w http.ResponseWriter, cfg *config.Config, actor ActorType) {
	accessName := CookieParticipantAccess
	refreshName := CookieParticipantRefresh
	if actor == ActorAdmin {
		accessName = CookieAdminAccess
		refreshName = CookieAdminRefresh
	}
	sameSite := parseSameSite(cfg.CookieSameSite)

	http.SetCookie(w, &http.Cookie{
		Name:     accessName,
		Value:    "",
		Path:     "/",
		Domain:   cfg.CookieDomain,
		MaxAge:   -1,
		Expires:  time.Unix(0, 0),
		HttpOnly: true,
		Secure:   cfg.CookieSecure,
		SameSite: sameSite,
	})

	http.SetCookie(w, &http.Cookie{
		Name:     refreshName,
		Value:    "",
		Path:     "/api/v1",
		Domain:   cfg.CookieDomain,
		MaxAge:   -1,
		Expires:  time.Unix(0, 0),
		HttpOnly: true,
		Secure:   cfg.CookieSecure,
		SameSite: sameSite,
	})
}

// IssueCSRFCookie sets a signed CSRF token cookie readable by frontend JS to echo in X-CSRF-Token.
func IssueCSRFCookie(w http.ResponseWriter, cfg *config.Config) (string, error) {
	raw, err := GenerateSecureToken(24)
	if err != nil {
		return "", err
	}
	sig := signCSRF(cfg.CSRFSecret, raw)
	token := raw + "." + sig

	http.SetCookie(w, &http.Cookie{
		Name:     CookieCSRF,
		Value:    token,
		Path:     "/",
		Domain:   cfg.CookieDomain,
		MaxAge:   int((24 * time.Hour).Seconds()),
		Expires:  time.Now().UTC().Add(24 * time.Hour),
		HttpOnly: false, // Intentional for double-submit header pattern
		Secure:   cfg.CookieSecure,
		SameSite: parseSameSite(cfg.CookieSameSite),
	})
	return token, nil
}

func VerifyCSRFToken(secret, cookieVal, headerVal string) bool {
	if cookieVal == "" || headerVal == "" || cookieVal != headerVal {
		return false
	}
	parts := strings.Split(cookieVal, ".")
	if len(parts) != 2 {
		return false
	}
	expected := signCSRF(secret, parts[0])
	return hmac.Equal([]byte(parts[1]), []byte(expected))
}

func signCSRF(secret, payload string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(payload))
	return hex.EncodeToString(mac.Sum(nil))
}

// SetOTPContextCookie stores an HttpOnly HMAC-signed verification context cookie so OTP verification
// survives page refreshes without exposing or trusting client-editable email fields.
func SetOTPContextCookie(w http.ResponseWriter, cfg *config.Config, email, purpose string) error {
	ttlMins := cfg.OTPTTLMinutes
	if ttlMins <= 0 {
		ttlMins = 10
	}
	ttl := time.Duration(ttlMins) * time.Minute
	payloadBytes, err := json.Marshal(OTPContext{
		Email:     strings.ToLower(strings.TrimSpace(email)),
		Purpose:   purpose,
		ExpiresAt: time.Now().UTC().Add(ttl).Unix(),
	})
	if err != nil {
		return err
	}
	encoded := base64.RawURLEncoding.EncodeToString(payloadBytes)
	sig := signCSRF(cfg.JWTAccessSecret, "otp_ctx:"+encoded)
	http.SetCookie(w, &http.Cookie{
		Name:     CookieOTPContext,
		Value:    encoded + "." + sig,
		Path:     "/api/v1/auth",
		Domain:   cfg.CookieDomain,
		MaxAge:   int(ttl.Seconds()),
		Expires:  time.Now().UTC().Add(ttl),
		HttpOnly: true,
		Secure:   cfg.CookieSecure,
		SameSite: parseSameSite(cfg.CookieSameSite),
	})
	return nil
}

// ReadOTPContextCookie validates and decodes the HttpOnly OTP verification context cookie.
func ReadOTPContextCookie(r *http.Request, cfg *config.Config) (*OTPContext, bool) {
	c, err := r.Cookie(CookieOTPContext)
	if err != nil || c.Value == "" {
		return nil, false
	}
	parts := strings.Split(c.Value, ".")
	if len(parts) != 2 {
		return nil, false
	}
	expected := signCSRF(cfg.JWTAccessSecret, "otp_ctx:"+parts[0])
	if !hmac.Equal([]byte(parts[1]), []byte(expected)) {
		return nil, false
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, false
	}
	var ctx OTPContext
	if err := json.Unmarshal(raw, &ctx); err != nil {
		return nil, false
	}
	if ctx.Email == "" || time.Now().UTC().Unix() > ctx.ExpiresAt {
		return nil, false
	}
	return &ctx, true
}

func ClearOTPContextCookie(w http.ResponseWriter, cfg *config.Config) {
	http.SetCookie(w, &http.Cookie{
		Name:     CookieOTPContext,
		Value:    "",
		Path:     "/api/v1/auth",
		Domain:   cfg.CookieDomain,
		MaxAge:   -1,
		Expires:  time.Unix(0, 0),
		HttpOnly: true,
		Secure:   cfg.CookieSecure,
		SameSite: parseSameSite(cfg.CookieSameSite),
	})
}

// MaskEmail returns a privacy-safe masked email like "a***@example.com".
func MaskEmail(email string) string {
	parts := strings.SplitN(strings.TrimSpace(email), "@", 2)
	if len(parts) != 2 || len(parts[0]) == 0 {
		return "***"
	}
	local := parts[0]
	if len(local) <= 2 {
		return local[:1] + "***@" + parts[1]
	}
	return local[:1] + "***" + local[len(local)-1:] + "@" + parts[1]
}
