package services

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pmrg/code-for-society/backend/internal/auth"
	"github.com/pmrg/code-for-society/backend/internal/config"
	"github.com/pmrg/code-for-society/backend/internal/database"
	"github.com/pmrg/code-for-society/backend/internal/models"
	"github.com/pmrg/code-for-society/backend/internal/notifications"
	"github.com/pmrg/code-for-society/backend/internal/payments"
	"github.com/pmrg/code-for-society/backend/internal/realtime"
)

var (
	ErrPaymentForbidden      = errors.New("only the team leader can initiate or verify payment for this registration")
	ErrAlreadyConfirmed      = errors.New("registration is already confirmed")
	ErrOrderNotFound         = errors.New("payment order not found")
	ErrIdempotencyConflict   = errors.New("idempotency key reused with different request payload")
	ErrAmountMismatch        = errors.New("payment amount or currency mismatch")
	ErrWebhookUnauthorized   = errors.New("invalid webhook signature")
	ErrSimulationDisabled    = errors.New("dummy payment simulation is disabled")
	ErrPaymentNotUnlocked    = errors.New("payment has not been unlocked for your registration yet; please wait for organizer approval")
	ErrPaymentWindowExpired  = errors.New("your payment window has expired; please contact the organizers if you need an extension")
)

type PaymentService struct {
	pool     *pgxpool.Pool
	cfg      *config.Config
	provider payments.Provider
	regSvc   *RegistrationService
	notif    *notifications.Service
	audit    *AuditService
	logger   *slog.Logger
	cache    database.CacheStore
}

func (s *PaymentService) SetCache(c database.CacheStore) {
	s.cache = c
}

func NewPaymentService(pool *pgxpool.Pool, cfg *config.Config, provider payments.Provider, regSvc *RegistrationService, notif *notifications.Service, audit *AuditService, logger *slog.Logger) *PaymentService {
	return &PaymentService{
		pool:     pool,
		cfg:      cfg,
		provider: provider,
		regSvc:   regSvc,
		notif:    notif,
		audit:    audit,
		logger:   logger,
	}
}

func (s *PaymentService) populateProviderEnv(p *models.Payment) {
	if p == nil {
		return
	}
	if strings.EqualFold(p.Provider, "cashfree") {
		if s.cfg != nil && (strings.EqualFold(s.cfg.CashfreeEnv, "production") || strings.EqualFold(s.cfg.CashfreeEnv, "prod")) {
			p.ProviderEnv = "production"
		} else {
			p.ProviderEnv = "sandbox"
		}
		return
	}
	if strings.EqualFold(p.Provider, "dummy") {
		p.ProviderEnv = "test"
	}
}

func (s *PaymentService) checkIdempotency(ctx context.Context, key, scope, reqHash string) (int, json.RawMessage, bool, error) {
	if key == "" {
		return 0, nil, false, nil
	}
	var storedHash string
	var status int
	var body json.RawMessage
	err := s.pool.QueryRow(ctx, `
		SELECT request_hash, response_status, response_body
		FROM idempotency_records
		WHERE key = $1 AND scope = $2 AND expires_at > NOW()
	`, key, scope).Scan(&storedHash, &status, &body)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return 0, nil, false, nil
		}
		return 0, nil, false, err
	}
	if storedHash != reqHash {
		return 0, nil, false, ErrIdempotencyConflict
	}
	return status, body, true, nil
}

func (s *PaymentService) saveIdempotency(ctx context.Context, key, scope, reqHash string, status int, body interface{}) {
	if key == "" {
		return
	}
	b, err := json.Marshal(body)
	if err != nil {
		return
	}
	_, _ = s.pool.Exec(ctx, `
		INSERT INTO idempotency_records (key, scope, request_hash, response_status, response_body, expires_at)
		VALUES ($1, $2, $3, $4, $5, NOW() + INTERVAL '24 hours')
		ON CONFLICT (key) DO NOTHING
	`, key, scope, reqHash, status, string(b))
}

func scanPaymentRow(row pgx.Row) (models.Payment, error) {
	var pay models.Payment
	err := row.Scan(
		&pay.ID, &pay.RegistrationID, &pay.OrderID, &pay.TransactionID, &pay.Amount, &pay.Currency,
		&pay.Provider, &pay.PaymentStage, &pay.PaymentStatus, &pay.ProviderReference, &pay.ProviderSessionID,
		&pay.FailureReason, &pay.VerifiedAt, &pay.CreatedAt, &pay.UpdatedAt,
	)
	return pay, err
}

