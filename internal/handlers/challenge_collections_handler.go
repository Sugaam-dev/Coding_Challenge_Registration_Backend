package handlers

import (
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/pmrg/code-for-society/backend/internal/httputil"
	"github.com/pmrg/code-for-society/backend/internal/middleware"
	"github.com/pmrg/code-for-society/backend/internal/services"
)

func (h *AdminHandler) GetChallengeItemsBundle(w http.ResponseWriter, r *http.Request) {
	slug := chi.URLParam(r, "slug")
	bundle, err := h.eventSvc.GetChallengeCollectionsBundle(r.Context(), slug)
	if err != nil {
		if errors.Is(err, services.ErrChallengeNotFound) {
			httputil.Error(w, http.StatusNotFound, "CHALLENGE_NOT_FOUND", err.Error())
			return
		}
		httputil.Error(w, http.StatusInternalServerError, "CHALLENGE_ITEMS_ERROR", "Failed to load challenge items.")
		return
	}
	httputil.JSON(w, http.StatusOK, bundle)
}

func (h *AdminHandler) UpdateChallengeGuidanceMeta(w http.ResponseWriter, r *http.Request) {
	claims, _ := middleware.GetClaims(r.Context())
	slug := chi.URLParam(r, "slug")
	var req services.ChallengeGuidanceMetaInput
	if err := httputil.DecodeJSON(r, &req); err != nil {
		httputil.WriteDecodeError(w, err, "Invalid guidance meta payload.")
		return
	}
	demoTitle, techRules, err := h.eventSvc.UpdateChallengeGuidanceMeta(r.Context(), slug, req)
	if err != nil {
		httputil.Error(w, http.StatusBadRequest, "GUIDANCE_META_ERROR", httputil.SafePublicError(err, "Failed to update section metadata."))
		return
	}
	if claims != nil {
		aid, _ := uuid.Parse(claims.UserID)
		h.auditSvc.Log(r.Context(), "admin", &aid, claims.Email, "admin_update_challenge_meta", "challenge", slug, req, httputil.ClientIP(r), r.UserAgent())
	}
	httputil.JSON(w, http.StatusOK, map[string]string{
		"demo_scenario_title": demoTitle,
		"tech_rules":          techRules,
	})
}

// ---------- Point Collections (build-items, features, deliverables, demo-steps) ----------

func (h *AdminHandler) ListChallengePoints(kind string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		slug := chi.URLParam(r, "slug")
		items, err := h.eventSvc.ListChallengePoints(r.Context(), slug, kind)
		if err != nil {
			httputil.Error(w, http.StatusBadRequest, "POINT_LIST_ERROR", httputil.SafePublicError(err, "Failed to load items."))
			return
		}
		httputil.JSON(w, http.StatusOK, map[string]interface{}{"items": items})
	}
}

func (h *AdminHandler) CreateChallengePoint(kind string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		claims, _ := middleware.GetClaims(r.Context())
		slug := chi.URLParam(r, "slug")
		var req services.ChallengePointInput
		if err := httputil.DecodeJSON(r, &req); err != nil {
			httputil.WriteDecodeError(w, err, "Invalid item payload.")
			return
		}
		item, err := h.eventSvc.CreateChallengePoint(r.Context(), slug, kind, req)
		if err != nil {
			httputil.Error(w, http.StatusBadRequest, "POINT_CREATE_ERROR", httputil.SafePublicError(err, "Failed to create item."))
			return
		}
		if claims != nil {
			aid, _ := uuid.Parse(claims.UserID)
			h.auditSvc.Log(r.Context(), "admin", &aid, claims.Email, "admin_create_challenge_"+kind, "challenge", slug, item, httputil.ClientIP(r), r.UserAgent())
		}
		httputil.JSON(w, http.StatusCreated, map[string]interface{}{"item": item})
	}
}

