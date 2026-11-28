package notifications

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"net/smtp"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pmrg/code-for-society/backend/internal/config"
)

type TemplateKey string

const (
	TplRegistrationStarted      TemplateKey = "registration_started"
	TplOTPVerification          TemplateKey = "otp_verification"
	TplPaymentSuccessful        TemplateKey = "payment_successful"
	TplRegistrationConfirmed    TemplateKey = "registration_confirmed"
	TplPaymentFailed            TemplateKey = "payment_failed"
	TplPaymentPending           TemplateKey = "payment_pending"
	TplPaymentRetry             TemplateKey = "payment_retry"
	TplRegistrationReminder     TemplateKey = "registration_reminder"
	TplEventAnnouncement        TemplateKey = "event_announcement"
	TplRound1Reminder           TemplateKey = "round1_reminder"
	TplShortlistingAnnouncement TemplateKey = "shortlisting_announcement"
	TplFinaleInvitation         TemplateKey = "finale_invitation"
)

type SendResult struct {
	Provider       string `json:"provider"`
	DeliveryStatus string `json:"delivery_status"` // SENT, LOGGED_DEV, FAILED
}

type emailJob struct {
	notificationID uuid.UUID
	recipient      string
	subject        string
	body           string
	key            TemplateKey
	isHighPriority bool
}

type Service struct {
	pool           *pgxpool.Pool
	cfg            *config.Config
	logger         *slog.Logger
	highPriorityCh chan emailJob
	stdPriorityCh  chan emailJob
	wg             sync.WaitGroup
	closeOnce      sync.Once
}

func NewService(pool *pgxpool.Pool, cfg *config.Config, logger *slog.Logger) *Service {
	s := &Service{
		pool:           pool,
		cfg:            cfg,
		logger:         logger,
		highPriorityCh: make(chan emailJob, 256),
		stdPriorityCh:  make(chan emailJob, 1024),
	}

	// Dedicated high-priority workers ensure OTPs are never blocked behind bulk/standard emails.
	for i := 0; i < 3; i++ {
		s.wg.Add(1)
		go s.runWorker(s.highPriorityCh, true)
	}
	for i := 0; i < 2; i++ {
		s.wg.Add(1)
		go s.runWorker(s.stdPriorityCh, false)
	}
	return s
}

func (s *Service) QueueStats() (highDepth int, stdDepth int) {
	return len(s.highPriorityCh), len(s.stdPriorityCh)
}

func (s *Service) Close() {
	s.closeOnce.Do(func() {
		close(s.highPriorityCh)
		close(s.stdPriorityCh)
		done := make(chan struct{})
		go func() {
			s.wg.Wait()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			s.logger.Warn("notification worker shutdown timed out with pending jobs")
		}
	})
}

func (s *Service) runWorker(ch <-chan emailJob, highPriority bool) {
	defer s.wg.Done()
	for job := range ch {
		s.deliverSMTPJob(job, highPriority)
	}
}

func (s *Service) deliverSMTPJob(job emailJob, highPriority bool) {
	maxAttempts := 2
	if !highPriority {
		maxAttempts = 1
	}

	var lastErr error
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		if err := s.sendSMTPWithTimeout(job.recipient, job.subject, job.body, 5*time.Second); err != nil {
			lastErr = err
			if attempt < maxAttempts {
				time.Sleep(250 * time.Millisecond)
			}
			continue
		}
		lastErr = nil
		break
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if lastErr != nil {
		msg := lastErr.Error()
		s.logger.Error("smtp send failed", "template", job.key, "recipient", job.recipient, "priority", highPriority, "error", lastErr)
		if job.notificationID != uuid.Nil {
			_, _ = s.pool.Exec(ctx, `
				UPDATE notifications SET delivery_status = 'FAILED', error_message = $2 WHERE id = $1
			`, job.notificationID, msg)
		}
		return
	}

	now := time.Now().UTC()
	if job.notificationID != uuid.Nil {
		_, _ = s.pool.Exec(ctx, `
			UPDATE notifications SET delivery_status = 'SENT', sent_at = $2 WHERE id = $1
		`, job.notificationID, now)
	}
}