func (s *PaymentService) CreateOrder(ctx context.Context, registrationID uuid.UUID, callerEmail, idempotencyKey, ip, ua string) (*models.Payment, error) {
	reqHash := auth.HashToken(registrationID.String() + ":" + strings.ToLower(callerEmail))
	if _, cachedBody, hit, err := s.checkIdempotency(ctx, idempotencyKey, "create_order", reqHash); err != nil {
		return nil, err
	} else if hit {
		var p models.Payment
		if err := json.Unmarshal(cachedBody, &p); err == nil {
			s.populateProviderEnv(&p)
			return &p, nil
		}
	}

	if s.regSvc != nil {
		_, _ = s.regSvc.ExpireOverduePaymentWindows(ctx)
	}

	providerName := s.provider.Name()

	// Phase 1: Short transaction to validate eligibility, expire stale sessions, and reuse active order without holding locks over HTTP.
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var leaderEmail, regStatus, payStatus, regCode, currency, selStatus string
	var totalAmount, initialFee, selectionFee, initialPaid, selectionPaid int
	var chSlug, chCode, chSector, chTitle string
	var paymentUnlocked bool
	var paymentDueAt *time.Time
	err = tx.QueryRow(ctx, `
		SELECT r.team_leader_email, r.registration_status, r.payment_status, r.registration_code,
		       r.total_amount, r.initial_fee_inr, r.selection_fee_inr, r.initial_paid_amount, r.selection_paid_amount,
		       r.selection_status, r.currency, COALESCE(rr.payment_unlocked, FALSE), rr.payment_due_at,
		       COALESCE(c.slug, ''), COALESCE(c.code, ''), COALESCE(c.sector, ''), COALESCE(c.title, '')
		FROM registrations r
		LEFT JOIN challenges c ON c.id = r.challenge_id
		LEFT JOIN registration_reviews rr ON rr.registration_id = r.id
		WHERE r.id = $1
		FOR UPDATE OF r
	`, registrationID).Scan(
		&leaderEmail, &regStatus, &payStatus, &regCode,
		&totalAmount, &initialFee, &selectionFee, &initialPaid, &selectionPaid,
		&selStatus, &currency, &paymentUnlocked, &paymentDueAt,
		&chSlug, &chCode, &chSector, &chTitle,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrRegistrationNotFound
		}
		return nil, err
	}

	if !strings.EqualFold(leaderEmail, callerEmail) {
		return nil, ErrPaymentForbidden
	}

	payStage := "INITIAL"
	payableAmount := totalAmount
	if initialFee > 0 && initialPaid < initialFee && regStatus != "CONFIRMED" {
		payStage = "INITIAL"
		payableAmount = initialFee
	} else if (regStatus == "CONFIRMED" || payStatus == "SUCCESS") && selStatus == "SHORTLISTED" && selectionFee > 0 && selectionPaid < selectionFee {
		payStage = "SELECTION"
		payableAmount = selectionFee
	} else if regStatus == "CONFIRMED" || payStatus == "SUCCESS" {
		return nil, ErrAlreadyConfirmed
	}

	if payStage == "INITIAL" {
		if regStatus == "PAYMENT_EXPIRED" {
			return nil, ErrPaymentWindowExpired
		}
		if !paymentUnlocked || regStatus == "UNDER_REVIEW" || regStatus == "WAITLISTED" || regStatus == "REJECTED" {
			return nil, ErrPaymentNotUnlocked
		}
		if paymentDueAt != nil && paymentDueAt.Before(time.Now().UTC()) {
			_, _ = tx.Exec(ctx, `
				UPDATE registrations
				SET registration_status = 'PAYMENT_EXPIRED', updated_at = NOW()
				WHERE id = $1
			`, registrationID)
			_, _ = tx.Exec(ctx, `
				UPDATE registration_reviews
				SET payment_unlocked = FALSE, updated_at = NOW()
				WHERE registration_id = $1
			`, registrationID)
			_, _ = tx.Exec(ctx, `
				INSERT INTO registration_status_history (registration_id, from_status, to_status, changed_by_type, reason)
				VALUES ($1, $2, 'PAYMENT_EXPIRED', 'system', 'Payment window expired')
			`, registrationID, regStatus)
			_ = tx.Commit(ctx)
			if s.notif != nil {
				var leaderFullName string
				_ = s.pool.QueryRow(ctx, `SELECT COALESCE(full_name, '') FROM participants WHERE registration_id = $1 AND is_team_leader = TRUE LIMIT 1`, registrationID).Scan(&leaderFullName)
				if strings.TrimSpace(leaderFullName) == "" {
					leaderFullName = "Participant"
				}
				s.notif.SendTemplate(ctx, leaderEmail, leaderFullName, notifications.TplPaymentExpired, map[string]string{
					"registration_code": regCode,
					"challenge_title":   chTitle,
				})
			}
			return nil, ErrPaymentWindowExpired
		}
	}

	// Expire any stale CREATED orders from a switched provider, changed amount, or older than 25 minutes before checking active orders.
	_, _ = tx.Exec(ctx, `
		UPDATE payments
		SET payment_status = 'EXPIRED',
		    failure_reason = COALESCE(NULLIF(failure_reason, ''), 'Superseded or expired payment session'),
		    updated_at = NOW()
		WHERE registration_id = $1 AND payment_stage = $2 AND payment_status = 'CREATED'
		  AND (provider <> $3 OR amount <> $4 OR created_at <= NOW() - INTERVAL '25 minutes')
	`, registrationID, payStage, providerName, payableAmount)

	existingPay, err := scanPaymentRow(tx.QueryRow(ctx, `
		SELECT id, registration_id, order_id, COALESCE(transaction_id, ''), amount, currency,
		       provider, COALESCE(payment_stage, 'INITIAL'), payment_status, COALESCE(provider_reference, ''), COALESCE(provider_session_id, ''),
		       COALESCE(failure_reason, ''), verified_at, created_at, updated_at
		FROM payments
		WHERE registration_id = $1 AND payment_stage = $2 AND provider = $3 AND payment_status IN ('CREATED', 'PENDING')
		ORDER BY created_at DESC
		LIMIT 1
	`, registrationID, payStage, providerName))

	pendingOrderID := ""
	if err == nil {
		if existingPay.PaymentStatus == "CREATED" && existingPay.Amount == payableAmount {
			_ = tx.Commit(ctx)
			s.populateProviderEnv(&existingPay)
			return &existingPay, nil
		}
		if existingPay.PaymentStatus == "PENDING" {
			pendingOrderID = existingPay.OrderID
		}
	}

	var leaderName, leaderPhone string
	_ = tx.QueryRow(ctx, `
		SELECT full_name, phone FROM participants WHERE registration_id = $1 AND is_team_leader = TRUE LIMIT 1
	`, registrationID).Scan(&leaderName, &leaderPhone)

	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}

	// Reconcile pending order with gateway before blocking or creating a new order.
	if pendingOrderID != "" {
		if providerName != "cashfree" {
			return nil, ErrPendingPaymentExists
		}
		statusRes, statusErr := s.provider.FetchOrderStatus(ctx, pendingOrderID)
		if statusErr != nil {
			return nil, ErrPendingPaymentExists
		}
		if statusRes.Status == "PENDING" {
			// If no bank/UPI transaction has started yet, allow resuming the active Cashfree checkout session.
			if statusRes.TransactionID == "" && existingPay.ProviderSessionID != "" && existingPay.Amount == payableAmount {
				s.populateProviderEnv(&existingPay)
				return &existingPay, nil
			}
			return nil, ErrPendingPaymentExists
		}
		if _, _, applyErr := s.applyPaymentStatusAtomic(ctx, pendingOrderID, statusRes.TransactionID, statusRes.ProviderReference, statusRes.Status, statusRes.FailureReason, statusRes.RawPayload, "reconcile_on_retry", statusRes.AmountINR, statusRes.Currency, ip, ua); applyErr != nil {
			return nil, applyErr
		}
		if statusRes.Status == "SUCCESS" {
			return nil, ErrAlreadyConfirmed
		}
	}

	// Phase 2: External payment gateway HTTP call runs outside DB row locks.
	notifyURL := ""
	if s.cfg != nil && s.cfg.BackendPublicURL != "" {
		notifyURL = s.cfg.BackendPublicURL + "/api/v1/payments/webhook"
	}
	orderID := fmt.Sprintf("ORD-%s-%s", strings.TrimPrefix(regCode, "PMRG-CFS-"), strings.ToUpper(uuid.NewString()[:6]))
	var orderExpiry *time.Time
	if payStage == "INITIAL" && paymentDueAt != nil {
		orderExpiry = paymentDueAt
	}
	stageLabel := "Round 1 Initial Fee"
	if payStage == "SELECTION" {
		stageLabel = "Round 2 Selection Fee"
	}
	orderNote := fmt.Sprintf("%s | %s (%s) | Ref: %s", chCode, chTitle, stageLabel, regCode)
	if chCode == "" {
		orderNote = fmt.Sprintf("%s (%s) | Ref: %s", chTitle, stageLabel, regCode)
	}
	orderResp, err := s.provider.CreateOrder(ctx, payments.OrderRequest{
		OrderID:       orderID,
		AmountINR:     payableAmount,
		Currency:      currency,
		CustomerID:    registrationID.String(),
		CustomerName:  leaderName,
		CustomerEmail: leaderEmail,
		CustomerPhone: leaderPhone,
		OrderNote:     orderNote,
		OrderTags: map[string]string{
			"challenge_slug":    chSlug,
			"challenge_code":    chCode,
			"challenge_sector":  chSector,
			"registration_code": regCode,
			"payment_stage":     payStage,
		},
		NotifyURL:       notifyURL,
		OrderExpiryTime: orderExpiry,
	})
	if err != nil {
		return nil, err
	}

	// Phase 3: Short transaction to persist the new order safely against concurrent requests.
	tx2, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx2.Rollback(ctx) }()

	var currentRegStatus, currentPayStatus, currentSelStatus string
	var currentInitPaid, currentSelPaid int
	if err := tx2.QueryRow(ctx, `
		SELECT registration_status, payment_status, selection_status, initial_paid_amount, selection_paid_amount
		FROM registrations WHERE id = $1 FOR UPDATE
	`, registrationID).Scan(&currentRegStatus, &currentPayStatus, &currentSelStatus, &currentInitPaid, &currentSelPaid); err != nil {
		return nil, err
	}
	if payStage == "INITIAL" && (currentRegStatus == "CONFIRMED" || currentPayStatus == "SUCCESS") {
		return nil, ErrAlreadyConfirmed
	}
	if payStage == "SELECTION" && (currentSelStatus != "SHORTLISTED" || (selectionFee > 0 && currentSelPaid >= selectionFee)) {
		return nil, ErrAlreadyConfirmed
	}

	racePay, raceErr := scanPaymentRow(tx2.QueryRow(ctx, `
		SELECT id, registration_id, order_id, COALESCE(transaction_id, ''), amount, currency,
		       provider, COALESCE(payment_stage, 'INITIAL'), payment_status, COALESCE(provider_reference, ''), COALESCE(provider_session_id, ''),
		       COALESCE(failure_reason, ''), verified_at, created_at, updated_at
		FROM payments
		WHERE registration_id = $1 AND payment_stage = $2 AND provider = $3 AND payment_status IN ('CREATED', 'PENDING')
		ORDER BY created_at DESC
		LIMIT 1
	`, registrationID, payStage, providerName))
	if raceErr == nil {
		if racePay.PaymentStatus == "PENDING" {
			return nil, ErrPendingPaymentExists
		}
		_ = tx2.Commit(ctx)
		s.populateProviderEnv(&racePay)
		return &racePay, nil
	}

	pay, err := scanPaymentRow(tx2.QueryRow(ctx, `
		INSERT INTO payments (
			registration_id, order_id, amount, currency, provider, payment_stage, payment_status,
			provider_reference, provider_session_id
		) VALUES ($1, $2, $3, $4, $5, $6, 'CREATED', $7, $8)
		RETURNING id, registration_id, order_id, COALESCE(transaction_id, ''), amount, currency,
		          provider, payment_stage, payment_status, COALESCE(provider_reference, ''), COALESCE(provider_session_id, ''),
		          COALESCE(failure_reason, ''), verified_at, created_at, updated_at
	`, registrationID, orderResp.OrderID, payableAmount, currency, orderResp.Provider, payStage,
		orderResp.ProviderReference, orderResp.ProviderSessionID))
	if err != nil {
		return nil, err
	}

	reqPayload, _ := json.Marshal(map[string]interface{}{"amount": payableAmount, "currency": currency, "stage": payStage})
	respPayload, _ := json.Marshal(orderResp)
	_, err = tx2.Exec(ctx, `
		INSERT INTO payment_attempts (payment_id, registration_id, attempt_number, provider, status, request_payload, response_payload)
		VALUES ($1, $2, (SELECT COALESCE(MAX(attempt_number), 0) + 1 FROM payment_attempts WHERE registration_id = $2), $3, 'CREATED', $4, $5)
	`, pay.ID, registrationID, pay.Provider, string(reqPayload), string(respPayload))
	if err != nil {
		return nil, err
	}

	if err := tx2.Commit(ctx); err != nil {
		return nil, err
	}

	s.populateProviderEnv(&pay)
	s.saveIdempotency(ctx, idempotencyKey, "create_order", reqHash, 201, pay)
	s.audit.Log(ctx, "user", nil, callerEmail, "payment_order_created", "payment", pay.OrderID, map[string]interface{}{
		"registration_id": registrationID,
		"stage":           payStage,
		"amount":          payableAmount,
		"provider":        pay.Provider,
	}, ip, ua)

	return &pay, nil
}

