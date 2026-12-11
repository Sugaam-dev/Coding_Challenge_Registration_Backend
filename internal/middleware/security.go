package middleware

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/pmrg/code-for-society/backend/internal/auth"
	"github.com/pmrg/code-for-society/backend/internal/config"
	"github.com/pmrg/code-for-society/backend/internal/database"
	"github.com/pmrg/code-for-society/backend/internal/httputil"
	"github.com/pmrg/code-for-society/backend/internal/models"
)

type contextKey string

const (
	ctxClaimsKey contextKey = "auth_claims"
)

func GetClaims(ctx context.Context) (*auth.AccessClaims, bool) {
	claims, ok := ctx.Value(ctxClaimsKey).(*auth.AccessClaims)
	return claims, ok && claims != nil
}

func SecurityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "strict-origin-when-cross-origin")
		w.Header().Set("X-XSS-Protection", "0")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
		next.ServeHTTP(w, r)
	})
}

func MaxBodySize(limitBytes int64) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			r.Body = http.MaxBytesReader(w, r.Body, limitBytes)
			next.ServeHTTP(w, r)
		})
	}
}

// RecoverJSON catches panics in HTTP handlers and returns a structured JSON 500 error instead of plain text.
func RecoverJSON(logger ...*slog.Logger) func(http.Handler) http.Handler {
	var l *slog.Logger
	if len(logger) > 0 {
		l = logger[0]
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer func() {
				if rec := recover(); rec != nil {
					if l != nil {
						l.Error("http_handler_panic", "panic", fmt.Sprintf("%v", rec), "path", r.URL.Path, "stack", string(debug.Stack()))
					} else {
						slog.Error("http_handler_panic", "panic", fmt.Sprintf("%v", rec), "path", r.URL.Path, "stack", string(debug.Stack()))
					}
					httputil.Error(w, http.StatusInternalServerError, "INTERNAL_ERROR", "An unexpected internal server error occurred.")
				}
			}()
			next.ServeHTTP(w, r)
		})
	}
}

func StructuredLogger(logger *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			rw := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
			next.ServeHTTP(rw, r)
			logger.Info("http_request",
				"method", r.Method,
				"path", r.URL.Path,
				"status", rw.status,
				"duration_ms", time.Since(start).Milliseconds(),
				"ip", httputil.ClientIP(r),
			)
		})
	}
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (s *statusRecorder) WriteHeader(code int) {
	s.status = code
	s.ResponseWriter.WriteHeader(code)
}

// RateLimit enforces a sliding-window request limit backed by Redis or MemoryStore.
func RateLimit(store database.CacheStore, prefix string, maxRequests int64, window time.Duration, trusted ...*config.Config) func(http.Handler) http.Handler {
	var cfg *config.Config
	if len(trusted) > 0 {
		cfg = trusted[0]
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var ip string
			if cfg != nil {
				ip = httputil.ClientIPWithTrusted(r, cfg.TrustedProxies)
			} else {
				ip = httputil.ClientIP(r)
			}
			key := fmt.Sprintf("rl:%s:%s", prefix, ip)
			allowed, remaining, retryAfter, err := store.AllowSlidingWindow(r.Context(), key, maxRequests, window)
			if err == nil {
				w.Header().Set("X-RateLimit-Limit", strconv.FormatInt(maxRequests, 10))
				w.Header().Set("X-RateLimit-Remaining", strconv.FormatInt(remaining, 10))
				if !allowed {
					secs := int(retryAfter.Seconds())
					if secs < 1 {
						secs = 1
					}
					w.Header().Set("Retry-After", strconv.Itoa(secs))
					httputil.Error(w, http.StatusTooManyRequests, "RATE_LIMITED", "Too many requests. Please try again shortly.")
					return
				}
			}
			next.ServeHTTP(w, r)
		})
	}
}

