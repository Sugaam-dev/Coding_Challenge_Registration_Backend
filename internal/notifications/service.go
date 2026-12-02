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
	textBody       string
	htmlBody       string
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
		if err := s.sendSMTPWithTimeout(job.recipient, job.subject, job.textBody, job.htmlBody, 5*time.Second); err != nil {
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
	subject, textBody, htmlBody := renderTemplate(key, recipientName, vars, s.cfg.FrontendURL)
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
				recipient_email, recipient_name, template_key, subject, body_text, body_html,
				provider, delivery_status, metadata
			) VALUES ($1, $2, $3, $4, $5, $6, 'smtp', 'QUEUED', $7)
			RETURNING id
		`, cleanEmail, recipientName, string(key), subject, textBody, htmlBody, metaBytes).Scan(&notifID)
		if err != nil {
			s.logger.Error("failed to persist queued notification", "error", err)
		}

		isHigh := key == TplOTPVerification
		job := emailJob{
			notificationID: notifID,
			recipient:      cleanEmail,
			subject:        subject,
			textBody:       textBody,
			htmlBody:       htmlBody,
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
			recipient_email, recipient_name, template_key, subject, body_text, body_html,
			provider, delivery_status, metadata
		) VALUES ($1, $2, $3, $4, $5, $6, 'console', 'LOGGED_DEV', $7)
	`, cleanEmail, recipientName, string(key), subject, textBody, htmlBody, metaBytes)
	if err != nil {
		s.logger.Error("failed to persist notification log", "error", err)
	}

	return SendResult{
		Provider:       "console",
		DeliveryStatus: "LOGGED_DEV",
	}
}

func (s *Service) sendSMTPWithTimeout(to, subject, textBody, htmlBody string, timeout time.Duration) error {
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
	boundary := "PMRG-" + strings.ReplaceAll(uuid.NewString(), "-", "")
	msg := fmt.Sprintf(
		"From: %s <%s>\r\nTo: %s\r\nSubject: %s\r\nMIME-Version: 1.0\r\nContent-Type: multipart/alternative; boundary=%q\r\n\r\n"+
			"--%s\r\nContent-Type: text/plain; charset=\"utf-8\"\r\n\r\n%s\r\n\r\n"+
			"--%s\r\nContent-Type: text/html; charset=\"utf-8\"\r\n\r\n%s\r\n\r\n--%s--\r\n",
		s.cfg.SMTPFromName, s.cfg.SMTPFromEmail, to, subject, boundary,
		boundary, textBody,
		boundary, htmlBody,
		boundary,
	)
	if _, err := w.Write([]byte(msg)); err != nil {
		_ = w.Close()
		return fmt.Errorf("smtp write: %w", err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("smtp close data: %w", err)
	}
	return client.Quit()
}
