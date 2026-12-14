package tests

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/pmrg/code-for-society/backend/internal/config"
	"github.com/pmrg/code-for-society/backend/internal/payments"
)

func TestDummyPaymentProviderOutcomesAndProdGuard(t *testing.T) {
	devCfg := &config.Config{
		AppEnv:                "development",
		EnableDummyPaymentSim: true,
	}
	prov := payments.NewDummyProvider(devCfg)

	for _, tc := range []struct {
		outcome string
		want    string
	}{
		{"success", "SUCCESS"},
		{"failed", "FAILED"},
		{"cancelled", "CANCELLED"},
		{"pending", "PENDING"},
	} {
		res, err := prov.VerifyPayment(context.Background(), payments.VerificationRequest{
			OrderID:         "ORD-TEST-1",
			SimulateOutcome: tc.outcome,
		})
		if err != nil {
			t.Fatalf("outcome %s unexpected err: %v", tc.outcome, err)
		}
		if res.Status != tc.want {
			t.Fatalf("outcome %s: want %s, got %s", tc.outcome, tc.want, res.Status)
		}
	}

	prodCfg := &config.Config{
		AppEnv:                "production",
		PaymentProvider:       "cashfree",
		EnableDummyPaymentSim: false,
	}
	prodProv := payments.NewDummyProvider(prodCfg)
	if _, err := prodProv.VerifyPayment(context.Background(), payments.VerificationRequest{
		OrderID:         "ORD-PROD-1",
		SimulateOutcome: "success",
	}); err == nil {
		t.Fatal("expected dummy payment verification to fail in production with cashfree provider")
	}

	prodTestCfg := &config.Config{
		AppEnv:                "production",
		PaymentProvider:       "dummy",
		EnableDummyPaymentSim: true,
	}
	prodTestProv := payments.NewDummyProvider(prodTestCfg)
	res, err := prodTestProv.VerifyPayment(context.Background(), payments.VerificationRequest{
		OrderID:         "ORD-PROD-TEST-1",
		SimulateOutcome: "success",
	})
	if err != nil || res.Status != "SUCCESS" {
		t.Fatalf("expected explicit dummy mode in production to succeed, got res=%+v err=%v", res, err)
	}
}

func TestConfigLoadProductionAllowsExplicitDummyAndGuardsCashfree(t *testing.T) {
	baseEnv := map[string]string{
		"APP_ENV":                         "production",
		"PORT":                            "8080",
		"LOG_LEVEL":                       "info",
		"DATABASE_URL":                    "postgres://user:pass@db.example.com:5432/app?sslmode=require",
		"DB_MAX_OPEN_CONNS":               "25",
		"DB_MAX_IDLE_CONNS":               "10",
		"DB_CONN_MAX_LIFETIME_MINUTES":    "15",
		"REDIS_URL":                       "redis://:secret@redis.example.com:6379/0",
		"JWT_ACCESS_SECRET":               "prod-jwt-secret-key-at-least-32-chars-long",
		"JWT_ACCESS_TTL_MINUTES":          "15",
		"REFRESH_TOKEN_TTL_HOURS":         "168",
		"CSRF_SECRET":                     "prod-csrf-secret-key-at-least-32-chars-long",
		"COOKIE_SECURE":                   "true",
		"COOKIE_SAMESITE":                 "lax",
		"FRONTEND_URL":                    "https://challenge.pmrgsolution.com",
		"BACKEND_PUBLIC_URL":              "https://api.challenge.pmrgsolution.com",
		"ALLOWED_ORIGINS":                 "https://challenge.pmrgsolution.com",
		"EMAIL_PROVIDER":                  "smtp",
		"SMTP_HOST":                       "smtp.example.com",
		"SMTP_PORT":                       "587",
		"SMTP_USERNAME":                   "mailer@pmrgsolution.com",
		"SMTP_PASSWORD":                   "strong-smtp-password",
		"SMTP_FROM_EMAIL":                 "mailer@pmrgsolution.com",
		"BOOTSTRAP_ADMIN_EMAIL":           "admin@pmrgsolution.com",
		"BOOTSTRAP_ADMIN_PASSWORD":        "SuperStrongAdmin#2026",
		"DRAFT_EXPIRY_HOURS":              "72",
		"OTP_TTL_MINUTES":                 "10",
		"OTP_MAX_ATTEMPTS":                "5",
		"OTP_RESEND_COOLDOWN_SECONDS":     "60",
		"PAYMENT_PROVIDER":                "dummy",
		"ENABLE_DUMMY_PAYMENT_SIMULATION": "true",
		"CASHFREE_ENV":                    "",
		"CASHFREE_APP_ID":                 "",
		"CASHFREE_SECRET_KEY":             "",
		"CASHFREE_WEBHOOK_SECRET":         "",
	}
	for k, v := range baseEnv {
		t.Setenv(k, v)
	}

	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("expected production config with explicit dummy provider to load, got err=%v", err)
	}
	if cfg.PaymentProvider != "dummy" || !cfg.EnableDummyPaymentSim {
		t.Fatalf("unexpected dummy payment config: %+v", cfg)
	}

	// Switching to cashfree without credentials must fail cleanly.
	t.Setenv("PAYMENT_PROVIDER", "cashfree")
	t.Setenv("ENABLE_DUMMY_PAYMENT_SIMULATION", "false")
	if _, err := config.Load(); err == nil {
		t.Fatal("expected production config with cashfree and empty keys to fail")
	}

	// Setting Cashfree credentials without touching code succeeds.
	t.Setenv("CASHFREE_ENV", "production")
	t.Setenv("CASHFREE_APP_ID", "cf_live_app_id")
	t.Setenv("CASHFREE_SECRET_KEY", "cf_live_secret_key")
	t.Setenv("CASHFREE_WEBHOOK_SECRET", "cf_live_webhook_secret")
	cfgCF, err := config.Load()
	if err != nil {
		t.Fatalf("expected production config with cashfree keys to load, got err=%v", err)
	}
	if cfgCF.PaymentProvider != "cashfree" || cfgCF.EnableDummyPaymentSim {
		t.Fatalf("unexpected cashfree config: %+v", cfgCF)
	}
}

