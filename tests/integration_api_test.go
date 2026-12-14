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
			"team_name":           "MedSync Squad",
			"primary_languages":   []string{"Go", "TypeScript"},
			"technical_skills":    []string{"Concurrency", "PostgreSQL"},
			"tech_stack":          []string{"Next.js", "Go"},
			"technical_interests": "Concurrency-safe dual-dispensary medicine reservation engine with audit logging.",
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
	if regResp.StatusCode != 201 || regRes.Data.Registration.TotalAmount != 1769 || regRes.Data.Registration.Status != "UNDER_REVIEW" {
		t.Fatalf("unexpected registration result status=%d body=%+v", regResp.StatusCode, regRes)
	}
	regID := regRes.Data.Registration.ID

	// Verify OTP-created leader account received backfilled full_name and phone from Step 3 registration
	meResp := doReq(client, "GET", "/api/v1/auth/me", nil)
	var meBody struct {
		Data struct {
			User struct {
				FullName string `json:"full_name"`
				Phone    string `json:"phone"`
			} `json:"user"`
		} `json:"data"`
	}
	_ = json.NewDecoder(meResp.Body).Decode(&meBody)
	meResp.Body.Close()
	if meResp.StatusCode != 200 || meBody.Data.User.FullName != "Aarav Leader" || meBody.Data.User.Phone != "+919876543210" {
		t.Fatalf("expected /auth/me profile backfilled from registration, got status=%d user=%+v", meResp.StatusCode, meBody.Data.User)
	}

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
			latestCSRF := sCsrfBody.Data.CSRFToken
			for _, ck := range superJar.Cookies(sCsrf.Request.URL) {
				if ck.Name == auth.CookieCSRF && ck.Value != "" {
					latestCSRF = ck.Value
				}
			}
			req.Header.Set("X-CSRF-Token", latestCSRF)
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

	// Super Admin can export CSV (including declarations, leader phone, profiles & financials)
	csvResp := doSuperReq("GET", "/api/v1/admin/registrations/export", nil)
	csvBytes, _ := io.ReadAll(csvResp.Body)
	csvResp.Body.Close()
	csvText := string(csvBytes)
	if csvResp.StatusCode != 200 || !strings.Contains(csvText, "PMRG-CFS-") {
		t.Fatalf("expected CSV export with registration code, got status=%d", csvResp.StatusCode)
	}
	for _, expectedHeader := range []string{
		"Leader Phone", "Team Members Details", "Initial Solution Approach",
		"Fee Commitment Accepted", "Consent Accurate", "Consent Rules",
		"Consent Terms", "Consent Privacy", "Consent Version", "Consent Accepted At (UTC)",
	} {
		if !strings.Contains(csvText, expectedHeader) {
			t.Fatalf("expected CSV export header %q to be present", expectedHeader)
		}
	}

	// 12. Per-challenge uniqueness + multi-challenge participation:
	// (a) Check-participants warns leader@test.in on the SAME challenge ("medicine") with Ref, while allowing a DIFFERENT challenge ("water")
	chkLeaderResp := doReq(client, "POST", "/api/v1/registrations/check-participants", map[string]interface{}{
		"challenge_slug": "medicine",
		"emails":         []string{"leader@test.in"},
	})
	var chkLeaderBody struct {
		Data struct {
			Conflicts []struct {
				Email          string `json:"email"`
				ConflictReason string `json:"conflict_reason"`
				Message        string `json:"message"`
			} `json:"conflicts"`
		} `json:"data"`
	}
	_ = json.NewDecoder(chkLeaderResp.Body).Decode(&chkLeaderBody)
	chkLeaderResp.Body.Close()
	if chkLeaderResp.StatusCode != 200 || len(chkLeaderBody.Data.Conflicts) != 1 || !strings.Contains(chkLeaderBody.Data.Conflicts[0].Message, "PMRG-CFS-") {
		t.Fatalf("expected conflict with registration code for leader@test.in on same challenge, got status=%d conflicts=%+v", chkLeaderResp.StatusCode, chkLeaderBody.Data.Conflicts)
	}

	chkOtherResp := doReq(client, "POST", "/api/v1/registrations/check-participants", map[string]interface{}{
		"challenge_slug": "water",
		"emails":         []string{"leader@test.in"},
	})
	var chkOtherBody struct {
		Data struct {
			Conflicts []struct {
				Email string `json:"email"`
			} `json:"conflicts"`
		} `json:"data"`
	}
	_ = json.NewDecoder(chkOtherResp.Body).Decode(&chkOtherBody)
	chkOtherResp.Body.Close()
	if chkOtherResp.StatusCode != 200 || len(chkOtherBody.Data.Conflicts) != 0 {
		t.Fatalf("expected 0 conflicts for leader@test.in on second challenge (water), got status=%d conflicts=%+v", chkOtherResp.StatusCode, chkOtherBody.Data.Conflicts)
	}

	// (b) Teammate meera@test.in cannot register a second time as Solo (and gets explicit participant email error)
	meeraJar, _ := cookiejar.New(nil)
	meeraClient := &http.Client{Jar: meeraJar}
	mCsrfResp, _ := meeraClient.Get(ts.URL + "/api/v1/auth/csrf")
	var mCsrf struct {
		Data struct {
			CSRFToken string `json:"csrf_token"`
		} `json:"data"`
	}
	_ = json.NewDecoder(mCsrfResp.Body).Decode(&mCsrf)
	mCsrfResp.Body.Close()
	doMeeraReq := func(method, path string, payload interface{}) *http.Response {
		var body io.Reader
		if payload != nil {
			b, _ := json.Marshal(payload)
			body = bytes.NewReader(b)
		}
		req, _ := http.NewRequest(method, ts.URL+path, body)
		req.Header.Set("Origin", "http://localhost:3000")
		req.Header.Set("Content-Type", "application/json")
		csrfVal := mCsrf.Data.CSRFToken
		for _, c := range meeraJar.Cookies(req.URL) {
			if c.Name == auth.CookieCSRF && c.Value != "" {
				csrfVal = c.Value
			}
		}
		req.Header.Set("X-CSRF-Token", csrfVal)
		resp, err := meeraClient.Do(req)
		if err != nil {
			t.Fatalf("meera req %s %s: %v", method, path, err)
		}
		return resp
	}
	mOtp := doMeeraReq("POST", "/api/v1/auth/send-otp", map[string]string{"email": "meera@test.in"})
	var mOtpData struct {
		Data struct {
			DevOTP string `json:"dev_otp"`
		} `json:"data"`
	}
	_ = json.NewDecoder(mOtp.Body).Decode(&mOtpData)
	mOtp.Body.Close()
	mv := doMeeraReq("POST", "/api/v1/auth/verify-otp", map[string]string{"email": "meera@test.in", "otp": mOtpData.Data.DevOTP})
	mv.Body.Close()

	soloPayload := map[string]interface{}{
		"registration_type": "solo",
		"challenge_slug":    "medicine",
		"team_info": map[string]interface{}{
			"primary_languages":   []string{"Go"},
			"technical_skills":    []string{"APIs"},
			"technical_interests": "Building an independent solo prototype for medicine availability checks across clinics.",
		},
		"participants": []map[string]interface{}{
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
				"is_team_leader":       true,
			},
		},
		"fee_commitment_accepted": true,
		"consent_accurate":        true,
		"consent_rules":           true,
		"consent_terms":           true,
		"consent_privacy":         true,
	}
	soloConflictResp := doMeeraReq("POST", "/api/v1/registrations", soloPayload)
	soloConflictBytes, _ := io.ReadAll(soloConflictResp.Body)
	soloConflictResp.Body.Close()
	if soloConflictResp.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(string(soloConflictBytes), "participants.0.email") {
		t.Fatalf("expected 422 participants.0.email conflict for meera@test.in registering solo after team membership, got status=%d body=%s", soloConflictResp.StatusCode, string(soloConflictBytes))
	}

	// 13. Controlled Multi-Challenge Participation (cap=2) & Problem-Wise Payment Traceability:
	// (a) Isolated drafts per challenge do not overwrite each other
	dWater := doMeeraReq("PUT", "/api/v1/registrations/draft", map[string]interface{}{
		"current_step": 3, "registration_type": "solo", "challenge_slug": "water", "payload": map[string]string{"track": "water"},
	})
	dWater.Body.Close()
	dReading := doMeeraReq("PUT", "/api/v1/registrations/draft", map[string]interface{}{
		"current_step": 4, "registration_type": "solo", "challenge_slug": "reading", "payload": map[string]string{"track": "reading"},
	})
	dReading.Body.Close()
	if dWater.StatusCode != 200 || dReading.StatusCode != 200 {
		t.Fatalf("expected 200 saving isolated drafts, got water=%d reading=%d", dWater.StatusCode, dReading.StatusCode)
	}
	getW := doMeeraReq("GET", "/api/v1/registrations/draft?challenge_slug=water", nil)
	getWBytes, _ := io.ReadAll(getW.Body)
	getW.Body.Close()
	if getW.StatusCode != 200 || !strings.Contains(string(getWBytes), `"track":"water"`) {
		t.Fatalf("expected isolated water draft, got status=%d body=%s", getW.StatusCode, string(getWBytes))
	}

	// (b) Meera registers & pays separately for 2nd challenge ("water")
	waterPayload := map[string]interface{}{
		"registration_type": "solo",
		"challenge_slug":    "water",
		"team_info":         soloPayload["team_info"],
		"participants":      soloPayload["participants"],
		"fee_commitment_accepted": true,
		"consent_accurate":        true,
		"consent_rules":           true,
		"consent_terms":           true,
		"consent_privacy":         true,
	}
	waterResp := doMeeraReq("POST", "/api/v1/registrations", waterPayload)
	var waterReg struct {
		Data struct {
			Registration struct {
				ID               string `json:"id"`
				RegistrationCode string `json:"registration_code"`
				ChallengeSlug    string `json:"challenge_slug"`
			} `json:"registration"`
		} `json:"data"`
	}
	_ = json.NewDecoder(waterResp.Body).Decode(&waterReg)
	waterResp.Body.Close()
	if waterResp.StatusCode != 201 || waterReg.Data.Registration.ChallengeSlug != "water" {
		t.Fatalf("expected 201 on second challenge (water), got status=%d body=%+v", waterResp.StatusCode, waterReg)
	}
	waterID := waterReg.Data.Registration.ID

	// Unlock & pay for water challenge
	wUnlock := doSuperReq("POST", "/api/v1/admin/registrations/"+waterID+"/payment-access", map[string]interface{}{
		"action": "enable_payment", "due_in_hours": 24,
	})
	wUnlock.Body.Close()
	wOrdResp := doMeeraReq("POST", "/api/v1/payments/create-order", map[string]string{"registration_id": waterID})
	var wOrdBody struct {
		Data struct {
			Payment struct {
				OrderID string `json:"order_id"`
			} `json:"payment"`
		} `json:"data"`
	}
	_ = json.NewDecoder(wOrdResp.Body).Decode(&wOrdBody)
	wOrdResp.Body.Close()
	if wOrdResp.StatusCode != 201 {
		t.Fatalf("expected 201 creating order for water registration, got %d", wOrdResp.StatusCode)
	}
	wVer := doMeeraReq("POST", "/api/v1/payments/verify", map[string]string{
		"order_id": wOrdBody.Data.Payment.OrderID, "simulate_outcome": "success",
	})
	wVer.Body.Close()
	if wVer.StatusCode != 200 {
		t.Fatalf("expected 200 verifying water payment, got %d", wVer.StatusCode)
	}

	// (c) Attempting a 3rd challenge ("reading") must be blocked by max_challenges_per_participant = 2
	readingPayload := map[string]interface{}{
		"registration_type": "solo",
		"challenge_slug":    "reading",
		"team_info":         soloPayload["team_info"],
		"participants":      soloPayload["participants"],
		"fee_commitment_accepted": true,
		"consent_accurate":        true,
		"consent_rules":           true,
		"consent_terms":           true,
		"consent_privacy":         true,
	}
	thirdResp := doMeeraReq("POST", "/api/v1/registrations", readingPayload)
	thirdBytes, _ := io.ReadAll(thirdResp.Body)
	thirdResp.Body.Close()
	if thirdResp.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 quota block on 3rd challenge when max=2, got status=%d body=%s", thirdResp.StatusCode, string(thirdBytes))
	}

	// (d) Admin Payments API returns challenge_slug/challenge_title and filters problem-wise
	adminPayWater := doSuperReq("GET", "/api/v1/admin/payments?challenge_slug=water&status=SUCCESS", nil)
	var adminPayBody struct {
		Data struct {
			Payments []struct {
				OrderID        string `json:"order_id"`
				ChallengeSlug  string `json:"challenge_slug"`
				ChallengeTitle string `json:"challenge_title"`
			} `json:"payments"`
		} `json:"data"`
	}
	_ = json.NewDecoder(adminPayWater.Body).Decode(&adminPayBody)
	adminPayWater.Body.Close()
	if adminPayWater.StatusCode != 200 || len(adminPayBody.Data.Payments) != 1 || adminPayBody.Data.Payments[0].ChallengeSlug != "water" || adminPayBody.Data.Payments[0].ChallengeTitle == "" {
		t.Fatalf("expected 1 filtered water payment with challenge_title, got status=%d body=%+v", adminPayWater.StatusCode, adminPayBody)
	}

	// 14. Admin Overview User Counts & Drill-Down Details API + Finance RBAC
	ovDetailUsers := doSuperReq("GET", "/api/v1/admin/overview/details?metric=registered-users", nil)
	var ovUsersBody struct {
		Data struct {
			Metric     string                   `json:"metric"`
			RecordKind string                   `json:"record_kind"`
			Total      int                      `json:"total"`
			Items      []map[string]interface{} `json:"items"`
		} `json:"data"`
	}
	_ = json.NewDecoder(ovDetailUsers.Body).Decode(&ovUsersBody)
	ovDetailUsers.Body.Close()
	if ovDetailUsers.StatusCode != 200 || ovUsersBody.Data.RecordKind != "users" || ovUsersBody.Data.Total < 2 {
		t.Fatalf("expected registered-users overview details with >=2 accounts, got status=%d body=%+v", ovDetailUsers.StatusCode, ovUsersBody)
	}

	ovDetailStudents := doSuperReq("GET", "/api/v1/admin/overview/details?metric=college-students", nil)
	var ovStudBody struct {
		Data struct {
			RecordKind string                   `json:"record_kind"`
			Total      int                      `json:"total"`
			Items      []map[string]interface{} `json:"items"`
		} `json:"data"`
	}
	_ = json.NewDecoder(ovDetailStudents.Body).Decode(&ovStudBody)
	ovDetailStudents.Body.Close()
	if ovDetailStudents.StatusCode != 200 || ovStudBody.Data.RecordKind != "participants" || ovStudBody.Data.Total < 1 {
		t.Fatalf("expected college-students overview details, got status=%d body=%+v", ovDetailStudents.StatusCode, ovStudBody)
	}

	// Analyst cannot read detailed payment order records via overview drilldown (403)
	analystRevDenied := doAdminReq(analystClient, aCsrfBody.Data.CSRFToken, "GET", "/api/v1/admin/overview/details?metric=verified-revenue", nil)
	analystRevDenied.Body.Close()
	if analystRevDenied.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for analyst on verified-revenue drilldown, got %d", analystRevDenied.StatusCode)
	}
}