// RateLimitEmail enforces a sliding-window per-email limit on JSON auth endpoints without consuming r.Body.
func RateLimitEmail(store database.CacheStore, prefix string, maxRequests int64, window time.Duration) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Body != nil {
				bodyBytes, err := io.ReadAll(r.Body)
				if err != nil {
					var maxBytesErr *http.MaxBytesError
					if errors.As(err, &maxBytesErr) {
						httputil.Error(w, http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE", "Request body exceeds the maximum allowed size (1 MB).")
						return
					}
					httputil.Error(w, http.StatusBadRequest, "INVALID_BODY", "Unable to read request body.")
					return
				}
				r.Body = io.NopCloser(bytes.NewReader(bodyBytes))
				var payload struct {
					Email string `json:"email"`
				}
				if json.Unmarshal(bodyBytes, &payload) == nil {
					email := strings.ToLower(strings.TrimSpace(payload.Email))
					if email != "" {
						key := fmt.Sprintf("rl_email:%s:%s", prefix, auth.HashToken(email))
						allowed, remaining, retryAfter, rlErr := store.AllowSlidingWindow(r.Context(), key, maxRequests, window)
						if rlErr == nil {
							w.Header().Set("X-RateLimit-Limit", strconv.FormatInt(maxRequests, 10))
							w.Header().Set("X-RateLimit-Remaining", strconv.FormatInt(remaining, 10))
							if !allowed {
								secs := int(retryAfter.Seconds())
								if secs < 1 {
									secs = 1
								}
								w.Header().Set("Retry-After", strconv.Itoa(secs))
								httputil.Error(w, http.StatusTooManyRequests, "RATE_LIMITED", "Too many attempts for this email. Please try again shortly.")
								return
							}
						}
					}
				}
			}
			next.ServeHTTP(w, r)
		})
	}
}

// CSRFProtect enforces Origin/Referer validation and HMAC double-submit CSRF token check
// on state-changing requests (POST, PUT, PATCH, DELETE) except explicit webhook routes.
func CSRFProtect(cfg *config.Config) func(http.Handler) http.Handler {
	allowedSet := make(map[string]struct{}, len(cfg.AllowedOrigins))
	for _, origin := range cfg.AllowedOrigins {
		allowedSet[strings.TrimRight(strings.ToLower(origin), "/")] = struct{}{}
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.Method {
			case http.MethodGet, http.MethodHead, http.MethodOptions:
				next.ServeHTTP(w, r)
				return
			}

			// External payment provider webhooks verify HMAC signatures directly instead of browser CSRF.
			if strings.HasPrefix(r.URL.Path, "/api/v1/payments/webhook") {
				next.ServeHTTP(w, r)
				return
			}

			// Validate Origin or Referer if supplied by browser.
			if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
				norm := strings.TrimRight(strings.ToLower(origin), "/")
				if _, ok := allowedSet[norm]; !ok {
					httputil.Error(w, http.StatusForbidden, "ORIGIN_FORBIDDEN", "Request origin is not permitted.")
					return
				}
			} else if ref := strings.TrimSpace(r.Header.Get("Referer")); ref != "" {
				if parsed, err := url.Parse(ref); err == nil && parsed.Scheme != "" && parsed.Host != "" {
					norm := strings.ToLower(parsed.Scheme + "://" + parsed.Host)
					if _, ok := allowedSet[norm]; !ok {
						httputil.Error(w, http.StatusForbidden, "REFERER_FORBIDDEN", "Request referer is not permitted.")
						return
					}
				}
			}

			cookie, err := r.Cookie(auth.CookieCSRF)
			headerToken := r.Header.Get("X-CSRF-Token")
			if err != nil || !auth.VerifyCSRFToken(cfg.CSRFSecret, cookie.Value, headerToken) {
				httputil.Error(w, http.StatusForbidden, "CSRF_INVALID", "Invalid or missing CSRF token.")
				return
			}

			next.ServeHTTP(w, r)
		})
	}
}

