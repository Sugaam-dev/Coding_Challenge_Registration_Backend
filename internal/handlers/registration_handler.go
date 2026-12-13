package handlers

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/pmrg/code-for-society/backend/internal/httputil"
	"github.com/pmrg/code-for-society/backend/internal/middleware"
	"github.com/pmrg/code-for-society/backend/internal/services"
)

type RegistrationHandler struct {
	regSvc       *services.RegistrationService
	eventSvc     *services.EventService
	subSvc       *services.SubmissionService
	analyticsSvc *services.AnalyticsService
}

func NewRegistrationHandler(regSvc *services.RegistrationService, eventSvc *services.EventService, deps ...interface{}) *RegistrationHandler {
	h := &RegistrationHandler{regSvc: regSvc, eventSvc: eventSvc}
	for _, d := range deps {
		switch v := d.(type) {
		case *services.SubmissionService:
			h.subSvc = v
		case *services.AnalyticsService:
			h.analyticsSvc = v
		}
	}
	return h
}

func (h *RegistrationHandler) SaveDraft(w http.ResponseWriter, r *http.Request) {
	claims, ok := middleware.GetClaims(r.Context())
	if !ok {
		httputil.Error(w, http.StatusUnauthorized, "UNAUTHORIZED", "Please verify your email to save your draft.")
		return
	}
	uid, _ := uuid.Parse(claims.UserID)

	var req services.SaveDraftInput
	if err := httputil.DecodeJSON(r, &req); err != nil {
		httputil.WriteDecodeError(w, err, "Invalid draft payload.")
		return
	}
	draft, err := h.regSvc.SaveDraft(r.Context(), uid, claims.Email, req)
	if err != nil {
		httputil.Error(w, http.StatusInternalServerError, "DRAFT_SAVE_ERROR", "Failed to save registration draft.")
		return
	}
	httputil.JSON(w, http.StatusOK, map[string]interface{}{"draft": draft})
}

