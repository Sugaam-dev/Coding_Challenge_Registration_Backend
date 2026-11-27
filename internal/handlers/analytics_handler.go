package handlers

import (
	"net/http"

	"github.com/pmrg/code-for-society/backend/internal/httputil"
	"github.com/pmrg/code-for-society/backend/internal/services"
)

type AnalyticsHandler struct {
	svc *services.AnalyticsService
}

func NewAnalyticsHandler(svc *services.AnalyticsService) *AnalyticsHandler {
	return &AnalyticsHandler{svc: svc}
}

type trackEventReq struct {
	EventName          string                 `json:"event_name"`
	SessionFingerprint string                 `json:"session_fingerprint"`
	PagePath           string                 `json:"page_path"`
	ChallengeSlug      string                 `json:"challenge_slug"`
	RegistrationType   string                 `json:"registration_type"`
	Metadata           map[string]interface{} `json:"metadata"`
}

func (h *AnalyticsHandler) Track(w http.ResponseWriter, r *http.Request) {
	var req trackEventReq
	if err := httputil.DecodeJSONLenient(r, &req); err != nil {
		httputil.Error(w, http.StatusBadRequest, "INVALID_JSON", "Invalid telemetry payload.")
		return
	}
	_ = h.svc.TrackEvent(r.Context(), req.EventName, req.SessionFingerprint, req.PagePath, req.ChallengeSlug, req.RegistrationType, req.Metadata)
	httputil.JSON(w, http.StatusAccepted, map[string]bool{"recorded": true})
}