func (s *PaymentService) VerifyPayment(ctx context.Context, orderID, callerEmail, simulateOutcome, idempotencyKey, ip, ua string) (*models.Payment, *models.Registration, error) {
	if simulateOutcome != "" && (!s.cfg.EnableDummyPaymentSim || s.provider == nil || s.provider.Name() != "dummy" || (s.cfg.IsProduction() && s.cfg.PaymentProvider != "dummy")) {
		return nil, nil, ErrSimulationDisabled
	}

	reqHash := auth.HashToken(orderID + ":" + simulateOutcome + ":" + strings.ToLower(callerEmail))
	if _, cachedBody, hit, err := s.checkIdempotency(ctx, idempotencyKey, "verify_payment", reqHash); err != nil {
		return nil, nil, err
	} else if hit {
		var cached struct {
			Payment      models.Payment      `json:"payment"`
			Registration models.Registration `json:"registration"`
		}
		if err := json.Unmarshal(cachedBody, &cached); err == nil {
			return &cached.Payment, &cached.Registration, nil
		}
	}

	// Verify ownership & load order before calling provider
	var regID uuid.UUID
	var leaderEmail, currentStatus string
	err := s.pool.QueryRow(ctx, `
		SELECT p.registration_id, r.team_leader_email, p.payment_status
		FROM payments p
		JOIN registrations r ON r.id = p.registration_id
		WHERE p.order_id = $1
	`, orderID).Scan(&regID, &leaderEmail, &currentStatus)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil, ErrOrderNotFound
		}
		return nil, nil, err
	}
	if !strings.EqualFold(leaderEmail, callerEmail) {
		return nil, nil, ErrPaymentForbidden
	}

	if currentStatus == "SUCCESS" {
		reg, _ := s.regSvc.GetRegistrationByID(ctx, regID)
		pay, _ := s.GetPaymentByOrderID(ctx, orderID)
		return pay, reg, nil
	}

	verRes, err := s.provider.VerifyPayment(ctx, payments.VerificationRequest{
		OrderID:         orderID,
		SimulateOutcome: simulateOutcome,
	})
	if err != nil {
		return nil, nil, err
	}

	pay, reg, err := s.applyPaymentStatusWithCompletion(ctx, orderID, verRes.TransactionID, verRes.ProviderReference, verRes.Status, verRes.FailureReason, verRes.RawPayload, "user_verify", verRes.AmountINR, verRes.Currency, verRes.CompletedAt, ip, ua)
	if err != nil {
		return nil, nil, err
	}

	s.saveIdempotency(ctx, idempotencyKey, "verify_payment", reqHash, 200, map[string]interface{}{
		"payment":      pay,
		"registration": reg,
	})
	return pay, reg, nil
}

