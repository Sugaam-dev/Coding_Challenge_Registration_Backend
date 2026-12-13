package handlers

import (
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/pmrg/code-for-society/backend/internal/httputil"
	"github.com/pmrg/code-for-society/backend/internal/middleware"
	"github.com/pmrg/code-for-society/backend/internal/services"
)

type PaymentHandler struct {
	paySvc *services.PaymentService
	regSvc *services.RegistrationService
}

func NewPaymentHandler(paySvc *services.PaymentService, regSvc *services.RegistrationService) *PaymentHandler {
	return &PaymentHandler{paySvc: paySvc, regSvc: regSvc}
}

type createOrderRequest struct {
	RegistrationID string `json:"registration_id"`
}

func (h *PaymentHandler) CreateOrder(w http.ResponseWriter, r *http.Request) {
	claims, ok := middleware.GetClaims(r.Context())
	if !ok {
		httputil.Error(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required.")
		return
	}
	var req createOrderRequest
	if err := httputil.DecodeJSON(r, &req); err != nil {
		httputil.Error(w, http.StatusBadRequest, "INVALID_JSON", "Invalid request body.")
		return
	}
	regID, err := uuid.Parse(req.RegistrationID)
	if err != nil {
		httputil.Error(w, http.StatusBadRequest, "INVALID_REGISTRATION_ID", "Invalid registration ID.")
		return
	}

	idemKey := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	pay, err := h.paySvc.CreateOrder(r.Context(), regID, claims.Email, idemKey, httputil.ClientIP(r), r.UserAgent())
	if err != nil {
		switch {
		case errors.Is(err, services.ErrRegistrationNotFound):
			httputil.Error(w, http.StatusNotFound, "NOT_FOUND", err.Error())
		case errors.Is(err, services.ErrPaymentForbidden):
			httputil.Error(w, http.StatusForbidden, "FORBIDDEN", err.Error())
		case errors.Is(err, services.ErrPaymentNotUnlocked):
			httputil.Error(w, http.StatusForbidden, "PAYMENT_NOT_UNLOCKED", err.Error())
		case errors.Is(err, services.ErrPaymentWindowExpired):
			httputil.Error(w, http.StatusBadRequest, "PAYMENT_WINDOW_EXPIRED", err.Error())
		case errors.Is(err, services.ErrAlreadyConfirmed):
			httputil.Error(w, http.StatusConflict, "ALREADY_CONFIRMED", err.Error())
		case errors.Is(err, services.ErrPendingPaymentExists):
			httputil.Error(w, http.StatusConflict, "PENDING_PAYMENT_EXISTS", err.Error())
		case errors.Is(err, services.ErrIdempotencyConflict):
			httputil.Error(w, http.StatusConflict, "IDEMPOTENCY_CONFLICT", err.Error())
		default:
			httputil.Error(w, http.StatusInternalServerError, "ORDER_CREATE_ERROR", "Unable to create payment order.")
		}
		return
	}

	httputil.JSON(w, http.StatusCreated, map[string]interface{}{"payment": pay})
}

type verifyPaymentRequest struct {
	OrderID         string `json:"order_id"`
	SimulateOutcome string `json:"simulate_outcome,omitempty"`
}

func (h *PaymentHandler) VerifyPayment(w http.ResponseWriter, r *http.Request) {
	claims, ok := middleware.GetClaims(r.Context())
	if !ok {
		httputil.Error(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required.")
		return
	}
	var req verifyPaymentRequest
	if err := httputil.DecodeJSON(r, &req); err != nil {
		httputil.Error(w, http.StatusBadRequest, "INVALID_JSON", "Invalid request body.")
		return
	}
	if strings.TrimSpace(req.OrderID) == "" {
		httputil.Error(w, http.StatusBadRequest, "ORDER_ID_REQUIRED", "Order ID is required.")
		return
	}

	idemKey := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	pay, reg, err := h.paySvc.VerifyPayment(r.Context(), strings.TrimSpace(req.OrderID), claims.Email, req.SimulateOutcome, idemKey, httputil.ClientIP(r), r.UserAgent())
	if err != nil {
		switch {
		case errors.Is(err, services.ErrSimulationDisabled):
			httputil.Error(w, http.StatusForbidden, "SIMULATION_DISABLED", err.Error())
		case errors.Is(err, services.ErrOrderNotFound):
			httputil.Error(w, http.StatusNotFound, "ORDER_NOT_FOUND", err.Error())
		case errors.Is(err, services.ErrPaymentForbidden):
			httputil.Error(w, http.StatusForbidden, "FORBIDDEN", err.Error())
		case errors.Is(err, services.ErrIdempotencyConflict):
			httputil.Error(w, http.StatusConflict, "IDEMPOTENCY_CONFLICT", err.Error())
		default:
			httputil.Error(w, http.StatusBadRequest, "PAYMENT_VERIFY_ERROR", err.Error())
		}
		return
	}

	httputil.JSON(w, http.StatusOK, map[string]interface{}{
		"payment":      pay,
		"registration": reg,
	})
}

func (h *PaymentHandler) Webhook(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 128<<10))
	if err != nil {
		httputil.WriteDecodeError(w, err, "Unable to read webhook payload.")
		return
	}
	headers := make(map[string]string)
	for k, vals := range r.Header {
		if len(vals) > 0 {
			headers[strings.ToLower(k)] = vals[0]
		}
	}

	pay, err := h.paySvc.HandleWebhook(r.Context(), headers, body, httputil.ClientIP(r), r.UserAgent())
	if err != nil {
		if errors.Is(err, services.ErrWebhookUnauthorized) {
			httputil.Error(w, http.StatusUnauthorized, "INVALID_WEBHOOK_SIGNATURE", err.Error())
			return
		}
		if errors.Is(err, services.ErrOrderNotFound) {
			httputil.Error(w, http.StatusNotFound, "ORDER_NOT_FOUND", err.Error())
			return
		}
		httputil.Error(w, http.StatusBadRequest, "WEBHOOK_ERROR", httputil.SafePublicError(err, "Unable to process payment webhook."))
		return
	}
	httputil.JSON(w, http.StatusOK, map[string]interface{}{
		"received": true,
		"payment":  pay,
	})
}

func (h *PaymentHandler) GetStatus(w http.ResponseWriter, r *http.Request) {
	claims, ok := middleware.GetClaims(r.Context())
	if !ok {
		httputil.Error(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required.")
		return
	}
	orderID := chi.URLParam(r, "order_id")
	pay, err := h.paySvc.GetPaymentByOrderID(r.Context(), orderID)
	if err != nil {
		httputil.Error(w, http.StatusNotFound, "ORDER_NOT_FOUND", "Payment order not found.")
		return
	}
	isLeader, isMember, _ := h.regSvc.IsEmailInRegistration(r.Context(), pay.RegistrationID, claims.Email)
	if !isLeader && !isMember {
		httputil.Error(w, http.StatusForbidden, "FORBIDDEN", "Access denied.")
		return
	}
	httputil.JSON(w, http.StatusOK, map[string]interface{}{"payment": pay})
}