func (h *RegistrationHandler) GetDraft(w http.ResponseWriter, r *http.Request) {
	claims, ok := middleware.GetClaims(r.Context())
	if !ok {
		httputil.Error(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required.")
		return
	}
	draft, err := h.regSvc.GetActiveDraft(r.Context(), claims.Email, r.URL.Query().Get("challenge_slug"))
	if err != nil {
		if errors.Is(err, services.ErrDraftNotFound) {
			httputil.JSON(w, http.StatusOK, map[string]interface{}{"draft": nil})
			return
		}
		httputil.Error(w, http.StatusInternalServerError, "DRAFT_FETCH_ERROR", "Failed to fetch draft.")
		return
	}
	httputil.JSON(w, http.StatusOK, map[string]interface{}{"draft": draft})
}

type checkParticipantsReq struct {
	ChallengeSlug string   `json:"challenge_slug,omitempty"`
	Emails        []string `json:"emails"`
}

func (h *RegistrationHandler) CheckParticipants(w http.ResponseWriter, r *http.Request) {
	claims, ok := middleware.GetClaims(r.Context())
	if !ok {
		httputil.Error(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required.")
		return
	}
	var req checkParticipantsReq
	if err := httputil.DecodeJSON(r, &req); err != nil {
		httputil.WriteDecodeError(w, err, "Invalid participant check payload.")
		return
	}
	if len(req.Emails) > 10 {
		httputil.Error(w, http.StatusBadRequest, "TOO_MANY_EMAILS", "Too many emails provided.")
		return
	}
	conflicts, err := h.regSvc.CheckParticipantConflicts(r.Context(), claims.Email, req.ChallengeSlug, req.Emails)
	if err != nil {
		if errors.Is(err, services.ErrChallengeNotFound) {
			httputil.Error(w, http.StatusBadRequest, "INVALID_CHALLENGE", "Selected challenge does not exist.")
			return
		}
		httputil.Error(w, http.StatusInternalServerError, "CHECK_ERROR", "Unable to verify participant eligibility.")
		return
	}
	httputil.JSON(w, http.StatusOK, map[string]interface{}{"conflicts": conflicts})
}

func (h *RegistrationHandler) SubmitRegistration(w http.ResponseWriter, r *http.Request) {
	claims, ok := middleware.GetClaims(r.Context())
	if !ok {
		httputil.Error(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required.")
		return
	}
	uid, _ := uuid.Parse(claims.UserID)

	var req services.SubmitRegistrationInput
	if err := httputil.DecodeJSON(r, &req); err != nil {
		httputil.WriteDecodeError(w, err, "Invalid registration payload.")
		return
	}

	reg, err := h.regSvc.CreateOrUpdatePendingRegistration(r.Context(), uid, claims.Email, req, httputil.ClientIP(r), r.UserAgent())
	if err != nil {
		var valErr *services.ValidationError
		switch {
		case errors.As(err, &valErr):
			httputil.Error(w, http.StatusUnprocessableEntity, "VALIDATION_ERROR", "Please fix the highlighted registration fields.", valErr.Fields)
		case errors.Is(err, services.ErrRegistrationClosed):
			httputil.Error(w, http.StatusForbidden, "REGISTRATION_CLOSED", err.Error())
		case errors.Is(err, services.ErrCapacityReached):
			httputil.Error(w, http.StatusConflict, "CAPACITY_REACHED", err.Error())
		case errors.Is(err, services.ErrDuplicateRegistration):
			httputil.Error(w, http.StatusConflict, "DUPLICATE_REGISTRATION", err.Error())
		case errors.Is(err, services.ErrPendingPaymentExists):
			httputil.Error(w, http.StatusConflict, "PENDING_PAYMENT_EXISTS", err.Error())
		case errors.Is(err, services.ErrChallengeNotFound):
			httputil.Error(w, http.StatusBadRequest, "INVALID_CHALLENGE", "Selected challenge does not exist.")
		default:
			httputil.Error(w, http.StatusInternalServerError, "REGISTRATION_ERROR", "Unable to save registration.")
		}
		return
	}

	httputil.JSON(w, http.StatusCreated, map[string]interface{}{"registration": reg})
}

func (h *RegistrationHandler) GetMyRegistrations(w http.ResponseWriter, r *http.Request) {
	claims, ok := middleware.GetClaims(r.Context())
	if !ok {
		httputil.Error(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required.")
		return
	}
	regs, err := h.regSvc.GetParticipantRegistrations(r.Context(), claims.Email)
	if err != nil {
		httputil.Error(w, http.StatusInternalServerError, "FETCH_ERROR", "Failed to load registrations.")
		return
	}
	httputil.JSON(w, http.StatusOK, map[string]interface{}{"registrations": regs})
}

func (h *RegistrationHandler) GetRegistration(w http.ResponseWriter, r *http.Request) {
	claims, ok := middleware.GetClaims(r.Context())
	if !ok {
		httputil.Error(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required.")
		return
	}
	regID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		httputil.Error(w, http.StatusBadRequest, "INVALID_ID", "Invalid registration ID.")
		return
	}

	isLeader, isMember, err := h.regSvc.IsEmailInRegistration(r.Context(), regID, claims.Email)
	if err != nil || (!isLeader && !isMember) {
		httputil.Error(w, http.StatusForbidden, "FORBIDDEN", "You do not have access to this registration.")
		return
	}

	reg, err := h.regSvc.GetRegistrationByID(r.Context(), regID)
	if err != nil {
		httputil.Error(w, http.StatusNotFound, "NOT_FOUND", "Registration not found.")
		return
	}
	httputil.JSON(w, http.StatusOK, map[string]interface{}{"registration": reg})
}

func (h *RegistrationHandler) DownloadConfirmationPDF(w http.ResponseWriter, r *http.Request) {
	claims, ok := middleware.GetClaims(r.Context())
	if !ok {
		httputil.Error(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required.")
		return
	}
	regID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		httputil.Error(w, http.StatusBadRequest, "INVALID_ID", "Invalid registration ID.")
		return
	}

	isLeader, isMember, err := h.regSvc.IsEmailInRegistration(r.Context(), regID, claims.Email)
	if err != nil || (!isLeader && !isMember) {
		httputil.Error(w, http.StatusForbidden, "FORBIDDEN", "You do not have access to this registration.")
		return
	}

	reg, err := h.regSvc.GetRegistrationByID(r.Context(), regID)
	if err != nil {
		httputil.Error(w, http.StatusNotFound, "NOT_FOUND", "Registration not found.")
		return
	}
	if reg.RegistrationStatus != "CONFIRMED" {
		httputil.Error(w, http.StatusConflict, "NOT_CONFIRMED", "Confirmation PDF is available only after payment verification.")
		return
	}

	ev, err := h.eventSvc.GetPrimaryEvent(r.Context())
	if err != nil {
		httputil.Error(w, http.StatusInternalServerError, "PDF_ERROR", "Failed to load event metadata.")
		return
	}

	pdfBytes, err := services.GenerateRegistrationPDF(ev, reg, h.regSvc.Config())
	if err != nil {
		httputil.Error(w, http.StatusInternalServerError, "PDF_ERROR", "Failed to generate confirmation PDF.")
		return
	}

	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/pdf")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="PMRG-Invoice-%s.pdf"`, reg.RegistrationCode))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(pdfBytes)
}

func (h *RegistrationHandler) ListSubmissions(w http.ResponseWriter, r *http.Request) {
	claims, ok := middleware.GetClaims(r.Context())
	if !ok {
		httputil.Error(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required.")
		return
	}
	regID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		httputil.Error(w, http.StatusBadRequest, "INVALID_ID", "Invalid registration ID.")
		return
	}
	isLeader, isMember, _ := h.regSvc.IsEmailInRegistration(r.Context(), regID, claims.Email)
	if !isLeader && !isMember {
		httputil.Error(w, http.StatusForbidden, "FORBIDDEN", "Access denied.")
		return
	}
	list, err := h.subSvc.ListByRegistration(r.Context(), regID)
	if err != nil {
		httputil.Error(w, http.StatusInternalServerError, "SUBMISSION_ERROR", "Failed to load submissions.")
		return
	}
	httputil.JSON(w, http.StatusOK, map[string]interface{}{"submissions": list})
}

func (h *RegistrationHandler) UpsertSubmission(w http.ResponseWriter, r *http.Request) {
	claims, ok := middleware.GetClaims(r.Context())
	if !ok {
		httputil.Error(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required.")
		return
	}
	regID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		httputil.Error(w, http.StatusBadRequest, "INVALID_ID", "Invalid registration ID.")
		return
	}
	var req services.SubmissionInput
	if err := httputil.DecodeJSON(r, &req); err != nil {
		httputil.Error(w, http.StatusBadRequest, "INVALID_JSON", "Invalid submission payload.")
		return
	}
	sub, err := h.subSvc.UpsertParticipantSubmission(r.Context(), regID, claims.Email, req)
	if err != nil {
		switch {
		case errors.Is(err, services.ErrSubmissionForbidden):
			httputil.Error(w, http.StatusForbidden, "FORBIDDEN", err.Error())
		case errors.Is(err, services.ErrSubmissionLocked):
			httputil.Error(w, http.StatusForbidden, "SUBMISSION_LOCKED", err.Error())
		case errors.Is(err, services.ErrRegistrationNotFound):
			httputil.Error(w, http.StatusNotFound, "NOT_FOUND", err.Error())
		default:
			httputil.Error(w, http.StatusBadRequest, "SUBMISSION_ERROR", err.Error())
		}
		return
	}
	httputil.JSON(w, http.StatusOK, map[string]interface{}{"submission": sub})
}

type respondWillingnessRequest struct {
	Willing string `json:"willing"`
	Note    string `json:"note"`
}

func (h *RegistrationHandler) RespondWillingness(w http.ResponseWriter, r *http.Request) {
	claims, ok := middleware.GetClaims(r.Context())
	if !ok {
		httputil.Error(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required.")
		return
	}
	regID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		httputil.Error(w, http.StatusBadRequest, "INVALID_ID", "Invalid registration ID.")
		return
	}
	var req respondWillingnessRequest
	if err := httputil.DecodeJSON(r, &req); err != nil {
		httputil.Error(w, http.StatusBadRequest, "INVALID_JSON", "Invalid willingness response payload.")
		return
	}
	reg, err := h.regSvc.RespondWillingness(r.Context(), regID, claims.Email, req.Willing, req.Note, httputil.ClientIP(r), r.UserAgent())
	if err != nil {
		var valErr *services.ValidationError
		switch {
		case errors.As(err, &valErr):
			httputil.Error(w, http.StatusUnprocessableEntity, "VALIDATION_ERROR", "Invalid willingness response.", valErr.Fields)
		case errors.Is(err, services.ErrRegistrationNotFound):
			httputil.Error(w, http.StatusNotFound, "NOT_FOUND", err.Error())
		case errors.Is(err, services.ErrPaymentForbidden):
			httputil.Error(w, http.StatusForbidden, "FORBIDDEN", err.Error())
		default:
			httputil.Error(w, http.StatusBadRequest, "WILLINGNESS_ERROR", err.Error())
		}
		return
	}
	if h.analyticsSvc != nil {
		h.analyticsSvc.InvalidateOverviewCache(r.Context())
	}
	httputil.JSON(w, http.StatusOK, map[string]interface{}{"registration": reg})
}