// HandleWebhook processes provider webhooks idempotently with signature, fingerprint deduplication, authoritative re-fetch & amount verification.
func (s *PaymentService) HandleWebhook(ctx context.Context, headers map[string]string, rawBody []byte, ip, ua string) (*models.Payment, error) {
	evt, err := s.provider.VerifyWebhookSignature(headers, rawBody)
	if err != nil {
		details := fmt.Sprintf("Signature verification failed from IP %s: %v", ip, err)
		s.recordException(ctx, nil, nil, "", ip, "invalid_webhook_signature", details)
		if s.notif != nil {
			s.notif.NotifyAdminsByRoles(
				ctx,
				[]string{string(models.RoleSuperAdmin), string(models.RoleFinanceManager)},
				[]string{s.cfg.BootstrapAdminEmail},
				false,
				notifications.TplAdminFinanceAlert,
				map[string]string{
					"alert_type": "Invalid Webhook Signature",
					"order_id":   "N/A",
					"details":    details,
				},
			)
		}
		return nil, ErrWebhookUnauthorized
	}

	providerName := s.provider.Name()
	if evt.Fingerprint != "" {
		_, _ = s.pool.Exec(ctx, `
			INSERT INTO payment_webhook_events (provider, fingerprint, order_id, event_type, refund_id, signed_at)
			VALUES ($1, $2, $3, $4, $5, $6)
			ON CONFLICT (provider, fingerprint) DO NOTHING
		`, providerName, evt.Fingerprint, evt.OrderID, evt.EventType, evt.RefundID, evt.SignedAt)

		var processedAt *time.Time
		if err := s.pool.QueryRow(ctx, `
			SELECT processed_at FROM payment_webhook_events WHERE provider = $1 AND fingerprint = $2
		`, providerName, evt.Fingerprint).Scan(&processedAt); err == nil && processedAt != nil {
			return s.GetPaymentByOrderID(ctx, evt.OrderID)
		}
	}

	var pay *models.Payment
	if evt.Status == "REFUNDED" {
		pay, err = s.applyRefundWebhook(ctx, evt, string(rawBody), ip, ua)
	} else {
		txID := evt.TransactionID
		provRef := evt.ProviderReference
		status := evt.Status
		reason := evt.FailureReason
		payload := string(rawBody)
		amt := evt.AmountINR
		curr := evt.Currency
		var completedAt *time.Time

		// Authoritatively re-fetch Cashfree order & payment status whenever possible instead of trusting webhook body alone.
		if providerName == "cashfree" {
			if fetched, fetchErr := s.provider.FetchOrderStatus(ctx, evt.OrderID); fetchErr == nil && fetched != nil {
				if fetched.TransactionID != "" {
					txID = fetched.TransactionID
				}
				if fetched.ProviderReference != "" {
					provRef = fetched.ProviderReference
				}
				status = fetched.Status
				if fetched.FailureReason != "" {
					reason = fetched.FailureReason
				}
				if fetched.RawPayload != "" {
					payload = fetched.RawPayload
				}
				if fetched.AmountINR > 0 {
					amt = fetched.AmountINR
				}
				if fetched.Currency != "" {
					curr = fetched.Currency
				}
				completedAt = fetched.CompletedAt
			}
		}

		pay, _, err = s.applyPaymentStatusWithCompletion(ctx, evt.OrderID, txID, provRef, status, reason, payload, "webhook", amt, curr, completedAt, ip, ua)
	}
	if err != nil {
		return nil, err
	}

	if evt.Fingerprint != "" {
		_, _ = s.pool.Exec(ctx, `
			UPDATE payment_webhook_events SET processed_at = NOW() WHERE provider = $1 AND fingerprint = $2
		`, providerName, evt.Fingerprint)
	}
	return pay, nil
}

func (s *PaymentService) applyPaymentStatusAtomic(ctx context.Context, orderID, txID, providerRef, targetStatus, failureReason, rawPayload, actorSource string, expectedEvtAmount int, expectedEvtCurrency string, ip, ua string) (*models.Payment, *models.Registration, error) {
	return s.applyPaymentStatusWithCompletion(ctx, orderID, txID, providerRef, targetStatus, failureReason, rawPayload, actorSource, expectedEvtAmount, expectedEvtCurrency, nil, ip, ua)
}

