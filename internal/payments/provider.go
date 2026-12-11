package payments

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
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

// CashfreeProvider implements the Cashfree PG v3 API adapter and HMAC webhook signature verification.
type CashfreeProvider struct {
	cfg    *config.Config
	client *http.Client
}

func NewCashfreeProvider(cfg *config.Config) *CashfreeProvider {
	return &CashfreeProvider{
		cfg:    cfg,
		client: &http.Client{Timeout: 15 * time.Second},
	}
}

func (c *CashfreeProvider) Name() string {
	return "cashfree"
}

func (c *CashfreeProvider) baseURL() string {
	if strings.EqualFold(strings.TrimSpace(c.cfg.CashfreeEnv), "production") || strings.EqualFold(strings.TrimSpace(c.cfg.CashfreeEnv), "prod") {
		return "https://api.cashfree.com/pg"
	}
	return "https://sandbox.cashfree.com/pg"
}

func (c *CashfreeProvider) doRequest(ctx context.Context, method, path string, payload interface{}) ([]byte, int, error) {
	if c.cfg.CashfreeAppID == "" || c.cfg.CashfreeSecretKey == "" {
		return nil, 0, errors.New("cashfree credentials are not configured")
	}
	var bodyReader io.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			return nil, 0, err
		}
		bodyReader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL()+path, bodyReader)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("x-client-id", c.cfg.CashfreeAppID)
	req.Header.Set("x-client-secret", c.cfg.CashfreeSecretKey)
	req.Header.Set("x-api-version", "2023-08-01")
	req.Header.Set("Accept", "application/json")
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, 0, fmt.Errorf("cashfree gateway unreachable: %w", err)
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, resp.StatusCode, err
	}
	return respBody, resp.StatusCode, nil
}

