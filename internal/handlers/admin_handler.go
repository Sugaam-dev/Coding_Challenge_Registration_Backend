package handlers

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/pmrg/code-for-society/backend/internal/httputil"
	"github.com/pmrg/code-for-society/backend/internal/middleware"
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
}

func NewAdminHandler(
	adminSvc *services.AdminService,
	analyticsSvc *services.AnalyticsService,
	regSvc *services.RegistrationService,
	paySvc *services.PaymentService,
	eventSvc *services.EventService,
	notifSvc *notifications.Service,
	auditSvc *services.AuditService,
) *AdminHandler {
	return &AdminHandler{
		adminSvc:     adminSvc,
		analyticsSvc: analyticsSvc,
		regSvc:       regSvc,
		paySvc:       paySvc,
		eventSvc:     eventSvc,
		notifSvc:     notifSvc,
		auditSvc:     auditSvc,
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
	}
	data, err := h.adminSvc.ExportRegistrationsCSV(r.Context(), filter)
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
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func (h *AdminHandler) ListPayments(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	page, _ := strconv.Atoi(q.Get("page"))
	limit, _ := strconv.Atoi(q.Get("limit"))
	items, total, err := h.adminSvc.ListPayments(r.Context(), q.Get("status"), page, limit)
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
		httputil.Error(w, http.StatusBadRequest, "INVALID_JSON", "Invalid reconciliation payload.")
		return
	}
	pay, err := h.paySvc.ReconcilePaymentByAdmin(r.Context(), orderID, req.Status, req.TxRef, req.EvidenceNote, aid, claims.Email, httputil.ClientIP(r), r.UserAgent())
	if err != nil {
		httputil.Error(w, http.StatusBadRequest, "RECONCILE_ERROR", err.Error())
		return
	}
	httputil.JSON(w, http.StatusOK, map[string]interface{}{"payment": pay})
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
		httputil.Error(w, http.StatusBadRequest, "INVALID_JSON", "Invalid event configuration payload.")
		return
	}

	updated, err := h.eventSvc.UpdateEventConfig(r.Context(), ev.ID, req)
	if err != nil {
		httputil.Error(w, http.StatusInternalServerError, "CONFIG_UPDATE_ERROR", "Failed to update event configuration.")
		return
	}

	if claims != nil {
		aid, _ := uuid.Parse(claims.UserID)
		h.auditSvc.Log(r.Context(), "admin", &aid, claims.Email, "admin_update_event_config", "event", ev.ID.String(), req, httputil.ClientIP(r), r.UserAgent())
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
		httputil.Error(w, http.StatusBadRequest, "INVALID_JSON", "Invalid challenge payload.")
		return
	}
	ch, err := h.eventSvc.CreateChallenge(r.Context(), ev.ID, req)
	if err != nil {
		httputil.Error(w, http.StatusBadRequest, "CHALLENGE_CREATE_ERROR", err.Error())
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
		httputil.Error(w, http.StatusBadRequest, "INVALID_JSON", "Invalid challenge update payload.")
		return
	}
	ch, err := h.eventSvc.UpdateChallengeFull(r.Context(), slug, req)
	if err != nil {
		httputil.Error(w, http.StatusBadRequest, "CHALLENGE_UPDATE_ERROR", err.Error())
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
	status := r.URL.Query().Get("status")
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	list, err := h.eventSvc.ListContactInquiries(r.Context(), status, limit)
	if err != nil {
		httputil.Error(w, http.StatusInternalServerError, "INQUIRIES_ERROR", "Failed to fetch contact inquiries.")
		return
	}
	httputil.JSON(w, http.StatusOK, map[string]interface{}{"inquiries": list})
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
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	list, err := h.eventSvc.ListNotificationsAdmin(r.Context(), limit)
	if err != nil {
		httputil.Error(w, http.StatusInternalServerError, "NOTIFICATIONS_ERROR", "Failed to fetch notifications.")
		return
	}
	httputil.JSON(w, http.StatusOK, map[string]interface{}{"notifications": list})
}

func (h *AdminHandler) ListAuditLogs(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	logs, err := h.adminSvc.ListAuditLogs(r.Context(), limit)
	if err != nil {
		httputil.Error(w, http.StatusInternalServerError, "AUDIT_ERROR", "Failed to fetch audit logs.")
		return
	}
	httputil.JSON(w, http.StatusOK, map[string]interface{}{"audit_logs": logs})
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
	res := h.notifSvc.SendTemplate(r.Context(), req.RecipientEmail, req.RecipientName, notifications.TemplateKey(req.TemplateKey), map[string]string{
		"title":   req.Title,
		"message": req.Message,
	})
	httputil.JSON(w, http.StatusOK, map[string]interface{}{"result": res})
}