func (s *PaymentService) applyPaymentStatusWithCompletion(ctx context.Context, orderID, txID, providerRef, targetStatus, failureReason, rawPayload, actorSource string, expectedEvtAmount int, expectedEvtCurrency string, completedAt *time.Time, ip, ua string) (*models.Payment, *models.Registration, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var payID, regID uuid.UUID
	var oldPayStatus, oldRegStatus, leaderEmail, provider, payStage string
	var expectedAmount int
	var currency string
	var paymentUnlocked bool
	var paymentDueAt *time.Time

	err = tx.QueryRow(ctx, `
		SELECT p.id, p.registration_id, p.payment_status, r.registration_status, r.team_leader_email, p.provider, p.payment_stage, p.amount, p.currency, COALESCE(rr.payment_unlocked, FALSE), rr.payment_due_at
		FROM payments p
		JOIN registrations r ON r.id = p.registration_id
		LEFT JOIN registration_reviews rr ON rr.registration_id = r.id
		WHERE p.order_id = $1
		FOR UPDATE OF p, r
	`, orderID).Scan(&payID, &regID, &oldPayStatus, &oldRegStatus, &leaderEmail, &provider, &payStage, &expectedAmount, &currency, &paymentUnlocked, &paymentDueAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil, ErrOrderNotFound
		}
		return nil, nil, err
	}

	// Idempotent guard: never downgrade or double-confirm an already SUCCESS payment.
	if oldPayStatus == "SUCCESS" {
		_ = tx.Commit(ctx)
		reg, _ := s.regSvc.GetRegistrationByID(ctx, regID)
		pay, _ := s.GetPaymentByOrderID(ctx, orderID)
		return pay, reg, nil
	}

	// Verify webhook amount and currency match the authoritative database order.
	if (expectedEvtAmount > 0 && expectedEvtAmount != expectedAmount) || (expectedEvtCurrency != "" && !strings.EqualFold(expectedEvtCurrency, currency)) {
		details := fmt.Sprintf("Expected %s %d, got %s %d (actor: %s, tx: %s)", currency, expectedAmount, expectedEvtCurrency, expectedEvtAmount, actorSource, txID)
		s.recordException(ctx, &payID, &regID, orderID, txID, "amount_or_currency_mismatch", details)
		if s.notif != nil {
			s.notif.NotifyAdminsByRoles(
				ctx,
				[]string{string(models.RoleSuperAdmin), string(models.RoleFinanceManager)},
				[]string{s.cfg.BootstrapAdminEmail},
				false,
				notifications.TplAdminFinanceAlert,
				map[string]string{
					"alert_type": "Payment Amount/Currency Mismatch",
					"order_id":   orderID,
					"details":    details,
				},
			)
		}
		return nil, nil, ErrAmountMismatch
	}

	var verifiedAt *time.Time
	newRegStatus := oldRegStatus
	var confirmedAt *time.Time
	latePayment := false

	switch targetStatus {
	case "SUCCESS":
		now := time.Now().UTC()
		settleTime := now
		if completedAt != nil && !completedAt.IsZero() {
			settleTime = completedAt.UTC()
		}
		verifiedAt = &settleTime
		if payStage != "SELECTION" && actorSource != "admin" && paymentDueAt != nil && settleTime.After(paymentDueAt.UTC()) {
			latePayment = true
			newRegStatus = "PAYMENT_EXPIRED"
			if strings.TrimSpace(failureReason) == "" {
				failureReason = "Payment completed after the registration payment window expired; flagged for organizer review."
			}
		} else {
			confirmedAt = &now
			newRegStatus = "CONFIRMED"
		}
	case "PENDING":
		if payStage != "SELECTION" {
			newRegStatus = "PAYMENT_PROCESSING"
		}
	case "FAILED", "CANCELLED", "EXPIRED":
		if payStage != "SELECTION" {
			if paymentDueAt != nil && time.Now().UTC().After(paymentDueAt.UTC()) {
				newRegStatus = "PAYMENT_EXPIRED"
			} else if paymentUnlocked || oldRegStatus == "PAYMENT_ELIGIBLE" {
				newRegStatus = "PAYMENT_ELIGIBLE"
			} else {
				newRegStatus = "PENDING_PAYMENT"
			}
		}
	}

	_, err = tx.Exec(ctx, `
		UPDATE payments SET
			payment_status = $2,
			transaction_id = COALESCE(NULLIF($3, ''), transaction_id),
			provider_reference = COALESCE(NULLIF($4, ''), provider_reference),
			failure_reason = NULLIF($5, ''),
			verified_at = COALESCE($6, verified_at),
			updated_at = NOW()
		WHERE id = $1
	`, payID, targetStatus, txID, providerRef, failureReason, verifiedAt)
	if err != nil {
		return nil, nil, err
	}

	if payStage == "SELECTION" {
		if targetStatus == "SUCCESS" {
			_, err = tx.Exec(ctx, `
				UPDATE registrations SET
					selection_paid_amount = $2,
					total_amount = initial_paid_amount + $2,
					payment_status = 'SUCCESS',
					registration_status = 'CONFIRMED',
					updated_at = NOW()
				WHERE id = $1
			`, regID, expectedAmount)
		}
	} else {
		if targetStatus == "SUCCESS" {
			_, err = tx.Exec(ctx, `
				UPDATE registrations SET
					initial_paid_amount = $2,
					payment_status = $3,
					registration_status = $4,
					confirmed_at = COALESCE($5, confirmed_at),
					updated_at = NOW()
				WHERE id = $1
			`, regID, expectedAmount, targetStatus, newRegStatus, confirmedAt)
		} else {
			_, err = tx.Exec(ctx, `
				UPDATE registrations SET
					payment_status = $2,
					registration_status = $3,
					confirmed_at = COALESCE($4, confirmed_at),
					updated_at = NOW()
				WHERE id = $1
			`, regID, targetStatus, newRegStatus, confirmedAt)
		}
	}
	if err != nil {
		return nil, nil, err
	}

	if newRegStatus != oldRegStatus {
		_, err = tx.Exec(ctx, `
			INSERT INTO registration_status_history (registration_id, from_status, to_status, changed_by_type, reason)
			VALUES ($1, $2, $3, $4, $5)
		`, regID, oldRegStatus, newRegStatus, actorSource, fmt.Sprintf("Payment %s (order %s)", targetStatus, orderID))
		if err != nil {
			return nil, nil, err
		}
	}

	if targetStatus == "SUCCESS" {
		_, _ = tx.Exec(ctx, `
			UPDATE registration_drafts SET status = 'SUBMITTED', linked_registration_id = $1, updated_at = NOW()
			WHERE status = 'ACTIVE'
			  AND (
				linked_registration_id = $1
				OR (LOWER(email) = LOWER($2) AND challenge_id = (SELECT challenge_id FROM registrations WHERE id = $1))
			  )
		`, regID, leaderEmail)
	}

	if rawPayload == "" {
		rawPayload = "{}"
	}
	_, _ = tx.Exec(ctx, `
		INSERT INTO payment_attempts (payment_id, registration_id, attempt_number, provider, status, response_payload)
		VALUES ($1, $2, (SELECT COALESCE(MAX(attempt_number), 0) + 1 FROM payment_attempts WHERE registration_id = $2), $3, $4, $5::jsonb)
	`, payID, regID, provider, targetStatus, rawPayload)

	if err := tx.Commit(ctx); err != nil {
		return nil, nil, err
	}

	pay, _ := s.GetPaymentByOrderID(ctx, orderID)
	reg, _ := s.regSvc.GetRegistrationByID(ctx, regID)

	// Send transactional notifications after commit
	if reg != nil {
		leaderName := reg.TeamLeaderEmail
		for _, m := range reg.Participants {
			if m.IsTeamLeader && strings.TrimSpace(m.FullName) != "" {
				leaderName = strings.TrimSpace(m.FullName)
				break
			}
		}
		if leaderName == reg.TeamLeaderEmail && len(reg.Participants) > 0 && strings.TrimSpace(reg.Participants[0].FullName) != "" {
			leaderName = strings.TrimSpace(reg.Participants[0].FullName)
		}
		stageLabel := "Round 1 Entry Fee"
		if payStage == "SELECTION" {
			stageLabel = "Round 2 Selection Fee"
		}
		switch targetStatus {
		case "SUCCESS":
			if latePayment {
				details := fmt.Sprintf("Order %s settled %s %d after payment window expiry (%s • %s). Review to confirm or refund.", orderID, currency, expectedAmount, reg.RegistrationCode, reg.ChallengeTitle)
				s.recordException(ctx, &payID, &regID, orderID, txID, "late_payment_after_expiry", details)
				if s.notif != nil {
					s.notif.NotifyAdminsByRoles(
						ctx,
						[]string{string(models.RoleSuperAdmin), string(models.RoleFinanceManager)},
						[]string{s.cfg.BootstrapAdminEmail},
						false,
						notifications.TplAdminFinanceAlert,
						map[string]string{
							"alert_type": "Late Payment After Expiry",
							"order_id":   orderID,
							"details":    details,
						},
					)
				}
			} else {
				s.notif.SendTemplate(ctx, reg.TeamLeaderEmail, leaderName, notifications.TplPaymentSuccessful, map[string]string{
					"amount":            fmt.Sprintf("%d", expectedAmount),
					"order_id":          orderID,
					"transaction_id":    txID,
					"registration_code": reg.RegistrationCode,
					"challenge_title":   reg.ChallengeTitle,
					"payment_stage":     stageLabel,
					"registration_type": reg.RegistrationType,
				})
				var fallbackAdmins []string
				if s.cfg != nil && s.cfg.BootstrapAdminEmail != "" {
					fallbackAdmins = []string{s.cfg.BootstrapAdminEmail}
				}
				s.notif.NotifyAdminsByRoles(
					ctx,
					[]string{string(models.RoleSuperAdmin), string(models.RoleFinanceManager)},
					fallbackAdmins,
					false,
					notifications.TplAdminPaymentAlert,
					map[string]string{
						"amount":            fmt.Sprintf("%d", expectedAmount),
						"order_id":          orderID,
						"transaction_id":    txID,
						"registration_code": reg.RegistrationCode,
						"challenge_title":   reg.ChallengeTitle,
						"payment_stage":     stageLabel,
						"leader_name":       leaderName,
						"leader_email":      reg.TeamLeaderEmail,
					},
				)
				// Team Leader already received TplPaymentSuccessful above; notify non-leader squad members on Stage 1 confirmation only.
				if payStage != "SELECTION" {
					for _, member := range reg.Participants {
						if strings.EqualFold(strings.TrimSpace(member.Email), strings.TrimSpace(reg.TeamLeaderEmail)) {
							continue
						}
						s.notif.SendTemplate(ctx, member.Email, member.FullName, notifications.TplRegistrationConfirmed, map[string]string{
							"registration_code": reg.RegistrationCode,
							"challenge_title":   reg.ChallengeTitle,
							"registration_type": reg.RegistrationType,
							"payment_stage":     stageLabel,
							"amount":            fmt.Sprintf("%d", expectedAmount),
						})
					}
				}
			}
		case "FAILED", "CANCELLED":
			s.notif.SendTemplate(ctx, reg.TeamLeaderEmail, leaderName, notifications.TplPaymentFailed, map[string]string{
				"order_id":          orderID,
				"registration_code": reg.RegistrationCode,
				"challenge_title":   reg.ChallengeTitle,
				"payment_stage":     stageLabel,
				"registration_type": reg.RegistrationType,
			})
		case "PENDING":
			s.notif.SendTemplate(ctx, reg.TeamLeaderEmail, leaderName, notifications.TplPaymentPending, map[string]string{
				"order_id":          orderID,
				"registration_code": reg.RegistrationCode,
				"challenge_title":   reg.ChallengeTitle,
				"payment_stage":     stageLabel,
				"registration_type": reg.RegistrationType,
			})
		}
	}

	s.audit.Log(ctx, actorSource, nil, leaderEmail, "payment_status_updated", "payment", orderID, map[string]interface{}{
		"from_status":  oldPayStatus,
		"to_status":    targetStatus,
		"tx_id":        txID,
		"late_payment": latePayment,
	}, ip, ua)

	realtime.Publish(ctx, s.cache, realtime.ChannelAdmin, "payments_updated", map[string]interface{}{"order_id": orderID})
	seenRealtime := make(map[string]struct{})
	if leaderEmail != "" {
		norm := strings.ToLower(strings.TrimSpace(leaderEmail))
		seenRealtime[norm] = struct{}{}
		realtime.Publish(ctx, s.cache, realtime.UserChannel(norm), "payment_updated", map[string]interface{}{"order_id": orderID})
	}
	if reg != nil {
		for _, m := range reg.Participants {
			norm := strings.ToLower(strings.TrimSpace(m.Email))
			if norm == "" {
				continue
			}
			if _, ok := seenRealtime[norm]; ok {
				continue
			}
			seenRealtime[norm] = struct{}{}
			realtime.Publish(ctx, s.cache, realtime.UserChannel(norm), "payment_updated", map[string]interface{}{"order_id": orderID})
		}
	}

	return pay, reg, nil
}

