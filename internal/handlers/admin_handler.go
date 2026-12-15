package handlers

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/pmrg/code-for-society/backend/internal/httputil"
	"github.com/pmrg/code-for-society/backend/internal/middleware"
	"github.com/pmrg/code-for-society/backend/internal/models"
	"github.com/pmrg/code-for-society/backend/internal/notifications"
	"github.com/pmrg/code-for-society/backend/internal/services"
)

type AdminHandler struct {
	adminSvc     *services.AdminService
	analyticsSvc *services.AnalyticsService
	regSvc       *services.RegistrationService
	paySvc       *services.PaymentService
	eventSvc     *services.EventService
	notifSvc     *notifications.Service
	auditSvc     *services.AuditService
	subSvc       *services.SubmissionService
}

func NewAdminHandler(
	adminSvc *services.AdminService,
	analyticsSvc *services.AnalyticsService,
	regSvc *services.RegistrationService,
	paySvc *services.PaymentService,
	eventSvc *services.EventService,
	notifSvc *notifications.Service,
	auditSvc *services.AuditService,
	subSvc ...*services.SubmissionService,
) *AdminHandler {
	var ss *services.SubmissionService
	if len(subSvc) > 0 {
		ss = subSvc[0]
	}
	return &AdminHandler{
		adminSvc:     adminSvc,
		analyticsSvc: analyticsSvc,
		regSvc:       regSvc,
		paySvc:       paySvc,
		eventSvc:     eventSvc,
		notifSvc:     notifSvc,
		auditSvc:     auditSvc,
		subSvc:       ss,
	}
}

func (h *AdminHandler) GetOverview(w http.ResponseWriter, r *http.Request) {
	stats, err := h.analyticsSvc.GetOverview(r.Context())
	if err != nil {
		httputil.Error(w, http.StatusInternalServerError, "ANALYTICS_ERROR", "Failed to load overview metrics.")
		return
	}
	httputil.JSON(w, http.StatusOK, map[string]interface{}{"overview": stats})
}

func (h *AdminHandler) GetOverviewDetails(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	metric := strings.ToLower(strings.TrimSpace(q.Get("metric")))
	if metric == "verified-revenue" || metric == "payment-health" {
		claims, ok := middleware.GetClaims(r.Context())
		if !ok || (claims.Role != string(models.RoleSuperAdmin) && claims.Role != string(models.RoleFinanceManager)) {
			httputil.Error(w, http.StatusForbidden, "FORBIDDEN", "Only Super Admin or Finance Manager can view detailed payment transactions.")
			return
		}
	}
	page, _ := strconv.Atoi(q.Get("page"))
	limit, _ := strconv.Atoi(q.Get("limit"))
	res, err := h.analyticsSvc.GetOverviewDetails(r.Context(), services.OverviewDetailFilter{
		Metric:    metric,
		Subfilter: q.Get("subfilter"),
		Sector:    q.Get("sector"),
		Search:    q.Get("q"),
		Page:      page,
		Limit:     limit,
	})
	if err != nil {
		if errors.Is(err, services.ErrInvalidOverviewMetric) {
			httputil.Error(w, http.StatusBadRequest, "INVALID_METRIC", "Unsupported overview metric requested.")
			return
		}
		httputil.Error(w, http.StatusInternalServerError, "ANALYTICS_DETAIL_ERROR", "Failed to load metric breakdown.")
		return
	}
	httputil.JSON(w, http.StatusOK, res)
}

func (h *AdminHandler) ListRegistrations(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	page, _ := strconv.Atoi(q.Get("page"))
	limit, _ := strconv.Atoi(q.Get("limit"))
	filter := services.RegistrationFilter{
		Search:              q.Get("q"),
		ChallengeSlug:       q.Get("challenge"),
		State:               q.Get("state"),
		RegistrationType:    q.Get("type"),
		ParticipantCategory: q.Get("category"),
		PaymentStatus:       q.Get("payment_status"),
		RegistrationStatus:  q.Get("registration_status"),
		WillingToPay:        q.Get("willing_to_pay"),
		Sort:                q.Get("sort"),
		Page:                page,
		Limit:               limit,
	}
	items, total, err := h.adminSvc.ListRegistrations(r.Context(), filter)
	if err != nil {
		httputil.Error(w, http.StatusInternalServerError, "REG_LIST_ERROR", "Failed to list registrations.")
		return
	}
	httputil.JSONWithMeta(w, http.StatusOK, map[string]interface{}{"registrations": items}, map[string]interface{}{
		"total": total,
		"page":  filter.Page,
		"limit": filter.Limit,
	})
}

func (h *AdminHandler) GetRegistrationDetail(w http.ResponseWriter, r *http.Request) {
	regID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		httputil.Error(w, http.StatusBadRequest, "INVALID_ID", "Invalid registration ID.")
		return
	}
	reg, err := h.regSvc.GetRegistrationByID(r.Context(), regID)
	if err != nil {
		httputil.Error(w, http.StatusNotFound, "NOT_FOUND", "Registration not found.")
		return
	}
	if h.subSvc != nil {
		if subs, subErr := h.subSvc.ListByRegistration(r.Context(), regID); subErr == nil {
			reg.Submissions = subs
		}
	}
	httputil.JSON(w, http.StatusOK, map[string]interface{}{"registration": reg})
}

