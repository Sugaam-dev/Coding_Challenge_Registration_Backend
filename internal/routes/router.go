package routes

import (
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	chimw "github.com/go-chi/chi/v5/middleware"
	"github.com/go-chi/cors"
	"github.com/pmrg/code-for-society/backend/internal/config"
	"github.com/pmrg/code-for-society/backend/internal/database"
	"github.com/pmrg/code-for-society/backend/internal/handlers"
	"github.com/pmrg/code-for-society/backend/internal/httputil"
	"github.com/pmrg/code-for-society/backend/internal/middleware"
	"github.com/pmrg/code-for-society/backend/internal/models"
	"github.com/pmrg/code-for-society/backend/internal/realtime"
	"github.com/pmrg/code-for-society/backend/internal/services"
)

type Dependencies struct {
	Config       *config.Config
	Cache        database.CacheStore
	AuthService  *services.AuthService
	AuthHandler  *handlers.AuthHandler
	Public       *handlers.PublicHandler
	Registration *handlers.RegistrationHandler
	Payment      *handlers.PaymentHandler
	Admin        *handlers.AdminHandler
	Analytics    *handlers.AnalyticsHandler
	Metrics      *middleware.MetricsRegistry
	HealthCheck  func(r *http.Request) error
}

func NewRouter(d Dependencies) http.Handler {
	r := chi.NewRouter()

	r.Use(chimw.RequestID)
	r.Use(middleware.RecoverJSON())
	timeout25 := chimw.Timeout(25 * time.Second)
	r.Use(func(next http.Handler) http.Handler {
		timed := timeout25(next)
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if strings.HasSuffix(req.URL.Path, "/stream") {
				next.ServeHTTP(w, req)
				return
			}
			timed.ServeHTTP(w, req)
		})
	})
	if d.Metrics != nil {
		r.Use(d.Metrics.Middleware)
	}
	r.Use(middleware.SecurityHeaders)
	r.Use(middleware.MaxBodySize(1 << 20)) // 1 MiB limit

	r.Use(cors.Handler(cors.Options{
		AllowedOrigins:   d.Config.AllowedOrigins,
		AllowedMethods:   []string{"GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"},
		AllowedHeaders:   []string{"Accept", "Authorization", "Content-Type", "X-CSRF-Token", "Idempotency-Key"},
		ExposedHeaders:   []string{"Content-Disposition"},
		AllowCredentials: true,
		MaxAge:           300,
	}))

	r.Use(middleware.CSRFProtect(d.Config))

	livenessHandler := func(w http.ResponseWriter, r *http.Request) {
		httputil.JSON(w, http.StatusOK, map[string]string{
			"status":      "ok",
			"environment": d.Config.AppEnv,
		})
	}
	readinessHandler := func(w http.ResponseWriter, r *http.Request) {
		if d.HealthCheck != nil {
			if err := d.HealthCheck(r); err != nil {
				httputil.Error(w, http.StatusServiceUnavailable, "DB_UNAVAILABLE", "Database readiness check failed.")
				return
			}
		}
		httputil.JSON(w, http.StatusOK, map[string]string{
			"status":      "ready",
			"environment": d.Config.AppEnv,
		})
	}
	r.Get("/health", livenessHandler)
	r.Get("/ready", readinessHandler)

	r.NotFound(func(w http.ResponseWriter, r *http.Request) {
		httputil.Error(w, http.StatusNotFound, "ROUTE_NOT_FOUND", "The requested API endpoint does not exist.")
	})
	r.MethodNotAllowed(func(w http.ResponseWriter, r *http.Request) {
		httputil.Error(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "HTTP method is not allowed for this endpoint.")
	})

	r.Route("/api/v1", func(api chi.Router) {
		// Health check, readiness probe & Prometheus metrics
		api.Get("/health", readinessHandler)
		api.Get("/ready", readinessHandler)
		if d.Metrics != nil {
			api.Get("/metrics", d.Metrics.Handler)
		}

		// Public Event & Challenge endpoints (global sliding-window rate limit applied)
		api.Group(func(pub chi.Router) {
			pub.Use(middleware.RateLimit(d.Cache, "global", 180, time.Minute, d.Config))
			pub.Get("/events/current", d.Public.GetEvent)
			pub.Get("/events/stream", func(w http.ResponseWriter, r *http.Request) {
				realtime.ServeSSE(w, r, d.Cache, realtime.ChannelPublic)
			})
			pub.Get("/challenges", d.Public.ListChallenges)
			pub.Get("/challenges/{slug}", d.Public.GetChallenge)
			pub.Get("/institutions/custom", d.Public.ListCustomInstitutions)
			pub.With(middleware.RateLimit(d.Cache, "contact", 10, time.Minute, d.Config)).Post("/contact", d.Public.SubmitContact)
			pub.With(middleware.RateLimit(d.Cache, "analytics", 60, time.Minute, d.Config)).Post("/analytics/track", d.Analytics.Track)
		})

		// Authentication endpoints (Participant & Session management)
		api.Route("/auth", func(ar chi.Router) {
			ar.With(middleware.RateLimit(d.Cache, "csrf", 60, time.Minute, d.Config)).Get("/csrf", d.AuthHandler.GetCSRF)
			ar.With(middleware.RateLimit(d.Cache, "otp_status", 60, time.Minute, d.Config)).Get("/otp-status", d.AuthHandler.GetOTPStatus)
			ar.With(middleware.RateLimit(d.Cache, "otp_cancel", 20, 5*time.Minute, d.Config)).Post("/cancel-otp", d.AuthHandler.CancelOTP)
			ar.With(
				middleware.RateLimit(d.Cache, "otp_send", 10, 5*time.Minute, d.Config),
				middleware.RateLimitEmail(d.Cache, "otp_send", 5, 5*time.Minute),
			).Post("/register", d.AuthHandler.Register)
			ar.With(
				middleware.RateLimit(d.Cache, "otp_send", 10, 5*time.Minute, d.Config),
				middleware.RateLimitEmail(d.Cache, "otp_send", 5, 5*time.Minute),
			).Post("/send-otp", d.AuthHandler.SendOTP)
			ar.With(
				middleware.RateLimit(d.Cache, "otp_verify", 15, 5*time.Minute, d.Config),
				middleware.RateLimitEmail(d.Cache, "otp_verify", 10, 5*time.Minute),
			).Post("/verify-otp", d.AuthHandler.VerifyOTP)
			ar.With(
				middleware.RateLimit(d.Cache, "login", 15, 5*time.Minute, d.Config),
				middleware.RateLimitEmail(d.Cache, "login", 10, 5*time.Minute),
			).Post("/login", d.AuthHandler.ParticipantLogin)
			ar.With(
				middleware.RateLimit(d.Cache, "otp_send", 10, 5*time.Minute, d.Config),
				middleware.RateLimitEmail(d.Cache, "otp_send", 5, 5*time.Minute),
			).Post("/forgot-password", d.AuthHandler.ForgotPassword)
			ar.With(
				middleware.RateLimit(d.Cache, "otp_verify", 15, 5*time.Minute, d.Config),
				middleware.RateLimitEmail(d.Cache, "otp_verify", 10, 5*time.Minute),
			).Post("/reset-password", d.AuthHandler.ResetPassword)
			ar.With(middleware.RateLimit(d.Cache, "refresh", 30, time.Minute, d.Config)).Post("/refresh", d.AuthHandler.Refresh)
			ar.With(middleware.OptionalParticipant(d.Config)).Post("/logout", d.AuthHandler.Logout)

			ar.Group(func(pr chi.Router) {
				pr.Use(middleware.RequireParticipant(d.Config, d.AuthService.IsParticipantSessionActive))
				pr.Use(middleware.RateLimit(d.Cache, "auth_session", 60, time.Minute, d.Config))
				pr.Post("/logout-all", d.AuthHandler.LogoutAll)
				pr.Get("/me", d.AuthHandler.Me)
				pr.Patch("/me", d.AuthHandler.UpdateMe)
				pr.Get("/sessions", d.AuthHandler.ListSessions)
				pr.Delete("/sessions/{session_id}", d.AuthHandler.DeleteSession)
			})
		})

		// Protected Participant Registration & Draft routes
		api.Route("/registrations", func(rr chi.Router) {
			rr.Use(middleware.RequireParticipant(d.Config, d.AuthService.IsParticipantSessionActive))
			rr.Get("/stream", func(w http.ResponseWriter, r *http.Request) {
				claims, ok := middleware.GetClaims(r.Context())
				if !ok {
					httputil.Error(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required.")
					return
				}
				realtime.ServeSSE(w, r, d.Cache, realtime.UserChannel(claims.Email))
			})
			rr.Group(func(rlim chi.Router) {
				rlim.Use(middleware.RateLimit(d.Cache, "reg_read", 120, time.Minute, d.Config))
				rlim.Get("/draft", d.Registration.GetDraft)
				rlim.With(middleware.RateLimit(d.Cache, "reg_draft", 60, time.Minute, d.Config)).Put("/draft", d.Registration.SaveDraft)
				rlim.With(middleware.RateLimit(d.Cache, "reg_check", 60, time.Minute, d.Config)).Post("/check-participants", d.Registration.CheckParticipants)
				rlim.With(middleware.RateLimit(d.Cache, "reg_submit", 10, 5*time.Minute, d.Config)).Post("/", d.Registration.SubmitRegistration)
				rlim.Get("/me", d.Registration.GetMyRegistrations)
				rlim.Get("/{id}", d.Registration.GetRegistration)
				rlim.With(middleware.RateLimit(d.Cache, "reg_willing", 15, 5*time.Minute, d.Config)).Post("/{id}/willingness", d.Registration.RespondWillingness)
				rlim.With(middleware.RateLimit(d.Cache, "reg_pdf", 15, time.Minute, d.Config)).Get("/{id}/pdf", d.Registration.DownloadConfirmationPDF)
				rlim.Get("/{id}/submissions", d.Registration.ListSubmissions)
				rlim.With(middleware.RateLimit(d.Cache, "reg_sub", 20, 5*time.Minute, d.Config)).Put("/{id}/submissions", d.Registration.UpsertSubmission)
			})
		})

		// Payment routes
		api.Route("/payments", func(pr chi.Router) {
			pr.Use(func(next http.Handler) http.Handler {
				return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Cache-Control", "no-store")
					next.ServeHTTP(w, r)
				})
			})
			pr.With(middleware.RateLimit(d.Cache, "pay_webhook", 120, time.Minute, d.Config)).Post("/webhook", d.Payment.Webhook)
			pr.Group(func(authPay chi.Router) {
				authPay.Use(middleware.RequireParticipant(d.Config, d.AuthService.IsParticipantSessionActive))
				authPay.With(middleware.RateLimit(d.Cache, "pay_create", 10, 5*time.Minute, d.Config)).Post("/create-order", d.Payment.CreateOrder)
				authPay.With(middleware.RateLimit(d.Cache, "pay_verify", 20, 5*time.Minute, d.Config)).Post("/verify", d.Payment.VerifyPayment)
				authPay.With(middleware.RateLimit(d.Cache, "pay_status", 60, time.Minute, d.Config)).Get("/status/{order_id}", d.Payment.GetStatus)
			})
		})

		// Separate Admin Authentication & RBAC routes
		api.Route("/admin", func(adm chi.Router) {
			adm.With(
				middleware.RateLimit(d.Cache, "admin_login", 10, 5*time.Minute, d.Config),
				middleware.RateLimitEmail(d.Cache, "admin_login", 6, 5*time.Minute),
			).Post("/auth/login", d.AuthHandler.AdminLogin)
			adm.With(middleware.RateLimit(d.Cache, "admin_refresh", 30, time.Minute, d.Config)).Post("/auth/refresh", d.AuthHandler.AdminRefresh)
			adm.Post("/auth/logout", d.AuthHandler.AdminLogout)

			adm.With(middleware.RequireAdmin(d.Config, d.AuthService.IsAdminSessionActive)).Get("/stream", func(w http.ResponseWriter, r *http.Request) {
				realtime.ServeSSE(w, r, d.Cache, realtime.ChannelAdmin)
			})
			adm.Group(func(prot chi.Router) {
				prot.Use(middleware.RequireAdmin(d.Config, d.AuthService.IsAdminSessionActive))
				prot.Use(middleware.RateLimit(d.Cache, "admin_api", 180, time.Minute, d.Config))

				prot.Get("/auth/me", d.AuthHandler.AdminMe)

				// All admin roles can read overview & registration views
				prot.With(middleware.RequireAdminRole(
					models.RoleSuperAdmin, models.RoleEventManager, models.RoleFinanceManager, models.RoleReadOnlyAnalyst,
				)).Group(func(readers chi.Router) {
					readers.Get("/overview", d.Admin.GetOverview)
					readers.Get("/overview/details", d.Admin.GetOverviewDetails)
					readers.Get("/registrations", d.Admin.ListRegistrations)
					readers.With(middleware.RateLimit(d.Cache, "admin_export", 10, 5*time.Minute, d.Config)).Get("/registrations/export", d.Admin.ExportRegistrationsCSV)
					readers.Get("/registrations/{id}", d.Admin.GetRegistrationDetail)
					readers.Get("/audit-logs", d.Admin.ListAuditLogs)
					readers.Get("/inquiries", d.Admin.ListInquiries)
					readers.Get("/notifications", d.Admin.ListNotifications)
					readers.Get("/challenges", d.Admin.ListAllChallenges)
					readers.Get("/challenges/{slug}/items", d.Admin.GetChallengeItemsBundle)
					readers.Get("/challenges/{slug}/build-items", d.Admin.ListChallengePoints("build-items"))
					readers.Get("/challenges/{slug}/features", d.Admin.ListChallengePoints("features"))
					readers.Get("/challenges/{slug}/deliverables", d.Admin.ListChallengePoints("deliverables"))
					readers.Get("/challenges/{slug}/demo-steps", d.Admin.ListChallengePoints("demo-steps"))
					readers.Get("/challenges/{slug}/rubric", d.Admin.ListChallengeRubric)
					readers.Get("/challenges/{slug}/sample-inputs", d.Admin.ListChallengeSampleInputs)
					readers.Get("/challenges/{slug}/checklists", d.Admin.ListChallengeChecklists)
					readers.Get("/challenge-categories", d.Admin.ListCategories)
					readers.Get("/submissions", d.Admin.ListSubmissions)
					readers.Get("/event-faqs", d.Admin.ListEventFAQs)
					readers.Get("/event-timeline", d.Admin.ListEventTimelineStages)
					readers.Get("/event-prizes", d.Admin.ListEventPrizes)
					readers.Get("/event-tiers", d.Admin.ListEventTiers)
				})

				// Financial records, reconciliation, refunds & exceptions restricted to Super Admin & Finance Manager
				prot.With(middleware.RequireAdminRole(
					models.RoleSuperAdmin, models.RoleFinanceManager,
				)).Group(func(fin chi.Router) {
					fin.Get("/payments", d.Admin.ListPayments)
					fin.Get("/payments/exceptions", d.Admin.ListPaymentExceptions)
					fin.Post("/payments/exceptions/{id}/resolve", d.Admin.ResolvePaymentException)
					fin.Post("/payments/{order_id}/reconcile", d.Admin.ReconcilePayment)
					fin.Post("/payments/{order_id}/refund", d.Admin.InitiateRefund)
				})

				// Dedicated Pricing Tiers, Prizes & Payment Access Gate endpoints (Super Admin, Event Manager, Finance Manager)
				prot.With(middleware.RequireAdminRole(
					models.RoleSuperAdmin, models.RoleEventManager, models.RoleFinanceManager,
				)).Group(func(pricing chi.Router) {
					pricing.Put("/event-tiers", d.Admin.UpdateEventTiers)
					pricing.Post("/event-tiers", d.Admin.CreateEventTier)
					pricing.Put("/event-tiers/{id}", d.Admin.UpdateEventTier)
					pricing.Delete("/event-tiers/{id}", d.Admin.DeleteEventTier)
					pricing.Put("/event-prizes", d.Admin.UpdateEventPrizes)
					pricing.Post("/event-prizes", d.Admin.CreateEventPrize)
					pricing.Put("/event-prizes/{id}", d.Admin.UpdateEventPrize)
					pricing.Delete("/event-prizes/{id}", d.Admin.DeleteEventPrize)
					pricing.Post("/registrations/{id}/payment-access", d.Admin.UpdatePaymentAccess)
					pricing.Post("/registrations/bulk-payment-access", d.Admin.BulkUpdatePaymentAccess)
				})

				// Event configuration, FAQs, timeline, challenges, categories, submissions, inquiries & notifications restricted to Super Admin & Event Manager
				prot.With(middleware.RequireAdminRole(
					models.RoleSuperAdmin, models.RoleEventManager,
				)).Group(func(evt chi.Router) {
					evt.Put("/event-config", d.Admin.UpdateEventConfig)
					evt.Post("/event-faqs", d.Admin.CreateEventFAQ)
					evt.Put("/event-faqs/{id}", d.Admin.UpdateEventFAQ)
					evt.Delete("/event-faqs/{id}", d.Admin.DeleteEventFAQ)
					evt.Put("/event-timeline", d.Admin.UpdateEventTimeline)
					evt.Post("/event-timeline", d.Admin.CreateEventTimelineStage)
					evt.Put("/event-timeline/{id}", d.Admin.UpdateEventTimelineStage)
					evt.Delete("/event-timeline/{id}", d.Admin.DeleteEventTimelineStage)
					evt.Post("/challenge-categories", d.Admin.CreateCategory)
					evt.Put("/challenge-categories/{slug}", d.Admin.UpdateCategory)
					evt.Delete("/challenge-categories/{slug}", d.Admin.DeleteCategory)
					evt.Post("/challenges", d.Admin.CreateChallenge)
					evt.Put("/challenges/{slug}", d.Admin.UpdateChallenge)
					evt.Delete("/challenges/{slug}", d.Admin.DeleteChallenge)
					evt.Put("/challenges/{slug}/guidance-meta", d.Admin.UpdateChallengeGuidanceMeta)
					evt.Put("/challenges/{slug}/build-items", d.Admin.ReplaceChallengePoints("build-items"))
					evt.Post("/challenges/{slug}/build-items", d.Admin.CreateChallengePoint("build-items"))
					evt.Put("/challenges/{slug}/build-items/{id}", d.Admin.UpdateChallengePoint("build-items"))
					evt.Delete("/challenges/{slug}/build-items/{id}", d.Admin.DeleteChallengePoint("build-items"))
					evt.Put("/challenges/{slug}/features", d.Admin.ReplaceChallengePoints("features"))
					evt.Post("/challenges/{slug}/features", d.Admin.CreateChallengePoint("features"))
					evt.Put("/challenges/{slug}/features/{id}", d.Admin.UpdateChallengePoint("features"))
					evt.Delete("/challenges/{slug}/features/{id}", d.Admin.DeleteChallengePoint("features"))
					evt.Put("/challenges/{slug}/deliverables", d.Admin.ReplaceChallengePoints("deliverables"))
					evt.Post("/challenges/{slug}/deliverables", d.Admin.CreateChallengePoint("deliverables"))
					evt.Put("/challenges/{slug}/deliverables/{id}", d.Admin.UpdateChallengePoint("deliverables"))
					evt.Delete("/challenges/{slug}/deliverables/{id}", d.Admin.DeleteChallengePoint("deliverables"))
					evt.Put("/challenges/{slug}/demo-scenario", d.Admin.SaveChallengeDemoScenario)
					evt.Put("/challenges/{slug}/demo-steps", d.Admin.ReplaceChallengePoints("demo-steps"))
					evt.Post("/challenges/{slug}/demo-steps", d.Admin.CreateChallengePoint("demo-steps"))
					evt.Put("/challenges/{slug}/demo-steps/{id}", d.Admin.UpdateChallengePoint("demo-steps"))
					evt.Delete("/challenges/{slug}/demo-steps/{id}", d.Admin.DeleteChallengePoint("demo-steps"))
					evt.Put("/challenges/{slug}/rubric", d.Admin.ReplaceChallengeRubric)
					evt.Post("/challenges/{slug}/rubric", d.Admin.CreateChallengeRubricCriterion)
					evt.Put("/challenges/{slug}/rubric/{id}", d.Admin.UpdateChallengeRubricCriterion)
					evt.Delete("/challenges/{slug}/rubric/{id}", d.Admin.DeleteChallengeRubricCriterion)
					evt.Put("/challenges/{slug}/sample-inputs", d.Admin.ReplaceChallengeSampleInputs)
					evt.Post("/challenges/{slug}/sample-inputs", d.Admin.CreateChallengeSampleInput)
					evt.Put("/challenges/{slug}/sample-inputs/{id}", d.Admin.UpdateChallengeSampleInput)
					evt.Delete("/challenges/{slug}/sample-inputs/{id}", d.Admin.DeleteChallengeSampleInput)
					evt.Put("/challenges/{slug}/submission-guide", d.Admin.SaveChallengeSubmissionGuide)
					evt.Post("/challenges/{slug}/checklists", d.Admin.CreateChallengeChecklistItem)
					evt.Put("/challenges/{slug}/checklists/{id}", d.Admin.UpdateChallengeChecklistItem)
					evt.Delete("/challenges/{slug}/checklists/{id}", d.Admin.DeleteChallengeChecklistItem)
					evt.Patch("/submissions/{id}/review", d.Admin.ReviewSubmission)
					evt.Patch("/inquiries/{id}", d.Admin.UpdateInquiry)
					evt.With(middleware.RateLimit(d.Cache, "admin_notif", 20, 5*time.Minute, d.Config)).Post("/notifications/send", d.Admin.SendNotification)
					evt.With(middleware.RateLimit(d.Cache, "admin_notif_retry", 30, 5*time.Minute, d.Config)).Post("/notifications/{id}/retry", d.Admin.RetryNotification)
					evt.With(middleware.RateLimit(d.Cache, "admin_notif_retry_all", 10, 5*time.Minute, d.Config)).Post("/notifications/retry-failed", d.Admin.RetryFailedNotifications)
				})

				// Super Admin only: User & Admin account management & force-deletion
				prot.With(middleware.RequireAdminRole(
					models.RoleSuperAdmin,
				)).Group(func(super chi.Router) {
					super.Get("/users", d.Admin.ListUsers)
					super.Get("/users/{id}", d.Admin.GetUserDetail)
					super.Get("/users/{id}/delete-preview", d.Admin.GetUserDeletePreview)
					super.With(middleware.RateLimit(d.Cache, "admin_delete", 20, 5*time.Minute, d.Config)).Delete("/users/{id}", d.Admin.DeleteUser)
					super.Get("/admins", d.Admin.ListAdmins)
					super.Post("/admins", d.Admin.CreateAdmin)
					super.Patch("/admins/{id}", d.Admin.UpdateAdmin)
					super.Get("/admins/{id}/delete-preview", d.Admin.GetAdminDeletePreview)
					super.With(middleware.RateLimit(d.Cache, "admin_delete", 20, 5*time.Minute, d.Config)).Delete("/admins/{id}", d.Admin.DeleteAdmin)
				})
			})
		})
	})

	return r
}
