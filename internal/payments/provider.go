package payments

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/pmrg/code-for-society/backend/internal/config"
)

type OrderRequest struct {
	OrderID       string `json:"order_id"`
	AmountINR     int    `json:"amount_inr"`
	Currency      string `json:"currency"`
	CustomerID    string `json:"customer_id"`
	CustomerName  string `json:"customer_name"`
	CustomerEmail string `json:"customer_email"`
	CustomerPhone string `json:"customer_phone"`
	ReturnURL     string `json:"return_url"`
	NotifyURL     string `json:"notify_url"`
}

type OrderResponse struct {
	OrderID           string `json:"order_id"`
	Provider          string `json:"provider"`
	ProviderSessionID string `json:"provider_session_id"`
	ProviderReference string `json:"provider_reference"`
	PaymentURL        string `json:"payment_url,omitempty"`
	Status            string `json:"status"`
}

type VerificationRequest struct {
	OrderID         string `json:"order_id"`
	TransactionID   string `json:"transaction_id"`
	SimulateOutcome string `json:"simulate_outcome,omitempty"` // dev-only: success, failed, cancelled, pending
}

type VerificationResult struct {
	OrderID           string `json:"order_id"`
	TransactionID     string `json:"transaction_id"`
	Provider          string `json:"provider"`
	ProviderReference string `json:"provider_reference"`
	Status            string `json:"status"` // CREATED, PENDING, SUCCESS, FAILED, CANCELLED
	FailureReason     string `json:"failure_reason,omitempty"`
	RawPayload        string `json:"raw_payload"`
}

type WebhookEvent struct {
	OrderID           string `json:"order_id"`
	TransactionID     string `json:"transaction_id"`
	ProviderReference string `json:"provider_reference"`
	Status            string `json:"status"`
	AmountINR         int    `json:"amount_inr"`
	Currency          string `json:"currency"`
	FailureReason     string `json:"failure_reason,omitempty"`
}

// Provider defines the provider-independent payment abstraction used by Dummy and Cashfree.
type Provider interface {
	Name() string
	CreateOrder(ctx context.Context, req OrderRequest) (*OrderResponse, error)
	VerifyPayment(ctx context.Context, req VerificationRequest) (*VerificationResult, error)
	FetchOrderStatus(ctx context.Context, orderID string) (*VerificationResult, error)
	VerifyWebhookSignature(headers map[string]string, body []byte) (*WebhookEvent, error)
}

func NewProvider(cfg *config.Config) (Provider, error) {
	switch strings.ToLower(cfg.PaymentProvider) {
	case "cashfree":
		return NewCashfreeProvider(cfg), nil
	case "dummy", "":
		return NewDummyProvider(cfg), nil
	default:
		return nil, fmt.Errorf("unsupported payment provider: %s", cfg.PaymentProvider)
	}
}

// DummyProvider implements the full PaymentProvider interface for development & staging verification.
type DummyProvider struct {
	cfg *config.Config
}

func NewDummyProvider(cfg *config.Config) *DummyProvider {
	return &DummyProvider{cfg: cfg}
}

func (d *DummyProvider) Name() string {
	return "dummy"
}

func (d *DummyProvider) CreateOrder(ctx context.Context, req OrderRequest) (*OrderResponse, error) {
	sessID := "dummy_sess_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:16]
	ref := "DUMMY_REF_" + strings.ToUpper(strings.ReplaceAll(uuid.NewString(), "-", "")[:10])
	return &OrderResponse{
		OrderID:           req.OrderID,
		Provider:          "dummy",
		ProviderSessionID: sessID,
		ProviderReference: ref,
		Status:            "CREATED",
	}, nil
}

func (d *DummyProvider) VerifyPayment(ctx context.Context, req VerificationRequest) (*VerificationResult, error) {
	if !d.cfg.EnableDummyPaymentSim || d.cfg.IsProduction() {
		return nil, errors.New("dummy payment simulation is disabled in this environment")
	}

	outcome := strings.ToLower(strings.TrimSpace(req.SimulateOutcome))
	if outcome == "" {
		outcome = "success"
	}

	txID := req.TransactionID
	if txID == "" {
		txID = fmt.Sprintf("DUMMY_TXN_%d_%s", time.Now().UTC().Unix(), strings.ToUpper(uuid.NewString()[:6]))
	}
	ref := "DUMMY_PG_" + strings.ToUpper(uuid.NewString()[:8])

	res := &VerificationResult{
		OrderID:           req.OrderID,
		TransactionID:     txID,
		Provider:          "dummy",
		ProviderReference: ref,
	}

	switch outcome {
	case "success":
		res.Status = "SUCCESS"
	case "failed":
		res.Status = "FAILED"
		res.FailureReason = "Simulated payment failure (insufficient balance / declined)."
	case "cancelled":
		res.Status = "CANCELLED"
		res.FailureReason = "Payment was cancelled by the user."
	case "pending":
		res.Status = "PENDING"
		res.FailureReason = "Payment is awaiting confirmation from bank/UPI."
	default:
		return nil, fmt.Errorf("invalid dummy simulation outcome: %s", outcome)
	}

	raw, _ := json.Marshal(res)
	res.RawPayload = string(raw)
	return res, nil
}

func (d *DummyProvider) FetchOrderStatus(ctx context.Context, orderID string) (*VerificationResult, error) {
	return &VerificationResult{
		OrderID:  orderID,
		Provider: "dummy",
		Status:   "PENDING",
	}, nil
}