func (h *AdminHandler) ExportRegistrationsCSV(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	filter := services.RegistrationFilter{
		Search:              q.Get("q"),
		ChallengeSlug:       q.Get("challenge"),
		State:               q.Get("state"),
		RegistrationType:    q.Get("type"),
		ParticipantCategory: q.Get("category"),
		PaymentStatus:       q.Get("payment_status"),
		RegistrationStatus:  q.Get("registration_status"),
		WillingToPay:        q.Get("willing_to_pay"),
		Sort:                q.Get("sort"),
	}
	data, truncated, err := h.adminSvc.ExportRegistrationsCSV(r.Context(), filter)
	if err != nil {
		httputil.Error(w, http.StatusInternalServerError, "EXPORT_ERROR", "Failed to export CSV.")
		return
	}

	if claims, ok := middleware.GetClaims(r.Context()); ok {
		aid, _ := uuid.Parse(claims.UserID)
		h.auditSvc.Log(r.Context(), "admin", &aid, claims.Email, "admin_export_registrations_csv", "registrations", "", filter, httputil.ClientIP(r), r.UserAgent())
	}

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", "attachment; filename=\"pmrg-registrations.csv\"")
	if truncated {
		w.Header().Set("X-Export-Truncated", "true")
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func (h *AdminHandler) ListPayments(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	page, _ := strconv.Atoi(q.Get("page"))
	limit, _ := strconv.Atoi(q.Get("limit"))
	items, total, err := h.adminSvc.ListPayments(
		r.Context(),
		q.Get("status"),
		q.Get("challenge_slug"),
		q.Get("payment_stage"),
		q.Get("search"),
		page,
		limit,
	)
	if err != nil {
		httputil.Error(w, http.StatusInternalServerError, "PAYMENT_LIST_ERROR", "Failed to list payments.")
		return
	}
	httputil.JSONWithMeta(w, http.StatusOK, map[string]interface{}{"payments": items}, map[string]interface{}{
		"total": total,
		"page":  page,
		"limit": limit,
	})
}

type reconcileRequest struct {
	Status       string `json:"status"`
	TxRef        string `json:"transaction_id"`
	EvidenceNote string `json:"evidence_note"`
}

func (h *AdminHandler) ReconcilePayment(w http.ResponseWriter, r *http.Request) {
	claims, ok := middleware.GetClaims(r.Context())
	if !ok {
		httputil.Error(w, http.StatusUnauthorized, "ADMIN_UNAUTHORIZED", "Admin authentication required.")
		return
	}
	aid, _ := uuid.Parse(claims.UserID)
	orderID := chi.URLParam(r, "order_id")

	var req reconcileRequest
	if err := httputil.DecodeJSON(r, &req); err != nil {
		httputil.WriteDecodeError(w, err, "Invalid reconciliation payload.")
		return
	}
	pay, err := h.paySvc.ReconcilePaymentByAdmin(r.Context(), orderID, req.Status, req.TxRef, req.EvidenceNote, aid, claims.Email, httputil.ClientIP(r), r.UserAgent())
	if err != nil {
		httputil.Error(w, http.StatusBadRequest, "RECONCILE_ERROR", httputil.SafePublicError(err, "Unable to reconcile payment."))
		return
	}
	httputil.JSON(w, http.StatusOK, map[string]interface{}{"payment": pay})
}

type refundRequest struct {
	AmountINR int    `json:"amount_inr"`
	Reason    string `json:"reason"`
}

func (h *AdminHandler) InitiateRefund(w http.ResponseWriter, r *http.Request) {
	claims, ok := middleware.GetClaims(r.Context())
	if !ok {
		httputil.Error(w, http.StatusUnauthorized, "ADMIN_UNAUTHORIZED", "Admin authentication required.")
		return
	}
	aid, _ := uuid.Parse(claims.UserID)
	orderID := chi.URLParam(r, "order_id")

	var req refundRequest
	if err := httputil.DecodeJSON(r, &req); err != nil {
		httputil.WriteDecodeError(w, err, "Invalid refund payload.")
		return
	}
	pay, err := h.paySvc.InitiateRefundByAdmin(r.Context(), orderID, req.AmountINR, req.Reason, aid, claims.Email, httputil.ClientIP(r), r.UserAgent())
	if err != nil {
		httputil.Error(w, http.StatusBadRequest, "REFUND_ERROR", httputil.SafePublicError(err, "Unable to initiate refund."))
		return
	}
	httputil.JSON(w, http.StatusOK, map[string]interface{}{"payment": pay})
}

func (h *AdminHandler) ListPaymentExceptions(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	page, _ := strconv.Atoi(q.Get("page"))
	limit, _ := strconv.Atoi(q.Get("limit"))
	onlyOpen := strings.ToLower(q.Get("only_open")) != "false"
	items, total, err := h.paySvc.ListPaymentExceptions(r.Context(), onlyOpen, page, limit)
	if err != nil {
		httputil.Error(w, http.StatusInternalServerError, "PAYMENT_EXCEPTION_ERROR", "Unable to load payment exceptions.")
		return
	}
	httputil.JSONWithMeta(w, http.StatusOK, map[string]interface{}{"exceptions": items}, map[string]interface{}{
		"total": total,
		"page":  page,
		"limit": limit,
	})
}

type resolveExceptionRequest struct {
	Note string `json:"note"`
}

func (h *AdminHandler) ResolvePaymentException(w http.ResponseWriter, r *http.Request) {
	claims, ok := middleware.GetClaims(r.Context())
	if !ok {
		httputil.Error(w, http.StatusUnauthorized, "ADMIN_UNAUTHORIZED", "Admin authentication required.")
		return
	}
	aid, _ := uuid.Parse(claims.UserID)
	exID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		httputil.Error(w, http.StatusBadRequest, "INVALID_ID", "Invalid exception ID.")
		return
	}
	var req resolveExceptionRequest
	if err := httputil.DecodeJSON(r, &req); err != nil {
		httputil.WriteDecodeError(w, err, "Invalid exception resolution payload.")
		return
	}
	if err := h.paySvc.ResolvePaymentException(r.Context(), exID, aid, claims.Email, req.Note, httputil.ClientIP(r), r.UserAgent()); err != nil {
		httputil.Error(w, http.StatusBadRequest, "PAYMENT_EXCEPTION_RESOLVE_ERROR", httputil.SafePublicError(err, "Unable to resolve payment exception."))
		return
	}
	httputil.JSON(w, http.StatusOK, map[string]interface{}{"resolved": true})
}

func (h *AdminHandler) UpdateEventConfig(w http.ResponseWriter, r *http.Request) {
	claims, _ := middleware.GetClaims(r.Context())
	ev, err := h.eventSvc.GetPrimaryEvent(r.Context())
	if err != nil {
		httputil.Error(w, http.StatusInternalServerError, "EVENT_ERROR", "Event not found.")
		return
	}

	var req services.UpdateEventConfigInput
	if err := httputil.DecodeJSON(r, &req); err != nil {
		httputil.WriteDecodeError(w, err, "Invalid event configuration payload.")
		return
	}

	updated, err := h.eventSvc.UpdateEventConfig(r.Context(), ev.ID, req)
	if err != nil {
		httputil.Error(w, http.StatusBadRequest, "CONFIG_UPDATE_ERROR", httputil.SafePublicError(err, "Failed to update event configuration."))
		return
	}

	if claims != nil {
		aid, _ := uuid.Parse(claims.UserID)
		h.auditSvc.Log(r.Context(), "admin", &aid, claims.Email, "admin_update_event_config", "event", ev.ID.String(), req, httputil.ClientIP(r), r.UserAgent())
	}
	httputil.JSON(w, http.StatusOK, map[string]interface{}{"event": updated})
}

func (h *AdminHandler) UpdateEventTiers(w http.ResponseWriter, r *http.Request) {
	claims, _ := middleware.GetClaims(r.Context())
	ev, err := h.eventSvc.GetPrimaryEvent(r.Context())
	if err != nil {
		httputil.Error(w, http.StatusInternalServerError, "EVENT_ERROR", "Event not found.")
		return
	}
	var req struct {
		GSTRatePercent    *int                      `json:"gst_rate_percent"`
		RegistrationTiers []models.RegistrationTier `json:"registration_tiers"`
	}
	if err := httputil.DecodeJSON(r, &req); err != nil {
		httputil.WriteDecodeError(w, err, "Invalid tiers payload.")
		return
	}
	updated, err := h.eventSvc.UpdateEventTiers(r.Context(), ev.ID, req.RegistrationTiers, req.GSTRatePercent)
	if err != nil {
		httputil.Error(w, http.StatusBadRequest, "TIERS_UPDATE_ERROR", httputil.SafePublicError(err, "Failed to update registration tiers."))
		return
	}
	if claims != nil {
		aid, _ := uuid.Parse(claims.UserID)
		h.auditSvc.Log(r.Context(), "admin", &aid, claims.Email, "admin_update_event_tiers", "event", ev.ID.String(), req, httputil.ClientIP(r), r.UserAgent())
	}
	httputil.JSON(w, http.StatusOK, map[string]interface{}{"event": updated})
}

func (h *AdminHandler) UpdateEventPrizes(w http.ResponseWriter, r *http.Request) {
	claims, _ := middleware.GetClaims(r.Context())
	ev, err := h.eventSvc.GetPrimaryEvent(r.Context())
	if err != nil {
		httputil.Error(w, http.StatusInternalServerError, "EVENT_ERROR", "Event not found.")
		return
	}
	var req struct {
		Prizes             []models.EventPrize `json:"prizes"`
		PrizePoolTotalINR  *int                `json:"prize_pool_total_inr"`
		PrizePoolConfirmed *bool               `json:"prize_pool_confirmed"`
	}
	if err := httputil.DecodeJSON(r, &req); err != nil {
		httputil.WriteDecodeError(w, err, "Invalid prizes payload.")
		return
	}
	updated, err := h.eventSvc.UpdateEventPrizes(r.Context(), ev.ID, req.Prizes, req.PrizePoolTotalINR, req.PrizePoolConfirmed)
	if err != nil {
		httputil.Error(w, http.StatusBadRequest, "PRIZES_UPDATE_ERROR", httputil.SafePublicError(err, "Failed to update event prizes."))
		return
	}
	if claims != nil {
		aid, _ := uuid.Parse(claims.UserID)
		h.auditSvc.Log(r.Context(), "admin", &aid, claims.Email, "admin_update_event_prizes", "event", ev.ID.String(), req, httputil.ClientIP(r), r.UserAgent())
	}
	httputil.JSON(w, http.StatusOK, map[string]interface{}{"event": updated})
}

