package config

import (
	"bufio"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// loadDotEnv reads key=value pairs from .env if present, without overriding existing env vars.
func loadDotEnv(path string) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		idx := strings.IndexByte(line, '=')
		if idx <= 0 {
			continue
		}
		key := strings.TrimSpace(line[:idx])
		val := strings.TrimSpace(line[idx+1:])
		if len(val) >= 2 && ((val[0] == '"' && val[len(val)-1] == '"') || (val[0] == '\'' && val[len(val)-1] == '\'')) {
			val = val[1 : len(val)-1]
		}
		if _, exists := os.LookupEnv(key); !exists {
			_ = os.Setenv(key, val)
		}
	}
}

// Config holds all backend runtime configuration loaded from environment variables.
type Config struct {
	AppEnv   string
	Port     string
	LogLevel string

	DatabaseURL        string
	DBMaxOpenConns     int32
	DBMaxIdleConns     int32
	DBConnMaxLifetime  time.Duration
	RedisURL           string
	FrontendURL        string
	AllowedOrigins     []string

	JWTAccessSecret    string
	JWTAccessTTL       time.Duration
	RefreshTokenTTL    time.Duration
	CookieDomain       string
	CookieSecure       bool
	CookieSameSite     string
	CSRFSecret         string

	PaymentProvider             string
	EnableDummyPaymentSim       bool
	CashfreeAppID               string
	CashfreeSecretKey           string
	CashfreeWebhookSecret       string
	CashfreeEnv                 string

	EmailProvider  string
	SMTPHost       string
	SMTPPort       int
	SMTPUsername   string
	SMTPPassword   string
	SMTPFromEmail  string
	SMTPFromName   string

	BootstrapAdminEmail    string
	BootstrapAdminPassword string
	BootstrapAdminName     string

	DraftExpiryHours       int
	OTPTTLMinutes          int
	OTPMaxAttempts         int
	OTPResendCooldownSecs  int
}