func (s *Service) SendTemplate(ctx context.Context, recipientEmail, recipientName string, key TemplateKey, vars map[string]string) SendResult {
	subject, textBody := renderTemplate(key, recipientName, vars)
	metaBytes, _ := json.Marshal(vars)
	cleanEmail := strings.ToLower(strings.TrimSpace(recipientEmail))

	provider := s.cfg.EmailProvider
	if provider != "smtp" {
		provider = "console"
	}

	if provider == "smtp" && s.cfg.SMTPHost != "" && s.cfg.SMTPFromEmail != "" {
		var notifID uuid.UUID
		err := s.pool.QueryRow(ctx, `
			INSERT INTO notifications (
				recipient_email, recipient_name, template_key, subject, body_text,
				provider, delivery_status, metadata
			) VALUES ($1, $2, $3, $4, $5, 'smtp', 'QUEUED', $6)
			RETURNING id
		`, cleanEmail, recipientName, string(key), subject, textBody, metaBytes).Scan(&notifID)
		if err != nil {
			s.logger.Error("failed to persist queued notification", "error", err)
		}

		isHigh := key == TplOTPVerification
		job := emailJob{
			notificationID: notifID,
			recipient:      cleanEmail,
			subject:        subject,
			body:           textBody,
			key:            key,
			isHighPriority: isHigh,
		}

		if isHigh {
			select {
			case s.highPriorityCh <- job:
				return SendResult{Provider: "smtp", DeliveryStatus: "QUEUED"}
			default:
				// Fallback to immediate goroutine if high-priority buffer is full so OTP is never delayed.
				go s.deliverSMTPJob(job, true)
				return SendResult{Provider: "smtp", DeliveryStatus: "QUEUED"}
			}
		}

		select {
		case s.stdPriorityCh <- job:
			return SendResult{Provider: "smtp", DeliveryStatus: "QUEUED"}
		default:
			go s.deliverSMTPJob(job, false)
			return SendResult{Provider: "smtp", DeliveryStatus: "QUEUED"}
		}
	}

	// Console dev mode: never claim an email was sent when it was only logged locally.
	s.logger.Info("dev_email_logged_only",
		"template", key,
		"recipient", cleanEmail,
		"subject", subject,
		"delivery_status", "LOGGED_DEV",
	)
	_, err := s.pool.Exec(ctx, `
		INSERT INTO notifications (
			recipient_email, recipient_name, template_key, subject, body_text,
			provider, delivery_status, metadata
		) VALUES ($1, $2, $3, $4, $5, 'console', 'LOGGED_DEV', $6)
	`, cleanEmail, recipientName, string(key), subject, textBody, metaBytes)
	if err != nil {
		s.logger.Error("failed to persist notification log", "error", err)
	}

	return SendResult{
		Provider:       "console",
		DeliveryStatus: "LOGGED_DEV",
	}
}