func (h *AdminHandler) UpdateChallengePoint(kind string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		claims, _ := middleware.GetClaims(r.Context())
		slug := chi.URLParam(r, "slug")
		itemID, err := uuid.Parse(chi.URLParam(r, "id"))
		if err != nil {
			httputil.Error(w, http.StatusBadRequest, "INVALID_ID", "Invalid item ID.")
			return
		}
		var req services.ChallengePointInput
		if err := httputil.DecodeJSON(r, &req); err != nil {
			httputil.WriteDecodeError(w, err, "Invalid item payload.")
			return
		}
		item, err := h.eventSvc.UpdateChallengePoint(r.Context(), slug, kind, itemID, req)
		if err != nil {
			httputil.Error(w, http.StatusBadRequest, "POINT_UPDATE_ERROR", httputil.SafePublicError(err, "Failed to update item."))
			return
		}
		if claims != nil {
			aid, _ := uuid.Parse(claims.UserID)
			h.auditSvc.Log(r.Context(), "admin", &aid, claims.Email, "admin_update_challenge_"+kind, "challenge_item", itemID.String(), item, httputil.ClientIP(r), r.UserAgent())
		}
		httputil.JSON(w, http.StatusOK, map[string]interface{}{"item": item})
	}
}

func (h *AdminHandler) DeleteChallengePoint(kind string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		claims, _ := middleware.GetClaims(r.Context())
		slug := chi.URLParam(r, "slug")
		itemID, err := uuid.Parse(chi.URLParam(r, "id"))
		if err != nil {
			httputil.Error(w, http.StatusBadRequest, "INVALID_ID", "Invalid item ID.")
			return
		}
		if err := h.eventSvc.DeleteChallengePoint(r.Context(), slug, kind, itemID); err != nil {
			httputil.Error(w, http.StatusBadRequest, "POINT_DELETE_ERROR", httputil.SafePublicError(err, "Failed to delete item."))
			return
		}
		if claims != nil {
			aid, _ := uuid.Parse(claims.UserID)
			h.auditSvc.Log(r.Context(), "admin", &aid, claims.Email, "admin_delete_challenge_"+kind, "challenge_item", itemID.String(), map[string]string{"slug": slug}, httputil.ClientIP(r), r.UserAgent())
		}
		httputil.JSON(w, http.StatusOK, map[string]interface{}{"deleted": true})
	}
}

// ---------- Rubric Criteria ----------

func (h *AdminHandler) ListChallengeRubric(w http.ResponseWriter, r *http.Request) {
	slug := chi.URLParam(r, "slug")
	items, err := h.eventSvc.ListChallengeRubric(r.Context(), slug)
	if err != nil {
		httputil.Error(w, http.StatusBadRequest, "RUBRIC_LIST_ERROR", httputil.SafePublicError(err, "Failed to load rubric."))
		return
	}
	httputil.JSON(w, http.StatusOK, map[string]interface{}{"items": items})
}

func (h *AdminHandler) CreateChallengeRubricCriterion(w http.ResponseWriter, r *http.Request) {
	claims, _ := middleware.GetClaims(r.Context())
	slug := chi.URLParam(r, "slug")
	var req services.ChallengeRubricInput
	if err := httputil.DecodeJSON(r, &req); err != nil {
		httputil.WriteDecodeError(w, err, "Invalid rubric criterion payload.")
		return
	}
	item, err := h.eventSvc.CreateChallengeRubricCriterion(r.Context(), slug, req)
	if err != nil {
		httputil.Error(w, http.StatusBadRequest, "RUBRIC_CREATE_ERROR", httputil.SafePublicError(err, "Failed to create rubric criterion."))
		return
	}
	if claims != nil {
		aid, _ := uuid.Parse(claims.UserID)
		h.auditSvc.Log(r.Context(), "admin", &aid, claims.Email, "admin_create_challenge_rubric", "challenge", slug, item, httputil.ClientIP(r), r.UserAgent())
	}
	httputil.JSON(w, http.StatusCreated, map[string]interface{}{"item": item})
}