func (h *AdminHandler) UpdateEventTimeline(w http.ResponseWriter, r *http.Request) {
	claims, _ := middleware.GetClaims(r.Context())
	ev, err := h.eventSvc.GetPrimaryEvent(r.Context())
	if err != nil {
		httputil.Error(w, http.StatusInternalServerError, "EVENT_ERROR", "Event not found.")
		return
	}
	var req struct {
		Timeline []models.TimelineStage `json:"timeline"`
	}
	if err := httputil.DecodeJSON(r, &req); err != nil {
		httputil.WriteDecodeError(w, err, "Invalid timeline payload.")
		return
	}
	updated, err := h.eventSvc.UpdateEventTimeline(r.Context(), ev.ID, req.Timeline)
	if err != nil {
		httputil.Error(w, http.StatusBadRequest, "TIMELINE_UPDATE_ERROR", httputil.SafePublicError(err, "Failed to update event timeline."))
		return
	}
	if claims != nil {
		aid, _ := uuid.Parse(claims.UserID)
		h.auditSvc.Log(r.Context(), "admin", &aid, claims.Email, "admin_update_event_timeline", "event", ev.ID.String(), req, httputil.ClientIP(r), r.UserAgent())
	}
	httputil.JSON(w, http.StatusOK, map[string]interface{}{"event": updated})
}

// ---------- Normalized Event Collection CRUD (FAQs, Timeline Stages, Prizes, Pricing Tiers) ----------

func (h *AdminHandler) ListEventFAQs(w http.ResponseWriter, r *http.Request) {
	ev, err := h.eventSvc.GetPrimaryEvent(r.Context())
	if err != nil {
		httputil.Error(w, http.StatusInternalServerError, "EVENT_ERROR", "Event not found.")
		return
	}
	items, err := h.eventSvc.ListFAQs(r.Context(), ev.ID)
	if err != nil {
		httputil.Error(w, http.StatusInternalServerError, "FAQ_LIST_ERROR", "Failed to load FAQs.")
		return
	}
	httputil.JSON(w, http.StatusOK, map[string]interface{}{"faqs": items})
}

func (h *AdminHandler) CreateEventFAQ(w http.ResponseWriter, r *http.Request) {
	claims, _ := middleware.GetClaims(r.Context())
	ev, err := h.eventSvc.GetPrimaryEvent(r.Context())
	if err != nil {
		httputil.Error(w, http.StatusInternalServerError, "EVENT_ERROR", "Event not found.")
		return
	}
	var req services.EventFAQInput
	if err := httputil.DecodeJSON(r, &req); err != nil {
		httputil.WriteDecodeError(w, err, "Invalid FAQ payload.")
		return
	}
	item, updated, err := h.eventSvc.CreateFAQ(r.Context(), ev.ID, req)
	if err != nil {
		httputil.Error(w, http.StatusBadRequest, "FAQ_CREATE_ERROR", httputil.SafePublicError(err, "Failed to create FAQ."))
		return
	}
	if claims != nil {
		aid, _ := uuid.Parse(claims.UserID)
		h.auditSvc.Log(r.Context(), "admin", &aid, claims.Email, "admin_create_event_faq", "event_faq", item.ID.String(), req, httputil.ClientIP(r), r.UserAgent())
	}
	httputil.JSON(w, http.StatusCreated, map[string]interface{}{"faq": item, "event": updated})
}

func (h *AdminHandler) UpdateEventFAQ(w http.ResponseWriter, r *http.Request) {
	claims, _ := middleware.GetClaims(r.Context())
	ev, err := h.eventSvc.GetPrimaryEvent(r.Context())
	if err != nil {
		httputil.Error(w, http.StatusInternalServerError, "EVENT_ERROR", "Event not found.")
		return
	}
	faqID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		httputil.Error(w, http.StatusBadRequest, "INVALID_ID", "Invalid FAQ ID.")
		return
	}
	var req services.EventFAQInput
	if err := httputil.DecodeJSON(r, &req); err != nil {
		httputil.WriteDecodeError(w, err, "Invalid FAQ payload.")
		return
	}
	item, updated, err := h.eventSvc.UpdateFAQ(r.Context(), ev.ID, faqID, req)
	if err != nil {
		httputil.Error(w, http.StatusBadRequest, "FAQ_UPDATE_ERROR", httputil.SafePublicError(err, "Failed to update FAQ."))
		return
	}
	if claims != nil {
		aid, _ := uuid.Parse(claims.UserID)
		h.auditSvc.Log(r.Context(), "admin", &aid, claims.Email, "admin_update_event_faq", "event_faq", faqID.String(), req, httputil.ClientIP(r), r.UserAgent())
	}
	httputil.JSON(w, http.StatusOK, map[string]interface{}{"faq": item, "event": updated})
}

func (h *AdminHandler) DeleteEventFAQ(w http.ResponseWriter, r *http.Request) {
	claims, _ := middleware.GetClaims(r.Context())
	ev, err := h.eventSvc.GetPrimaryEvent(r.Context())
	if err != nil {
		httputil.Error(w, http.StatusInternalServerError, "EVENT_ERROR", "Event not found.")
		return
	}
	faqID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		httputil.Error(w, http.StatusBadRequest, "INVALID_ID", "Invalid FAQ ID.")
		return
	}
	updated, err := h.eventSvc.DeleteFAQ(r.Context(), ev.ID, faqID)
	if err != nil {
		httputil.Error(w, http.StatusBadRequest, "FAQ_DELETE_ERROR", httputil.SafePublicError(err, "Failed to delete FAQ."))
		return
	}
	if claims != nil {
		aid, _ := uuid.Parse(claims.UserID)
		h.auditSvc.Log(r.Context(), "admin", &aid, claims.Email, "admin_delete_event_faq", "event_faq", faqID.String(), nil, httputil.ClientIP(r), r.UserAgent())
	}
	httputil.JSON(w, http.StatusOK, map[string]interface{}{"event": updated})
}

func (h *AdminHandler) ListEventTimelineStages(w http.ResponseWriter, r *http.Request) {
	ev, err := h.eventSvc.GetPrimaryEvent(r.Context())
	if err != nil {
		httputil.Error(w, http.StatusInternalServerError, "EVENT_ERROR", "Event not found.")
		return
	}
	items, err := h.eventSvc.ListTimelineStages(r.Context(), ev.ID)
	if err != nil {
		httputil.Error(w, http.StatusInternalServerError, "TIMELINE_LIST_ERROR", "Failed to load timeline stages.")
		return
	}
	httputil.JSON(w, http.StatusOK, map[string]interface{}{"timeline": items})
}

func (h *AdminHandler) CreateEventTimelineStage(w http.ResponseWriter, r *http.Request) {
	claims, _ := middleware.GetClaims(r.Context())
	ev, err := h.eventSvc.GetPrimaryEvent(r.Context())
	if err != nil {
		httputil.Error(w, http.StatusInternalServerError, "EVENT_ERROR", "Event not found.")
		return
	}
	var req services.EventTimelineInput
	if err := httputil.DecodeJSON(r, &req); err != nil {
		httputil.WriteDecodeError(w, err, "Invalid timeline stage payload.")
		return
	}
	item, updated, err := h.eventSvc.CreateTimelineStage(r.Context(), ev.ID, req)
	if err != nil {
		httputil.Error(w, http.StatusBadRequest, "TIMELINE_CREATE_ERROR", httputil.SafePublicError(err, "Failed to create timeline stage."))
		return
	}
	if claims != nil {
		aid, _ := uuid.Parse(claims.UserID)
		h.auditSvc.Log(r.Context(), "admin", &aid, claims.Email, "admin_create_timeline_stage", "event_timeline", item.ID.String(), req, httputil.ClientIP(r), r.UserAgent())
	}
	httputil.JSON(w, http.StatusCreated, map[string]interface{}{"stage": item, "event": updated})
}