func (s *PaymentService) GetPaymentByOrderID(ctx context.Context, orderID string) (*models.Payment, error) {
	var pay models.Payment
	err := s.pool.QueryRow(ctx, `
		SELECT p.id, p.registration_id, p.order_id, COALESCE(p.transaction_id, ''), p.amount, p.currency,
		       p.provider, COALESCE(p.payment_stage, 'INITIAL'), p.payment_status, COALESCE(p.provider_reference, ''), COALESCE(p.provider_session_id, ''),
		       COALESCE(p.failure_reason, ''),
		       COALESCE((SELECT pr.refund_id FROM payment_refunds pr WHERE pr.payment_id = p.id ORDER BY pr.created_at DESC LIMIT 1), ''),
		       COALESCE((SELECT SUM(pr.amount) FROM payment_refunds pr WHERE pr.payment_id = p.id AND pr.refund_status IN ('PENDING', 'SUCCESS')), 0),
		       (SELECT MAX(pr.refunded_at) FROM payment_refunds pr WHERE pr.payment_id = p.id AND pr.refund_status = 'SUCCESS'),
		       p.verified_at, p.created_at, p.updated_at
		FROM payments p
		WHERE p.order_id = $1
	`, orderID).Scan(
		&pay.ID, &pay.RegistrationID, &pay.OrderID, &pay.TransactionID, &pay.Amount, &pay.Currency,
		&pay.Provider, &pay.PaymentStage, &pay.PaymentStatus, &pay.ProviderReference, &pay.ProviderSessionID,
		&pay.FailureReason, &pay.RefundID, &pay.RefundAmount, &pay.RefundedAt, &pay.VerifiedAt, &pay.CreatedAt, &pay.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrOrderNotFound
		}
		return nil, err
	}
	rRows, rErr := s.pool.Query(ctx, `
		SELECT id, payment_id, refund_id, COALESCE(cf_refund_id, ''), amount, currency,
		       refund_status, COALESCE(reason, ''), initiated_by, refunded_at, created_at, updated_at
		FROM payment_refunds
		WHERE payment_id = $1
		ORDER BY created_at DESC
	`, pay.ID)
	if rErr == nil {
		defer rRows.Close()
		for rRows.Next() {
			var pr models.PaymentRefund
			if rRows.Scan(&pr.ID, &pr.PaymentID, &pr.RefundID, &pr.CFRefundID, &pr.Amount, &pr.Currency,
				&pr.RefundStatus, &pr.Reason, &pr.InitiatedBy, &pr.RefundedAt, &pr.CreatedAt, &pr.UpdatedAt) == nil {
				pay.Refunds = append(pay.Refunds, pr)
			}
		}
	}
	s.populateProviderEnv(&pay)
	return &pay, nil
}

// ReconcilePaymentByAdmin lets authorised Finance/Super Admin reconcile a pending/failed order with audit trail & evidence.
func (s *PaymentService) ReconcilePaymentByAdmin(ctx context.Context, orderID, newStatus, txRef, evidenceNote string, adminID uuid.UUID, adminEmail, ip, ua string) (*models.Payment, error) {
	if newStatus != "SUCCESS" && newStatus != "FAILED" && newStatus != "CANCELLED" {
		return nil, fmt.Errorf("invalid reconciliation status: %s", newStatus)
	}
	if strings.TrimSpace(evidenceNote) == "" {
		return nil, errors.New("reconciliation requires an evidence note")
	}

	payload, _ := json.Marshal(map[string]string{
		"reconciled_by": adminEmail,
		"evidence":      evidenceNote,
		"tx_ref":        txRef,
	})
	pay, _, err := s.applyPaymentStatusAtomic(ctx, orderID, txRef, txRef, newStatus, evidenceNote, string(payload), "admin", 0, "", ip, ua)
	if err != nil {
		return nil, err
	}

	s.audit.Log(ctx, "admin", &adminID, adminEmail, "admin_payment_reconciled", "payment", orderID, map[string]interface{}{
		"new_status": newStatus,
		"tx_ref":     txRef,
		"evidence":   evidenceNote,
	}, ip, ua)

	return pay, nil
}