func (h *AdminHandler) UpdateChallengeRubricCriterion(w http.ResponseWriter, r *http.Request) {
	claims, _ := middleware.GetClaims(r.Context())
	slug := chi.URLParam(r, "slug")
	itemID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		httputil.Error(w, http.StatusBadRequest, "INVALID_ID", "Invalid rubric ID.")
		return
	}
	var req services.ChallengeRubricInput
	if err := httputil.DecodeJSON(r, &req); err != nil {
		httputil.WriteDecodeError(w, err, "Invalid rubric criterion payload.")
		return
	}
	item, err := h.eventSvc.UpdateChallengeRubricCriterion(r.Context(), slug, itemID, req)
	if err != nil {
		httputil.Error(w, http.StatusBadRequest, "RUBRIC_UPDATE_ERROR", httputil.SafePublicError(err, "Failed to update rubric criterion."))
		return
	}
	if claims != nil {
		aid, _ := uuid.Parse(claims.UserID)
		h.auditSvc.Log(r.Context(), "admin", &aid, claims.Email, "admin_update_challenge_rubric", "challenge_rubric", itemID.String(), item, httputil.ClientIP(r), r.UserAgent())
	}
	httputil.JSON(w, http.StatusOK, map[string]interface{}{"item": item})
}

func (h *AdminHandler) DeleteChallengeRubricCriterion(w http.ResponseWriter, r *http.Request) {
	claims, _ := middleware.GetClaims(r.Context())
	slug := chi.URLParam(r, "slug")
	itemID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		httputil.Error(w, http.StatusBadRequest, "INVALID_ID", "Invalid rubric ID.")
		return
	}
	if err := h.eventSvc.DeleteChallengeRubricCriterion(r.Context(), slug, itemID); err != nil {
		httputil.Error(w, http.StatusBadRequest, "RUBRIC_DELETE_ERROR", httputil.SafePublicError(err, "Failed to delete rubric criterion."))
		return
	}
	if claims != nil {
		aid, _ := uuid.Parse(claims.UserID)
		h.auditSvc.Log(r.Context(), "admin", &aid, claims.Email, "admin_delete_challenge_rubric", "challenge_rubric", itemID.String(), map[string]string{"slug": slug}, httputil.ClientIP(r), r.UserAgent())
	}
	httputil.JSON(w, http.StatusOK, map[string]interface{}{"deleted": true})
}

// ---------- Sample Test Inputs ----------

func (h *AdminHandler) ListChallengeSampleInputs(w http.ResponseWriter, r *http.Request) {
	slug := chi.URLParam(r, "slug")
	items, err := h.eventSvc.ListChallengeSampleInputs(r.Context(), slug)
	if err != nil {
		httputil.Error(w, http.StatusBadRequest, "SAMPLE_LIST_ERROR", httputil.SafePublicError(err, "Failed to load sample inputs."))
		return
	}
	httputil.JSON(w, http.StatusOK, map[string]interface{}{"items": items})
}

func (h *AdminHandler) CreateChallengeSampleInput(w http.ResponseWriter, r *http.Request) {
	claims, _ := middleware.GetClaims(r.Context())
	slug := chi.URLParam(r, "slug")
	var req services.ChallengeSampleInputReq
	if err := httputil.DecodeJSON(r, &req); err != nil {
		httputil.WriteDecodeError(w, err, "Invalid sample input payload.")
		return
	}
	item, err := h.eventSvc.CreateChallengeSampleInput(r.Context(), slug, req)
	if err != nil {
		httputil.Error(w, http.StatusBadRequest, "SAMPLE_CREATE_ERROR", httputil.SafePublicError(err, "Failed to create sample input."))
		return
	}
	if claims != nil {
		aid, _ := uuid.Parse(claims.UserID)
		h.auditSvc.Log(r.Context(), "admin", &aid, claims.Email, "admin_create_challenge_sample", "challenge", slug, item, httputil.ClientIP(r), r.UserAgent())
	}
	httputil.JSON(w, http.StatusCreated, map[string]interface{}{"item": item})
}