func (h *AdminHandler) UpdateEventTimelineStage(w http.ResponseWriter, r *http.Request) {
	claims, _ := middleware.GetClaims(r.Context())
	ev, err := h.eventSvc.GetPrimaryEvent(r.Context())
	if err != nil {
		httputil.Error(w, http.StatusInternalServerError, "EVENT_ERROR", "Event not found.")
		return
	}
	stageID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		httputil.Error(w, http.StatusBadRequest, "INVALID_ID", "Invalid timeline stage ID.")
		return
	}
	var req services.EventTimelineInput
	if err := httputil.DecodeJSON(r, &req); err != nil {
		httputil.WriteDecodeError(w, err, "Invalid timeline stage payload.")
		return
	}
	item, updated, err := h.eventSvc.UpdateTimelineStage(r.Context(), ev.ID, stageID, req)
	if err != nil {
		httputil.Error(w, http.StatusBadRequest, "TIMELINE_UPDATE_ERROR", httputil.SafePublicError(err, "Failed to update timeline stage."))
		return
	}
	if claims != nil {
		aid, _ := uuid.Parse(claims.UserID)
		h.auditSvc.Log(r.Context(), "admin", &aid, claims.Email, "admin_update_timeline_stage", "event_timeline", stageID.String(), req, httputil.ClientIP(r), r.UserAgent())
	}
	httputil.JSON(w, http.StatusOK, map[string]interface{}{"stage": item, "event": updated})
}

func (h *AdminHandler) DeleteEventTimelineStage(w http.ResponseWriter, r *http.Request) {
	claims, _ := middleware.GetClaims(r.Context())
	ev, err := h.eventSvc.GetPrimaryEvent(r.Context())
	if err != nil {
		httputil.Error(w, http.StatusInternalServerError, "EVENT_ERROR", "Event not found.")
		return
	}
	stageID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		httputil.Error(w, http.StatusBadRequest, "INVALID_ID", "Invalid timeline stage ID.")
		return
	}
	updated, err := h.eventSvc.DeleteTimelineStage(r.Context(), ev.ID, stageID)
	if err != nil {
		httputil.Error(w, http.StatusBadRequest, "TIMELINE_DELETE_ERROR", httputil.SafePublicError(err, "Failed to delete timeline stage."))
		return
	}
	if claims != nil {
		aid, _ := uuid.Parse(claims.UserID)
		h.auditSvc.Log(r.Context(), "admin", &aid, claims.Email, "admin_delete_timeline_stage", "event_timeline", stageID.String(), nil, httputil.ClientIP(r), r.UserAgent())
	}
	httputil.JSON(w, http.StatusOK, map[string]interface{}{"event": updated})
}

func (h *AdminHandler) ListEventPrizes(w http.ResponseWriter, r *http.Request) {
	ev, err := h.eventSvc.GetPrimaryEvent(r.Context())
	if err != nil {
		httputil.Error(w, http.StatusInternalServerError, "EVENT_ERROR", "Event not found.")
		return
	}
	items, err := h.eventSvc.ListPrizes(r.Context(), ev.ID)
	if err != nil {
		httputil.Error(w, http.StatusInternalServerError, "PRIZE_LIST_ERROR", "Failed to load prizes.")
		return
	}
	httputil.JSON(w, http.StatusOK, map[string]interface{}{"prizes": items})
}

func (h *AdminHandler) CreateEventPrize(w http.ResponseWriter, r *http.Request) {
	claims, _ := middleware.GetClaims(r.Context())
	ev, err := h.eventSvc.GetPrimaryEvent(r.Context())
	if err != nil {
		httputil.Error(w, http.StatusInternalServerError, "EVENT_ERROR", "Event not found.")
		return
	}
	var req services.EventPrizeInput
	if err := httputil.DecodeJSON(r, &req); err != nil {
		httputil.WriteDecodeError(w, err, "Invalid prize payload.")
		return
	}
	item, updated, err := h.eventSvc.CreatePrize(r.Context(), ev.ID, req)
	if err != nil {
		httputil.Error(w, http.StatusBadRequest, "PRIZE_CREATE_ERROR", httputil.SafePublicError(err, "Failed to create prize."))
		return
	}
	if claims != nil {
		aid, _ := uuid.Parse(claims.UserID)
		h.auditSvc.Log(r.Context(), "admin", &aid, claims.Email, "admin_create_event_prize", "event_prize", item.ID.String(), req, httputil.ClientIP(r), r.UserAgent())
	}
	httputil.JSON(w, http.StatusCreated, map[string]interface{}{"prize": item, "event": updated})
}

func (h *AdminHandler) UpdateEventPrize(w http.ResponseWriter, r *http.Request) {
	claims, _ := middleware.GetClaims(r.Context())
	ev, err := h.eventSvc.GetPrimaryEvent(r.Context())
	if err != nil {
		httputil.Error(w, http.StatusInternalServerError, "EVENT_ERROR", "Event not found.")
		return
	}
	prizeID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		httputil.Error(w, http.StatusBadRequest, "INVALID_ID", "Invalid prize ID.")
		return
	}
	var req services.EventPrizeInput
	if err := httputil.DecodeJSON(r, &req); err != nil {
		httputil.WriteDecodeError(w, err, "Invalid prize payload.")
		return
	}
	item, updated, err := h.eventSvc.UpdatePrize(r.Context(), ev.ID, prizeID, req)
	if err != nil {
		httputil.Error(w, http.StatusBadRequest, "PRIZE_UPDATE_ERROR", httputil.SafePublicError(err, "Failed to update prize."))
		return
	}
	if claims != nil {
		aid, _ := uuid.Parse(claims.UserID)
		h.auditSvc.Log(r.Context(), "admin", &aid, claims.Email, "admin_update_event_prize", "event_prize", prizeID.String(), req, httputil.ClientIP(r), r.UserAgent())
	}
	httputil.JSON(w, http.StatusOK, map[string]interface{}{"prize": item, "event": updated})
}

func (h *AdminHandler) DeleteEventPrize(w http.ResponseWriter, r *http.Request) {
	claims, _ := middleware.GetClaims(r.Context())
	ev, err := h.eventSvc.GetPrimaryEvent(r.Context())
	if err != nil {
		httputil.Error(w, http.StatusInternalServerError, "EVENT_ERROR", "Event not found.")
		return
	}
	prizeID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		httputil.Error(w, http.StatusBadRequest, "INVALID_ID", "Invalid prize ID.")
		return
	}
	updated, err := h.eventSvc.DeletePrize(r.Context(), ev.ID, prizeID)
	if err != nil {
		httputil.Error(w, http.StatusBadRequest, "PRIZE_DELETE_ERROR", httputil.SafePublicError(err, "Failed to delete prize."))
		return
	}
	if claims != nil {
		aid, _ := uuid.Parse(claims.UserID)
		h.auditSvc.Log(r.Context(), "admin", &aid, claims.Email, "admin_delete_event_prize", "event_prize", prizeID.String(), nil, httputil.ClientIP(r), r.UserAgent())
	}
	httputil.JSON(w, http.StatusOK, map[string]interface{}{"event": updated})
}

func (h *AdminHandler) ListEventTiers(w http.ResponseWriter, r *http.Request) {
	ev, err := h.eventSvc.GetPrimaryEvent(r.Context())
	if err != nil {
		httputil.Error(w, http.StatusInternalServerError, "EVENT_ERROR", "Event not found.")
		return
	}
	items, err := h.eventSvc.ListTiers(r.Context(), ev.ID)
	if err != nil {
		httputil.Error(w, http.StatusInternalServerError, "TIER_LIST_ERROR", "Failed to load pricing tiers.")
		return
	}
	httputil.JSON(w, http.StatusOK, map[string]interface{}{"tiers": items})
}

