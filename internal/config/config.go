package config

import (
	"bufio"
	"fmt"
	"net"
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
	TrustedProxies     []*net.IPNet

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

	EmailProvider     string
	SMTPHost          string
	SMTPPort          int
	SMTPUsername      string
	SMTPPassword      string
	SMTPFromEmail     string
	SMTPFromName      string
	AzureTenantID     string
	AzureClientID     string
	AzureClientSecret string
	MailSender        string

	BootstrapAdminEmail    string
	BootstrapAdminPassword string
	BootstrapAdminName     string

	DraftExpiryHours       int
	OTPTTLMinutes          int
	OTPMaxAttempts         int
	OTPResendCooldownSecs  int

	InvoiceCompanyName    string
	InvoiceCompanyAddress string
	InvoiceCompanyState   string
	InvoiceGSTIN          string
	InvoiceSACCode        string
}

func Load() (*Config, error) {
	loadDotEnv(".env")
	loadDotEnv("backend/.env")

	var missing []string
	reqStr := func(key string) string {
		v := strings.TrimSpace(os.Getenv(key))
		if v == "" {
			missing = append(missing, key)
		}
		return v
	}
	reqInt := func(key string) int {
		v := strings.TrimSpace(os.Getenv(key))
		if v == "" {
			missing = append(missing, key)
			return 0
		}
		parsed, err := strconv.Atoi(v)
		if err != nil {
			missing = append(missing, key+" (invalid int)")
			return 0
		}
		return parsed
	}
	reqBool := func(key string) bool {
		v := strings.TrimSpace(strings.ToLower(os.Getenv(key)))
		if v == "" {
			missing = append(missing, key)
			return false
		}
		return v == "true" || v == "1" || v == "yes"
	}

	appEnv := strings.ToLower(reqStr("APP_ENV"))
	isProd := appEnv == "production"

	cfg := &Config{
		AppEnv:                 appEnv,
		Port:                   reqStr("PORT"),
		LogLevel:               reqStr("LOG_LEVEL"),
		DatabaseURL:            reqStr("DATABASE_URL"),
		DBMaxOpenConns:         int32(reqInt("DB_MAX_OPEN_CONNS")),
		DBMaxIdleConns:         int32(reqInt("DB_MAX_IDLE_CONNS")),
		DBConnMaxLifetime:      time.Duration(reqInt("DB_CONN_MAX_LIFETIME_MINUTES")) * time.Minute,
		RedisURL:               strings.TrimSpace(os.Getenv("REDIS_URL")),
		FrontendURL:            reqStr("FRONTEND_URL"),
		AllowedOrigins:         splitCSV(reqStr("ALLOWED_ORIGINS")),
		TrustedProxies:         parseCIDRs(splitCSV(strings.TrimSpace(os.Getenv("TRUSTED_PROXIES")))),
		JWTAccessSecret:        reqStr("JWT_ACCESS_SECRET"),
		JWTAccessTTL:           time.Duration(reqInt("JWT_ACCESS_TTL_MINUTES")) * time.Minute,
		RefreshTokenTTL:        time.Duration(reqInt("REFRESH_TOKEN_TTL_HOURS")) * time.Hour,
		CookieDomain:           strings.TrimSpace(os.Getenv("COOKIE_DOMAIN")),
		CookieSecure:           reqBool("COOKIE_SECURE"),
		CookieSameSite:         strings.ToLower(reqStr("COOKIE_SAMESITE")),
		CSRFSecret:             reqStr("CSRF_SECRET"),
		PaymentProvider:        strings.ToLower(reqStr("PAYMENT_PROVIDER")),
		EnableDummyPaymentSim:  reqBool("ENABLE_DUMMY_PAYMENT_SIMULATION"),
		CashfreeAppID:          strings.TrimSpace(os.Getenv("CASHFREE_APP_ID")),
		CashfreeSecretKey:      strings.TrimSpace(os.Getenv("CASHFREE_SECRET_KEY")),
		CashfreeWebhookSecret:  strings.TrimSpace(os.Getenv("CASHFREE_WEBHOOK_SECRET")),
		CashfreeEnv:            strings.ToLower(strings.TrimSpace(os.Getenv("CASHFREE_ENV"))),
		EmailProvider:          strings.ToLower(reqStr("EMAIL_PROVIDER")),
		SMTPHost:               strings.TrimSpace(os.Getenv("SMTP_HOST")),
		SMTPPort:               getEnvInt("SMTP_PORT", 0),
		SMTPUsername:           strings.TrimSpace(os.Getenv("SMTP_USERNAME")),
		SMTPPassword:           strings.TrimSpace(os.Getenv("SMTP_PASSWORD")),
		SMTPFromEmail:          strings.TrimSpace(os.Getenv("SMTP_FROM_EMAIL")),
		SMTPFromName:           strings.TrimSpace(os.Getenv("SMTP_FROM_NAME")),
		AzureTenantID:          strings.TrimSpace(os.Getenv("AZURE_TENANT_ID")),
		AzureClientID:          strings.TrimSpace(os.Getenv("AZURE_CLIENT_ID")),
		AzureClientSecret:      strings.TrimSpace(os.Getenv("AZURE_CLIENT_SECRET")),
		MailSender:             strings.TrimSpace(os.Getenv("MAIL_SENDER")),
		BootstrapAdminEmail:    strings.TrimSpace(os.Getenv("BOOTSTRAP_ADMIN_EMAIL")),
		BootstrapAdminPassword: strings.TrimSpace(os.Getenv("BOOTSTRAP_ADMIN_PASSWORD")),
		BootstrapAdminName:     strings.TrimSpace(os.Getenv("BOOTSTRAP_ADMIN_NAME")),
		DraftExpiryHours:       reqInt("DRAFT_EXPIRY_HOURS"),
		OTPTTLMinutes:          reqInt("OTP_TTL_MINUTES"),
		OTPMaxAttempts:         reqInt("OTP_MAX_ATTEMPTS"),
		OTPResendCooldownSecs:  reqInt("OTP_RESEND_COOLDOWN_SECONDS"),
		InvoiceCompanyName:     getEnv("INVOICE_COMPANY_NAME", "PMRG Solutions"),
		InvoiceCompanyAddress:  getEnv("INVOICE_COMPANY_ADDRESS", "All-India Innovation Code Challenge Desk, India"),
		InvoiceCompanyState:    getEnv("INVOICE_SUPPLIER_STATE", ""),
		InvoiceGSTIN:           getEnv("INVOICE_GSTIN", ""),
		InvoiceSACCode:         getEnv("INVOICE_SAC_CODE", "998596"),
	}

	if len(missing) > 0 {
		return nil, fmt.Errorf("missing or invalid required environment variables: %s", strings.Join(missing, ", "))
	}

	if cfg.EmailProvider == "azure" {
		if cfg.AzureTenantID == "" || cfg.AzureClientID == "" || cfg.AzureClientSecret == "" || cfg.MailSender == "" {
			return nil, fmt.Errorf("configuration error: EMAIL_PROVIDER=azure requires AZURE_TENANT_ID, AZURE_CLIENT_ID, AZURE_CLIENT_SECRET, and MAIL_SENDER")
		}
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
		if cfg.BootstrapAdminPassword != "" && (len(cfg.BootstrapAdminPassword) < 12 || cfg.BootstrapAdminPassword == "PMrg@1234") {
			return nil, fmt.Errorf("security violation: weak BOOTSTRAP_ADMIN_PASSWORD cannot be used in production")
		}
		for _, orig := range cfg.AllowedOrigins {
			low := strings.ToLower(orig)
			if strings.Contains(low, "localhost") || strings.Contains(low, "127.0.0.1") {
				return nil, fmt.Errorf("security violation: localhost origins are not permitted in production ALLOWED_ORIGINS")
			}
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

func parseCIDRs(entries []string) []*net.IPNet {
	nets := make([]*net.IPNet, 0, len(entries))
	for _, entry := range entries {
		if strings.Contains(entry, "/") {
			if _, ipNet, err := net.ParseCIDR(entry); err == nil {
				nets = append(nets, ipNet)
			}
			continue
		}
		if ip := net.ParseIP(entry); ip != nil {
			bits := 32
			if ip.To4() == nil {
				bits = 128
			}
			nets = append(nets, &net.IPNet{IP: ip, Mask: net.CIDRMask(bits, bits)})
		}
	}
	return nets
}