func (h *AdminHandler) UpdateChallengeSampleInput(w http.ResponseWriter, r *http.Request) {
	claims, _ := middleware.GetClaims(r.Context())
	slug := chi.URLParam(r, "slug")
	itemID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		httputil.Error(w, http.StatusBadRequest, "INVALID_ID", "Invalid sample ID.")
		return
	}
	var req services.ChallengeSampleInputReq
	if err := httputil.DecodeJSON(r, &req); err != nil {
		httputil.WriteDecodeError(w, err, "Invalid sample input payload.")
		return
	}
	item, err := h.eventSvc.UpdateChallengeSampleInput(r.Context(), slug, itemID, req)
	if err != nil {
		httputil.Error(w, http.StatusBadRequest, "SAMPLE_UPDATE_ERROR", httputil.SafePublicError(err, "Failed to update sample input."))
		return
	}
	if claims != nil {
		aid, _ := uuid.Parse(claims.UserID)
		h.auditSvc.Log(r.Context(), "admin", &aid, claims.Email, "admin_update_challenge_sample", "challenge_sample", itemID.String(), item, httputil.ClientIP(r), r.UserAgent())
	}
	httputil.JSON(w, http.StatusOK, map[string]interface{}{"item": item})
}

func (h *AdminHandler) DeleteChallengeSampleInput(w http.ResponseWriter, r *http.Request) {
	claims, _ := middleware.GetClaims(r.Context())
	slug := chi.URLParam(r, "slug")
	itemID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		httputil.Error(w, http.StatusBadRequest, "INVALID_ID", "Invalid sample ID.")
		return
	}
	if err := h.eventSvc.DeleteChallengeSampleInput(r.Context(), slug, itemID); err != nil {
		httputil.Error(w, http.StatusBadRequest, "SAMPLE_DELETE_ERROR", httputil.SafePublicError(err, "Failed to delete sample input."))
		return
	}
	if claims != nil {
		aid, _ := uuid.Parse(claims.UserID)
		h.auditSvc.Log(r.Context(), "admin", &aid, claims.Email, "admin_delete_challenge_sample", "challenge_sample", itemID.String(), map[string]string{"slug": slug}, httputil.ClientIP(r), r.UserAgent())
	}
	httputil.JSON(w, http.StatusOK, map[string]interface{}{"deleted": true})
}

// ---------- Submission Checklists ----------

func (h *AdminHandler) ListChallengeChecklists(w http.ResponseWriter, r *http.Request) {
	slug := chi.URLParam(r, "slug")
	items, err := h.eventSvc.ListChallengeChecklists(r.Context(), slug)
	if err != nil {
		httputil.Error(w, http.StatusBadRequest, "CHECKLIST_LIST_ERROR", httputil.SafePublicError(err, "Failed to load checklists."))
		return
	}
	httputil.JSON(w, http.StatusOK, map[string]interface{}{"items": items})
}

func (h *AdminHandler) CreateChallengeChecklistItem(w http.ResponseWriter, r *http.Request) {
	claims, _ := middleware.GetClaims(r.Context())
	slug := chi.URLParam(r, "slug")
	var req services.ChallengeChecklistInput
	if err := httputil.DecodeJSON(r, &req); err != nil {
		httputil.WriteDecodeError(w, err, "Invalid checklist item payload.")
		return
	}
	item, err := h.eventSvc.CreateChallengeChecklistItem(r.Context(), slug, req)
	if err != nil {
		httputil.Error(w, http.StatusBadRequest, "CHECKLIST_CREATE_ERROR", httputil.SafePublicError(err, "Failed to create checklist item."))
		return
	}
	if claims != nil {
		aid, _ := uuid.Parse(claims.UserID)
		h.auditSvc.Log(r.Context(), "admin", &aid, claims.Email, "admin_create_challenge_checklist", "challenge", slug, item, httputil.ClientIP(r), r.UserAgent())
	}
	httputil.JSON(w, http.StatusCreated, map[string]interface{}{"item": item})
}

