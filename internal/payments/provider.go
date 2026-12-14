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
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/pmrg/code-for-society/backend/internal/config"
)

type OrderRequest struct {
	OrderID         string            `json:"order_id"`
	AmountINR       int               `json:"amount_inr"`
	Currency        string            `json:"currency"`
	CustomerID      string            `json:"customer_id"`
	CustomerName    string            `json:"customer_name"`
	CustomerEmail   string            `json:"customer_email"`
	CustomerPhone   string            `json:"customer_phone"`
	OrderNote       string            `json:"order_note,omitempty"`
	OrderTags       map[string]string `json:"order_tags,omitempty"`
	ReturnURL       string            `json:"return_url"`
	NotifyURL       string            `json:"notify_url"`
	OrderExpiryTime *time.Time        `json:"order_expiry_time,omitempty"`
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
	OrderID           string     `json:"order_id"`
	TransactionID     string     `json:"transaction_id"`
	Provider          string     `json:"provider"`
	ProviderReference string     `json:"provider_reference"`
	Status            string     `json:"status"` // CREATED, PENDING, SUCCESS, FAILED, CANCELLED, EXPIRED
	AmountINR         int        `json:"amount_inr,omitempty"`
	Currency          string     `json:"currency,omitempty"`
	CompletedAt       *time.Time `json:"completed_at,omitempty"`
	FailureReason     string     `json:"failure_reason,omitempty"`
	RawPayload        string     `json:"raw_payload"`
}

type WebhookEvent struct {
	OrderID           string     `json:"order_id"`
	TransactionID     string     `json:"transaction_id"`
	ProviderReference string     `json:"provider_reference"`
	Status            string     `json:"status"`
	AmountINR         int        `json:"amount_inr"`
	Currency          string     `json:"currency"`
	EventType         string     `json:"event_type,omitempty"`
	RefundID          string     `json:"refund_id,omitempty"`
	RefundAmountINR   int        `json:"refund_amount_inr,omitempty"`
	Fingerprint       string     `json:"fingerprint,omitempty"`
	SignedAt          *time.Time `json:"signed_at,omitempty"`
	FailureReason     string     `json:"failure_reason,omitempty"`
}

type RefundRequest struct {
	OrderID   string `json:"order_id"`
	RefundID  string `json:"refund_id"`
	AmountINR int    `json:"amount_inr"`
	Reason    string `json:"reason"`
}

type RefundResult struct {
	OrderID           string `json:"order_id"`
	RefundID          string `json:"refund_id"`
	ProviderReference string `json:"provider_reference"`
	Status            string `json:"status"` // PENDING, REFUNDED, FAILED, CANCELLED
	AmountINR         int    `json:"amount_inr"`
	Currency          string `json:"currency"`
	FailureReason     string `json:"failure_reason,omitempty"`
	RawPayload        string `json:"raw_payload"`
}