// RequireParticipant validates the participant HttpOnly JWT cookie and ensures session is active.
func RequireParticipant(cfg *config.Config, sessionChecker func(ctx context.Context, sessionID uuid.UUID) (bool, error)) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			cookie, err := r.Cookie(auth.CookieParticipantAccess)
			if err != nil || cookie.Value == "" {
				httputil.Error(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required.")
				return
			}
			claims, err := auth.ParseAccessToken(cfg.JWTAccessSecret, cookie.Value)
			if err != nil || claims.ActorType != auth.ActorParticipant {
				httputil.Error(w, http.StatusUnauthorized, "INVALID_TOKEN", "Session expired or invalid.")
				return
			}
			if sessionChecker != nil {
				sid, err := uuid.Parse(claims.SessionID)
				if err != nil {
					httputil.Error(w, http.StatusUnauthorized, "INVALID_SESSION", "Invalid session.")
					return
				}
				active, err := sessionChecker(r.Context(), sid)
				if err != nil || !active {
					httputil.Error(w, http.StatusUnauthorized, "SESSION_REVOKED", "Session has been revoked.")
					return
				}
			}
			ctx := context.WithValue(r.Context(), ctxClaimsKey, claims)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// OptionalParticipant attaches claims if valid participant cookie exists without blocking anonymous requests.
func OptionalParticipant(cfg *config.Config) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if cookie, err := r.Cookie(auth.CookieParticipantAccess); err == nil && cookie.Value != "" {
				if claims, err := auth.ParseAccessToken(cfg.JWTAccessSecret, cookie.Value); err == nil && claims.ActorType == auth.ActorParticipant {
					ctx := context.WithValue(r.Context(), ctxClaimsKey, claims)
					next.ServeHTTP(w, r.WithContext(ctx))
					return
				}
			}
			next.ServeHTTP(w, r)
		})
	}
}

// RequireAdmin validates the admin HttpOnly JWT cookie and ensures admin session is active.
func RequireAdmin(cfg *config.Config, sessionChecker func(ctx context.Context, sessionID uuid.UUID) (bool, error)) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			cookie, err := r.Cookie(auth.CookieAdminAccess)
			if err != nil || cookie.Value == "" {
				httputil.Error(w, http.StatusUnauthorized, "ADMIN_UNAUTHORIZED", "Admin authentication required.")
				return
			}
			claims, err := auth.ParseAccessToken(cfg.JWTAccessSecret, cookie.Value)
			if err != nil || claims.ActorType != auth.ActorAdmin {
				httputil.Error(w, http.StatusUnauthorized, "INVALID_ADMIN_TOKEN", "Admin session expired or invalid.")
				return
			}
			if sessionChecker != nil {
				sid, err := uuid.Parse(claims.SessionID)
				if err != nil {
					httputil.Error(w, http.StatusUnauthorized, "INVALID_SESSION", "Invalid admin session.")
					return
				}
				active, err := sessionChecker(r.Context(), sid)
				if err != nil || !active {
					httputil.Error(w, http.StatusUnauthorized, "SESSION_REVOKED", "Admin session has been revoked.")
					return
				}
			}
			ctx := context.WithValue(r.Context(), ctxClaimsKey, claims)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// RequireAdminRole enforces RBAC role permissions on admin routes.
func RequireAdminRole(allowed ...models.AdminRole) func(http.Handler) http.Handler {
	roleSet := make(map[string]struct{}, len(allowed))
	for _, r := range allowed {
		roleSet[string(r)] = struct{}{}
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			claims, ok := GetClaims(r.Context())
			if !ok || claims.ActorType != auth.ActorAdmin {
				httputil.Error(w, http.StatusUnauthorized, "ADMIN_UNAUTHORIZED", "Admin authentication required.")
				return
			}
			if _, ok := roleSet[claims.Role]; !ok {
				httputil.Error(w, http.StatusForbidden, "FORBIDDEN", "Insufficient permissions for this action.")
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