func (h *AdminHandler) UpdateChallengeChecklistItem(w http.ResponseWriter, r *http.Request) {
	claims, _ := middleware.GetClaims(r.Context())
	slug := chi.URLParam(r, "slug")
	itemID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		httputil.Error(w, http.StatusBadRequest, "INVALID_ID", "Invalid checklist item ID.")
		return
	}
	var req services.ChallengeChecklistInput
	if err := httputil.DecodeJSON(r, &req); err != nil {
		httputil.WriteDecodeError(w, err, "Invalid checklist item payload.")
		return
	}
	item, err := h.eventSvc.UpdateChallengeChecklistItem(r.Context(), slug, itemID, req)
	if err != nil {
		httputil.Error(w, http.StatusBadRequest, "CHECKLIST_UPDATE_ERROR", httputil.SafePublicError(err, "Failed to update checklist item."))
		return
	}
	if claims != nil {
		aid, _ := uuid.Parse(claims.UserID)
		h.auditSvc.Log(r.Context(), "admin", &aid, claims.Email, "admin_update_challenge_checklist", "challenge_checklist", itemID.String(), item, httputil.ClientIP(r), r.UserAgent())
	}
	httputil.JSON(w, http.StatusOK, map[string]interface{}{"item": item})
}

func (h *AdminHandler) DeleteChallengeChecklistItem(w http.ResponseWriter, r *http.Request) {
	claims, _ := middleware.GetClaims(r.Context())
	slug := chi.URLParam(r, "slug")
	itemID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		httputil.Error(w, http.StatusBadRequest, "INVALID_ID", "Invalid checklist item ID.")
		return
	}
	if err := h.eventSvc.DeleteChallengeChecklistItem(r.Context(), slug, itemID); err != nil {
		httputil.Error(w, http.StatusBadRequest, "CHECKLIST_DELETE_ERROR", httputil.SafePublicError(err, "Failed to delete checklist item."))
		return
	}
	if claims != nil {
		aid, _ := uuid.Parse(claims.UserID)
		h.auditSvc.Log(r.Context(), "admin", &aid, claims.Email, "admin_delete_challenge_checklist", "challenge_checklist", itemID.String(), map[string]string{"slug": slug}, httputil.ClientIP(r), r.UserAgent())
	}
	httputil.JSON(w, http.StatusOK, map[string]interface{}{"deleted": true})
}

// ---------- Section-Level Atomic PUT Handlers ----------

func (h *AdminHandler) ReplaceChallengePoints(kind string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		claims, _ := middleware.GetClaims(r.Context())
		slug := chi.URLParam(r, "slug")
		var req struct {
			Items []string `json:"items"`
		}
		if err := httputil.DecodeJSON(r, &req); err != nil {
			httputil.WriteDecodeError(w, err, "Invalid section payload.")
			return
		}
		items, err := h.eventSvc.ReplaceChallengePoints(r.Context(), slug, kind, req.Items)
		if err != nil {
			httputil.Error(w, http.StatusBadRequest, "SECTION_SAVE_ERROR", httputil.SafePublicError(err, "Failed to save section."))
			return
		}
		if claims != nil {
			aid, _ := uuid.Parse(claims.UserID)
			h.auditSvc.Log(r.Context(), "admin", &aid, claims.Email, "admin_save_challenge_"+kind, "challenge", slug, map[string]int{"count": len(items)}, httputil.ClientIP(r), r.UserAgent())
		}
		httputil.JSON(w, http.StatusOK, map[string]interface{}{"items": items})
	}
}

func (h *AdminHandler) SaveChallengeDemoScenario(w http.ResponseWriter, r *http.Request) {
	claims, _ := middleware.GetClaims(r.Context())
	slug := chi.URLParam(r, "slug")
	var req services.ChallengeDemoScenarioSectionInput
	if err := httputil.DecodeJSON(r, &req); err != nil {
		httputil.WriteDecodeError(w, err, "Invalid demo scenario payload.")
		return
	}
	title, steps, err := h.eventSvc.SaveChallengeDemoScenarioSection(r.Context(), slug, req)
	if err != nil {
		httputil.Error(w, http.StatusBadRequest, "DEMO_SCENARIO_SAVE_ERROR", httputil.SafePublicError(err, "Failed to save demo scenario."))
		return
	}
	if claims != nil {
		aid, _ := uuid.Parse(claims.UserID)
		h.auditSvc.Log(r.Context(), "admin", &aid, claims.Email, "admin_save_challenge_demo_scenario", "challenge", slug, map[string]interface{}{"title": title, "steps": len(steps)}, httputil.ClientIP(r), r.UserAgent())
	}
	httputil.JSON(w, http.StatusOK, map[string]interface{}{"demo_scenario_title": title, "demo_steps": steps})
}

