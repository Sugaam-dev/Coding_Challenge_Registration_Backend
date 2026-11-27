package handlers

import (
	"errors"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/pmrg/code-for-society/backend/internal/httputil"
	"github.com/pmrg/code-for-society/backend/internal/services"
)

type PublicHandler struct {
	eventSvc *services.EventService
}

func NewPublicHandler(eventSvc *services.EventService) *PublicHandler {
	return &PublicHandler{eventSvc: eventSvc}
}

func (h *PublicHandler) GetEvent(w http.ResponseWriter, r *http.Request) {
	ev, err := h.eventSvc.GetPrimaryEvent(r.Context())
	if err != nil {
		httputil.Error(w, http.StatusInternalServerError, "EVENT_FETCH_ERROR", "Failed to load event details.")
		return
	}
	challenges, err := h.eventSvc.ListChallenges(r.Context(), ev.ID)
	if err != nil {
		httputil.Error(w, http.StatusInternalServerError, "CHALLENGE_FETCH_ERROR", "Failed to load challenges.")
		return
	}
	httputil.JSON(w, http.StatusOK, map[string]interface{}{
		"event":      ev,
		"challenges": challenges,
	})
}

func (h *PublicHandler) ListChallenges(w http.ResponseWriter, r *http.Request) {
	ev, err := h.eventSvc.GetPrimaryEvent(r.Context())
	if err != nil {
		httputil.Error(w, http.StatusInternalServerError, "EVENT_FETCH_ERROR", "Failed to load event details.")
		return
	}
	challenges, err := h.eventSvc.ListChallenges(r.Context(), ev.ID)
	if err != nil {
		httputil.Error(w, http.StatusInternalServerError, "CHALLENGE_FETCH_ERROR", "Failed to load challenges.")
		return
	}
	httputil.JSON(w, http.StatusOK, map[string]interface{}{"challenges": challenges})
}

func (h *PublicHandler) GetChallenge(w http.ResponseWriter, r *http.Request) {
	slug := chi.URLParam(r, "slug")
	ch, err := h.eventSvc.GetChallengeBySlug(r.Context(), slug)
	if err != nil {
		if errors.Is(err, services.ErrChallengeNotFound) {
			httputil.Error(w, http.StatusNotFound, "CHALLENGE_NOT_FOUND", "Challenge not found.")
			return
		}
		httputil.Error(w, http.StatusInternalServerError, "CHALLENGE_FETCH_ERROR", "Failed to load challenge.")
		return
	}
	httputil.JSON(w, http.StatusOK, map[string]interface{}{"challenge": ch})
}

type contactRequest struct {
	Name    string `json:"name"`
	Email   string `json:"email"`
	Subject string `json:"subject"`
	Message string `json:"message"`
}

func (h *PublicHandler) SubmitContact(w http.ResponseWriter, r *http.Request) {
	var req contactRequest
	if err := httputil.DecodeJSON(r, &req); err != nil {
		httputil.Error(w, http.StatusBadRequest, "INVALID_JSON", "Invalid contact request.")
		return
	}
	email, err := services.NormalizeEmail(req.Email)
	if err != nil || strings.TrimSpace(req.Name) == "" || strings.TrimSpace(req.Subject) == "" || strings.TrimSpace(req.Message) == "" {
		httputil.Error(w, http.StatusBadRequest, "VALIDATION_ERROR", "Name, valid email, subject, and message are required.")
		return
	}
	if err := h.eventSvc.SaveContactInquiry(r.Context(), strings.TrimSpace(req.Name), email, strings.TrimSpace(req.Subject), strings.TrimSpace(req.Message)); err != nil {
		httputil.Error(w, http.StatusInternalServerError, "CONTACT_ERROR", "Unable to submit contact inquiry.")
		return
	}
	httputil.JSON(w, http.StatusCreated, map[string]string{"message": "Your message has been recorded for PMRG Solutions."})
}
