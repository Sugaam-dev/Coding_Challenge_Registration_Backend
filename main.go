package main

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/pmrg/code-for-society/backend/internal/config"
	"github.com/pmrg/code-for-society/backend/internal/database"
	"github.com/pmrg/code-for-society/backend/internal/handlers"
	"github.com/pmrg/code-for-society/backend/internal/httputil"
	"github.com/pmrg/code-for-society/backend/internal/middleware"
	"github.com/pmrg/code-for-society/backend/internal/notifications"
	"github.com/pmrg/code-for-society/backend/internal/payments"
	"github.com/pmrg/code-for-society/backend/internal/routes"
	"github.com/pmrg/code-for-society/backend/internal/services"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))

	cfg, err := config.Load()
	if err != nil {
		logger.Error("failed to load configuration", "error", err)
		os.Exit(1)
	}
	httputil.SetTrustedProxies(cfg.TrustedProxies)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	pool, err := database.NewPostgresPool(ctx, cfg)
	if err != nil {
		logger.Error("failed to connect to postgresql", "error", err)
		os.Exit(1)
	}
	defer pool.Close()

	if err := database.RunMigrations(ctx, pool, logger); err != nil {
		logger.Error("failed to run migrations", "error", err)
		os.Exit(1)
	}

	cache, err := database.NewCacheStore(ctx, cfg.RedisURL, logger)
	if err != nil {
		logger.Error("failed to initialize cache store", "error", err)
		os.Exit(1)
	}
	defer cache.Close()

	payProvider, err := payments.NewProvider(cfg)
	if err != nil {
		logger.Error("failed to initialize payment provider", "error", err)
		os.Exit(1)
	}

	notifSvc := notifications.NewService(pool, cfg, logger)
	notifSvc.SetCache(cache)
	defer notifSvc.Close()
	auditSvc := services.NewAuditService(pool, logger)
	authSvc := services.NewAuthService(pool, cache, cfg, notifSvc, auditSvc, logger)
	eventSvc := services.NewEventService(pool, cache)
	regSvc := services.NewRegistrationService(pool, cfg, eventSvc, notifSvc, auditSvc, logger)
	paySvc := services.NewPaymentService(pool, cfg, payProvider, regSvc, notifSvc, auditSvc, logger)
	analyticsSvc := services.NewAnalyticsService(pool, cache)
	adminSvc := services.NewAdminService(pool, regSvc, cfg, notifSvc, auditSvc, cache)
	subSvc := services.NewSubmissionService(pool, regSvc, notifSvc, auditSvc)
	regSvc.SetCache(cache)
	paySvc.SetCache(cache)
	subSvc.SetCache(cache)

	if err := authSvc.BootstrapAdmin(ctx); err != nil {
		logger.Error("failed to bootstrap admin", "error", err)
	}

	metrics := middleware.NewMetricsRegistry()
	metrics.DBStats = func() (int32, int32, int32) {
		st := pool.Stat()
		return st.TotalConns(), st.IdleConns(), st.AcquiredConns()
	}
	metrics.QueueStats = notifSvc.QueueStats

	router := routes.NewRouter(routes.Dependencies{
		Config:       cfg,
		Cache:        cache,
		AuthService:  authSvc,
		AuthHandler:  handlers.NewAuthHandler(authSvc, cfg),
		Public:       handlers.NewPublicHandler(eventSvc, notifSvc, cfg.BootstrapAdminEmail),
		Registration: handlers.NewRegistrationHandler(regSvc, eventSvc, subSvc, analyticsSvc),
		Payment:      handlers.NewPaymentHandler(paySvc, regSvc),
		Admin:        handlers.NewAdminHandler(adminSvc, analyticsSvc, regSvc, paySvc, eventSvc, notifSvc, auditSvc, subSvc),
		Analytics:    handlers.NewAnalyticsHandler(analyticsSvc),
		Metrics:      metrics,
		HealthCheck: func(r *http.Request) error {
			return pool.Ping(r.Context())
		},
	})

	loggedRouter := middleware.StructuredLogger(logger)(router)

	srv := &http.Server{
		Addr:              ":" + cfg.Port,
		Handler:           loggedRouter,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       20 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	bgCtx, bgCancel := context.WithCancel(context.Background())
	defer bgCancel()
	go func() {
		defer func() {
			if r := recover(); r != nil {
				logger.Error("payment window expiry sweep panicked", "panic", r)
			}
		}()
		ticker := time.NewTicker(15 * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-bgCtx.Done():
				return
			case <-ticker.C:
				expCtx, expCancel := context.WithTimeout(bgCtx, 30*time.Second)
				if count, err := regSvc.ExpireOverduePaymentWindows(expCtx); err != nil {
					logger.Warn("payment window expiry sweep failed", "error", err)
				} else if count > 0 {
					logger.Info("expired overdue payment windows", "count", count)
					analyticsSvc.InvalidateOverviewCache(expCtx)
				}
				expCancel()
			}
		}
	}()

	go func() {
		defer func() {
			if r := recover(); r != nil {
				logger.Error("payment reconciliation worker panicked", "panic", r)
			}
		}()
		ticker := time.NewTicker(20 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-bgCtx.Done():
				return
			case <-ticker.C:
				recCtx, recCancel := context.WithTimeout(bgCtx, 25*time.Second)
				if count, err := paySvc.ReconcilePendingOrders(recCtx); err != nil {
					logger.Warn("payment reconciliation sweep failed", "error", err)
				} else if count > 0 {
					logger.Info("reconciled pending cashfree payments", "count", count)
					analyticsSvc.InvalidateOverviewCache(recCtx)
				}
				recCancel()
			}
		}
	}()

	go func() {
		logger.Info("starting PMRG backend server", "port", cfg.Port, "env", cfg.AppEnv)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			logger.Error("server error", "error", err)
			os.Exit(1)
		}
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	<-stop

	bgCancel()
	logger.Info("shutting down gracefully...")
	shutCtx, shutCancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer shutCancel()
	if err := srv.Shutdown(shutCtx); err != nil {
		logger.Error("graceful shutdown error", "error", err)
	}
}
