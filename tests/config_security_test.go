package tests

import (
	"bytes"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/pmrg/code-for-society/backend/internal/config"
	"github.com/pmrg/code-for-society/backend/internal/database"
	"github.com/pmrg/code-for-society/backend/internal/handlers"
	"github.com/pmrg/code-for-society/backend/internal/httputil"
	"github.com/pmrg/code-for-society/backend/internal/routes"
)

func TestConfigLogValueRedactsSecrets(t *testing.T) {
	cfg := config.Config{
		AppEnv:                 "production",
		Port:                   "8080",
		DatabaseURL:            "postgres://user:supersecret@db.host/app",
		RedisURL:               "redis://:redissecret@cache.host:6379/0",
		JWTAccessSecret:        "jwt-very-secret-value-1234567890",
		CSRFSecret:             "csrf-very-secret-value-1234567890",
		CashfreeSecretKey:      "cfsk_live_secret_value",
		CashfreeWebhookSecret:  "cfwh_live_secret_value",
		SMTPPassword:           "smtp-app-password-secret",
		AzureClientSecret:      "azure-secret-value",
		BootstrapAdminPassword: "AdminSuperPassword#2026",
	}

	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, nil))
	logger.Info("startup", "cfg", cfg)
	out := buf.String()

	for _, leaked := range []string{
		"supersecret", "redissecret", "jwt-very-secret", "csrf-very-secret",
		"cfsk_live_secret_value", "cfwh_live_secret_value", "smtp-app-password-secret",
		"azure-secret-value", "AdminSuperPassword#2026",
	} {
		if strings.Contains(out, leaked) {
			t.Fatalf("Config.LogValue leaked secret substring %q in log output: %s", leaked, out)
		}
	}
	if !strings.Contains(out, "[REDACTED]") {
		t.Fatalf("expected [REDACTED] markers in Config.LogValue output: %s", out)
	}
}

func TestDecodeJSONRejectsUnknownFieldsAndTrailingPayloads(t *testing.T) {
	type sampleReq struct {
		Name string `json:"name"`
	}

	var dst sampleReq
	reqValid := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"name":"Pamir"}`))
	if err := httputil.DecodeJSON(reqValid, &dst); err != nil || dst.Name != "Pamir" {
		t.Fatalf("expected valid JSON to decode cleanly, got err=%v dst=%+v", err, dst)
	}

	reqUnknown := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"name":"Pamir","extra":true}`))
	if err := httputil.DecodeJSON(reqUnknown, &dst); err == nil {
		t.Fatal("expected unknown field to be rejected")
	}

	reqTrailing := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"name":"Pamir"}{"name":"Extra"}`))
	if err := httputil.DecodeJSON(reqTrailing, &dst); err == nil {
		t.Fatal("expected trailing stacked JSON object to be rejected")
	}
}

func TestClientIPWithTrustedHonorsCloudflareHeaderOnlyFromTrustedProxy(t *testing.T) {
	_, cfCIDR, _ := net.ParseCIDR("173.245.48.0/20")
	_, localCIDR, _ := net.ParseCIDR("127.0.0.1/32")
	trusted := []*net.IPNet{cfCIDR, localCIDR}

	reqTrusted := httptest.NewRequest(http.MethodPost, "/", nil)
	reqTrusted.RemoteAddr = "173.245.48.10:54321"
	reqTrusted.Header.Set("CF-Connecting-IP", "203.0.113.45")
	if got := httputil.ClientIPWithTrusted(reqTrusted, trusted); got != "203.0.113.45" {
		t.Fatalf("expected CF-Connecting-IP from trusted Cloudflare proxy, got %q", got)
	}

	reqUntrusted := httptest.NewRequest(http.MethodPost, "/", nil)
	reqUntrusted.RemoteAddr = "198.51.100.22:54321"
	reqUntrusted.Header.Set("CF-Connecting-IP", "203.0.113.45")
	if got := httputil.ClientIPWithTrusted(reqUntrusted, trusted); got != "198.51.100.22" {
		t.Fatalf("expected untrusted peer IP to prevent CF-Connecting-IP spoofing, got %q", got)
	}
}

func TestNewRouterConstructsWithoutPanicAndServesProbes(t *testing.T) {
	cfg := &config.Config{
		AppEnv:         "development",
		AllowedOrigins: []string{"http://localhost:3000"},
		CSRFSecret:     "router-test-csrf-secret-key-32-bytes",
	}
	router := routes.NewRouter(routes.Dependencies{
		Config:       cfg,
		Cache:        database.NewMemoryStore(),
		AuthHandler:  &handlers.AuthHandler{},
		Public:       &handlers.PublicHandler{},
		Registration: &handlers.RegistrationHandler{},
		Payment:      &handlers.PaymentHandler{},
		Admin:        &handlers.AdminHandler{},
		Analytics:    &handlers.AnalyticsHandler{},
		HealthCheck:  func(r *http.Request) error { return nil },
	})

	for _, path := range []string{"/health", "/ready", "/api/v1/health", "/api/v1/ready"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s returned %d (%s)", path, rec.Code, rec.Body.String())
		}
	}
}