func (h *AdminHandler) CreateEventTier(w http.ResponseWriter, r *http.Request) {
	claims, _ := middleware.GetClaims(r.Context())
	ev, err := h.eventSvc.GetPrimaryEvent(r.Context())
	if err != nil {
		httputil.Error(w, http.StatusInternalServerError, "EVENT_ERROR", "Event not found.")
		return
	}
	var req services.EventTierInput
	if err := httputil.DecodeJSON(r, &req); err != nil {
		httputil.WriteDecodeError(w, err, "Invalid pricing tier payload.")
		return
	}
	item, updated, err := h.eventSvc.CreateTier(r.Context(), ev.ID, req)
	if err != nil {
		httputil.Error(w, http.StatusBadRequest, "TIER_CREATE_ERROR", httputil.SafePublicError(err, "Failed to create pricing tier."))
		return
	}
	if claims != nil {
		aid, _ := uuid.Parse(claims.UserID)
		h.auditSvc.Log(r.Context(), "admin", &aid, claims.Email, "admin_create_event_tier", "event_tier", item.ID.String(), req, httputil.ClientIP(r), r.UserAgent())
	}
	httputil.JSON(w, http.StatusCreated, map[string]interface{}{"tier": item, "event": updated})
}

func (h *AdminHandler) UpdateEventTier(w http.ResponseWriter, r *http.Request) {
	claims, _ := middleware.GetClaims(r.Context())
	ev, err := h.eventSvc.GetPrimaryEvent(r.Context())
	if err != nil {
		httputil.Error(w, http.StatusInternalServerError, "EVENT_ERROR", "Event not found.")
		return
	}
	tierID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		httputil.Error(w, http.StatusBadRequest, "INVALID_ID", "Invalid tier ID.")
		return
	}
	var req services.EventTierInput
	if err := httputil.DecodeJSON(r, &req); err != nil {
		httputil.WriteDecodeError(w, err, "Invalid pricing tier payload.")
		return
	}
	item, updated, err := h.eventSvc.UpdateTier(r.Context(), ev.ID, tierID, req)
	if err != nil {
		httputil.Error(w, http.StatusBadRequest, "TIER_UPDATE_ERROR", httputil.SafePublicError(err, "Failed to update pricing tier."))
		return
	}
	if claims != nil {
		aid, _ := uuid.Parse(claims.UserID)
		h.auditSvc.Log(r.Context(), "admin", &aid, claims.Email, "admin_update_event_tier", "event_tier", tierID.String(), req, httputil.ClientIP(r), r.UserAgent())
	}
	httputil.JSON(w, http.StatusOK, map[string]interface{}{"tier": item, "event": updated})
}

func (h *AdminHandler) DeleteEventTier(w http.ResponseWriter, r *http.Request) {
	claims, _ := middleware.GetClaims(r.Context())
	ev, err := h.eventSvc.GetPrimaryEvent(r.Context())
	if err != nil {
		httputil.Error(w, http.StatusInternalServerError, "EVENT_ERROR", "Event not found.")
		return
	}
	tierID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		httputil.Error(w, http.StatusBadRequest, "INVALID_ID", "Invalid tier ID.")
		return
	}
	updated, err := h.eventSvc.DeleteTier(r.Context(), ev.ID, tierID)
	if err != nil {
		httputil.Error(w, http.StatusBadRequest, "TIER_DELETE_ERROR", httputil.SafePublicError(err, "Failed to delete pricing tier."))
		return
	}
	if claims != nil {
		aid, _ := uuid.Parse(claims.UserID)
		h.auditSvc.Log(r.Context(), "admin", &aid, claims.Email, "admin_delete_event_tier", "event_tier", tierID.String(), nil, httputil.ClientIP(r), r.UserAgent())
	}
	httputil.JSON(w, http.StatusOK, map[string]interface{}{"event": updated})
}

func (h *AdminHandler) ListAllChallenges(w http.ResponseWriter, r *http.Request) {
	ev, err := h.eventSvc.GetPrimaryEvent(r.Context())
	if err != nil {
		httputil.Error(w, http.StatusInternalServerError, "EVENT_ERROR", "Event not found.")
		return
	}
	list, err := h.eventSvc.ListAllChallengesAdmin(r.Context(), ev.ID)
	if err != nil {
		httputil.Error(w, http.StatusInternalServerError, "CHALLENGES_ERROR", "Failed to list challenges.")
		return
	}
	httputil.JSON(w, http.StatusOK, map[string]interface{}{"challenges": list})
}

func (h *AdminHandler) CreateChallenge(w http.ResponseWriter, r *http.Request) {
	claims, _ := middleware.GetClaims(r.Context())
	ev, err := h.eventSvc.GetPrimaryEvent(r.Context())
	if err != nil {
		httputil.Error(w, http.StatusInternalServerError, "EVENT_ERROR", "Event not found.")
		return
	}
	var req services.ChallengeUpsertInput
	if err := httputil.DecodeJSON(r, &req); err != nil {
		httputil.WriteDecodeError(w, err, "Invalid challenge payload.")
		return
	}
	ch, err := h.eventSvc.CreateChallenge(r.Context(), ev.ID, req)
	if err != nil {
		httputil.Error(w, http.StatusBadRequest, "CHALLENGE_CREATE_ERROR", httputil.SafePublicError(err, "Failed to create challenge."))
		return
	}
	if claims != nil {
		aid, _ := uuid.Parse(claims.UserID)
		h.auditSvc.Log(r.Context(), "admin", &aid, claims.Email, "admin_create_challenge", "challenge", ch.Slug, req, httputil.ClientIP(r), r.UserAgent())
	}
	httputil.JSON(w, http.StatusCreated, map[string]interface{}{"challenge": ch})
}

func (h *AdminHandler) UpdateChallenge(w http.ResponseWriter, r *http.Request) {
	claims, _ := middleware.GetClaims(r.Context())
	slug := chi.URLParam(r, "slug")
	var req services.ChallengeUpsertInput
	if err := httputil.DecodeJSON(r, &req); err != nil {
		httputil.WriteDecodeError(w, err, "Invalid challenge update payload.")
		return
	}
	ch, err := h.eventSvc.UpdateChallengeFull(r.Context(), slug, req)
	if err != nil {
		httputil.Error(w, http.StatusBadRequest, "CHALLENGE_UPDATE_ERROR", httputil.SafePublicError(err, "Failed to update challenge."))
		return
	}
	if claims != nil {
		aid, _ := uuid.Parse(claims.UserID)
		h.auditSvc.Log(r.Context(), "admin", &aid, claims.Email, "admin_update_challenge", "challenge", slug, req, httputil.ClientIP(r), r.UserAgent())
	}
	httputil.JSON(w, http.StatusOK, map[string]interface{}{"challenge": ch})
}

func (h *AdminHandler) DeleteChallenge(w http.ResponseWriter, r *http.Request) {
	claims, _ := middleware.GetClaims(r.Context())
	slug := chi.URLParam(r, "slug")
	deleted, err := h.eventSvc.DeleteChallenge(r.Context(), slug)
	if err != nil {
		if errors.Is(err, services.ErrChallengeNotFound) {
			httputil.Error(w, http.StatusNotFound, "CHALLENGE_NOT_FOUND", err.Error())
			return
		}
		httputil.Error(w, http.StatusBadRequest, "CHALLENGE_DELETE_ERROR", err.Error())
		return
	}
	if claims != nil {
		aid, _ := uuid.Parse(claims.UserID)
		h.auditSvc.Log(r.Context(), "admin", &aid, claims.Email, "admin_delete_challenge", "challenge", slug, map[string]bool{"hard_deleted": deleted}, httputil.ClientIP(r), r.UserAgent())
	}
	httputil.JSON(w, http.StatusOK, map[string]interface{}{
		"deleted":     deleted,
		"deactivated": !deleted,
	})
}

