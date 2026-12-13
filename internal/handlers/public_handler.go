package handlers

import (
	"errors"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/pmrg/code-for-society/backend/internal/httputil"
	"github.com/pmrg/code-for-society/backend/internal/models"
	"github.com/pmrg/code-for-society/backend/internal/notifications"
	"github.com/pmrg/code-for-society/backend/internal/services"
)

type PublicHandler struct {
	eventSvc      *services.EventService
	notif         *notifications.Service
	fallbackAdmin string
}

func NewPublicHandler(eventSvc *services.EventService, extra ...interface{}) *PublicHandler {
	h := &PublicHandler{eventSvc: eventSvc}
	for _, x := range extra {
		switch v := x.(type) {
		case *notifications.Service:
			h.notif = v
		case string:
			h.fallbackAdmin = v
		}
	}
	return h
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
	categories, err := h.eventSvc.ListCategories(r.Context(), ev.ID, false)
	if err != nil {
		httputil.Error(w, http.StatusInternalServerError, "CATEGORY_FETCH_ERROR", "Failed to load categories.")
		return
	}
	httputil.JSON(w, http.StatusOK, map[string]interface{}{
		"event":      ev,
		"challenges": challenges,
		"categories": categories,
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
	catFilter := strings.TrimSpace(r.URL.Query().Get("category"))
	if catFilter != "" {
		filtered := challenges[:0]
		for _, c := range challenges {
			if strings.EqualFold(c.CategorySlug, catFilter) || strings.EqualFold(c.Sector, catFilter) {
				filtered = append(filtered, c)
			}
		}
		challenges = filtered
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
		httputil.WriteDecodeError(w, err, "Invalid contact request.")
		return
	}
	email, err := services.NormalizeEmail(req.Email)
	name := strings.TrimSpace(req.Name)
	subject := strings.TrimSpace(req.Subject)
	message := strings.TrimSpace(req.Message)
	if err != nil || name == "" || subject == "" || message == "" {
		httputil.Error(w, http.StatusBadRequest, "VALIDATION_ERROR", "Name, valid email, subject, and message are required.")
		return
	}
	if len(name) < 2 || len(name) > 150 || len(subject) < 3 || len(subject) > 200 || len(message) < 10 || len(message) > 5000 {
		httputil.Error(w, http.StatusBadRequest, "VALIDATION_ERROR", "Name (2–150 chars), subject (3–200 chars), and message (10–5000 chars) are required.")
		return
	}
	if err := h.eventSvc.SaveContactInquiry(r.Context(), name, email, subject, message); err != nil {
		httputil.Error(w, http.StatusInternalServerError, "CONTACT_ERROR", "Unable to submit contact inquiry.")
		return
	}
	if h.notif != nil {
		var contactEmail string
		if ev, evErr := h.eventSvc.GetPrimaryEvent(r.Context()); evErr == nil && ev.ContactEmail != nil && strings.TrimSpace(*ev.ContactEmail) != "" {
			contactEmail = strings.TrimSpace(*ev.ContactEmail)
		}
		extras := []string{contactEmail}
		if contactEmail == "" && h.fallbackAdmin != "" {
			extras = append(extras, h.fallbackAdmin)
		}
		h.notif.NotifyAdminsByRoles(
			r.Context(),
			[]string{string(models.RoleSuperAdmin), string(models.RoleEventManager)},
			extras,
			contactEmail != "",
			notifications.TplAdminInquiryAlert,
			map[string]string{
				"sender_name":  name,
				"sender_email": email,
				"subject":      subject,
				"message":      message,
			},
		)
	}
	httputil.JSON(w, http.StatusCreated, map[string]string{"message": "Your message has been recorded for PMRG Solutions."})
}

func (h *PublicHandler) ListCustomInstitutions(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	state := strings.TrimSpace(r.URL.Query().Get("state"))
	items, err := h.eventSvc.ListCustomInstitutions(r.Context(), q, state, 50)
	if err != nil {
		httputil.Error(w, http.StatusInternalServerError, "INSTITUTION_FETCH_ERROR", "Failed to load institutions.")
		return
	}
	httputil.JSON(w, http.StatusOK, map[string]interface{}{"institutions": items})
}
