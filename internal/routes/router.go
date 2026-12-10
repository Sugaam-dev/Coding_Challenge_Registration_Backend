package routes

import (
	"net/http"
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
	r.Use(chimw.Recoverer)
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

	r.Route("/api/v1", func(api chi.Router) {
		// Health check & Prometheus metrics
		api.Get("/health", func(w http.ResponseWriter, r *http.Request) {
			if d.HealthCheck != nil {
				if err := d.HealthCheck(r); err != nil {
					httputil.Error(w, http.StatusServiceUnavailable, "DB_UNAVAILABLE", "Database health check failed.")
					return
				}
			}
			httputil.JSON(w, http.StatusOK, map[string]string{
				"status":      "ok",
				"environment": d.Config.AppEnv,
			})
		})
		if d.Metrics != nil {
			api.Get("/metrics", d.Metrics.Handler)
		}

		// Public Event & Challenge endpoints (global sliding-window rate limit applied)
		api.Group(func(pub chi.Router) {
			pub.Use(middleware.RateLimit(d.Cache, "global", 180, time.Minute, d.Config))
			pub.Get("/events/current", d.Public.GetEvent)
			pub.Get("/challenges", d.Public.ListChallenges)
			pub.Get("/challenges/{slug}", d.Public.GetChallenge)
			pub.With(middleware.RateLimit(d.Cache, "contact", 10, time.Minute, d.Config)).Post("/contact", d.Public.SubmitContact)
			pub.With(middleware.RateLimit(d.Cache, "analytics", 60, time.Minute, d.Config)).Post("/analytics/track", d.Analytics.Track)
		})

		// Authentication endpoints (Participant & Session management)
		api.Route("/auth", func(ar chi.Router) {
			ar.Get("/csrf", d.AuthHandler.GetCSRF)
			ar.Get("/otp-status", d.AuthHandler.GetOTPStatus)
			ar.Post("/cancel-otp", d.AuthHandler.CancelOTP)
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
				pr.Post("/logout-all", d.AuthHandler.LogoutAll)
				pr.Get("/me", d.AuthHandler.Me)
				pr.Get("/sessions", d.AuthHandler.ListSessions)
				pr.Delete("/sessions/{session_id}", d.AuthHandler.DeleteSession)
			})
		})

		// Protected Participant Registration & Draft routes
		api.Route("/registrations", func(rr chi.Router) {
			rr.Use(middleware.RequireParticipant(d.Config, d.AuthService.IsParticipantSessionActive))
			rr.Get("/draft", d.Registration.GetDraft)
			rr.Put("/draft", d.Registration.SaveDraft)
			rr.Post("/", d.Registration.SubmitRegistration)
			rr.Get("/me", d.Registration.GetMyRegistrations)
			rr.Get("/{id}", d.Registration.GetRegistration)
			rr.Post("/{id}/willingness", d.Registration.RespondWillingness)
			rr.Get("/{id}/pdf", d.Registration.DownloadConfirmationPDF)
			rr.Get("/{id}/submissions", d.Registration.ListSubmissions)
			rr.Put("/{id}/submissions", d.Registration.UpsertSubmission)
		})

		// Payment routes
		api.Route("/payments", func(pr chi.Router) {
			pr.Post("/webhook", d.Payment.Webhook)
			pr.Group(func(authPay chi.Router) {
				authPay.Use(middleware.RequireParticipant(d.Config, d.AuthService.IsParticipantSessionActive))
				authPay.Post("/create-order", d.Payment.CreateOrder)
				authPay.Post("/verify", d.Payment.VerifyPayment)
				authPay.Get("/status/{order_id}", d.Payment.GetStatus)
			})
		})

		// Separate Admin Authentication & RBAC routes
		api.Route("/admin", func(adm chi.Router) {
			adm.With(
				middleware.RateLimit(d.Cache, "admin_login", 10, 5*time.Minute, d.Config),
				middleware.RateLimitEmail(d.Cache, "admin_login", 6, 5*time.Minute),
			).Post("/auth/login", d.AuthHandler.AdminLogin)
			adm.Post("/auth/refresh", d.AuthHandler.AdminRefresh)
			adm.Post("/auth/logout", d.AuthHandler.AdminLogout)

			adm.Group(func(prot chi.Router) {
				prot.Use(middleware.RequireAdmin(d.Config, d.AuthService.IsAdminSessionActive))

				prot.Get("/auth/me", d.AuthHandler.AdminMe)

				// All admin roles can read overview & registration views
				prot.With(middleware.RequireAdminRole(
					models.RoleSuperAdmin, models.RoleEventManager, models.RoleFinanceManager, models.RoleReadOnlyAnalyst,
				)).Group(func(readers chi.Router) {
					readers.Get("/overview", d.Admin.GetOverview)
					readers.Get("/registrations", d.Admin.ListRegistrations)
					readers.Get("/registrations/export", d.Admin.ExportRegistrationsCSV)
					readers.Get("/registrations/{id}", d.Admin.GetRegistrationDetail)
					readers.Get("/audit-logs", d.Admin.ListAuditLogs)
					readers.Get("/inquiries", d.Admin.ListInquiries)
					readers.Get("/notifications", d.Admin.ListNotifications)
					readers.Get("/challenges", d.Admin.ListAllChallenges)
					readers.Get("/challenge-categories", d.Admin.ListCategories)
					readers.Get("/submissions", d.Admin.ListSubmissions)
				})

				// Financial records & reconciliation restricted to Super Admin & Finance Manager
				prot.With(middleware.RequireAdminRole(
					models.RoleSuperAdmin, models.RoleFinanceManager,
				)).Group(func(fin chi.Router) {
					fin.Get("/payments", d.Admin.ListPayments)
					fin.Post("/payments/{order_id}/reconcile", d.Admin.ReconcilePayment)
				})

				// Dedicated Pricing Tiers, Prizes & Payment Access Gate endpoints (Super Admin, Event Manager, Finance Manager)
				prot.With(middleware.RequireAdminRole(
					models.RoleSuperAdmin, models.RoleEventManager, models.RoleFinanceManager,
				)).Group(func(pricing chi.Router) {
					pricing.Put("/event-tiers", d.Admin.UpdateEventTiers)
					pricing.Put("/event-prizes", d.Admin.UpdateEventPrizes)
					pricing.Post("/registrations/{id}/payment-access", d.Admin.UpdatePaymentAccess)
					pricing.Post("/registrations/bulk-payment-access", d.Admin.BulkUpdatePaymentAccess)
				})

				// Event configuration, timeline, challenges, categories, submissions, inquiries & notifications restricted to Super Admin & Event Manager
				prot.With(middleware.RequireAdminRole(
					models.RoleSuperAdmin, models.RoleEventManager,
				)).Group(func(evt chi.Router) {
					evt.Put("/event-config", d.Admin.UpdateEventConfig)
					evt.Put("/event-timeline", d.Admin.UpdateEventTimeline)
					evt.Post("/challenge-categories", d.Admin.CreateCategory)
					evt.Put("/challenge-categories/{slug}", d.Admin.UpdateCategory)
					evt.Delete("/challenge-categories/{slug}", d.Admin.DeleteCategory)
					evt.Post("/challenges", d.Admin.CreateChallenge)
					evt.Put("/challenges/{slug}", d.Admin.UpdateChallenge)
					evt.Delete("/challenges/{slug}", d.Admin.DeleteChallenge)
					evt.Patch("/submissions/{id}/review", d.Admin.ReviewSubmission)
					evt.Patch("/inquiries/{id}", d.Admin.UpdateInquiry)
					evt.Post("/notifications/send", d.Admin.SendNotification)
				})
			})
		})
	})

	return r
}
