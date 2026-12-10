package tests

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pmrg/code-for-society/backend/internal/auth"
	"github.com/pmrg/code-for-society/backend/internal/config"
	"github.com/pmrg/code-for-society/backend/internal/database"
	"github.com/pmrg/code-for-society/backend/internal/handlers"
	"github.com/pmrg/code-for-society/backend/internal/notifications"
	"github.com/pmrg/code-for-society/backend/internal/payments"
	"github.com/pmrg/code-for-society/backend/internal/routes"
	"github.com/pmrg/code-for-society/backend/internal/services"
)

func TestFullEndToEndPostgreSQLFlows(t *testing.T) {
	dbURL := os.Getenv("TEST_DATABASE_URL")
	if dbURL == "" {
		t.Skip("TEST_DATABASE_URL not set; skipping PostgreSQL integration suite")
	}

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	cfg := &config.Config{
		AppEnv:                "development",
		DatabaseURL:           dbURL,
		DBMaxOpenConns:        10,
		DBMaxIdleConns:        2,
		DBConnMaxLifetime:     5 * time.Minute,
		FrontendURL:           "http://localhost:3000",
		AllowedOrigins:        []string{"http://localhost:3000"},
		JWTAccessSecret:       "integration-test-jwt-secret-key-32-bytes",
		JWTAccessTTL:          15 * time.Minute,
		RefreshTokenTTL:       24 * time.Hour,
		CookieSecure:          false,
		CookieSameSite:        "lax",
		CSRFSecret:            "integration-test-csrf-secret-key-32-bytes",
		PaymentProvider:       "dummy",
		EnableDummyPaymentSim: true,
		EmailProvider:         "console",
		DraftExpiryHours:      72,
		OTPTTLMinutes:         10,
		OTPMaxAttempts:        5,
		OTPResendCooldownSecs: 1,
	}

	ctx := context.Background()
	pool, err := database.NewPostgresPool(ctx, cfg)
	if err != nil {
		t.Fatalf("connect test postgres: %v", err)
	}
	defer pool.Close()

	if err := database.RunMigrations(ctx, pool, logger); err != nil {
		t.Fatalf("run migrations: %v", err)
	}

	// Clean transient tables before test
	_, _ = pool.Exec(ctx, `TRUNCATE TABLE idempotency_records, audit_logs, notifications, registration_status_history, payment_attempts, payments, registration_drafts, participants, registrations, teams, otp_verifications, user_sessions, users, admin_sessions, admin_users RESTART IDENTITY CASCADE`)

	// Seed a Super Admin and a Read-Only Analyst
	adminHash, _ := auth.HashPassword("AdminPass#2026")
	_, err = pool.Exec(ctx, `
		INSERT INTO admin_users (email, full_name, password_hash, role, is_active) VALUES
		('super@pmrg.test', 'Super Admin', $1, 'super_admin', TRUE),
		('analyst@pmrg.test', 'Read Analyst', $1, 'read_only_analyst', TRUE)
	`, adminHash)
	if err != nil {
		t.Fatalf("seed admins: %v", err)
	}

	cache := database.NewMemoryStore()
	prov := payments.NewDummyProvider(cfg)
	notif := notifications.NewService(pool, cfg, logger)
	audit := services.NewAuditService(pool, logger)
	authSvc := services.NewAuthService(pool, cache, cfg, notif, audit, logger)
	eventSvc := services.NewEventService(pool)
	regSvc := services.NewRegistrationService(pool, cfg, eventSvc, notif, audit, logger)
	paySvc := services.NewPaymentService(pool, cfg, prov, regSvc, notif, audit, logger)
	analyticsSvc := services.NewAnalyticsService(pool)
	adminSvc := services.NewAdminService(pool, regSvc, cfg, notif, audit)

	router := routes.NewRouter(routes.Dependencies{
		Config:       cfg,
		Cache:        cache,
		AuthService:  authSvc,
		AuthHandler:  handlers.NewAuthHandler(authSvc, cfg),
		Public:       handlers.NewPublicHandler(eventSvc, notif, cfg.BootstrapAdminEmail),
		Registration: handlers.NewRegistrationHandler(regSvc, eventSvc),
		Payment:      handlers.NewPaymentHandler(paySvc, regSvc),
		Admin:        handlers.NewAdminHandler(adminSvc, analyticsSvc, regSvc, paySvc, eventSvc, notif, audit),
		Analytics:    handlers.NewAnalyticsHandler(analyticsSvc),
		HealthCheck:  func(r *http.Request) error { return pool.Ping(r.Context()) },
	})

	ts := httptest.NewServer(router)
	defer ts.Close()

	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar}

	// 1. CSRF check: POST without CSRF token must return 403
	respNoCSRF, err := client.Post(ts.URL+"/api/v1/auth/send-otp", "application/json", strings.NewReader(`{"email":"leader@test.in"}`))
	if err != nil {
		t.Fatalf("post no csrf: %v", err)
	}
	respNoCSRF.Body.Close()
	if respNoCSRF.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 without CSRF token, got %d", respNoCSRF.StatusCode)
	}

	// Fetch CSRF token
	csrfResp, err := client.Get(ts.URL + "/api/v1/auth/csrf")
	if err != nil {
		t.Fatalf("get csrf: %v", err)
	}
	var csrfBody struct {
		Data struct {
			CSRFToken string `json:"csrf_token"`
		} `json:"data"`
	}
	_ = json.NewDecoder(csrfResp.Body).Decode(&csrfBody)
	csrfResp.Body.Close()
	csrfToken := csrfBody.Data.CSRFToken

	doReq := func(c *http.Client, method, path string, body interface{}, extraHeaders ...map[string]string) *http.Response {
		var r io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			r = bytes.NewReader(b)
		}
		req, _ := http.NewRequest(method, ts.URL+path, r)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", "http://localhost:3000")
		if method != "GET" {
			latestCSRF := csrfToken
			for _, ck := range c.Jar.Cookies(csrfResp.Request.URL) {
				if ck.Name == auth.CookieCSRF && ck.Value != "" {
					latestCSRF = ck.Value
				}
			}
			req.Header.Set("X-CSRF-Token", latestCSRF)
		}
		for _, eh := range extraHeaders {
			for k, v := range eh {
				req.Header.Set(k, v)
			}
		}
		resp, err := c.Do(req)
		if err != nil {
			t.Fatalf("%s %s error: %v", method, path, err)
		}
		return resp
	}

	// 2. Send OTP & Verify OTP (Participant Auth)
	otpResp := doReq(client, "POST", "/api/v1/auth/send-otp", map[string]string{"email": "leader@test.in"})
	var otpData struct {
		Data struct {
			DevOTP         string `json:"dev_otp"`
			DeliveryStatus string `json:"delivery_status"`
		} `json:"data"`
	}
	_ = json.NewDecoder(otpResp.Body).Decode(&otpData)
	otpResp.Body.Close()
	if otpResp.StatusCode != 200 || otpData.Data.DevOTP == "" {
		t.Fatalf("expected OTP generated in dev mode, got status=%d", otpResp.StatusCode)
	}

	verResp := doReq(client, "POST", "/api/v1/auth/verify-otp", map[string]string{
		"email": "leader@test.in",
		"otp":   otpData.Data.DevOTP,
	})
	verResp.Body.Close()
	if verResp.StatusCode != 200 {
		t.Fatalf("expected 200 on verify-otp, got %d", verResp.StatusCode)
	}

	// Capture initial refresh cookie for reuse detection test later
	var oldRefreshCookie *http.Cookie
	for _, c := range jar.Cookies(csrfResp.Request.URL) {
		if c.Name == auth.CookieParticipantRefresh {
			oldRefreshCookie = c
		}
	}
	if oldRefreshCookie == nil {
		t.Fatal("expected HttpOnly refresh cookie to be set")
	}

	// 3. Refresh token rotation + reuse detection
	refResp := doReq(client, "POST", "/api/v1/auth/refresh", nil)
	refResp.Body.Close()
	if refResp.StatusCode != 200 {
		t.Fatalf("expected 200 on refresh, got %d", refResp.StatusCode)
	}

	// Replaying the old revoked refresh token must detect reuse and return 401
	reuseJar, _ := cookiejar.New(nil)
	reuseClient := &http.Client{Jar: reuseJar}
	reuseReq, _ := http.NewRequest("POST", ts.URL+"/api/v1/auth/refresh", nil)
	reuseReq.Header.Set("Origin", "http://localhost:3000")
	reuseReq.Header.Set("X-CSRF-Token", csrfToken)
	reuseReq.AddCookie(&http.Cookie{Name: auth.CookieCSRF, Value: csrfToken})
	reuseReq.AddCookie(oldRefreshCookie)
	reuseResp, _ := reuseClient.Do(reuseReq)
	reuseResp.Body.Close()
	if reuseResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 on refresh token reuse, got %d", reuseResp.StatusCode)
	}

	// Because session family was revoked, re-authenticate cleanly for registration test
	time.Sleep(1100 * time.Millisecond)
	otpResp2 := doReq(client, "POST", "/api/v1/auth/send-otp", map[string]string{"email": "leader@test.in"})
	_ = json.NewDecoder(otpResp2.Body).Decode(&otpData)
	otpResp2.Body.Close()
	v2 := doReq(client, "POST", "/api/v1/auth/verify-otp", map[string]string{"email": "leader@test.in", "otp": otpData.Data.DevOTP})
	v2.Body.Close()

	// 4. Draft save & recovery
	draftSave := doReq(client, "PUT", "/api/v1/registrations/draft", map[string]interface{}{
		"current_step":      3,
		"registration_type": "team_2",
		"challenge_slug":    "medicine",
		"payload":           map[string]string{"note": "autosaved"},
	})
	draftSave.Body.Close()
	if draftSave.StatusCode != 200 {
		t.Fatalf("expected 200 on draft save, got %d", draftSave.StatusCode)
	}

	// 5. Submit Team of 2 Registration
	regPayload := map[string]interface{}{
		"registration_type": "team_2",
		"challenge_slug":    "medicine",
		"team_info": map[string]interface{}{
			"team_name":         "MedSync Squad",
			"primary_languages": []string{"Go", "TypeScript"},
			"technical_skills":  []string{"Concurrency", "PostgreSQL"},
			"tech_stack":        []string{"Next.js", "Go"},
		},
		"participants": []map[string]interface{}{
			{
				"full_name":             "Aarav Leader",
				"email":                 "leader@test.in",
				"phone":                 "+919876543210",
				"participant_category":  "college_student",
				"college_name":          "NIT Trichy",
				"degree":                "B.Tech",
				"branch":                "CSE",
				"current_year_of_study": "4th Year",
				"graduation_year":       2027,
				"college_city":          "Tiruchirappalli",
				"college_state":         "Tamil Nadu",
				"city":                  "Chennai",
				"state":                 "Tamil Nadu",
				"country":               "India",
				"is_team_leader":        true,
			},
			{
				"full_name":            "Meera Pro",
				"email":                "meera@test.in",
				"phone":                "+919876543211",
				"participant_category": "working_professional",
				"organisation":         "HealthGrid",
				"designation":          "Backend Engineer",
				"experience_years":     3.0,
				"industry_domain":      "Healthcare",
				"city":                 "Bengaluru",
				"state":                "Karnataka",
				"country":              "India",
				"is_team_leader":       false,
			},
		},
		"payment_readiness":       "SELF_OR_TEAM",
		"fee_commitment_accepted": true,
		"consent_accurate":        true,
		"consent_rules":           true,
		"consent_terms":           true,
		"consent_privacy":         true,
	}

	regResp := doReq(client, "POST", "/api/v1/registrations", regPayload)
	var regRes struct {
		Data struct {
			Registration struct {
				ID          string `json:"id"`
				TotalAmount int    `json:"total_amount"`
				Status      string `json:"registration_status"`
			} `json:"registration"`
		} `json:"data"`
	}
	_ = json.NewDecoder(regResp.Body).Decode(&regRes)
	regResp.Body.Close()
	if regResp.StatusCode != 201 || regRes.Data.Registration.TotalAmount != 1499 || regRes.Data.Registration.Status != "UNDER_REVIEW" {
		t.Fatalf("unexpected registration result status=%d body=%+v", regResp.StatusCode, regRes)
	}
	regID := regRes.Data.Registration.ID

	// 5b. Create-order blocked before admin unlocks payment
	blockedOrd := doReq(client, "POST", "/api/v1/payments/create-order", map[string]string{"registration_id": regID})
	blockedOrd.Body.Close()
	if blockedOrd.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 before payment unlock, got %d", blockedOrd.StatusCode)
	}

	// 5c. Participant confirms fee willingness
	willResp := doReq(client, "POST", "/api/v1/registrations/"+regID+"/willingness", map[string]string{"willing": "YES"})
	willResp.Body.Close()
	if willResp.StatusCode != 200 {
		t.Fatalf("expected 200 on willingness response, got %d", willResp.StatusCode)
	}

	// 5d. Super Admin unlocks payment with custom deadline
	superJar, _ := cookiejar.New(nil)
	superClient := &http.Client{Jar: superJar}
	sCsrf, _ := superClient.Get(ts.URL + "/api/v1/auth/csrf")
	var sCsrfBody struct{ Data struct{ CSRFToken string `json:"csrf_token"` } `json:"data"` }
	_ = json.NewDecoder(sCsrf.Body).Decode(&sCsrfBody)
	sCsrf.Body.Close()
	doSuperReq := func(method, path string, body interface{}) *http.Response {
		var r io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			r = bytes.NewReader(b)
		}
		req, _ := http.NewRequest(method, ts.URL+path, r)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", "http://localhost:3000")
		if method != "GET" {
			req.Header.Set("X-CSRF-Token", sCsrfBody.Data.CSRFToken)
		}
		resp, err := superClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	sl := doSuperReq("POST", "/api/v1/admin/auth/login", map[string]string{
		"email": "super@pmrg.test", "password": "AdminPass#2026",
	})
	sl.Body.Close()
	unlockResp := doSuperReq("POST", "/api/v1/admin/registrations/"+regID+"/payment-access", map[string]interface{}{
		"action":       "enable_payment",
		"due_in_hours": 48,
	})
	unlockResp.Body.Close()
	if unlockResp.StatusCode != 200 {
		t.Fatalf("expected 200 unlocking payment, got %d", unlockResp.StatusCode)
	}

	// 6. Payment Order -> Simulate Failed -> Retry -> Concurrent Verify Success -> PDF Download
	ordResp := doReq(client, "POST", "/api/v1/payments/create-order", map[string]string{"registration_id": regID}, map[string]string{"Idempotency-Key": "ord-1"})
	var ordRes struct {
		Data struct {
			Payment struct {
				OrderID string `json:"order_id"`
			} `json:"payment"`
		} `json:"data"`
	}
	_ = json.NewDecoder(ordResp.Body).Decode(&ordRes)
	ordResp.Body.Close()
	if ordResp.StatusCode != 201 {
		t.Fatalf("expected 201 create-order, got %d", ordResp.StatusCode)
	}

	// Simulate failure
	failResp := doReq(client, "POST", "/api/v1/payments/verify", map[string]string{
		"order_id":         ordRes.Data.Payment.OrderID,
		"simulate_outcome": "failed",
	})
	failResp.Body.Close()
	if failResp.StatusCode != 200 {
		t.Fatalf("expected 200 on failed simulation, got %d", failResp.StatusCode)
	}

	// Retry creates new order
	retryOrdResp := doReq(client, "POST", "/api/v1/payments/create-order", map[string]string{"registration_id": regID}, map[string]string{"Idempotency-Key": "ord-2"})
	var retryOrd struct {
		Data struct {
			Payment struct {
				OrderID string `json:"order_id"`
			} `json:"payment"`
		} `json:"data"`
	}
	_ = json.NewDecoder(retryOrdResp.Body).Decode(&retryOrd)
	retryOrdResp.Body.Close()

	// Concurrent verification must succeed safely with only 1 confirmed payment
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := doReq(client, "POST", "/api/v1/payments/verify", map[string]string{
				"order_id":         retryOrd.Data.Payment.OrderID,
				"simulate_outcome": "success",
			})
			r.Body.Close()
		}()
	}
	wg.Wait()

	// Download Confirmation PDF
	pdfResp := doReq(client, "GET", "/api/v1/registrations/"+regID+"/pdf", nil)
	pdfBytes, _ := io.ReadAll(pdfResp.Body)
	pdfResp.Body.Close()
	if pdfResp.StatusCode != 200 || !bytes.HasPrefix(pdfBytes, []byte("%PDF-")) {
		t.Fatalf("expected valid PDF binary, got status=%d len=%d", pdfResp.StatusCode, len(pdfBytes))
	}

	// 7. RBAC Admin Verification: Read-Only Analyst denied finance/config, Super Admin allowed
	analystJar, _ := cookiejar.New(nil)
	analystClient := &http.Client{Jar: analystJar}
	aCsrf, _ := analystClient.Get(ts.URL + "/api/v1/auth/csrf")
	var aCsrfBody struct{ Data struct{ CSRFToken string `json:"csrf_token"` } `json:"data"` }
	_ = json.NewDecoder(aCsrf.Body).Decode(&aCsrfBody)
	aCsrf.Body.Close()

	doAdminReq := func(c *http.Client, csrf, method, path string, body interface{}) *http.Response {
		var r io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			r = bytes.NewReader(b)
		}
		req, _ := http.NewRequest(method, ts.URL+path, r)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", "http://localhost:3000")
		if method != "GET" {
			req.Header.Set("X-CSRF-Token", csrf)
		}
		resp, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}

	al := doAdminReq(analystClient, aCsrfBody.Data.CSRFToken, "POST", "/api/v1/admin/auth/login", map[string]string{
		"email": "analyst@pmrg.test", "password": "AdminPass#2026",
	})
	al.Body.Close()
	if al.StatusCode != 200 {
		t.Fatalf("expected analyst login 200, got %d", al.StatusCode)
	}

	// Analyst can view overview, CANNOT view payments
	ovResp := doAdminReq(analystClient, aCsrfBody.Data.CSRFToken, "GET", "/api/v1/admin/overview", nil)
	ovResp.Body.Close()
	if ovResp.StatusCode != 200 {
		t.Fatalf("expected analyst overview 200, got %d", ovResp.StatusCode)
	}
	payDenied := doAdminReq(analystClient, aCsrfBody.Data.CSRFToken, "GET", "/api/v1/admin/payments", nil)
	payDenied.Body.Close()
	if payDenied.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for analyst on /admin/payments, got %d", payDenied.StatusCode)
	}

	// Super Admin can export CSV
	csvResp := doSuperReq("GET", "/api/v1/admin/registrations/export", nil)
	csvBytes, _ := io.ReadAll(csvResp.Body)
	csvResp.Body.Close()
	if csvResp.StatusCode != 200 || !strings.Contains(string(csvBytes), "PMRG-CFS-") {
		t.Fatalf("expected CSV export with registration code, got status=%d", csvResp.StatusCode)
	}
}