func (s *Service) sendSMTPWithTimeout(to, subject, body string, timeout time.Duration) error {
	addr := fmt.Sprintf("%s:%d", s.cfg.SMTPHost, s.cfg.SMTPPort)
	conn, err := net.DialTimeout("tcp", addr, timeout)
	if err != nil {
		return fmt.Errorf("smtp dial: %w", err)
	}
	_ = conn.SetDeadline(time.Now().Add(timeout))

	client, err := smtp.NewClient(conn, s.cfg.SMTPHost)
	if err != nil {
		_ = conn.Close()
		return fmt.Errorf("smtp client: %w", err)
	}
	defer func() { _ = client.Close() }()

	if ok, _ := client.Extension("STARTTLS"); ok {
		tlsCfg := &tls.Config{ServerName: s.cfg.SMTPHost, MinVersion: tls.VersionTLS12}
		if err := client.StartTLS(tlsCfg); err != nil {
			return fmt.Errorf("smtp starttls: %w", err)
		}
	}

	if s.cfg.SMTPUsername != "" {
		auth := smtp.PlainAuth("", s.cfg.SMTPUsername, s.cfg.SMTPPassword, s.cfg.SMTPHost)
		if err := client.Auth(auth); err != nil {
			return fmt.Errorf("smtp auth: %w", err)
		}
	}

	if err := client.Mail(s.cfg.SMTPFromEmail); err != nil {
		return fmt.Errorf("smtp mail from: %w", err)
	}
	if err := client.Rcpt(to); err != nil {
		return fmt.Errorf("smtp rcpt to: %w", err)
	}

	w, err := client.Data()
	if err != nil {
		return fmt.Errorf("smtp data: %w", err)
	}
	msg := fmt.Sprintf("From: %s <%s>\r\nTo: %s\r\nSubject: %s\r\nMIME-Version: 1.0\r\nContent-Type: text/plain; charset=\"utf-8\"\r\n\r\n%s",
		s.cfg.SMTPFromName, s.cfg.SMTPFromEmail, to, subject, body)
	if _, err := w.Write([]byte(msg)); err != nil {
		_ = w.Close()
		return fmt.Errorf("smtp write: %w", err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("smtp close data: %w", err)
	}
	return client.Quit()
}

func renderTemplate(key TemplateKey, name string, vars map[string]string) (string, string) {
	if name == "" {
		name = "Participant"
	}
	get := func(k, def string) string {
		if v, ok := vars[k]; ok && v != "" {
			return v
		}
		return def
	}

	switch key {
	case TplOTPVerification:
		otp := get("otp", "******")
		ttl := get("ttl_minutes", "10")
		return "Your PMRG Code for Society Challenge Verification Code",
			fmt.Sprintf("Hello %s,\n\nYour one-time verification code is: %s\n\nThis code expires in %s minutes and can only be used once.\n\nIf you did not request this code, please ignore this message.\n\n— PMRG Solutions", name, otp, ttl)
	case TplRegistrationStarted:
		return "Draft Saved — PMRG Code for Society Challenge",
			fmt.Sprintf("Hello %s,\n\nYour registration draft for PMRG Code for Society Challenge has been saved. You can sign in with your email at any time before draft expiry to resume and complete your registration.\n\n— PMRG Solutions", name)
	case TplPaymentSuccessful:
		return "Payment Verified — PMRG Code for Society Challenge",
			fmt.Sprintf("Hello %s,\n\nYour payment of ₹%s (Order: %s, Ref: %s) has been verified.\n\n— PMRG Solutions", name, get("amount", ""), get("order_id", ""), get("transaction_id", ""))
	case TplRegistrationConfirmed:
		return fmt.Sprintf("Registration Confirmed (%s) — PMRG Code for Society Challenge", get("registration_code", "")),
			fmt.Sprintf("Hello %s,\n\nYour registration for PMRG Code for Society Challenge is confirmed!\n\nRegistration ID: %s\nChallenge: %s\nRegistration Type: %s\nAmount Paid: ₹%s\n\nSign in to your Participant Dashboard to download your confirmation PDF and view updates.\n\n— PMRG Solutions",
				name, get("registration_code", ""), get("challenge_title", ""), get("registration_type", ""), get("amount", ""))
	case TplPaymentFailed:
		return "Payment Failed — PMRG Code for Society Challenge",
			fmt.Sprintf("Hello %s,\n\nYour payment attempt (Order: %s) did not succeed. Your registration draft is preserved and you can safely retry payment from your dashboard or registration flow.\n\n— PMRG Solutions", name, get("order_id", ""))
	case TplPaymentPending:
		return "Payment Pending Reconciliation — PMRG Code for Society Challenge",
			fmt.Sprintf("Hello %s,\n\nYour payment (Order: %s) is currently pending confirmation. Please check status before initiating another payment attempt.\n\n— PMRG Solutions", name, get("order_id", ""))
	case TplPaymentRetry:
		return "Payment Retry Initiated — PMRG Code for Society Challenge",
			fmt.Sprintf("Hello %s,\n\nA new payment attempt (Order: %s) has been initiated for your registration.\n\n— PMRG Solutions", name, get("order_id", ""))
	case TplRegistrationReminder:
		return "Complete Your PMRG Code for Society Challenge Registration",
			fmt.Sprintf("Hello %s,\n\nYou have an incomplete registration draft for PMRG Code for Society Challenge. Resume before your draft expires.\n\n— PMRG Solutions", name)
	case TplEventAnnouncement:
		return fmt.Sprintf("Event Announcement: %s", get("title", "PMRG Code for Society Challenge")),
			fmt.Sprintf("Hello %s,\n\n%s\n\n— PMRG Solutions", name, get("message", ""))
	case TplRound1Reminder:
		return "Round 1 Proposal Reminder — PMRG Code for Society Challenge",
			fmt.Sprintf("Hello %s,\n\nThis is a reminder regarding your Round 1 one-page problem pitch deliverable.\n\n— PMRG Solutions", name)
	case TplShortlistingAnnouncement:
		return "Shortlisting Update — PMRG Code for Society Challenge",
			fmt.Sprintf("Hello %s,\n\n%s\n\n— PMRG Solutions", name, get("message", "Check your Participant Dashboard for Round 2 shortlisting status."))
	case TplFinaleInvitation:
		return "Finale & Awards Invitation — PMRG Code for Society Challenge",
			fmt.Sprintf("Hello %s,\n\nCongratulations on advancing! Please view your Participant Dashboard for Round 3 Finale details.\n\n— PMRG Solutions", name)
	default:
		return "PMRG Code for Society Challenge Notification",
			fmt.Sprintf("Hello %s,\n\n%s\n\n— PMRG Solutions", name, get("message", ""))
	}
}