func TestCashfreeWebhookSignatureVerification(t *testing.T) {
	secret := "cashfree-webhook-secret-123"
	cfg := &config.Config{
		CashfreeWebhookSecret: secret,
	}
	cf := payments.NewCashfreeProvider(cfg)

	ts := strconv.FormatInt(time.Now().Unix(), 10)
	body := []byte(`{"data":{"order":{"order_id":"ORD-CF-1","order_amount":1499,"order_currency":"INR"},"payment":{"cf_payment_id":"CF999","payment_status":"SUCCESS","payment_message":"Transaction Successful"}}}`)

	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(ts))
	mac.Write(body)
	sig := base64.StdEncoding.EncodeToString(mac.Sum(nil))

	evt, err := cf.VerifyWebhookSignature(map[string]string{
		"x-webhook-timestamp": ts,
		"x-webhook-signature": sig,
	}, body)
	if err != nil {
		t.Fatalf("expected valid webhook signature, got err: %v", err)
	}
	if evt.OrderID != "ORD-CF-1" || evt.Status != "SUCCESS" || evt.AmountINR != 1499 {
		t.Fatalf("unexpected webhook event: %+v", evt)
	}

	if _, err := cf.VerifyWebhookSignature(map[string]string{
		"x-webhook-timestamp": ts,
		"x-webhook-signature": "invalid-sig",
	}, body); err == nil {
		t.Fatal("expected invalid signature to be rejected")
	}

	// Stale timestamp must be rejected to prevent replay attacks
	staleTS := "1700000000"
	staleMac := hmac.New(sha256.New, []byte(secret))
	staleMac.Write([]byte(staleTS))
	staleMac.Write(body)
	staleSig := base64.StdEncoding.EncodeToString(staleMac.Sum(nil))
	if _, err := cf.VerifyWebhookSignature(map[string]string{
		"x-webhook-timestamp": staleTS,
		"x-webhook-signature": staleSig,
	}, body); err == nil {
		t.Fatal("expected stale webhook timestamp to be rejected")
	}

	// Cashfree v2023-08-01 often sends numeric cf_payment_id and order_amount decimals.
	numericBody := []byte(`{"type":"PAYMENT_SUCCESS_WEBHOOK","data":{"order":{"order_id":"ORD-CF-NUM","order_amount":1499.00,"order_currency":"INR","order_status":"PAID"},"payment":{"cf_payment_id":50012345678,"payment_status":"SUCCESS","payment_message":"Success"}}}`)
	numMac := hmac.New(sha256.New, []byte(secret))
	numMac.Write([]byte(ts))
	numMac.Write(numericBody)
	numSig := base64.StdEncoding.EncodeToString(numMac.Sum(nil))
	numEvt, err := cf.VerifyWebhookSignature(map[string]string{
		"x-webhook-timestamp": ts,
		"x-webhook-signature": numSig,
	}, numericBody)
	if err != nil {
		t.Fatalf("expected numeric cf_payment_id webhook to succeed, got err: %v", err)
	}
	if numEvt.TransactionID != "50012345678" || numEvt.AmountINR != 1499 || numEvt.Status != "SUCCESS" {
		t.Fatalf("unexpected numeric webhook event: %+v", numEvt)
	}

	signAt := func(tsVal string, payload []byte) map[string]string {
		m := hmac.New(sha256.New, []byte(secret))
		m.Write([]byte(tsVal))
		m.Write(payload)
		return map[string]string{
			"x-webhook-timestamp": tsVal,
			"x-webhook-signature": base64.StdEncoding.EncodeToString(m.Sum(nil)),
		}
	}

	// ORDER_EXPIRED webhook without nested payment object must map to EXPIRED.
	expiredBody := []byte(`{"type":"ORDER_EXPIRED","data":{"order":{"order_id":"ORD-CF-EXP","order_amount":999,"order_currency":"INR","order_status":"EXPIRED"}}}`)
	expEvt, err := cf.VerifyWebhookSignature(signAt(ts, expiredBody), expiredBody)
	if err != nil {
		t.Fatalf("expected ORDER_EXPIRED webhook to succeed, got err: %v", err)
	}
	if expEvt.Status != "EXPIRED" || expEvt.AmountINR != 999 || expEvt.Fingerprint == "" || expEvt.SignedAt == nil {
		t.Fatalf("unexpected ORDER_EXPIRED webhook event: %+v", expEvt)
	}

	// REFUND_STATUS_WEBHOOK must parse numeric cf_refund_id/cf_payment_id and map SUCCESS -> REFUNDED.
	refundBody := []byte(`{"type":"REFUND_STATUS_WEBHOOK","data":{"order":{"order_id":"ORD-CF-1","order_amount":1499,"order_currency":"INR"},"refund":{"order_id":"ORD-CF-1","refund_id":"REF-101","cf_refund_id":77001,"cf_payment_id":500123,"refund_amount":1499.00,"refund_currency":"INR","refund_status":"SUCCESS","refund_note":"Cohort cancelled"}}}`)
	refEvt, err := cf.VerifyWebhookSignature(signAt(ts, refundBody), refundBody)
	if err != nil {
		t.Fatalf("expected REFUND_STATUS_WEBHOOK to succeed, got err: %v", err)
	}
	if refEvt.Status != "REFUNDED" || refEvt.RefundID != "REF-101" || refEvt.RefundAmountINR != 1499 || refEvt.ProviderReference != "77001" {
		t.Fatalf("unexpected REFUND_STATUS_WEBHOOK event: %+v", refEvt)
	}

	// Future timestamp beyond 1m skew must be rejected.
	futureTS := strconv.FormatInt(time.Now().Add(2*time.Minute).Unix(), 10)
	if _, err := cf.VerifyWebhookSignature(signAt(futureTS, body), body); err == nil {
		t.Fatal("expected future webhook timestamp beyond 1m to be rejected")
	}
}

