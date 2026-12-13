package httputil

import (
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
)

type APIResponse struct {
	Success bool        `json:"success"`
	Data    interface{} `json:"data,omitempty"`
	Error   *APIError   `json:"error,omitempty"`
	Meta    interface{} `json:"meta,omitempty"`
}

type APIError struct {
	Code    string      `json:"code"`
	Message string      `json:"message"`
	Details interface{} `json:"details,omitempty"`
}

func JSON(w http.ResponseWriter, status int, data interface{}) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(APIResponse{
		Success: status >= 200 && status < 300,
		Data:    data,
	})
}

func JSONWithMeta(w http.ResponseWriter, status int, data interface{}, meta interface{}) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(APIResponse{
		Success: true,
		Data:    data,
		Meta:    meta,
	})
}

func Error(w http.ResponseWriter, status int, code, message string, details ...interface{}) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	var det interface{}
	if len(details) > 0 {
		det = details[0]
	}
	_ = json.NewEncoder(w).Encode(APIResponse{
		Success: false,
		Error: &APIError{
			Code:    code,
			Message: message,
			Details: det,
		},
	})
}

func DecodeJSON(r *http.Request, dst interface{}) error {
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	var extra interface{}
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return errors.New("unexpected trailing data after JSON payload")
	}
	return nil
}

func DecodeJSONLenient(r *http.Request, dst interface{}) error {
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(dst); err != nil {
		return err
	}
	var extra interface{}
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return errors.New("unexpected trailing data after JSON payload")
	}
	return nil
}

// WriteDecodeError writes an HTTP 413 for oversized payloads or 400 for malformed/empty JSON bodies.
func WriteDecodeError(w http.ResponseWriter, err error, defaultMsg string) {
	var maxBytesErr *http.MaxBytesError
	if errors.As(err, &maxBytesErr) {
		Error(w, http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE", "Request body exceeds the maximum allowed size (1 MB).")
		return
	}
	if errors.Is(err, io.EOF) {
		Error(w, http.StatusBadRequest, "EMPTY_BODY", "Request body cannot be empty.")
		return
	}
	Error(w, http.StatusBadRequest, "INVALID_JSON", defaultMsg)
}

// SafePublicError prevents internal SQL/pgx/network error details from leaking to API clients.
func SafePublicError(err error, fallback string) string {
	if err == nil {
		return fallback
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return fallback
	}
	msg := err.Error()
	lower := strings.ToLower(msg)
	for _, sensitive := range []string{
		"sqlstate", "pgconn", "pgx", "relation ", "column ", "syntax error at",
		"dial tcp", "connection refused", "context deadline exceeded", "context canceled",
		"broken pipe", "eof",
	} {
		if strings.Contains(lower, sensitive) {
			return fallback
		}
	}
	return msg
}

var configuredTrustedProxies []*net.IPNet

// SetTrustedProxies configures the trusted proxy CIDRs used by ClientIP across handlers & middleware.
func SetTrustedProxies(nets []*net.IPNet) {
	configuredTrustedProxies = nets
}

func ClientIP(r *http.Request) string {
	return ClientIPWithTrusted(r, configuredTrustedProxies)
}

// ClientIPWithTrusted extracts the client IP, honoring CF-Connecting-IP / X-Forwarded-For / X-Real-IP
// only when the immediate peer (r.RemoteAddr) belongs to a configured trusted proxy CIDR.
func ClientIPWithTrusted(r *http.Request, trustedProxies []*net.IPNet) string {
	remoteIP := remoteHostIP(r.RemoteAddr)
	if len(trustedProxies) > 0 && isTrustedIP(remoteIP, trustedProxies) {
		if cfIP := strings.TrimSpace(r.Header.Get("CF-Connecting-IP")); cfIP != "" {
			if parsed := net.ParseIP(cfIP); parsed != nil && !isTrustedIP(parsed.String(), trustedProxies) {
				return parsed.String()
			}
		}
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			parts := strings.Split(xff, ",")
			// Walk right-to-left to find the first untrusted IP (closest client IP not added by a trusted proxy).
			for i := len(parts) - 1; i >= 0; i-- {
				candidate := strings.TrimSpace(parts[i])
				if candidate == "" {
					continue
				}
				if !isTrustedIP(candidate, trustedProxies) {
					return candidate
				}
			}
			if first := strings.TrimSpace(parts[0]); first != "" {
				return first
			}
		}
		if xri := strings.TrimSpace(r.Header.Get("X-Real-IP")); xri != "" {
			return xri
		}
	}
	return remoteIP
}

func remoteHostIP(remoteAddr string) string {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err == nil {
		return host
	}
	return remoteAddr
}

func isTrustedIP(rawIP string, trusted []*net.IPNet) bool {
	ip := net.ParseIP(strings.TrimSpace(rawIP))
	if ip == nil {
		return false
	}
	for _, n := range trusted {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}