func Load() (*Config, error) {
	loadDotEnv(".env")
	loadDotEnv("backend/.env")
	appEnv := strings.ToLower(getEnv("APP_ENV", "development"))
	isProd := appEnv == "production"

	cfg := &Config{
		AppEnv:                appEnv,
		Port:                  getEnv("PORT", "8080"),
		LogLevel:              getEnv("LOG_LEVEL", "info"),
		DatabaseURL:           getEnv("DATABASE_URL", "postgres://pmrg_user:pmrg_dev_password@localhost:5432/pmrg_challenge?sslmode=disable"),
		DBMaxOpenConns:        int32(getEnvInt("DB_MAX_OPEN_CONNS", 25)),
		DBMaxIdleConns:        int32(getEnvInt("DB_MAX_IDLE_CONNS", 10)),
		DBConnMaxLifetime:     time.Duration(getEnvInt("DB_CONN_MAX_LIFETIME_MINUTES", 15)) * time.Minute,
		RedisURL:              strings.TrimSpace(os.Getenv("REDIS_URL")),
		FrontendURL:           getEnv("FRONTEND_URL", "http://localhost:3000"),
		AllowedOrigins:        splitCSV(getEnv("ALLOWED_ORIGINS", "http://localhost:3000,http://localhost")),
		JWTAccessSecret:       getEnv("JWT_ACCESS_SECRET", "dev-only-jwt-secret-change-me-in-production-32bytes"),
		JWTAccessTTL:          time.Duration(getEnvInt("JWT_ACCESS_TTL_MINUTES", 15)) * time.Minute,
		RefreshTokenTTL:       time.Duration(getEnvInt("REFRESH_TOKEN_TTL_HOURS", 168)) * time.Hour,
		CookieDomain:          strings.TrimSpace(os.Getenv("COOKIE_DOMAIN")),
		CookieSecure:          getEnvBool("COOKIE_SECURE", isProd),
		CookieSameSite:        strings.ToLower(getEnv("COOKIE_SAMESITE", "lax")),
		CSRFSecret:            getEnv("CSRF_SECRET", "dev-only-csrf-secret-change-me-in-production-32bytes"),
		PaymentProvider:       strings.ToLower(getEnv("PAYMENT_PROVIDER", "dummy")),
		EnableDummyPaymentSim: getEnvBool("ENABLE_DUMMY_PAYMENT_SIMULATION", !isProd),
		CashfreeAppID:         strings.TrimSpace(os.Getenv("CASHFREE_APP_ID")),
		CashfreeSecretKey:     strings.TrimSpace(os.Getenv("CASHFREE_SECRET_KEY")),
		CashfreeWebhookSecret: strings.TrimSpace(os.Getenv("CASHFREE_WEBHOOK_SECRET")),
		CashfreeEnv:           strings.ToLower(getEnv("CASHFREE_ENV", "sandbox")),
		EmailProvider:         strings.ToLower(getEnv("EMAIL_PROVIDER", "console")),
		SMTPHost:              strings.TrimSpace(os.Getenv("SMTP_HOST")),
		SMTPPort:              getEnvInt("SMTP_PORT", 587),
		SMTPUsername:          strings.TrimSpace(os.Getenv("SMTP_USERNAME")),
		SMTPPassword:          strings.TrimSpace(os.Getenv("SMTP_PASSWORD")),
		SMTPFromEmail:         strings.TrimSpace(os.Getenv("SMTP_FROM_EMAIL")),
		SMTPFromName:          getEnv("SMTP_FROM_NAME", "PMRG Code for Society Challenge"),
		BootstrapAdminEmail:    strings.TrimSpace(os.Getenv("BOOTSTRAP_ADMIN_EMAIL")),
		BootstrapAdminPassword: strings.TrimSpace(os.Getenv("BOOTSTRAP_ADMIN_PASSWORD")),
		BootstrapAdminName:     getEnv("BOOTSTRAP_ADMIN_NAME", "Super Admin"),
		DraftExpiryHours:      getEnvInt("DRAFT_EXPIRY_HOURS", 72),
		OTPTTLMinutes:         getEnvInt("OTP_TTL_MINUTES", 10),
		OTPMaxAttempts:        getEnvInt("OTP_MAX_ATTEMPTS", 5),
		OTPResendCooldownSecs: getEnvInt("OTP_RESEND_COOLDOWN_SECONDS", 60),
	}

	if isProd {
		if cfg.EnableDummyPaymentSim {
			return nil, fmt.Errorf("security violation: dummy payment simulation cannot be enabled in production")
		}
		if len(cfg.JWTAccessSecret) < 32 || strings.Contains(cfg.JWTAccessSecret, "dev-only") || strings.Contains(cfg.JWTAccessSecret, "replace-with") {
			return nil, fmt.Errorf("security violation: strong JWT_ACCESS_SECRET is required in production")
		}
		if len(cfg.CSRFSecret) < 32 || strings.Contains(cfg.CSRFSecret, "dev-only") || strings.Contains(cfg.CSRFSecret, "replace-with") {
			return nil, fmt.Errorf("security violation: strong CSRF_SECRET is required in production")
		}
		if !cfg.CookieSecure {
			return nil, fmt.Errorf("security violation: COOKIE_SECURE must be true in production")
		}
		if cfg.RedisURL == "" {
			return nil, fmt.Errorf("configuration error: REDIS_URL is required in production")
		}
	}

	return cfg, nil
}

func (c *Config) IsProduction() bool {
	return c.AppEnv == "production"
}

func getEnv(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func getEnvInt(key string, fallback int) int {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback
	}
	parsed, err := strconv.Atoi(v)
	if err != nil {
		return fallback
	}
	return parsed
}

func getEnvBool(key string, fallback bool) bool {
	v := strings.TrimSpace(strings.ToLower(os.Getenv(key)))
	if v == "" {
		return fallback
	}
	return v == "true" || v == "1" || v == "yes"
}

func splitCSV(v string) []string {
	parts := strings.Split(v, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		trimmed := strings.TrimSpace(p)
		if trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}
