package auth

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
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
)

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