func (h *AdminHandler) ReplaceChallengeRubric(w http.ResponseWriter, r *http.Request) {
	claims, _ := middleware.GetClaims(r.Context())
	slug := chi.URLParam(r, "slug")
	var req struct {
		Items []services.ChallengeRubricInput `json:"items"`
	}
	if err := httputil.DecodeJSON(r, &req); err != nil {
		httputil.WriteDecodeError(w, err, "Invalid rubric payload.")
		return
	}
	items, err := h.eventSvc.ReplaceChallengeRubric(r.Context(), slug, req.Items)
	if err != nil {
		httputil.Error(w, http.StatusBadRequest, "RUBRIC_SAVE_ERROR", httputil.SafePublicError(err, "Failed to save judging rubric."))
		return
	}
	if claims != nil {
		aid, _ := uuid.Parse(claims.UserID)
		h.auditSvc.Log(r.Context(), "admin", &aid, claims.Email, "admin_save_challenge_rubric", "challenge", slug, map[string]int{"count": len(items)}, httputil.ClientIP(r), r.UserAgent())
	}
	httputil.JSON(w, http.StatusOK, map[string]interface{}{"items": items})
}

func (h *AdminHandler) ReplaceChallengeSampleInputs(w http.ResponseWriter, r *http.Request) {
	claims, _ := middleware.GetClaims(r.Context())
	slug := chi.URLParam(r, "slug")
	var req struct {
		Items []services.ChallengeSampleInputReq `json:"items"`
	}
	if err := httputil.DecodeJSON(r, &req); err != nil {
		httputil.WriteDecodeError(w, err, "Invalid sample inputs payload.")
		return
	}
	items, err := h.eventSvc.ReplaceChallengeSampleInputs(r.Context(), slug, req.Items)
	if err != nil {
		httputil.Error(w, http.StatusBadRequest, "SAMPLES_SAVE_ERROR", httputil.SafePublicError(err, "Failed to save sample inputs."))
		return
	}
	if claims != nil {
		aid, _ := uuid.Parse(claims.UserID)
		h.auditSvc.Log(r.Context(), "admin", &aid, claims.Email, "admin_save_challenge_samples", "challenge", slug, map[string]int{"count": len(items)}, httputil.ClientIP(r), r.UserAgent())
	}
	httputil.JSON(w, http.StatusOK, map[string]interface{}{"items": items})
}

func (h *AdminHandler) SaveChallengeSubmissionGuide(w http.ResponseWriter, r *http.Request) {
	claims, _ := middleware.GetClaims(r.Context())
	slug := chi.URLParam(r, "slug")
	var req services.ChallengeSubmissionGuideSectionInput
	if err := httputil.DecodeJSON(r, &req); err != nil {
		httputil.WriteDecodeError(w, err, "Invalid submission guide payload.")
		return
	}
	techRules, checklists, err := h.eventSvc.SaveChallengeSubmissionGuideSection(r.Context(), slug, req)
	if err != nil {
		httputil.Error(w, http.StatusBadRequest, "GUIDE_SAVE_ERROR", httputil.SafePublicError(err, "Failed to save submission guide."))
		return
	}
	if claims != nil {
		aid, _ := uuid.Parse(claims.UserID)
		h.auditSvc.Log(r.Context(), "admin", &aid, claims.Email, "admin_save_challenge_guide", "challenge", slug, map[string]int{"checklists": len(checklists)}, httputil.ClientIP(r), r.UserAgent())
	}
	httputil.JSON(w, http.StatusOK, map[string]interface{}{"tech_rules": techRules, "checklists": checklists})
}
