package tests

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"strconv"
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
		EnableDummyPaymentSim: false,
	}
	prodProv := payments.NewDummyProvider(prodCfg)
	if _, err := prodProv.VerifyPayment(context.Background(), payments.VerificationRequest{
		OrderID:         "ORD-PROD-1",
		SimulateOutcome: "success",
	}); err == nil {
		t.Fatal("expected dummy payment verification to fail in production")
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
}