func (h *AdminHandler) ListInquiries(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	status := q.Get("status")
	page, _ := strconv.Atoi(q.Get("page"))
	limit, _ := strconv.Atoi(q.Get("limit"))
	if page < 1 {
		page = 1
	}
	if limit < 1 || limit > 100 {
		limit = 25
	}
	list, total, err := h.eventSvc.ListContactInquiries(r.Context(), status, page, limit)
	if err != nil {
		httputil.Error(w, http.StatusInternalServerError, "INQUIRIES_ERROR", "Failed to fetch contact inquiries.")
		return
	}
	httputil.JSONWithMeta(w, http.StatusOK, map[string]interface{}{"inquiries": list}, map[string]int{
		"page":  page,
		"limit": limit,
		"total": total,
	})
}

type updateInquiryReq struct {
	Status     string `json:"status"`
	AdminNotes string `json:"admin_notes"`
}

func (h *AdminHandler) UpdateInquiry(w http.ResponseWriter, r *http.Request) {
	claims, _ := middleware.GetClaims(r.Context())
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		httputil.Error(w, http.StatusBadRequest, "INVALID_ID", "Invalid inquiry ID.")
		return
	}
	var req updateInquiryReq
	if err := httputil.DecodeJSON(r, &req); err != nil {
		httputil.Error(w, http.StatusBadRequest, "INVALID_JSON", "Invalid inquiry update payload.")
		return
	}
	updated, err := h.eventSvc.UpdateContactInquiryStatus(r.Context(), id, req.Status, req.AdminNotes)
	if err != nil {
		if errors.Is(err, services.ErrInquiryNotFound) {
			httputil.Error(w, http.StatusNotFound, "NOT_FOUND", err.Error())
			return
		}
		httputil.Error(w, http.StatusBadRequest, "INQUIRY_UPDATE_ERROR", err.Error())
		return
	}
	if claims != nil {
		aid, _ := uuid.Parse(claims.UserID)
		h.auditSvc.Log(r.Context(), "admin", &aid, claims.Email, "admin_update_inquiry", "contact_inquiry", id.String(), req, httputil.ClientIP(r), r.UserAgent())
	}
	httputil.JSON(w, http.StatusOK, map[string]interface{}{"inquiry": updated})
}

func (h *AdminHandler) ListNotifications(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	page, _ := strconv.Atoi(q.Get("page"))
	limit, _ := strconv.Atoi(q.Get("limit"))
	if page < 1 {
		page = 1
	}
	if limit < 1 || limit > 100 {
		limit = 25
	}
	statusFilter := q.Get("status")
	search := q.Get("search")
	list, total, counts, err := h.eventSvc.ListNotificationsAdmin(r.Context(), statusFilter, search, page, limit)
	if err != nil {
		httputil.Error(w, http.StatusInternalServerError, "NOTIFICATIONS_ERROR", "Failed to fetch notifications.")
		return
	}
	httputil.JSONWithMeta(w, http.StatusOK, map[string]interface{}{
		"notifications": list,
		"counts":        counts,
	}, map[string]int{
		"page":  page,
		"limit": limit,
		"total": total,
	})
}

func (h *AdminHandler) ListAuditLogs(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	page, _ := strconv.Atoi(q.Get("page"))
	limit, _ := strconv.Atoi(q.Get("limit"))
	if page < 1 {
		page = 1
	}
	if limit < 1 || limit > 100 {
		limit = 25
	}
	logs, total, err := h.adminSvc.ListAuditLogs(r.Context(), page, limit)
	if err != nil {
		httputil.Error(w, http.StatusInternalServerError, "AUDIT_ERROR", "Failed to fetch audit logs.")
		return
	}
	httputil.JSONWithMeta(w, http.StatusOK, map[string]interface{}{"audit_logs": logs}, map[string]int{
		"page":  page,
		"limit": limit,
		"total": total,
	})
}

type broadcastNotificationReq struct {
	RecipientEmail string `json:"recipient_email"`
	RecipientName  string `json:"recipient_name"`
	TemplateKey    string `json:"template_key"`
	Title          string `json:"title"`
	Message        string `json:"message"`
}

func (h *AdminHandler) SendNotification(w http.ResponseWriter, r *http.Request) {
	var req broadcastNotificationReq
	if err := httputil.DecodeJSON(r, &req); err != nil {
		httputil.Error(w, http.StatusBadRequest, "INVALID_JSON", "Invalid notification payload.")
		return
	}
	email, err := services.NormalizeEmail(req.RecipientEmail)
	if err != nil {
		httputil.Error(w, http.StatusBadRequest, "INVALID_EMAIL", "Please provide a valid recipient email address.")
		return
	}
	title := strings.TrimSpace(req.Title)
	msg := strings.TrimSpace(req.Message)
	recipientName := strings.TrimSpace(req.RecipientName)
	if len(title) > 150 {
		httputil.Error(w, http.StatusBadRequest, "TITLE_TOO_LONG", "Notification title cannot exceed 150 characters.")
		return
	}
	if len(recipientName) > 150 {
		httputil.Error(w, http.StatusBadRequest, "NAME_TOO_LONG", "Recipient name cannot exceed 150 characters.")
		return
	}
	if len(msg) < 5 || len(msg) > 2000 {
		httputil.Error(w, http.StatusBadRequest, "INVALID_MESSAGE", "Notification message must be between 5 and 2000 characters.")
		return
	}
	res := h.notifSvc.SendTemplate(r.Context(), email, recipientName, notifications.TemplateKey(strings.TrimSpace(req.TemplateKey)), map[string]string{
		"title":   title,
		"message": msg,
	})
	httputil.JSON(w, http.StatusOK, map[string]interface{}{"result": res})
}

func (h *AdminHandler) RetryNotification(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		httputil.Error(w, http.StatusBadRequest, "INVALID_ID", "Invalid notification ID.")
		return
	}
	res, err := h.notifSvc.RetryByID(r.Context(), id)
	if err != nil {
		httputil.Error(w, http.StatusBadRequest, "RETRY_FAILED", err.Error())
		return
	}
	httputil.JSON(w, http.StatusOK, map[string]interface{}{"result": res, "message": "Notification queued for immediate resend."})
}

func (h *AdminHandler) RetryFailedNotifications(w http.ResponseWriter, r *http.Request) {
	count, err := h.notifSvc.RetryAllFailed(r.Context())
	if err != nil {
		httputil.Error(w, http.StatusBadRequest, "RETRY_FAILED", err.Error())
		return
	}
	httputil.JSON(w, http.StatusOK, map[string]interface{}{
		"retried": count,
		"message": fmt.Sprintf("%d failed notification(s) queued for resend.", count),
	})
}

func (h *AdminHandler) ListCategories(w http.ResponseWriter, r *http.Request) {
	ev, err := h.eventSvc.GetPrimaryEvent(r.Context())
	if err != nil {
		httputil.Error(w, http.StatusInternalServerError, "EVENT_ERROR", "Event not found.")
		return
	}
	list, err := h.eventSvc.ListCategories(r.Context(), ev.ID, true)
	if err != nil {
		httputil.Error(w, http.StatusInternalServerError, "CATEGORY_ERROR", "Failed to list categories.")
		return
	}
	httputil.JSON(w, http.StatusOK, map[string]interface{}{"categories": list})
}

func (h *AdminHandler) CreateCategory(w http.ResponseWriter, r *http.Request) {
	claims, _ := middleware.GetClaims(r.Context())
	ev, err := h.eventSvc.GetPrimaryEvent(r.Context())
	if err != nil {
		httputil.Error(w, http.StatusInternalServerError, "EVENT_ERROR", "Event not found.")
		return
	}
	var req services.CategoryUpsertInput
	if err := httputil.DecodeJSON(r, &req); err != nil {
		httputil.WriteDecodeError(w, err, "Invalid category payload.")
		return
	}
	cat, err := h.eventSvc.CreateCategory(r.Context(), ev.ID, req)
	if err != nil {
		httputil.Error(w, http.StatusBadRequest, "CATEGORY_CREATE_ERROR", httputil.SafePublicError(err, "Failed to create category."))
		return
	}
	if claims != nil {
		aid, _ := uuid.Parse(claims.UserID)
		h.auditSvc.Log(r.Context(), "admin", &aid, claims.Email, "admin_create_category", "challenge_category", cat.Slug, req, httputil.ClientIP(r), r.UserAgent())
	}
	httputil.JSON(w, http.StatusCreated, map[string]interface{}{"category": cat})
}