func sanitizePhoneForCashfree(raw string) string {
	var b strings.Builder
	for _, r := range raw {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	digits := b.String()
	if len(digits) > 10 && strings.HasPrefix(digits, "91") {
		digits = digits[len(digits)-10:]
	}
	if len(digits) < 10 {
		return "9999999999"
	}
	return digits
}

func (c *CashfreeProvider) CreateOrder(ctx context.Context, req OrderRequest) (*OrderResponse, error) {
	if c.cfg.CashfreeAppID == "" || c.cfg.CashfreeSecretKey == "" {
		return nil, errors.New("cashfree credentials are not configured")
	}
	currency := strings.TrimSpace(req.Currency)
	if currency == "" {
		currency = "INR"
	}
	returnURL := strings.TrimSpace(req.ReturnURL)
	if returnURL == "" && c.cfg.FrontendURL != "" {
		returnURL = strings.TrimRight(c.cfg.FrontendURL, "/") + "/dashboard?order_id=" + url.QueryEscape(req.OrderID)
	}
	custName := strings.TrimSpace(req.CustomerName)
	if custName == "" {
		custName = "Participant"
	}
	payload := map[string]interface{}{
		"order_id":       req.OrderID,
		"order_amount":   req.AmountINR,
		"order_currency": currency,
		"customer_details": map[string]interface{}{
			"customer_id":    req.CustomerID,
			"customer_name":  custName,
			"customer_email": req.CustomerEmail,
			"customer_phone": sanitizePhoneForCashfree(req.CustomerPhone),
		},
	}
	meta := map[string]string{}
	if returnURL != "" {
		meta["return_url"] = returnURL
	}
	if strings.TrimSpace(req.NotifyURL) != "" {
		meta["notify_url"] = strings.TrimSpace(req.NotifyURL)
	}
	if len(meta) > 0 {
		payload["order_meta"] = meta
	}

	raw, statusCode, err := c.doRequest(ctx, http.MethodPost, "/orders", payload)
	if err != nil {
		return nil, err
	}
	var parsed struct {
		CFOrderID        json.RawMessage `json:"cf_order_id"`
		OrderID          string          `json:"order_id"`
		PaymentSessionID string          `json:"payment_session_id"`
		OrderStatus      string          `json:"order_status"`
		Message          string          `json:"message"`
	}
	_ = json.Unmarshal(raw, &parsed)
	if statusCode < 200 || statusCode >= 300 || parsed.PaymentSessionID == "" {
		if parsed.Message != "" {
			return nil, fmt.Errorf("cashfree order creation failed: %s", parsed.Message)
		}
		return nil, fmt.Errorf("cashfree order creation failed (HTTP %d)", statusCode)
	}
	cfRef := strings.Trim(string(parsed.CFOrderID), `" `)
	return &OrderResponse{
		OrderID:           req.OrderID,
		Provider:          "cashfree",
		ProviderSessionID: parsed.PaymentSessionID,
		ProviderReference: cfRef,
		Status:            "CREATED",
	}, nil
}

func (c *CashfreeProvider) VerifyPayment(ctx context.Context, req VerificationRequest) (*VerificationResult, error) {
	return c.FetchOrderStatus(ctx, req.OrderID)
}

func (c *CashfreeProvider) FetchOrderStatus(ctx context.Context, orderID string) (*VerificationResult, error) {
	if c.cfg.CashfreeAppID == "" || c.cfg.CashfreeSecretKey == "" {
		return nil, errors.New("cashfree credentials are not configured")
	}
	orderPath := "/orders/" + url.PathEscape(strings.TrimSpace(orderID))
	rawOrder, statusCode, err := c.doRequest(ctx, http.MethodGet, orderPath, nil)
	if err != nil {
		return nil, err
	}
	var ord struct {
		CFOrderID   json.RawMessage `json:"cf_order_id"`
		OrderID     string          `json:"order_id"`
		OrderStatus string          `json:"order_status"`
		Message     string          `json:"message"`
	}
	_ = json.Unmarshal(rawOrder, &ord)
	if statusCode < 200 || statusCode >= 300 {
		if ord.Message != "" {
			return nil, fmt.Errorf("cashfree order status error: %s", ord.Message)
		}
		return nil, fmt.Errorf("cashfree order status error (HTTP %d)", statusCode)
	}

	rawPays, payCode, _ := c.doRequest(ctx, http.MethodGet, orderPath+"/payments", nil)
	var paymentsList []struct {
		CFPaymentID   json.RawMessage `json:"cf_payment_id"`
		PaymentStatus string          `json:"payment_status"`
		PaymentMsg    string          `json:"payment_message"`
	}
	if payCode >= 200 && payCode < 300 {
		_ = json.Unmarshal(rawPays, &paymentsList)
	}

	txID := ""
	failureReason := ""
	latestPayStatus := ""
	if len(paymentsList) > 0 {
		latest := paymentsList[0]
		for _, p := range paymentsList {
			if strings.EqualFold(p.PaymentStatus, "SUCCESS") {
				latest = p
				break
			}
		}
		txID = strings.Trim(string(latest.CFPaymentID), `" `)
		latestPayStatus = strings.ToUpper(strings.TrimSpace(latest.PaymentStatus))
		failureReason = latest.PaymentMsg
	}

	mapped := "PENDING"
	switch strings.ToUpper(strings.TrimSpace(ord.OrderStatus)) {
	case "PAID":
		mapped = "SUCCESS"
	case "EXPIRED":
		mapped = "EXPIRED"
	case "TERMINATED", "TERMINATION_REQUESTED", "CANCELLED":
		mapped = "CANCELLED"
	default:
		switch latestPayStatus {
		case "SUCCESS":
			mapped = "SUCCESS"
		case "FAILED":
			mapped = "FAILED"
		case "CANCELLED", "USER_DROPPED":
			mapped = "CANCELLED"
		default:
			mapped = "PENDING"
		}
	}

	return &VerificationResult{
		OrderID:           orderID,
		TransactionID:     txID,
		Provider:          "cashfree",
		ProviderReference: strings.Trim(string(ord.CFOrderID), `" `),
		Status:            mapped,
		FailureReason:     failureReason,
		RawPayload:        string(rawOrder),
	}, nil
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