func TestCashfreeHTTPOrderFetchAndRefundContracts(t *testing.T) {
	const orderID = "ORD-PMRG-1001"
	const refundID = "REF-PMRG-1001"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-api-version") != "2023-08-01" ||
			r.Header.Get("x-client-id") != "cf_test_id" ||
			r.Header.Get("x-client-secret") != "cf_test_secret" {
			t.Errorf("missing Cashfree auth/version headers on %s %s", r.Method, r.URL.Path)
		}
		switch r.Method + " " + r.URL.Path {
		case "POST /orders":
			body, _ := io.ReadAll(r.Body)
			if r.Header.Get("x-idempotency-key") != orderID || r.Header.Get("x-request-id") != orderID {
				t.Errorf("expected x-idempotency-key and x-request-id = %s", orderID)
			}
			s := string(body)
			if !strings.Contains(s, `"order_expiry_time"`) || !strings.Contains(s, `"notify_url":"https://api.example.test/api/v1/payments/webhook"`) {
				t.Errorf("expected order_expiry_time and notify_url in payload: %s", s)
			}
			fmt.Fprintf(w, `{"order_id":%q,"cf_order_id":998877,"order_amount":1499,"order_currency":"INR","order_status":"ACTIVE","payment_session_id":"session_test_abc"}`, orderID)
		case "GET /orders/" + orderID:
			fmt.Fprintf(w, `{"order_id":%q,"cf_order_id":"998877","order_amount":1499.00,"order_currency":"INR","order_status":"PAID"}`, orderID)
		case "GET /orders/" + orderID + "/payments":
			fmt.Fprintf(w, `[{"cf_payment_id":500987654,"payment_status":"SUCCESS","payment_message":"Completed","payment_completion_time":"2026-12-13T05:30:00Z"}]`)
		case "POST /orders/" + orderID + "/refunds":
			if r.Header.Get("x-idempotency-key") != refundID {
				t.Errorf("expected refund x-idempotency-key = %s", refundID)
			}
			fmt.Fprintf(w, `{"order_id":%q,"refund_id":%q,"cf_refund_id":880011,"refund_amount":1499.00,"refund_currency":"INR","refund_status":"PENDING","status_description":"Queued"}`, orderID, refundID)
		case "GET /orders/" + orderID + "/refunds/" + refundID:
			fmt.Fprintf(w, `{"order_id":%q,"refund_id":%q,"cf_refund_id":"880011","refund_amount":1499.00,"refund_currency":"INR","refund_status":"SUCCESS","status_description":"Processed"}`, orderID, refundID)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cfg := &config.Config{
		CashfreeAppID:     "cf_test_id",
		CashfreeSecretKey: "cf_test_secret",
		FrontendURL:       "https://app.example.test",
	}
	cf := payments.NewCashfreeProviderWithBaseURL(cfg, srv.URL, srv.Client())
	exp := time.Now().UTC().Add(2 * time.Hour)

	ord, err := cf.CreateOrder(context.Background(), payments.OrderRequest{
		OrderID:         orderID,
		AmountINR:       1499,
		Currency:        "INR",
		CustomerID:      "cust-1",
		CustomerName:    "Pamir Nayak",
		CustomerEmail:   "pamir@example.test",
		CustomerPhone:   "+91 9876543210",
		NotifyURL:       "https://api.example.test/api/v1/payments/webhook",
		OrderExpiryTime: &exp,
	})
	if err != nil {
		t.Fatalf("CreateOrder failed: %v", err)
	}
	if ord.ProviderSessionID != "session_test_abc" || ord.ProviderReference != "998877" {
		t.Fatalf("unexpected CreateOrder response: %+v", ord)
	}

	ver, err := cf.FetchOrderStatus(context.Background(), orderID)
	if err != nil {
		t.Fatalf("FetchOrderStatus failed: %v", err)
	}
	if ver.Status != "SUCCESS" || ver.TransactionID != "500987654" || ver.AmountINR != 1499 || ver.CompletedAt == nil {
		t.Fatalf("unexpected FetchOrderStatus result: %+v", ver)
	}

	refCreate, err := cf.CreateRefund(context.Background(), payments.RefundRequest{
		OrderID:   orderID,
		RefundID:  refundID,
		AmountINR: 1499,
		Reason:    "Requested cancellation",
	})
	if err != nil || refCreate.Status != "PENDING" || refCreate.ProviderReference != "880011" {
		t.Fatalf("unexpected CreateRefund result: %+v, err=%v", refCreate, err)
	}

	refFetch, err := cf.FetchRefundStatus(context.Background(), orderID, refundID)
	if err != nil || refFetch.Status != "REFUNDED" || refFetch.AmountINR != 1499 {
		t.Fatalf("unexpected FetchRefundStatus result: %+v, err=%v", refFetch, err)
	}
}