func (h *AdminHandler) UpdateCategory(w http.ResponseWriter, r *http.Request) {
	claims, _ := middleware.GetClaims(r.Context())
	slug := chi.URLParam(r, "slug")
	var req services.CategoryUpsertInput
	if err := httputil.DecodeJSON(r, &req); err != nil {
		httputil.WriteDecodeError(w, err, "Invalid category payload.")
		return
	}
	cat, err := h.eventSvc.UpdateCategory(r.Context(), slug, req)
	if err != nil {
		httputil.Error(w, http.StatusBadRequest, "CATEGORY_UPDATE_ERROR", httputil.SafePublicError(err, "Failed to update category."))
		return
	}
	if claims != nil {
		aid, _ := uuid.Parse(claims.UserID)
		h.auditSvc.Log(r.Context(), "admin", &aid, claims.Email, "admin_update_category", "challenge_category", slug, req, httputil.ClientIP(r), r.UserAgent())
	}
	httputil.JSON(w, http.StatusOK, map[string]interface{}{"category": cat})
}

func (h *AdminHandler) DeleteCategory(w http.ResponseWriter, r *http.Request) {
	claims, _ := middleware.GetClaims(r.Context())
	slug := chi.URLParam(r, "slug")
	if err := h.eventSvc.DeleteCategory(r.Context(), slug); err != nil {
		httputil.Error(w, http.StatusBadRequest, "CATEGORY_DELETE_ERROR", httputil.SafePublicError(err, "Failed to delete category."))
		return
	}
	if claims != nil {
		aid, _ := uuid.Parse(claims.UserID)
		h.auditSvc.Log(r.Context(), "admin", &aid, claims.Email, "admin_delete_category", "challenge_category", slug, nil, httputil.ClientIP(r), r.UserAgent())
	}
	httputil.JSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

func (h *AdminHandler) ListSubmissions(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	roundNum, _ := strconv.Atoi(q.Get("round"))
	page, _ := strconv.Atoi(q.Get("page"))
	limit, _ := strconv.Atoi(q.Get("limit"))
	if page < 1 {
		page = 1
	}
	if limit < 1 || limit > 100 {
		limit = 25
	}
	list, total, err := h.subSvc.ListAdmin(r.Context(), roundNum, q.Get("review_status"), page, limit)
	if err != nil {
		httputil.Error(w, http.StatusInternalServerError, "SUBMISSIONS_ERROR", "Failed to list submissions.")
		return
	}
	httputil.JSONWithMeta(w, http.StatusOK, map[string]interface{}{"submissions": list}, map[string]int{
		"page":  page,
		"limit": limit,
		"total": total,
	})
}

type reviewSubmissionReq struct {
	ReviewStatus  string `json:"review_status"`
	Score         *int   `json:"score"`
	ReviewerNotes string `json:"reviewer_notes"`
}

func (h *AdminHandler) ReviewSubmission(w http.ResponseWriter, r *http.Request) {
	claims, _ := middleware.GetClaims(r.Context())
	subID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		httputil.Error(w, http.StatusBadRequest, "INVALID_ID", "Invalid submission ID.")
		return
	}
	var req reviewSubmissionReq
	if err := httputil.DecodeJSON(r, &req); err != nil {
		httputil.WriteDecodeError(w, err, "Invalid review payload.")
		return
	}
	var aid uuid.UUID
	var aEmail string
	if claims != nil {
		aid, _ = uuid.Parse(claims.UserID)
		aEmail = claims.Email
	}
	sub, err := h.subSvc.ReviewAdmin(r.Context(), subID, aid, aEmail, req.ReviewStatus, req.Score, req.ReviewerNotes, httputil.ClientIP(r), r.UserAgent())
	if err != nil {
		httputil.Error(w, http.StatusBadRequest, "REVIEW_ERROR", httputil.SafePublicError(err, "Failed to review submission."))
		return
	}
	httputil.JSON(w, http.StatusOK, map[string]interface{}{"submission": sub})
}

func (h *AdminHandler) UpdatePaymentAccess(w http.ResponseWriter, r *http.Request) {
	claims, ok := middleware.GetClaims(r.Context())
	if !ok {
		httputil.Error(w, http.StatusUnauthorized, "ADMIN_UNAUTHORIZED", "Admin authentication required.")
		return
	}
	aid, _ := uuid.Parse(claims.UserID)
	regID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		httputil.Error(w, http.StatusBadRequest, "INVALID_ID", "Invalid registration ID.")
		return
	}

	var req services.PaymentAccessInput
	if err := httputil.DecodeJSON(r, &req); err != nil {
		httputil.Error(w, http.StatusBadRequest, "INVALID_JSON", "Invalid payment access payload.")
		return
	}

	reg, err := h.adminSvc.AdminUpdatePaymentAccess(r.Context(), regID, req, aid, claims.Email, httputil.ClientIP(r), r.UserAgent())
	if err != nil {
		if errors.Is(err, services.ErrRegistrationNotFound) {
			httputil.Error(w, http.StatusNotFound, "NOT_FOUND", err.Error())
			return
		}
		httputil.Error(w, http.StatusBadRequest, "PAYMENT_ACCESS_ERROR", err.Error())
		return
	}
	h.analyticsSvc.InvalidateOverviewCache(r.Context())
	httputil.JSON(w, http.StatusOK, map[string]interface{}{"registration": reg})
}

func (h *AdminHandler) BulkUpdatePaymentAccess(w http.ResponseWriter, r *http.Request) {
	claims, ok := middleware.GetClaims(r.Context())
	if !ok {
		httputil.Error(w, http.StatusUnauthorized, "ADMIN_UNAUTHORIZED", "Admin authentication required.")
		return
	}
	aid, _ := uuid.Parse(claims.UserID)

	var req services.BulkPaymentAccessInput
	if err := httputil.DecodeJSON(r, &req); err != nil {
		httputil.Error(w, http.StatusBadRequest, "INVALID_JSON", "Invalid bulk payment access payload.")
		return
	}

	res, err := h.adminSvc.AdminBulkUpdatePaymentAccess(r.Context(), req, aid, claims.Email, httputil.ClientIP(r), r.UserAgent())
	if err != nil {
		httputil.Error(w, http.StatusBadRequest, "BULK_PAYMENT_ACCESS_ERROR", err.Error())
		return
	}
	h.analyticsSvc.InvalidateOverviewCache(r.Context())
	httputil.JSON(w, http.StatusOK, map[string]interface{}{"result": res})
}

func (h *AdminHandler) ListUsers(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	page, _ := strconv.Atoi(q.Get("page"))
	limit, _ := strconv.Atoi(q.Get("limit"))
	users, total, err := h.adminSvc.ListUsers(r.Context(), q.Get("q"), page, limit)
	if err != nil {
		httputil.Error(w, http.StatusInternalServerError, "USER_LIST_ERROR", "Failed to list users.")
		return
	}
	if page <= 0 {
		page = 1
	}
	if limit <= 0 || limit > 100 {
		limit = 25
	}
	httputil.JSONWithMeta(w, http.StatusOK, map[string]interface{}{"users": users}, map[string]interface{}{
		"total": total,
		"page":  page,
		"limit": limit,
	})
}

func (h *AdminHandler) GetUserDetail(w http.ResponseWriter, r *http.Request) {
	userID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		httputil.Error(w, http.StatusBadRequest, "INVALID_ID", "Invalid user ID.")
		return
	}
	detail, err := h.adminSvc.GetUserFullDetail(r.Context(), userID)
	if err != nil {
		if errors.Is(err, services.ErrUserNotFound) {
			httputil.Error(w, http.StatusNotFound, "NOT_FOUND", err.Error())
			return
		}
		httputil.Error(w, http.StatusInternalServerError, "USER_DETAIL_ERROR", "Failed to load user details.")
		return
	}
	httputil.JSON(w, http.StatusOK, map[string]interface{}{"detail": detail})
}