func (s *PaymentService) applyRefundWebhook(ctx context.Context, evt *payments.WebhookEvent, rawPayload, ip, ua string) (*models.Payment, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var payID, regID uuid.UUID
	var oldPayStatus, oldRegStatus, leaderEmail, provider, payStage, currency string
	var expectedAmount int
	err = tx.QueryRow(ctx, `
		SELECT p.id, p.registration_id, p.payment_status, r.registration_status, r.team_leader_email,
		       p.provider, COALESCE(p.payment_stage, 'INITIAL'), p.amount, p.currency
		FROM payments p
		JOIN registrations r ON r.id = p.registration_id
		WHERE p.order_id = $1
		FOR UPDATE OF p, r
	`, evt.OrderID).Scan(&payID, &regID, &oldPayStatus, &oldRegStatus, &leaderEmail, &provider, &payStage, &expectedAmount, &currency)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrOrderNotFound
		}
		return nil, err
	}

	if (evt.RefundAmountINR > expectedAmount) || (evt.Currency != "" && !strings.EqualFold(evt.Currency, currency)) {
		return nil, ErrAmountMismatch
	}

	refundAmt := evt.RefundAmountINR
	if refundAmt <= 0 {
		refundAmt = expectedAmount
	}

	refID := strings.TrimSpace(evt.RefundID)
	if refID == "" {
		refID = fmt.Sprintf("REF-WH-%s", strings.TrimPrefix(evt.OrderID, "ORD-"))
	}

	if rawPayload == "" {
		rawPayload = "{}"
	}

	var existingStatus string
	_ = tx.QueryRow(ctx, `SELECT refund_status FROM payment_refunds WHERE refund_id = $1 FOR UPDATE`, refID).Scan(&existingStatus)
	if existingStatus == "SUCCESS" || (existingStatus == "" && oldPayStatus == "REFUNDED") {
		_ = tx.Commit(ctx)
		return s.GetPaymentByOrderID(ctx, evt.OrderID)
	}

	var priorSuccessSum int
	_ = tx.QueryRow(ctx, `
		SELECT COALESCE(SUM(amount), 0) FROM payment_refunds
		WHERE payment_id = $1 AND refund_status = 'SUCCESS' AND refund_id <> $2
	`, payID, refID).Scan(&priorSuccessSum)
	if priorSuccessSum+refundAmt > expectedAmount {
		return nil, ErrAmountMismatch
	}

	if _, err = tx.Exec(ctx, `
		INSERT INTO payment_refunds (
			payment_id, registration_id, refund_id, cf_refund_id, amount, currency,
			refund_status, reason, provider_payload, refunded_at
		) VALUES ($1, $2, $3, $4, $5, $6, 'SUCCESS', $7, $8::jsonb, NOW())
		ON CONFLICT (refund_id) DO UPDATE SET
			cf_refund_id = COALESCE(NULLIF(EXCLUDED.cf_refund_id, ''), payment_refunds.cf_refund_id),
			amount = EXCLUDED.amount,
			refund_status = 'SUCCESS',
			reason = COALESCE(NULLIF(EXCLUDED.reason, ''), payment_refunds.reason),
			provider_payload = EXCLUDED.provider_payload,
			refunded_at = COALESCE(payment_refunds.refunded_at, NOW()),
			updated_at = NOW()
	`, payID, regID, refID, strings.TrimSpace(evt.ProviderReference), refundAmt, currency, strings.TrimSpace(evt.FailureReason), rawPayload); err != nil {
		return nil, err
	}

	totalRefunded := priorSuccessSum + refundAmt
	newPayStatus := oldPayStatus
	if totalRefunded >= expectedAmount {
		newPayStatus = "REFUNDED"
	}

	_, err = tx.Exec(ctx, `
		UPDATE payments SET
			payment_status = $2,
			provider_reference = COALESCE(NULLIF($3, ''), provider_reference),
			failure_reason = COALESCE(NULLIF($4, ''), failure_reason),
			updated_at = NOW()
		WHERE id = $1
	`, payID, newPayStatus, evt.ProviderReference, evt.FailureReason)
	if err != nil {
		return nil, err
	}

	if payStage == "SELECTION" {
		_, err = tx.Exec(ctx, `
			UPDATE registrations SET
				selection_paid_amount = GREATEST(0, selection_paid_amount - $2),
				total_amount = GREATEST(0, total_amount - $2),
				updated_at = NOW()
			WHERE id = $1
		`, regID, refundAmt)
	} else if totalRefunded >= expectedAmount {
		_, err = tx.Exec(ctx, `
			UPDATE registrations SET
				initial_paid_amount = GREATEST(0, initial_paid_amount - $2),
				total_amount = GREATEST(0, total_amount - $2),
				payment_status = 'REFUNDED',
				registration_status = 'CANCELLED',
				updated_at = NOW()
			WHERE id = $1
		`, regID, refundAmt)
		_, _ = tx.Exec(ctx, `
			UPDATE registration_reviews SET payment_unlocked = FALSE, updated_at = NOW() WHERE registration_id = $1
		`, regID)
		if err == nil && oldRegStatus != "CANCELLED" {
			_, _ = tx.Exec(ctx, `
				INSERT INTO registration_status_history (registration_id, from_status, to_status, changed_by_type, reason)
				VALUES ($1, $2, 'CANCELLED', 'webhook', $3)
			`, regID, oldRegStatus, fmt.Sprintf("Payment refunded (order %s, refund %s)", evt.OrderID, refID))
		}
	} else {
		_, err = tx.Exec(ctx, `
			UPDATE registrations SET
				initial_paid_amount = GREATEST(0, initial_paid_amount - $2),
				total_amount = GREATEST(0, total_amount - $2),
				updated_at = NOW()
			WHERE id = $1
		`, regID, refundAmt)
	}
	if err != nil {
		return nil, err
	}
	_, _ = tx.Exec(ctx, `
		INSERT INTO payment_attempts (payment_id, registration_id, attempt_number, provider, status, response_payload)
		VALUES ($1, $2, (SELECT COALESCE(MAX(attempt_number), 0) + 1 FROM payment_attempts WHERE registration_id = $2), $3, 'REFUNDED', $4::jsonb)
	`, payID, regID, provider, rawPayload)

	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}

	if s.notif != nil {
		s.notif.NotifyAdminsByRoles(
			ctx,
			[]string{string(models.RoleSuperAdmin), string(models.RoleFinanceManager)},
			[]string{s.cfg.BootstrapAdminEmail},
			false,
			notifications.TplAdminFinanceAlert,
			map[string]string{
				"alert_type": "Payment Refund Processed",
				"order_id":   evt.OrderID,
				"details":    fmt.Sprintf("Refund %s for %s %d settled via Cashfree webhook.", evt.RefundID, currency, refundAmt),
			},
		)
	}
	s.audit.Log(ctx, "webhook", nil, leaderEmail, "payment_refunded", "payment", evt.OrderID, map[string]interface{}{
		"refund_id":     evt.RefundID,
		"refund_amount": refundAmt,
		"stage":         payStage,
	}, ip, ua)

	return s.GetPaymentByOrderID(ctx, evt.OrderID)
}

