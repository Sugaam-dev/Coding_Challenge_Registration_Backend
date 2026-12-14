package config

import (
	"bufio"
	"fmt"
	"log/slog"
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
type BootstrapAdminEntry struct {
	Email    string
	Password string
	Name     string
	Role     string
}

type Config struct {
	AppEnv   string
	Port     string
	LogLevel string

	DatabaseURL        string
	DBMaxOpenConns     int32
	DBMaxIdleConns     int32
	DBConnMaxLifetime  time.Duration
	RedisURL           string
	BackendPublicURL   string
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
	BootstrapAdmins        []BootstrapAdminEntry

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

func redactIfSet(v string) string {
	if strings.TrimSpace(v) == "" {
		return ""
	}
	return "[REDACTED]"
}

// LogValue implements slog.LogValuer so secrets cannot be accidentally printed in structured logs.
func (c Config) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("app_env", c.AppEnv),
		slog.String("port", c.Port),
		slog.String("database_url", redactIfSet(c.DatabaseURL)),
		slog.String("redis_url", redactIfSet(c.RedisURL)),
		slog.String("frontend_url", c.FrontendURL),
		slog.String("backend_public_url", c.BackendPublicURL),
		slog.String("jwt_access_secret", redactIfSet(c.JWTAccessSecret)),
		slog.String("csrf_secret", redactIfSet(c.CSRFSecret)),
		slog.String("payment_provider", c.PaymentProvider),
		slog.String("cashfree_env", c.CashfreeEnv),
		slog.String("cashfree_secret_key", redactIfSet(c.CashfreeSecretKey)),
		slog.String("cashfree_webhook_secret", redactIfSet(c.CashfreeWebhookSecret)),
		slog.String("email_provider", c.EmailProvider),
		slog.String("smtp_password", redactIfSet(c.SMTPPassword)),
		slog.String("azure_client_secret", redactIfSet(c.AzureClientSecret)),
		slog.String("bootstrap_admin_password", redactIfSet(c.BootstrapAdminPassword)),
		slog.Int("bootstrap_admins_count", len(c.BootstrapAdmins)),
	)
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
		BackendPublicURL:       strings.TrimRight(strings.TrimSpace(os.Getenv("BACKEND_PUBLIC_URL")), "/"),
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
		BootstrapAdmins:        parseBootstrapAdmins(os.Getenv("BOOTSTRAP_ADMIN_EMAIL"), os.Getenv("BOOTSTRAP_ADMIN_PASSWORD"), os.Getenv("BOOTSTRAP_ADMIN_NAME"), os.Getenv("BOOTSTRAP_ADMINS")),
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

	if cfg.PaymentProvider == "cashfree" {
		if cfg.CashfreeAppID == "" || cfg.CashfreeSecretKey == "" {
			return nil, fmt.Errorf("configuration error: PAYMENT_PROVIDER=cashfree requires CASHFREE_APP_ID and CASHFREE_SECRET_KEY")
		}
	}

	if cfg.EmailProvider == "azure" {
		if cfg.AzureTenantID == "" || cfg.AzureClientID == "" || cfg.AzureClientSecret == "" || cfg.MailSender == "" {
			return nil, fmt.Errorf("configuration error: EMAIL_PROVIDER=azure requires AZURE_TENANT_ID, AZURE_CLIENT_ID, AZURE_CLIENT_SECRET, and MAIL_SENDER")
		}
	}

	if cfg.BootstrapAdminEmail != "" && strings.Contains(cfg.BootstrapAdminEmail, ",") {
		parts := splitCSV(cfg.BootstrapAdminEmail)
		if len(parts) > 0 {
			cfg.BootstrapAdminEmail = parts[0]
		}
	}
	if cfg.BootstrapAdminEmail == "" && len(cfg.BootstrapAdmins) > 0 {
		cfg.BootstrapAdminEmail = cfg.BootstrapAdmins[0].Email
	}

	if isProd {
		switch cfg.PaymentProvider {
		case "cashfree":
			if cfg.EnableDummyPaymentSim {
				return nil, fmt.Errorf("security violation: dummy payment simulation cannot be enabled when PAYMENT_PROVIDER=cashfree in production")
			}
			if cfg.CashfreeAppID == "" || cfg.CashfreeSecretKey == "" || cfg.CashfreeWebhookSecret == "" {
				return nil, fmt.Errorf("configuration error: production Cashfree requires CASHFREE_APP_ID, CASHFREE_SECRET_KEY, and CASHFREE_WEBHOOK_SECRET")
			}
			if cfg.CashfreeEnv != "production" && cfg.CashfreeEnv != "prod" && cfg.CashfreeEnv != "sandbox" {
				return nil, fmt.Errorf("security violation: production Cashfree requires CASHFREE_ENV=production or sandbox (got %q)", cfg.CashfreeEnv)
			}
		case "dummy":
			if !cfg.EnableDummyPaymentSim {
				return nil, fmt.Errorf("configuration error: PAYMENT_PROVIDER=dummy requires ENABLE_DUMMY_PAYMENT_SIMULATION=true")
			}
		default:
			return nil, fmt.Errorf("configuration error: production requires PAYMENT_PROVIDER=cashfree or dummy (got %q)", cfg.PaymentProvider)
		}
		if !strings.HasPrefix(strings.ToLower(cfg.FrontendURL), "https://") {
			return nil, fmt.Errorf("security violation: production FRONTEND_URL must use https://")
		}
		if cfg.BackendPublicURL != "" && !strings.HasPrefix(strings.ToLower(cfg.BackendPublicURL), "https://") {
			return nil, fmt.Errorf("security violation: production BACKEND_PUBLIC_URL must use https://")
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
		for _, ba := range cfg.BootstrapAdmins {
			if len(ba.Password) < 12 || ba.Password == "PMrg@1234" {
				return nil, fmt.Errorf("security violation: weak bootstrap admin password for %s cannot be used in production", ba.Email)
			}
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

func parseBootstrapAdmins(singleEmails, singlePassword, singleNames, multiRaw string) []BootstrapAdminEntry {
	seen := make(map[string]bool)
	var out []BootstrapAdminEntry

	add := func(email, password, name, role string) {
		em := strings.ToLower(strings.TrimSpace(email))
		pw := strings.TrimSpace(password)
		if em == "" || pw == "" || seen[em] {
			return
		}
		nm := strings.TrimSpace(name)
		if nm == "" {
			nm = "Super Admin"
		}
		rl := strings.ToLower(strings.TrimSpace(role))
		switch rl {
		case "super_admin", "event_manager", "finance_manager", "read_only_analyst":
		default:
			rl = "super_admin"
		}
		seen[em] = true
		out = append(out, BootstrapAdminEntry{
			Email:    em,
			Password: pw,
			Name:     nm,
			Role:     rl,
		})
	}

	// 1. Structured multi-admin list: email|password|name|role,email2|password2|name2|role2
	for _, entry := range splitCSV(multiRaw) {
		parts := strings.Split(entry, "|")
		if len(parts) < 2 {
			continue
		}
		var name, role string
		if len(parts) >= 3 {
			name = parts[2]
		}
		if len(parts) >= 4 {
			role = parts[3]
		}
		add(parts[0], parts[1], name, role)
	}

	// 2. Single or comma-separated BOOTSTRAP_ADMIN_EMAIL sharing BOOTSTRAP_ADMIN_PASSWORD
	names := splitCSV(singleNames)
	pw := strings.TrimSpace(singlePassword)
	if pw != "" {
		for idx, em := range splitCSV(singleEmails) {
			nm := ""
			if idx < len(names) {
				nm = names[idx]
			} else if len(names) == 1 {
				nm = names[0]
			}
			add(em, pw, nm, "super_admin")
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