func (h *AdminHandler) GetUserDeletePreview(w http.ResponseWriter, r *http.Request) {
	userID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		httputil.Error(w, http.StatusBadRequest, "INVALID_ID", "Invalid user ID.")
		return
	}
	preview, err := h.adminSvc.GetUserDeletePreview(r.Context(), userID)
	if err != nil {
		if errors.Is(err, services.ErrUserNotFound) {
			httputil.Error(w, http.StatusNotFound, "NOT_FOUND", err.Error())
			return
		}
		httputil.Error(w, http.StatusInternalServerError, "USER_PREVIEW_ERROR", "Failed to load user delete preview.")
		return
	}
	httputil.JSON(w, http.StatusOK, map[string]interface{}{"preview": preview})
}

func (h *AdminHandler) DeleteUser(w http.ResponseWriter, r *http.Request) {
	claims, ok := middleware.GetClaims(r.Context())
	if !ok {
		httputil.Error(w, http.StatusUnauthorized, "ADMIN_UNAUTHORIZED", "Admin authentication required.")
		return
	}
	aid, _ := uuid.Parse(claims.UserID)
	userID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		httputil.Error(w, http.StatusBadRequest, "INVALID_ID", "Invalid user ID.")
		return
	}
	deleted, err := h.adminSvc.DeleteUserForce(r.Context(), userID, aid, claims.Email, httputil.ClientIP(r), r.UserAgent())
	if err != nil {
		if errors.Is(err, services.ErrUserNotFound) {
			httputil.Error(w, http.StatusNotFound, "NOT_FOUND", err.Error())
			return
		}
		httputil.Error(w, http.StatusInternalServerError, "USER_DELETE_ERROR", "Failed to delete user.")
		return
	}
	h.analyticsSvc.InvalidateOverviewCache(r.Context())
	httputil.JSON(w, http.StatusOK, map[string]interface{}{
		"deleted": deleted,
		"message": "User and all associated records deleted.",
	})
}

func (h *AdminHandler) ListAdmins(w http.ResponseWriter, r *http.Request) {
	claims, ok := middleware.GetClaims(r.Context())
	if !ok {
		httputil.Error(w, http.StatusUnauthorized, "ADMIN_UNAUTHORIZED", "Admin authentication required.")
		return
	}
	aid, _ := uuid.Parse(claims.UserID)
	admins, err := h.adminSvc.ListAdmins(r.Context(), aid)
	if err != nil {
		httputil.Error(w, http.StatusInternalServerError, "ADMIN_LIST_ERROR", "Failed to list admin accounts.")
		return
	}
	httputil.JSON(w, http.StatusOK, map[string]interface{}{"admins": admins})
}

func (h *AdminHandler) GetAdminDeletePreview(w http.ResponseWriter, r *http.Request) {
	claims, ok := middleware.GetClaims(r.Context())
	if !ok {
		httputil.Error(w, http.StatusUnauthorized, "ADMIN_UNAUTHORIZED", "Admin authentication required.")
		return
	}
	aid, _ := uuid.Parse(claims.UserID)
	targetID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		httputil.Error(w, http.StatusBadRequest, "INVALID_ID", "Invalid admin ID.")
		return
	}
	preview, err := h.adminSvc.GetAdminDeletePreview(r.Context(), targetID, aid)
	if err != nil {
		if errors.Is(err, services.ErrAdminNotFound) {
			httputil.Error(w, http.StatusNotFound, "NOT_FOUND", err.Error())
			return
		}
		httputil.Error(w, http.StatusInternalServerError, "ADMIN_PREVIEW_ERROR", "Failed to load admin delete preview.")
		return
	}
	httputil.JSON(w, http.StatusOK, map[string]interface{}{"preview": preview})
}

func (h *AdminHandler) DeleteAdmin(w http.ResponseWriter, r *http.Request) {
	claims, ok := middleware.GetClaims(r.Context())
	if !ok {
		httputil.Error(w, http.StatusUnauthorized, "ADMIN_UNAUTHORIZED", "Admin authentication required.")
		return
	}
	aid, _ := uuid.Parse(claims.UserID)
	targetID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		httputil.Error(w, http.StatusBadRequest, "INVALID_ID", "Invalid admin ID.")
		return
	}
	deleted, err := h.adminSvc.DeleteAdminForce(r.Context(), targetID, aid, claims.Email, httputil.ClientIP(r), r.UserAgent())
	if err != nil {
		if errors.Is(err, services.ErrAdminNotFound) {
			httputil.Error(w, http.StatusNotFound, "NOT_FOUND", err.Error())
			return
		}
		if errors.Is(err, services.ErrCannotDeleteSelf) || errors.Is(err, services.ErrLastSuperAdmin) {
			httputil.Error(w, http.StatusBadRequest, "ADMIN_DELETE_BLOCKED", err.Error())
			return
		}
		httputil.Error(w, http.StatusInternalServerError, "ADMIN_DELETE_ERROR", "Failed to delete admin account.")
		return
	}
	httputil.JSON(w, http.StatusOK, map[string]interface{}{
		"deleted": deleted,
		"message": "Admin account deleted.",
	})
}

func (h *AdminHandler) CreateAdmin(w http.ResponseWriter, r *http.Request) {
	claims, ok := middleware.GetClaims(r.Context())
	if !ok {
		httputil.Error(w, http.StatusUnauthorized, "ADMIN_UNAUTHORIZED", "Admin authentication required.")
		return
	}
	aid, _ := uuid.Parse(claims.UserID)
	var req services.CreateAdminInput
	if err := httputil.DecodeJSON(r, &req); err != nil {
		httputil.WriteDecodeError(w, err, "Invalid admin creation payload.")
		return
	}
	created, err := h.adminSvc.CreateAdminAccount(r.Context(), req, aid, claims.Email, httputil.ClientIP(r), r.UserAgent())
	if err != nil {
		if errors.Is(err, services.ErrAdminEmailExists) {
			httputil.Error(w, http.StatusConflict, "ADMIN_EXISTS", err.Error())
			return
		}
		httputil.Error(w, http.StatusBadRequest, "ADMIN_CREATE_ERROR", httputil.SafePublicError(err, "Failed to create admin account."))
		return
	}
	httputil.JSON(w, http.StatusCreated, map[string]interface{}{"admin": created})
}

func (h *AdminHandler) UpdateAdmin(w http.ResponseWriter, r *http.Request) {
	claims, ok := middleware.GetClaims(r.Context())
	if !ok {
		httputil.Error(w, http.StatusUnauthorized, "ADMIN_UNAUTHORIZED", "Admin authentication required.")
		return
	}
	aid, _ := uuid.Parse(claims.UserID)
	targetID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		httputil.Error(w, http.StatusBadRequest, "INVALID_ID", "Invalid admin ID.")
		return
	}
	var req services.UpdateAdminInput
	if err := httputil.DecodeJSON(r, &req); err != nil {
		httputil.WriteDecodeError(w, err, "Invalid admin update payload.")
		return
	}
	updated, err := h.adminSvc.UpdateAdminAccount(r.Context(), targetID, req, aid, claims.Email, httputil.ClientIP(r), r.UserAgent())
	if err != nil {
		if errors.Is(err, services.ErrAdminNotFound) {
			httputil.Error(w, http.StatusNotFound, "NOT_FOUND", err.Error())
			return
		}
		httputil.Error(w, http.StatusBadRequest, "ADMIN_UPDATE_ERROR", httputil.SafePublicError(err, "Failed to update admin account."))
		return
	}
	httputil.JSON(w, http.StatusOK, map[string]interface{}{"admin": updated})
}
