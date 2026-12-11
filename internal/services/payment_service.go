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
	"github.com/pmrg/code-for-society/backend/internal/models"
	"github.com/pmrg/code-for-society/backend/internal/notifications"
	"github.com/pmrg/code-for-society/backend/internal/payments"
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

func (s *PaymentService) CreateOrder(ctx context.Context, registrationID uuid.UUID, callerEmail, idempotencyKey, ip, ua string) (*models.Payment, error) {
	reqHash := auth.HashToken(registrationID.String() + ":" + strings.ToLower(callerEmail))
	if _, cachedBody, hit, err := s.checkIdempotency(ctx, idempotencyKey, "create_order", reqHash); err != nil {
		return nil, err
	} else if hit {
		var p models.Payment
		if err := json.Unmarshal(cachedBody, &p); err == nil {
			return &p, nil
		}
	}

	if s.regSvc != nil {
		_, _ = s.regSvc.ExpireOverduePaymentWindows(ctx)
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var leaderEmail, regStatus, payStatus, regCode, currency, selStatus string
	var totalAmount, initialFee, selectionFee, initialPaid, selectionPaid int
	var paymentUnlocked bool
	var paymentDueAt *time.Time
	err = tx.QueryRow(ctx, `
		SELECT team_leader_email, registration_status, payment_status, registration_code,
		       total_amount, initial_fee_inr, selection_fee_inr, initial_paid_amount, selection_paid_amount,
		       selection_status, currency, payment_unlocked, payment_due_at
		FROM registrations
		WHERE id = $1
		FOR UPDATE
	`, registrationID).Scan(
		&leaderEmail, &regStatus, &payStatus, &regCode,
		&totalAmount, &initialFee, &selectionFee, &initialPaid, &selectionPaid,
		&selStatus, &currency, &paymentUnlocked, &paymentDueAt,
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
				SET registration_status = 'PAYMENT_EXPIRED', payment_unlocked = FALSE, updated_at = NOW()
				WHERE id = $1
			`, registrationID)
			_, _ = tx.Exec(ctx, `
				INSERT INTO registration_status_history (registration_id, from_status, to_status, changed_by_type, reason)
				VALUES ($1, $2, 'PAYMENT_EXPIRED', 'system', 'Payment window expired')
			`, registrationID, regStatus)
			_ = tx.Commit(ctx)
			if s.notif != nil {
				s.notif.SendTemplate(ctx, leaderEmail, leaderEmail, notifications.TplPaymentExpired, map[string]string{
					"registration_code": regCode,
				})
			}
			return nil, ErrPaymentWindowExpired
		}
	}

	// Reconcile or block if a CREATED/PENDING payment already exists for this stage
	var existingOrderID, existingStatus string
	err = tx.QueryRow(ctx, `
		SELECT order_id, payment_status
		FROM payments
		WHERE registration_id = $1 AND payment_stage = $2 AND payment_status IN ('CREATED', 'PENDING')
		ORDER BY created_at DESC
		LIMIT 1
	`, registrationID, payStage).Scan(&existingOrderID, &existingStatus)
	if err == nil {
		if existingStatus == "PENDING" {
			return nil, ErrPendingPaymentExists
		}
		// Reuse existing CREATED order if not paid yet instead of spawning duplicate orders
		var existingPay models.Payment
		err = tx.QueryRow(ctx, `
			SELECT id, registration_id, order_id, COALESCE(transaction_id, ''), amount, currency,
			       provider, payment_stage, payment_status, COALESCE(provider_reference, ''), COALESCE(provider_session_id, ''),
			       COALESCE(failure_reason, ''), verified_at, created_at, updated_at
			FROM payments WHERE order_id = $1
		`, existingOrderID).Scan(
			&existingPay.ID, &existingPay.RegistrationID, &existingPay.OrderID, &existingPay.TransactionID,
			&existingPay.Amount, &existingPay.Currency, &existingPay.Provider, &existingPay.PaymentStage, &existingPay.PaymentStatus,
			&existingPay.ProviderReference, &existingPay.ProviderSessionID, &existingPay.FailureReason,
			&existingPay.VerifiedAt, &existingPay.CreatedAt, &existingPay.UpdatedAt,
		)
		if err == nil {
			_ = tx.Commit(ctx)
			return &existingPay, nil
		}
	}

	var leaderName, leaderPhone string
	_ = tx.QueryRow(ctx, `
		SELECT full_name, phone FROM participants WHERE registration_id = $1 AND is_team_leader = TRUE LIMIT 1
	`, registrationID).Scan(&leaderName, &leaderPhone)

	orderID := fmt.Sprintf("ORD-%s-%s", strings.TrimPrefix(regCode, "PMRG-CFS-"), strings.ToUpper(uuid.NewString()[:6]))
	orderResp, err := s.provider.CreateOrder(ctx, payments.OrderRequest{
		OrderID:       orderID,
		AmountINR:     payableAmount,
		Currency:      currency,
		CustomerID:    registrationID.String(),
		CustomerName:  leaderName,
		CustomerEmail: leaderEmail,
		CustomerPhone: leaderPhone,
	})
	if err != nil {
		return nil, err
	}

	var pay models.Payment
	err = tx.QueryRow(ctx, `
		INSERT INTO payments (
			registration_id, order_id, amount, currency, provider, payment_stage, payment_status,
			provider_reference, provider_session_id
		) VALUES ($1, $2, $3, $4, $5, $6, 'CREATED', $7, $8)
		RETURNING id, registration_id, order_id, COALESCE(transaction_id, ''), amount, currency,
		          provider, payment_stage, payment_status, COALESCE(provider_reference, ''), COALESCE(provider_session_id, ''),
		          COALESCE(failure_reason, ''), verified_at, created_at, updated_at
	`, registrationID, orderResp.OrderID, payableAmount, currency, orderResp.Provider, payStage,
		orderResp.ProviderReference, orderResp.ProviderSessionID).Scan(
		&pay.ID, &pay.RegistrationID, &pay.OrderID, &pay.TransactionID, &pay.Amount, &pay.Currency,
		&pay.Provider, &pay.PaymentStage, &pay.PaymentStatus, &pay.ProviderReference, &pay.ProviderSessionID,
		&pay.FailureReason, &pay.VerifiedAt, &pay.CreatedAt, &pay.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}

	reqPayload, _ := json.Marshal(map[string]interface{}{"amount": payableAmount, "currency": currency, "stage": payStage})
	respPayload, _ := json.Marshal(orderResp)
	_, err = tx.Exec(ctx, `
		INSERT INTO payment_attempts (payment_id, registration_id, attempt_number, provider, status, request_payload, response_payload)
		VALUES ($1, $2, (SELECT COALESCE(MAX(attempt_number), 0) + 1 FROM payment_attempts WHERE registration_id = $2), $3, 'CREATED', $4, $5)
	`, pay.ID, registrationID, pay.Provider, string(reqPayload), string(respPayload))
	if err != nil {
		return nil, err
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}

	s.saveIdempotency(ctx, idempotencyKey, "create_order", reqHash, 201, pay)
	s.audit.Log(ctx, "user", nil, callerEmail, "payment_order_created", "payment", pay.OrderID, map[string]interface{}{
		"registration_id": registrationID,
		"amount":          totalAmount,
		"provider":        pay.Provider,
	}, ip, ua)

	return &pay, nil
}

func (s *PaymentService) VerifyPayment(ctx context.Context, orderID, callerEmail, simulateOutcome, idempotencyKey, ip, ua string) (*models.Payment, *models.Registration, error) {
	if simulateOutcome != "" && (!s.cfg.EnableDummyPaymentSim || s.cfg.IsProduction()) {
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

	pay, reg, err := s.applyPaymentStatusAtomic(ctx, orderID, verRes.TransactionID, verRes.ProviderReference, verRes.Status, verRes.FailureReason, verRes.RawPayload, "user_verify", 0, "", ip, ua)
	if err != nil {
		return nil, nil, err
	}

	s.saveIdempotency(ctx, idempotencyKey, "verify_payment", reqHash, 200, map[string]interface{}{
		"payment":      pay,
		"registration": reg,
	})
	return pay, reg, nil
}

// HandleWebhook processes provider webhooks idempotently with signature & amount verification.
func (s *PaymentService) HandleWebhook(ctx context.Context, headers map[string]string, rawBody []byte, ip, ua string) (*models.Payment, error) {
	evt, err := s.provider.VerifyWebhookSignature(headers, rawBody)
	if err != nil {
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
					"details":    fmt.Sprintf("Signature verification failed from IP %s: %v", ip, err),
				},
			)
		}
		return nil, ErrWebhookUnauthorized
	}

	pay, _, err := s.applyPaymentStatusAtomic(ctx, evt.OrderID, evt.TransactionID, evt.ProviderReference, evt.Status, evt.FailureReason, string(rawBody), "webhook", evt.AmountINR, evt.Currency, ip, ua)
	if err != nil {
		return nil, err
	}
	return pay, nil
}

func (s *PaymentService) applyPaymentStatusAtomic(ctx context.Context, orderID, txID, providerRef, targetStatus, failureReason, rawPayload, actorSource string, expectedEvtAmount int, expectedEvtCurrency string, ip, ua string) (*models.Payment, *models.Registration, error) {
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

	err = tx.QueryRow(ctx, `
		SELECT p.id, p.registration_id, p.payment_status, r.registration_status, r.team_leader_email, p.provider, p.payment_stage, p.amount, p.currency, r.payment_unlocked
		FROM payments p
		JOIN registrations r ON r.id = p.registration_id
		WHERE p.order_id = $1
		FOR UPDATE OF p, r
	`, orderID).Scan(&payID, &regID, &oldPayStatus, &oldRegStatus, &leaderEmail, &provider, &payStage, &expectedAmount, &currency, &paymentUnlocked)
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
					"details":    fmt.Sprintf("Expected %s %d, got %s %d (actor: %s, tx: %s)", currency, expectedAmount, expectedEvtCurrency, expectedEvtAmount, actorSource, txID),
				},
			)
		}
		return nil, nil, ErrAmountMismatch
	}

	var verifiedAt *time.Time
	newRegStatus := oldRegStatus
	var confirmedAt *time.Time

	switch targetStatus {
	case "SUCCESS":
		now := time.Now().UTC()
		verifiedAt = &now
		confirmedAt = &now
		newRegStatus = "CONFIRMED"
	case "PENDING":
		if payStage != "SELECTION" {
			newRegStatus = "PAYMENT_PROCESSING"
		}
	case "FAILED", "CANCELLED", "EXPIRED":
		if payStage != "SELECTION" {
			if paymentUnlocked || oldRegStatus == "PAYMENT_ELIGIBLE" {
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
			WHERE LOWER(email) = LOWER($2) AND status = 'ACTIVE'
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
		switch targetStatus {
		case "SUCCESS":
			s.notif.SendTemplate(ctx, reg.TeamLeaderEmail, reg.TeamName, notifications.TplPaymentSuccessful, map[string]string{
				"amount":         fmt.Sprintf("%d", reg.TotalAmount),
				"order_id":       orderID,
				"transaction_id": txID,
			})
			for _, member := range reg.Participants {
				s.notif.SendTemplate(ctx, member.Email, member.FullName, notifications.TplRegistrationConfirmed, map[string]string{
					"registration_code": reg.RegistrationCode,
					"challenge_title":   reg.ChallengeTitle,
					"registration_type": reg.RegistrationType,
					"amount":            fmt.Sprintf("%d", reg.TotalAmount),
				})
			}
		case "FAILED", "CANCELLED":
			s.notif.SendTemplate(ctx, reg.TeamLeaderEmail, reg.TeamName, notifications.TplPaymentFailed, map[string]string{
				"order_id": orderID,
			})
		case "PENDING":
			s.notif.SendTemplate(ctx, reg.TeamLeaderEmail, reg.TeamName, notifications.TplPaymentPending, map[string]string{
				"order_id": orderID,
			})
		}
	}

	s.audit.Log(ctx, actorSource, nil, leaderEmail, "payment_status_updated", "payment", orderID, map[string]interface{}{
		"from_status": oldPayStatus,
		"to_status":   targetStatus,
		"tx_id":       txID,
	}, ip, ua)

	return pay, reg, nil
}

func (s *PaymentService) GetPaymentByOrderID(ctx context.Context, orderID string) (*models.Payment, error) {
	var pay models.Payment
	err := s.pool.QueryRow(ctx, `
		SELECT id, registration_id, order_id, COALESCE(transaction_id, ''), amount, currency,
		       provider, COALESCE(payment_stage, 'INITIAL'), payment_status, COALESCE(provider_reference, ''), COALESCE(provider_session_id, ''),
		       COALESCE(failure_reason, ''), verified_at, created_at, updated_at
		FROM payments
		WHERE order_id = $1
	`, orderID).Scan(
		&pay.ID, &pay.RegistrationID, &pay.OrderID, &pay.TransactionID, &pay.Amount, &pay.Currency,
		&pay.Provider, &pay.PaymentStage, &pay.PaymentStatus, &pay.ProviderReference, &pay.ProviderSessionID,
		&pay.FailureReason, &pay.VerifiedAt, &pay.CreatedAt, &pay.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrOrderNotFound
		}
		return nil, err
	}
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