// ReconcilePendingOrders polls open Cashfree orders older than 45s so abandoned tabs/delayed webhooks settle automatically.
func (s *PaymentService) ReconcilePendingOrders(ctx context.Context) (int, error) {
	if s.provider == nil || s.provider.Name() != "cashfree" {
		return 0, nil
	}

	type pendingOrderRow struct {
		orderID       string
		paymentStatus string
	}
	rows, err := s.pool.Query(ctx, `
		SELECT order_id, payment_status
		FROM payments
		WHERE provider = 'cashfree'
		  AND payment_status IN ('CREATED', 'PENDING')
		  AND created_at < NOW() - INTERVAL '45 seconds'
		ORDER BY updated_at ASC
		LIMIT 25
	`)
	if err != nil {
		return 0, err
	}
	var candidates []pendingOrderRow
	for rows.Next() {
		var r pendingOrderRow
		if scanErr := rows.Scan(&r.orderID, &r.paymentStatus); scanErr == nil {
			candidates = append(candidates, r)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}

	updated := 0
	for _, item := range candidates {
		res, fetchErr := s.provider.FetchOrderStatus(ctx, item.orderID)
		if fetchErr != nil || res == nil {
			continue
		}
		if res.Status == item.paymentStatus || (item.paymentStatus == "CREATED" && res.Status == "PENDING" && res.TransactionID == "") {
			continue
		}
		if _, _, applyErr := s.applyPaymentStatusWithCompletion(
			ctx, item.orderID, res.TransactionID, res.ProviderReference, res.Status, res.FailureReason,
			res.RawPayload, "reconcile_worker", res.AmountINR, res.Currency, res.CompletedAt, "", "",
		); applyErr == nil {
			updated++
		} else if s.logger != nil {
			s.logger.Warn("payment_worker_reconcile_failed", "order_id", item.orderID, "error", applyErr)
		}
	}

	// Reconcile any in-flight initiated refunds that have not yet settled as SUCCESS in payment_refunds.
	refRows, refErr := s.pool.Query(ctx, `
		SELECT p.order_id, pr.refund_id, pr.amount, pr.currency
		FROM payment_refunds pr
		JOIN payments p ON p.id = pr.payment_id
		WHERE p.provider = 'cashfree'
		  AND pr.refund_status = 'PENDING'
		ORDER BY pr.updated_at ASC
		LIMIT 15
	`)
	if refErr == nil {
		type pendingRefundRow struct {
			orderID, refundID, currency string
			amountINR                   int
		}
		var refCandidates []pendingRefundRow
		for refRows.Next() {
			var r pendingRefundRow
			if scanErr := refRows.Scan(&r.orderID, &r.refundID, &r.amountINR, &r.currency); scanErr == nil {
				refCandidates = append(refCandidates, r)
			}
		}
		refRows.Close()
		for _, rc := range refCandidates {
			res, fetchErr := s.provider.FetchRefundStatus(ctx, rc.orderID, rc.refundID)
			if fetchErr != nil || res == nil || res.Status != "REFUNDED" {
				continue
			}
			amt := res.AmountINR
			if amt <= 0 {
				amt = rc.amountINR
			}
			curr := res.Currency
			if curr == "" {
				curr = rc.currency
			}
			if _, applyErr := s.applyRefundWebhook(ctx, &payments.WebhookEvent{
				OrderID:           rc.orderID,
				RefundID:          rc.refundID,
				ProviderReference: res.ProviderReference,
				Status:            "REFUNDED",
				RefundAmountINR:   amt,
				Currency:          curr,
				FailureReason:     res.FailureReason,
			}, res.RawPayload, "", ""); applyErr == nil {
				updated++
			}
		}
	}
	return updated, nil
}

func (s *PaymentService) recordException(ctx context.Context, payID, regID *uuid.UUID, orderID, evidenceRef, code, details string) {
	_, _ = s.pool.Exec(ctx, `
		INSERT INTO payment_exceptions (payment_id, registration_id, order_id, evidence_ref, code, details)
		VALUES ($1, $2, $3, $4, $5, $6)
	`, payID, regID, orderID, evidenceRef, code, details)
}

// InitiateRefundByAdmin initiates a full or partial refund through the configured payment provider with full audit logging.
func (s *PaymentService) InitiateRefundByAdmin(ctx context.Context, orderID string, amountINR int, reason string, adminID uuid.UUID, adminEmail, ip, ua string) (*models.Payment, error) {
	reason = strings.TrimSpace(reason)
	if len(reason) < 3 || len(reason) > 500 {
		return nil, errors.New("refund reason must be between 3 and 500 characters")
	}

	pay, err := s.GetPaymentByOrderID(ctx, orderID)
	if err != nil {
		return nil, err
	}
	if pay.PaymentStatus != "SUCCESS" {
		return nil, fmt.Errorf("only settled SUCCESS payments can be refunded (current status: %s)", pay.PaymentStatus)
	}
	var committedRefundSum int
	_ = s.pool.QueryRow(ctx, `
		SELECT COALESCE(SUM(amount), 0)
		FROM payment_refunds
		WHERE payment_id = $1 AND refund_status IN ('PENDING', 'SUCCESS')
	`, pay.ID).Scan(&committedRefundSum)
	remainingRefundable := pay.Amount - committedRefundSum
	if remainingRefundable <= 0 {
		return nil, errors.New("this payment has already been fully refunded or has a full refund pending")
	}
	if amountINR <= 0 {
		amountINR = remainingRefundable
	}
	if amountINR > remainingRefundable {
		return nil, fmt.Errorf("refund amount ₹%d exceeds remaining refundable balance ₹%d", amountINR, remainingRefundable)
	}
	if pay.Provider != s.provider.Name() {
		return nil, fmt.Errorf("order provider (%s) does not match active provider (%s)", pay.Provider, s.provider.Name())
	}

	refundID := fmt.Sprintf("REF-%s-%s", strings.TrimPrefix(pay.OrderID, "ORD-"), strings.ToUpper(uuid.NewString()[:6]))
	if len(refundID) > 40 {
		refundID = refundID[:40]
	}

	res, err := s.provider.CreateRefund(ctx, payments.RefundRequest{
		OrderID:   pay.OrderID,
		RefundID:  refundID,
		AmountINR: amountINR,
		Reason:    reason,
	})
	if err != nil {
		s.recordException(ctx, &pay.ID, &pay.RegistrationID, pay.OrderID, refundID, "refund_initiation_failed", err.Error())
		return nil, err
	}

	// Persist initiated refund row in payment_refunds before checking immediate completion.
	rawPl := strings.TrimSpace(res.RawPayload)
	if rawPl == "" {
		rawPl = "{}"
	}
	_, _ = s.pool.Exec(ctx, `
		INSERT INTO payment_refunds (
			payment_id, registration_id, refund_id, cf_refund_id, amount, currency,
			refund_status, reason, initiated_by, provider_payload
		) VALUES ($1, $2, $3, $4, $5, $6, 'PENDING', $7, $8, $9::jsonb)
		ON CONFLICT (refund_id) DO NOTHING
	`, pay.ID, pay.RegistrationID, res.RefundID, strings.TrimSpace(res.ProviderReference), amountINR, pay.Currency, reason, adminID, rawPl)

	_, _ = s.pool.Exec(ctx, `
		UPDATE payments SET
			provider_reference = COALESCE(NULLIF($2, ''), provider_reference),
			failure_reason = COALESCE(NULLIF($3, ''), failure_reason),
			updated_at = NOW()
		WHERE id = $1
	`, pay.ID, res.ProviderReference, reason)

	s.audit.Log(ctx, "admin", &adminID, adminEmail, "admin_refund_initiated", "payment", pay.OrderID, map[string]interface{}{
		"refund_id":     res.RefundID,
		"refund_amount": amountINR,
		"status":        res.Status,
		"reason":        reason,
	}, ip, ua)

	if res.Status == "REFUNDED" {
		return s.applyRefundWebhook(ctx, &payments.WebhookEvent{
			OrderID:           pay.OrderID,
			RefundID:          res.RefundID,
			ProviderReference: res.ProviderReference,
			Status:            "REFUNDED",
			RefundAmountINR:   amountINR,
			Currency:          pay.Currency,
			FailureReason:     reason,
		}, res.RawPayload, ip, ua)
	}

	return s.GetPaymentByOrderID(ctx, pay.OrderID)
}

func (s *PaymentService) ListPaymentExceptions(ctx context.Context, onlyOpen bool, page, limit int) ([]models.PaymentException, int, error) {
	if page < 1 {
		page = 1
	}
	if limit < 1 || limit > 100 {
		limit = 25
	}
	offset := (page - 1) * limit

	where := ""
	if onlyOpen {
		where = "WHERE resolved_at IS NULL"
	}

	var total int
	if err := s.pool.QueryRow(ctx, "SELECT COUNT(*) FROM payment_exceptions "+where).Scan(&total); err != nil {
		return nil, 0, err
	}

	rows, err := s.pool.Query(ctx, `
		SELECT id, payment_id, registration_id, order_id, evidence_ref, code, details,
		       resolved_at, resolved_by, resolution_note, created_at
		FROM payment_exceptions
		`+where+`
		ORDER BY created_at DESC
		LIMIT $1 OFFSET $2
	`, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	list := make([]models.PaymentException, 0)
	for rows.Next() {
		var ex models.PaymentException
		if err := rows.Scan(
			&ex.ID, &ex.PaymentID, &ex.RegistrationID, &ex.OrderID, &ex.EvidenceRef,
			&ex.Code, &ex.Details, &ex.ResolvedAt, &ex.ResolvedBy, &ex.ResolutionNote, &ex.CreatedAt,
		); err != nil {
			return nil, 0, err
		}
		list = append(list, ex)
	}
	return list, total, rows.Err()
}

func (s *PaymentService) ResolvePaymentException(ctx context.Context, exceptionID, adminID uuid.UUID, adminEmail, note, ip, ua string) error {
	note = strings.TrimSpace(note)
	if len(note) < 3 || len(note) > 500 {
		return errors.New("resolution note must be between 3 and 500 characters")
	}
	tag, err := s.pool.Exec(ctx, `
		UPDATE payment_exceptions
		SET resolved_at = NOW(), resolved_by = $2, resolution_note = $3
		WHERE id = $1 AND resolved_at IS NULL
	`, exceptionID, adminID, note)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return errors.New("payment exception not found or already resolved")
	}
	s.audit.Log(ctx, "admin", &adminID, adminEmail, "payment_exception_resolved", "payment_exception", exceptionID.String(), map[string]interface{}{
		"note": note,
	}, ip, ua)
	return nil
}