func (d *DummyProvider) VerifyWebhookSignature(headers map[string]string, body []byte) (*WebhookEvent, error) {
	if d.cfg.IsProduction() || !d.cfg.EnableDummyPaymentSim {
		return nil, errors.New("dummy webhook disabled in production")
	}
	var evt WebhookEvent
	if err := json.Unmarshal(body, &evt); err != nil {
		return nil, err
	}
	if evt.OrderID == "" {
		return nil, errors.New("missing order_id in dummy webhook")
	}
	return &evt, nil
}

// CashfreeProvider implements the Cashfree-ready payment interface and HMAC webhook signature verification.
type CashfreeProvider struct {
	cfg *config.Config
}

func NewCashfreeProvider(cfg *config.Config) *CashfreeProvider {
	return &CashfreeProvider{cfg: cfg}
}

func (c *CashfreeProvider) Name() string {
	return "cashfree"
}

func (c *CashfreeProvider) CreateOrder(ctx context.Context, req OrderRequest) (*OrderResponse, error) {
	if c.cfg.CashfreeAppID == "" || c.cfg.CashfreeSecretKey == "" {
		return nil, errors.New("cashfree credentials are not configured")
	}
	// Ready for Cashfree PG v3 /pg/orders API call using c.cfg.CashfreeAppID & c.cfg.CashfreeSecretKey.
	return nil, errors.New("cashfree live HTTP adapter requires configured Cashfree merchant credentials and sandbox/prod API activation")
}

func (c *CashfreeProvider) VerifyPayment(ctx context.Context, req VerificationRequest) (*VerificationResult, error) {
	if c.cfg.CashfreeAppID == "" || c.cfg.CashfreeSecretKey == "" {
		return nil, errors.New("cashfree credentials are not configured")
	}
	return nil, errors.New("cashfree verification uses trusted server-side order fetch (/pg/orders/{order_id})")
}

func (c *CashfreeProvider) FetchOrderStatus(ctx context.Context, orderID string) (*VerificationResult, error) {
	if c.cfg.CashfreeAppID == "" || c.cfg.CashfreeSecretKey == "" {
		return nil, errors.New("cashfree credentials are not configured")
	}
	return nil, errors.New("cashfree order fetch requires live merchant credentials")
}

// VerifyWebhookSignature verifies Cashfree x-webhook-signature = base64(HMAC-SHA256(timestamp + rawBody, webhookSecret)).
func (c *CashfreeProvider) VerifyWebhookSignature(headers map[string]string, body []byte) (*WebhookEvent, error) {
	secret := c.cfg.CashfreeWebhookSecret
	if secret == "" {
		secret = c.cfg.CashfreeSecretKey
	}
	if secret == "" {
		return nil, errors.New("cashfree webhook secret not configured")
	}

	ts := headers["x-webhook-timestamp"]
	sig := headers["x-webhook-signature"]
	if ts == "" || sig == "" {
		return nil, errors.New("missing cashfree webhook signature headers")
	}

	if err := verifyWebhookTimestampFresh(ts, 5*time.Minute); err != nil {
		return nil, err
	}

	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(ts))
	mac.Write(body)
	expectedSig := base64.StdEncoding.EncodeToString(mac.Sum(nil))

	if !hmac.Equal([]byte(sig), []byte(expectedSig)) {
		return nil, errors.New("invalid cashfree webhook signature")
	}

	var payload struct {
		Data struct {
			Order struct {
				OrderID       string  `json:"order_id"`
				OrderAmount   float64 `json:"order_amount"`
				OrderCurrency string  `json:"order_currency"`
			} `json:"order"`
			Payment struct {
				CFPaymentID   string `json:"cf_payment_id"`
				PaymentStatus string `json:"payment_status"`
				PaymentMessage string `json:"payment_message"`
			} `json:"payment"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, err
	}

	status := strings.ToUpper(payload.Data.Payment.PaymentStatus)
	switch status {
	case "SUCCESS":
		status = "SUCCESS"
	case "FAILED":
		status = "FAILED"
	case "USER_DROPPED", "CANCELLED":
		status = "CANCELLED"
	default:
		status = "PENDING"
	}

	return &WebhookEvent{
		OrderID:           payload.Data.Order.OrderID,
		TransactionID:     payload.Data.Payment.CFPaymentID,
		ProviderReference: payload.Data.Payment.CFPaymentID,
		Status:            status,
		AmountINR:         int(payload.Data.Order.OrderAmount),
		Currency:          payload.Data.Order.OrderCurrency,
		FailureReason:     payload.Data.Payment.PaymentMessage,
	}, nil
}

func verifyWebhookTimestampFresh(rawTS string, maxSkew time.Duration) error {
	trimmed := strings.TrimSpace(rawTS)
	var tsTime time.Time
	if n, err := strconv.ParseInt(trimmed, 10, 64); err == nil {
		if n > 1e12 {
			tsTime = time.UnixMilli(n)
		} else {
			tsTime = time.Unix(n, 0)
		}
	} else if parsed, err := time.Parse(time.RFC3339, trimmed); err == nil {
		tsTime = parsed
	} else {
		return errors.New("invalid webhook timestamp format")
	}

	skew := time.Since(tsTime)
	if skew < 0 {
		skew = -skew
	}
	if skew > maxSkew {
		return errors.New("stale webhook timestamp (possible replay attack)")
	}
	return nil
}