// Provider defines the provider-independent payment abstraction used by Dummy and Cashfree.
type Provider interface {
	Name() string
	CreateOrder(ctx context.Context, req OrderRequest) (*OrderResponse, error)
	VerifyPayment(ctx context.Context, req VerificationRequest) (*VerificationResult, error)
	FetchOrderStatus(ctx context.Context, orderID string) (*VerificationResult, error)
	CreateRefund(ctx context.Context, req RefundRequest) (*RefundResult, error)
	FetchRefundStatus(ctx context.Context, orderID, refundID string) (*RefundResult, error)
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

func (d *DummyProvider) isSimulationEnabled() bool {
	if !d.cfg.EnableDummyPaymentSim {
		return false
	}
	return !d.cfg.IsProduction() || strings.EqualFold(strings.TrimSpace(d.cfg.PaymentProvider), "dummy")
}

func (d *DummyProvider) VerifyPayment(ctx context.Context, req VerificationRequest) (*VerificationResult, error) {
	if !d.isSimulationEnabled() {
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
	if !d.isSimulationEnabled() {
		return nil, errors.New("dummy webhook disabled in this environment")
	}
	var evt WebhookEvent
	if err := json.Unmarshal(body, &evt); err != nil {
		return nil, err
	}
	if evt.OrderID == "" {
		return nil, errors.New("missing order_id in dummy webhook")
	}
	if evt.Fingerprint == "" {
		evt.Fingerprint = fmt.Sprintf("%x", sha256.Sum256(body))
	}
	now := time.Now().UTC()
	evt.SignedAt = &now
	return &evt, nil
}

func (d *DummyProvider) CreateRefund(ctx context.Context, req RefundRequest) (*RefundResult, error) {
	if !d.isSimulationEnabled() {
		return nil, errors.New("dummy refund simulation is disabled in this environment")
	}
	res := &RefundResult{
		OrderID:           req.OrderID,
		RefundID:          req.RefundID,
		ProviderReference: "DUMMY_REFUND_" + strings.ToUpper(uuid.NewString()[:8]),
		Status:            "REFUNDED",
		AmountINR:         req.AmountINR,
		Currency:          "INR",
		FailureReason:     req.Reason,
	}
	raw, _ := json.Marshal(res)
	res.RawPayload = string(raw)
	return res, nil
}

func (d *DummyProvider) FetchRefundStatus(ctx context.Context, orderID, refundID string) (*RefundResult, error) {
	return &RefundResult{
		OrderID:  orderID,
		RefundID: refundID,
		Status:   "REFUNDED",
		Currency: "INR",
	}, nil
}

// CashfreeProvider implements the Cashfree PG v3 API adapter and HMAC webhook signature verification.
type CashfreeProvider struct {
	cfg     *config.Config
	client  *http.Client
	baseURLOverride string
}

func NewCashfreeProvider(cfg *config.Config) *CashfreeProvider {
	return &CashfreeProvider{
		cfg: cfg,
		client: &http.Client{
			Timeout: 15 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
}

// NewCashfreeProviderWithBaseURL constructs a CashfreeProvider targeting a custom endpoint (for contract tests).
func NewCashfreeProviderWithBaseURL(cfg *config.Config, baseURL string, client *http.Client) *CashfreeProvider {
	p := NewCashfreeProvider(cfg)
	p.baseURLOverride = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if client != nil {
		p.client = client
	}
	return p
}

func (c *CashfreeProvider) Name() string {
	return "cashfree"
}

func (c *CashfreeProvider) baseURL() string {
	if c.baseURLOverride != "" {
		return c.baseURLOverride
	}
	if strings.EqualFold(strings.TrimSpace(c.cfg.CashfreeEnv), "production") || strings.EqualFold(strings.TrimSpace(c.cfg.CashfreeEnv), "prod") {
		return "https://api.cashfree.com/pg"
	}
	return "https://sandbox.cashfree.com/pg"
}

func (c *CashfreeProvider) doRequest(ctx context.Context, method, path, idempotencyKey string, payload interface{}) ([]byte, int, error) {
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
	if idempotencyKey != "" {
		req.Header.Set("x-idempotency-key", idempotencyKey)
		req.Header.Set("x-request-id", idempotencyKey)
	}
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
	if len(digits) == 12 && strings.HasPrefix(digits, "91") {
		return digits[2:]
	}
	if len(digits) < 10 {
		return "9999999999"
	}
	if len(digits) > 15 {
		return digits[:15]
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
	if req.OrderExpiryTime != nil && !req.OrderExpiryTime.IsZero() {
		exp := req.OrderExpiryTime.UTC()
		minExp := time.Now().UTC().Add(16 * time.Minute)
		if exp.Before(minExp) {
			exp = minExp
		}
		payload["order_expiry_time"] = exp.Format(time.RFC3339)
	}
	if note := strings.TrimSpace(req.OrderNote); note != "" {
		if len(note) > 200 {
			note = note[:200]
		}
		payload["order_note"] = note
	}
	if len(req.OrderTags) > 0 {
		cleanTags := make(map[string]string, len(req.OrderTags))
		for k, v := range req.OrderTags {
			tk := strings.TrimSpace(k)
			tv := strings.TrimSpace(v)
			if tk == "" || tv == "" {
				continue
			}
			if len(tv) > 255 {
				tv = tv[:255]
			}
			cleanTags[tk] = tv
			if len(cleanTags) >= 10 {
				break
			}
		}
		if len(cleanTags) > 0 {
			payload["order_tags"] = cleanTags
		}
	}

	raw, statusCode, err := c.doRequest(ctx, http.MethodPost, "/orders", req.OrderID, payload)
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
	rawOrder, statusCode, err := c.doRequest(ctx, http.MethodGet, orderPath, "", nil)
	if err != nil {
		return nil, err
	}
	var ord struct {
		CFOrderID     json.RawMessage `json:"cf_order_id"`
		OrderID       string          `json:"order_id"`
		OrderStatus   string          `json:"order_status"`
		OrderAmount   float64         `json:"order_amount"`
		OrderCurrency string          `json:"order_currency"`
		Message       string          `json:"message"`
	}
	_ = json.Unmarshal(rawOrder, &ord)
	if statusCode < 200 || statusCode >= 300 {
		if ord.Message != "" {
			return nil, fmt.Errorf("cashfree order status error: %s", ord.Message)
		}
		return nil, fmt.Errorf("cashfree order status error (HTTP %d)", statusCode)
	}

	rawPays, payCode, _ := c.doRequest(ctx, http.MethodGet, orderPath+"/payments", "", nil)
	var paymentsList []struct {
		CFPaymentID   json.RawMessage `json:"cf_payment_id"`
		PaymentStatus string          `json:"payment_status"`
		PaymentMsg    string          `json:"payment_message"`
		PaymentTime   string          `json:"payment_completion_time"`
	}
	if payCode >= 200 && payCode < 300 {
		_ = json.Unmarshal(rawPays, &paymentsList)
	}

	txID := ""
	failureReason := ""
	latestPayStatus := ""
	var completedAt *time.Time
	if len(paymentsList) > 0 {
		latest := paymentsList[0]
		for _, p := range paymentsList {
			if strings.EqualFold(p.PaymentStatus, "SUCCESS") {
				latest = p
				break
			}
		}
		txID = strings.Trim(string(latest.CFPaymentID), `" `)
		if txID == "null" {
			txID = ""
		}
		latestPayStatus = strings.ToUpper(strings.TrimSpace(latest.PaymentStatus))
		failureReason = latest.PaymentMsg
		if tStr := strings.TrimSpace(latest.PaymentTime); tStr != "" {
			if parsed, err := time.Parse(time.RFC3339, tStr); err == nil {
				utc := parsed.UTC()
				completedAt = &utc
			}
		}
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
		AmountINR:         int(math.Round(ord.OrderAmount)),
		Currency:          strings.TrimSpace(ord.OrderCurrency),
		CompletedAt:       completedAt,
		FailureReason:     failureReason,
		RawPayload:        string(rawOrder),
	}, nil
}

func (c *CashfreeProvider) CreateRefund(ctx context.Context, req RefundRequest) (*RefundResult, error) {
	if c.cfg.CashfreeAppID == "" || c.cfg.CashfreeSecretKey == "" {
		return nil, errors.New("cashfree credentials are not configured")
	}
	path := "/orders/" + url.PathEscape(strings.TrimSpace(req.OrderID)) + "/refunds"
	payload := map[string]interface{}{
		"refund_amount": req.AmountINR,
		"refund_id":     strings.TrimSpace(req.RefundID),
		"refund_note":   strings.TrimSpace(req.Reason),
		"refund_speed":  "STANDARD",
	}
	raw, statusCode, err := c.doRequest(ctx, http.MethodPost, path, req.RefundID, payload)
	if err != nil {
		return nil, err
	}
	return parseCashfreeRefundResponse(raw, statusCode, req.OrderID, req.RefundID)
}

func (c *CashfreeProvider) FetchRefundStatus(ctx context.Context, orderID, refundID string) (*RefundResult, error) {
	if c.cfg.CashfreeAppID == "" || c.cfg.CashfreeSecretKey == "" {
		return nil, errors.New("cashfree credentials are not configured")
	}
	path := "/orders/" + url.PathEscape(strings.TrimSpace(orderID)) + "/refunds/" + url.PathEscape(strings.TrimSpace(refundID))
	raw, statusCode, err := c.doRequest(ctx, http.MethodGet, path, "", nil)
	if err != nil {
		return nil, err
	}
	return parseCashfreeRefundResponse(raw, statusCode, orderID, refundID)
}

func parseCashfreeRefundResponse(raw []byte, statusCode int, orderID, refundID string) (*RefundResult, error) {
	var parsed struct {
		CFRefundID     json.RawMessage `json:"cf_refund_id"`
		RefundID       string          `json:"refund_id"`
		OrderID        string          `json:"order_id"`
		RefundAmount   float64         `json:"refund_amount"`
		RefundCurrency string          `json:"refund_currency"`
		RefundStatus   string          `json:"refund_status"`
		StatusDesc     string          `json:"status_description"`
		Message        string          `json:"message"`
	}
	_ = json.Unmarshal(raw, &parsed)
	if statusCode < 200 || statusCode >= 300 {
		if parsed.Message != "" {
			return nil, fmt.Errorf("cashfree refund error: %s", parsed.Message)
		}
		return nil, fmt.Errorf("cashfree refund error (HTTP %d)", statusCode)
	}
	mapped := "PENDING"
	switch strings.ToUpper(strings.TrimSpace(parsed.RefundStatus)) {
	case "SUCCESS":
		mapped = "REFUNDED"
	case "FAILED", "CANCELLED":
		mapped = strings.ToUpper(strings.TrimSpace(parsed.RefundStatus))
	}
	cfRef := strings.Trim(string(parsed.CFRefundID), `" `)
	if cfRef == "null" {
		cfRef = ""
	}
	refID := strings.TrimSpace(parsed.RefundID)
	if refID == "" {
		refID = refundID
	}
	return &RefundResult{
		OrderID:           orderID,
		RefundID:          refID,
		ProviderReference: cfRef,
		Status:            mapped,
		AmountINR:         int(math.Round(parsed.RefundAmount)),
		Currency:          strings.TrimSpace(parsed.RefundCurrency),
		FailureReason:     strings.TrimSpace(parsed.StatusDesc),
		RawPayload:        string(raw),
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

	signedAt, err := verifyWebhookTimestampFresh(ts, 5*time.Minute, time.Minute)
	if err != nil {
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
		Type string `json:"type"`
		Data struct {
			Order struct {
				OrderID       string  `json:"order_id"`
				OrderAmount   float64 `json:"order_amount"`
				OrderCurrency string  `json:"order_currency"`
				OrderStatus   string  `json:"order_status"`
			} `json:"order"`
			Payment struct {
				CFPaymentID    json.RawMessage `json:"cf_payment_id"`
				PaymentStatus  string          `json:"payment_status"`
				PaymentMessage string          `json:"payment_message"`
			} `json:"payment"`
			Refund struct {
				OrderID        string          `json:"order_id"`
				RefundID       string          `json:"refund_id"`
				CFRefundID     json.RawMessage `json:"cf_refund_id"`
				CFPaymentID    json.RawMessage `json:"cf_payment_id"`
				RefundStatus   string          `json:"refund_status"`
				RefundAmount   float64         `json:"refund_amount"`
				RefundCurrency string          `json:"refund_currency"`
				RefundNote     string          `json:"refund_note"`
			} `json:"refund"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, err
	}

	fingerprint := fmt.Sprintf("%x", sha256.Sum256(body))
	eventType := strings.ToUpper(strings.TrimSpace(payload.Type))

	// Handle Cashfree refund webhooks cleanly.
	if eventType == "REFUND_STATUS_WEBHOOK" || strings.TrimSpace(payload.Data.Refund.RefundID) != "" {
		orderID := strings.TrimSpace(payload.Data.Refund.OrderID)
		if orderID == "" {
			orderID = strings.TrimSpace(payload.Data.Order.OrderID)
		}
		if orderID == "" {
			return nil, errors.New("missing order_id in cashfree refund webhook payload")
		}
		cfRefundID := strings.Trim(string(payload.Data.Refund.CFRefundID), `" `)
		if cfRefundID == "null" {
			cfRefundID = ""
		}
		refundStatus := strings.ToUpper(strings.TrimSpace(payload.Data.Refund.RefundStatus))
		mappedStatus := "PENDING"
		switch refundStatus {
		case "SUCCESS":
			mappedStatus = "REFUNDED"
		case "FAILED", "CANCELLED":
			mappedStatus = refundStatus
		}
		return &WebhookEvent{
			OrderID:           orderID,
			TransactionID:     strings.Trim(string(payload.Data.Refund.CFPaymentID), `" `),
			ProviderReference: cfRefundID,
			Status:            mappedStatus,
			AmountINR:         int(math.Round(payload.Data.Order.OrderAmount)),
			Currency:          strings.TrimSpace(payload.Data.Refund.RefundCurrency),
			EventType:         eventType,
			RefundID:          strings.TrimSpace(payload.Data.Refund.RefundID),
			RefundAmountINR:   int(math.Round(payload.Data.Refund.RefundAmount)),
			Fingerprint:       fingerprint,
			SignedAt:          &signedAt,
			FailureReason:     strings.TrimSpace(payload.Data.Refund.RefundNote),
		}, nil
	}

	if strings.TrimSpace(payload.Data.Order.OrderID) == "" {
		return nil, errors.New("missing order_id in cashfree webhook payload")
	}

	status := strings.ToUpper(strings.TrimSpace(payload.Data.Payment.PaymentStatus))
	switch status {
	case "SUCCESS":
		status = "SUCCESS"
	case "FAILED":
		status = "FAILED"
	case "USER_DROPPED", "CANCELLED":
		status = "CANCELLED"
	case "":
		switch strings.ToUpper(strings.TrimSpace(payload.Data.Order.OrderStatus)) {
		case "PAID":
			status = "SUCCESS"
		case "EXPIRED":
			status = "EXPIRED"
		case "TERMINATED", "TERMINATION_REQUESTED", "CANCELLED":
			status = "CANCELLED"
		default:
			if eventType == "ORDER_EXPIRED" {
				status = "EXPIRED"
			} else {
				status = "PENDING"
			}
		}
	default:
		status = "PENDING"
	}

	cfPayID := strings.Trim(string(payload.Data.Payment.CFPaymentID), `" `)
	if cfPayID == "null" {
		cfPayID = ""
	}

	return &WebhookEvent{
		OrderID:           strings.TrimSpace(payload.Data.Order.OrderID),
		TransactionID:     cfPayID,
		ProviderReference: cfPayID,
		Status:            status,
		AmountINR:         int(math.Round(payload.Data.Order.OrderAmount)),
		Currency:          strings.TrimSpace(payload.Data.Order.OrderCurrency),
		EventType:         eventType,
		Fingerprint:       fingerprint,
		SignedAt:          &signedAt,
		FailureReason:     payload.Data.Payment.PaymentMessage,
	}, nil
}

func verifyWebhookTimestampFresh(rawTS string, maxPastSkew, maxFutureSkew time.Duration) (time.Time, error) {
	trimmed := strings.TrimSpace(rawTS)
	var tsTime time.Time
	if n, err := strconv.ParseInt(trimmed, 10, 64); err == nil {
		if n > 1e12 {
			tsTime = time.UnixMilli(n).UTC()
		} else {
			tsTime = time.Unix(n, 0).UTC()
		}
	} else if parsed, err := time.Parse(time.RFC3339, trimmed); err == nil {
		tsTime = parsed.UTC()
	} else {
		return time.Time{}, errors.New("invalid webhook timestamp format")
	}

	now := time.Now().UTC()
	if tsTime.After(now.Add(maxFutureSkew)) || tsTime.Before(now.Add(-maxPastSkew)) {
		return time.Time{}, errors.New("stale webhook timestamp (possible replay attack)")
	}
	return tsTime, nil
}
