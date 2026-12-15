package notifications

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"mime"
	"net"
	"net/smtp"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pmrg/code-for-society/backend/internal/config"
	"github.com/pmrg/code-for-society/backend/internal/database"
	"github.com/pmrg/code-for-society/backend/internal/realtime"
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
	TplPasswordChanged          TemplateKey = "password_changed"
	TplApplicationSubmitted     TemplateKey = "application_submitted"
	TplApplicationWaitlisted    TemplateKey = "application_waitlisted"
	TplApplicationRejected      TemplateKey = "application_rejected"
	TplPaymentWillingnessCheck  TemplateKey = "payment_willingness_check"
	TplPaymentUnlocked          TemplateKey = "payment_unlocked"
	TplPaymentExpired           TemplateKey = "payment_expired"
	TplSubmissionReceived       TemplateKey = "submission_received"
	TplRoundResultWaitlisted    TemplateKey = "round_waitlisted"
	TplRoundResultNotSelected   TemplateKey = "round_not_selected"
	TplWinnerAnnouncement       TemplateKey = "winner_announcement"
	TplAdminInquiryAlert        TemplateKey = "admin_inquiry_alert"
	TplAdminFinanceAlert        TemplateKey = "admin_finance_alert"
	TplAdminApplicationAlert    TemplateKey = "admin_application_alert"
	TplAdminSubmissionAlert     TemplateKey = "admin_submission_alert"
	TplAdminPaymentAlert        TemplateKey = "admin_payment_alert"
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
	provider       string // azure | smtp
	priority       int    // 1 = critical (OTP/security/finance alert), 2 = transactional, 3 = bulk/lifecycle
}

type Service struct {
	pool           *pgxpool.Pool
	cfg            *config.Config
	logger         *slog.Logger
	azure          *azureMailer
	cache          database.CacheStore
	highPriorityCh chan emailJob
	txPriorityCh   chan emailJob
	bulkPriorityCh chan emailJob
	stopCh         chan struct{}
	wg             sync.WaitGroup
	closeOnce      sync.Once
}

func (s *Service) SetCache(c database.CacheStore) {
	s.cache = c
}

func (s *Service) publishUpdate(ctx context.Context) {
	if s.cache != nil {
		realtime.Publish(ctx, s.cache, realtime.ChannelAdmin, "notifications_updated", nil)
	}
}

func classifyTemplatePriority(key TemplateKey) int {
	switch key {
	case TplOTPVerification, TplPasswordChanged, TplAdminFinanceAlert:
		return 1 // Tier 1: Critical real-time (OTP / security / finance alerts)
	case TplPaymentSuccessful, TplRegistrationConfirmed, TplPaymentUnlocked, TplPaymentFailed,
		TplApplicationSubmitted, TplApplicationRejected, TplSubmissionReceived,
		TplRoundResultNotSelected, TplWinnerAnnouncement, TplAdminInquiryAlert,
		TplAdminApplicationAlert, TplAdminSubmissionAlert, TplAdminPaymentAlert:
		return 2 // Tier 2: Transactional receipts & direct user status changes
	default:
		return 3 // Tier 3: Bulk invitations, reminders, and lifecycle outreach
	}
}

func NewService(pool *pgxpool.Pool, cfg *config.Config, logger *slog.Logger) *Service {
	var az *azureMailer
	if cfg != nil && strings.EqualFold(cfg.EmailProvider, "azure") && cfg.AzureTenantID != "" && cfg.AzureClientID != "" && cfg.AzureClientSecret != "" && cfg.MailSender != "" {
		az = newAzureMailer(cfg.AzureTenantID, cfg.AzureClientID, cfg.AzureClientSecret, cfg.MailSender)
	}

	s := &Service{
		pool:           pool,
		cfg:            cfg,
		logger:         logger,
		azure:          az,
		highPriorityCh: make(chan emailJob, 512),
		txPriorityCh:   make(chan emailJob, 1024),
		bulkPriorityCh: make(chan emailJob, 4096),
		stopCh:         make(chan struct{}),
	}

	// Tier 1: 3 dedicated high-priority workers ensure OTPs & security alerts never wait behind payments or bulk blasts.
	for i := 0; i < 3; i++ {
		s.wg.Add(1)
		go s.runWorker(s.highPriorityCh, 1, 0)
	}
	// Tier 2: 2 transactional workers for receipts, confirmations, and payment unlocks.
	for i := 0; i < 2; i++ {
		s.wg.Add(1)
		go s.runWorker(s.txPriorityCh, 2, 0)
	}
	// Tier 3: 1 paced worker (~6 emails/sec) prevents bulk blasts from hitting free-tier SMTP/Graph burst limits.
	s.wg.Add(1)
	go s.runWorker(s.bulkPriorityCh, 3, 150*time.Millisecond)

	// Durable PostgreSQL Outbox sweeper recovers missed/retryable QUEUED jobs after restarts or transient rate limits.
	if pool != nil && cfg != nil && (cfg.EmailProvider == "azure" || cfg.EmailProvider == "smtp") {
		s.wg.Add(1)
		go s.runOutboxSweeper()
	}
	return s
}

func (s *Service) QueueStats() (highDepth int, stdDepth int) {
	return len(s.highPriorityCh), len(s.txPriorityCh) + len(s.bulkPriorityCh)
}

func (s *Service) Close() {
	s.closeOnce.Do(func() {
		close(s.stopCh)
		close(s.highPriorityCh)
		close(s.txPriorityCh)
		close(s.bulkPriorityCh)
		done := make(chan struct{})
		go func() {
			s.wg.Wait()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(15 * time.Second):
			s.logger.Warn("notification worker shutdown timed out with pending jobs")
		}
	})
}

func (s *Service) runWorker(ch <-chan emailJob, tier int, pacing time.Duration) {
	defer s.wg.Done()
	defer func() {
		if r := recover(); r != nil && s.logger != nil {
			s.logger.Error("notification worker panicked", "tier", tier, "panic", fmt.Sprintf("%v", r))
		}
	}()
	for job := range ch {
		s.deliverJob(job, tier)
		if pacing > 0 {
			time.Sleep(pacing)
		}
	}
}

func (s *Service) runOutboxSweeper() {
	defer s.wg.Done()
	defer func() {
		if r := recover(); r != nil && s.logger != nil {
			s.logger.Error("notification outbox sweeper panicked", "panic", fmt.Sprintf("%v", r))
		}
	}()
	select {
	case <-s.stopCh:
		return
	case <-time.After(3 * time.Second):
	}
	s.sweepOutboxOnce()

	ticker := time.NewTicker(20 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-s.stopCh:
			return
		case <-ticker.C:
			s.sweepOutboxOnce()
		}
	}
}

func (s *Service) sweepOutboxOnce() {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	rows, err := s.pool.Query(ctx, `
		WITH due AS (
			SELECT id
			FROM notifications
			WHERE delivery_status = 'QUEUED'
			  AND provider IN ('azure', 'smtp')
			  AND next_attempt_at <= NOW()
			  AND attempts < max_attempts
			  AND (attempts > 0 OR created_at < NOW() - INTERVAL '15 seconds')
			ORDER BY priority ASC, next_attempt_at ASC, created_at ASC
			LIMIT 25
			FOR UPDATE SKIP LOCKED
		)
		UPDATE notifications n
		SET next_attempt_at = NOW() + INTERVAL '2 minutes'
		FROM due
		WHERE n.id = due.id
		RETURNING n.id, n.recipient_email, n.subject, n.body_text, COALESCE(n.body_html, ''), n.template_key, n.provider, n.priority
	`)
	if err != nil {
		return
	}
	defer rows.Close()

	for rows.Next() {
		var job emailJob
		var tplKey string
		if err := rows.Scan(&job.notificationID, &job.recipient, &job.subject, &job.textBody, &job.htmlBody, &tplKey, &job.provider, &job.priority); err != nil {
			continue
		}
		job.key = TemplateKey(tplKey)
		s.enqueueJob(job)
	}
}

func (s *Service) enqueueJob(job emailJob) {
	switch job.priority {
	case 1:
		select {
		case s.highPriorityCh <- job:
		case <-s.stopCh:
		default:
			go s.deliverJob(job, 1)
		}
	case 2:
		select {
		case s.txPriorityCh <- job:
		case <-s.stopCh:
		default:
			go s.deliverJob(job, 2)
		}
	default:
		select {
		case s.bulkPriorityCh <- job:
		case <-s.stopCh:
		default:
			go func(j emailJob) {
				select {
				case s.bulkPriorityCh <- j:
				case <-s.stopCh:
				}
			}(job)
		}
	}
}

func (s *Service) deliverJob(job emailJob, tier int) {
	defer func() {
		if r := recover(); r != nil && s.logger != nil {
			s.logger.Error("notification delivery panicked", "tier", tier, "notification_id", job.notificationID.String(), "panic", fmt.Sprintf("%v", r))
		}
	}()
	maxQuickAttempts := 1
	switch tier {
	case 1:
		maxQuickAttempts = 3
	case 2:
		maxQuickAttempts = 2
	case 3:
		maxQuickAttempts = 2
	}

	var lastErr error
	for attempt := 1; attempt <= maxQuickAttempts; attempt++ {
		var sendErr error
		if job.provider == "azure" {
			if s.azure == nil {
				sendErr = fmt.Errorf("azure mailer not configured")
			} else {
				reqCtx, reqCancel := context.WithTimeout(context.Background(), 12*time.Second)
				sendErr = s.azure.sendMail(reqCtx, job.recipient, job.subject, job.textBody, job.htmlBody)
				reqCancel()
			}
		} else {
			sendErr = s.sendSMTPWithTimeout(job.recipient, job.subject, job.textBody, job.htmlBody, 6*time.Second)
		}

		if sendErr != nil {
			lastErr = sendErr
			if attempt < maxQuickAttempts {
				backoff := time.Duration(attempt) * 350 * time.Millisecond
				if tier == 3 {
					backoff = 750 * time.Millisecond
				}
				time.Sleep(backoff)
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
		s.logger.Error("email send failed", "provider", job.provider, "template", job.key, "recipient", job.recipient, "tier", tier, "error", lastErr)
		if job.notificationID != uuid.Nil {
			_, _ = s.pool.Exec(ctx, `
				UPDATE notifications
				SET attempts = attempts + 1,
				    error_message = $2,
				    delivery_status = CASE WHEN attempts + 1 >= max_attempts THEN 'FAILED' ELSE 'QUEUED' END,
				    next_attempt_at = CASE
				        WHEN attempts + 1 = 1 THEN NOW() + INTERVAL '30 seconds'
				        WHEN attempts + 1 = 2 THEN NOW() + INTERVAL '2 minutes'
				        WHEN attempts + 1 = 3 THEN NOW() + INTERVAL '10 minutes'
				        ELSE NOW() + INTERVAL '30 minutes'
				    END
				WHERE id = $1
			`, job.notificationID, msg)
			s.publishUpdate(ctx)
		}
		return
	}

	now := time.Now().UTC()
	if job.notificationID != uuid.Nil {
		_, _ = s.pool.Exec(ctx, `
			UPDATE notifications
			SET delivery_status = 'SENT',
			    attempts = attempts + 1,
			    error_message = NULL,
			    sent_at = $2
			WHERE id = $1
		`, job.notificationID, now)
		s.publishUpdate(ctx)
	}
}

// RetryByID re-queues and dispatches an existing notification immediately (used by Admin Resend).
func (s *Service) RetryByID(ctx context.Context, id uuid.UUID) (SendResult, error) {
	if s.cfg == nil {
		return SendResult{}, errors.New("notification service not configured")
	}
	provider := strings.ToLower(strings.TrimSpace(s.cfg.EmailProvider))
	azureReady := provider == "azure" && s.azure != nil
	smtpReady := provider == "smtp" && s.cfg.SMTPHost != "" && s.cfg.SMTPFromEmail != ""
	if !azureReady && !smtpReady {
		return SendResult{}, errors.New("no live email provider (azure or smtp) is configured; emails can only be logged locally")
	}

	var recipient, subject, textBody, htmlBody, tplKey string
	err := s.pool.QueryRow(ctx, `
		SELECT recipient_email, subject, body_text, COALESCE(body_html, ''), template_key
		FROM notifications
		WHERE id = $1
	`, id).Scan(&recipient, &subject, &textBody, &htmlBody, &tplKey)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return SendResult{}, errors.New("notification record not found")
		}
		return SendResult{}, err
	}

	tier := classifyTemplatePriority(TemplateKey(tplKey))
	if tier > 2 {
		tier = 2
	}
	_, err = s.pool.Exec(ctx, `
		UPDATE notifications
		SET provider = $2,
		    delivery_status = 'QUEUED',
		    attempts = 0,
		    max_attempts = 5,
		    priority = $3,
		    error_message = NULL,
		    next_attempt_at = NOW(),
		    sent_at = NULL
		WHERE id = $1
	`, id, provider, tier)
	if err != nil {
		return SendResult{}, err
	}

	s.enqueueJob(emailJob{
		notificationID: id,
		recipient:      recipient,
		subject:        subject,
		textBody:       textBody,
		htmlBody:       htmlBody,
		key:            TemplateKey(tplKey),
		provider:       provider,
		priority:       tier,
	})
	s.publishUpdate(ctx)
	return SendResult{Provider: provider, DeliveryStatus: "QUEUED"}, nil
}

// RetryAllFailed re-queues up to 50 FAILED notifications so Admin can recover after rate limits or outages clear.
func (s *Service) RetryAllFailed(ctx context.Context) (int, error) {
	if s.cfg == nil {
		return 0, errors.New("notification service not configured")
	}
	provider := strings.ToLower(strings.TrimSpace(s.cfg.EmailProvider))
	azureReady := provider == "azure" && s.azure != nil
	smtpReady := provider == "smtp" && s.cfg.SMTPHost != "" && s.cfg.SMTPFromEmail != ""
	if !azureReady && !smtpReady {
		return 0, errors.New("no live email provider (azure or smtp) is configured")
	}

	rows, err := s.pool.Query(ctx, `
		WITH target AS (
			SELECT id
			FROM notifications
			WHERE delivery_status = 'FAILED'
			ORDER BY created_at DESC
			LIMIT 50
			FOR UPDATE SKIP LOCKED
		)
		UPDATE notifications n
		SET provider = $1,
		    delivery_status = 'QUEUED',
		    attempts = 0,
		    max_attempts = 5,
		    error_message = NULL,
		    next_attempt_at = NOW(),
		    sent_at = NULL
		FROM target
		WHERE n.id = target.id
		RETURNING n.id, n.recipient_email, n.subject, n.body_text, COALESCE(n.body_html, ''), n.template_key, n.priority
	`, provider)
	if err != nil {
		return 0, err
	}
	defer rows.Close()

	count := 0
	for rows.Next() {
		var job emailJob
		var tplKey string
		if rows.Scan(&job.notificationID, &job.recipient, &job.subject, &job.textBody, &job.htmlBody, &tplKey, &job.priority) != nil {
			continue
		}
		job.key = TemplateKey(tplKey)
		job.provider = provider
		s.enqueueJob(job)
		count++
	}
	if count > 0 {
		s.publishUpdate(ctx)
	}
	return count, nil
}

func (s *Service) SendTemplate(ctx context.Context, recipientEmail, recipientName string, key TemplateKey, vars map[string]string) SendResult {
	subject, textBody, htmlBody := renderTemplate(key, recipientName, vars, s.cfg.FrontendURL)
	metaBytes, _ := json.Marshal(vars)
	if len(metaBytes) == 0 || string(metaBytes) == "null" {
		metaBytes = []byte("{}")
	}
	metaJSON := string(metaBytes)
	cleanEmail := strings.ToLower(strings.TrimSpace(recipientEmail))

	provider := strings.ToLower(strings.TrimSpace(s.cfg.EmailProvider))
	azureReady := provider == "azure" && s.azure != nil
	smtpReady := provider == "smtp" && s.cfg.SMTPHost != "" && s.cfg.SMTPFromEmail != ""

	if azureReady || smtpReady {
		tier := classifyTemplatePriority(key)
		var notifID uuid.UUID
		err := s.pool.QueryRow(ctx, `
			INSERT INTO notifications (
				recipient_email, recipient_name, template_key, subject, body_text, body_html,
				provider, delivery_status, priority, attempts, max_attempts, next_attempt_at, metadata
			) VALUES ($1, $2, $3, $4, $5, $6, $7, 'QUEUED', $8, 0, 5, NOW(), $9)
			RETURNING id
		`, cleanEmail, recipientName, string(key), subject, textBody, htmlBody, provider, tier, metaJSON).Scan(&notifID)
		if err != nil {
			s.logger.Error("failed to persist queued notification", "error", err)
		}

		s.enqueueJob(emailJob{
			notificationID: notifID,
			recipient:      cleanEmail,
			subject:        subject,
			textBody:       textBody,
			htmlBody:       htmlBody,
			key:            key,
			provider:       provider,
			priority:       tier,
		})
		return SendResult{Provider: provider, DeliveryStatus: "QUEUED"}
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
	`, cleanEmail, recipientName, string(key), subject, textBody, htmlBody, metaJSON)
	if err != nil {
		s.logger.Error("failed to persist notification log", "error", err)
	}

	return SendResult{
		Provider:       "console",
		DeliveryStatus: "LOGGED_DEV",
	}
}

// NotifyAdminsByRoles delivers an alert template to every active admin in admin_users
// matching any role in roles (plus optional extraEmails when alwaysIncludeExtras is true,
// or as fallback if no active matching admins exist), deduplicated case-insensitively.
func (s *Service) NotifyAdminsByRoles(
	ctx context.Context,
	roles []string,
	extraEmails []string,
	alwaysIncludeExtras bool,
	key TemplateKey,
	vars map[string]string,
) {
	if s == nil {
		return
	}

	roleSet := make(map[string]bool, len(roles))
	for _, r := range roles {
		roleSet[strings.ToLower(strings.TrimSpace(r))] = true
	}

	type recipient struct {
		email string
		name  string
	}
	seen := make(map[string]bool)
	var targets []recipient

	addTarget := func(rawEmail, fullName string) {
		em := strings.ToLower(strings.TrimSpace(rawEmail))
		if em == "" || seen[em] {
			return
		}
		seen[em] = true
		n := strings.TrimSpace(fullName)
		if n == "" {
			n = "Admin"
		}
		targets = append(targets, recipient{email: em, name: n})
	}

	if s.pool != nil {
		qCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		rows, err := s.pool.Query(qCtx, `
			SELECT email, COALESCE(full_name, ''), role
			FROM admin_users
			WHERE is_active = TRUE
			ORDER BY created_at ASC
		`)
		if err == nil {
			for rows.Next() {
				var em, fullName, role string
				if scanErr := rows.Scan(&em, &fullName, &role); scanErr == nil {
					if len(roleSet) == 0 || roleSet[strings.ToLower(strings.TrimSpace(role))] {
						addTarget(em, fullName)
					}
				}
			}
			rows.Close()
		} else if s.logger != nil {
			s.logger.Warn("failed to load active admins for notification fanout", "error", err)
		}
		cancel()
	}

	if alwaysIncludeExtras || len(targets) == 0 {
		for _, extra := range extraEmails {
			addTarget(extra, "Admin")
		}
	}

	for _, t := range targets {
		_ = s.SendTemplate(ctx, t.email, t.name, key, vars)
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
	encodeBase64Body := func(s string) string {
		raw := base64.StdEncoding.EncodeToString([]byte(s))
		var sb strings.Builder
		for i := 0; i < len(raw); i += 76 {
			end := i + 76
			if end > len(raw) {
				end = len(raw)
			}
			sb.WriteString(raw[i:end])
			sb.WriteString("\r\n")
		}
		return sb.String()
	}
	encodedFromName := mime.QEncoding.Encode("UTF-8", s.cfg.SMTPFromName)
	encodedSubject := mime.QEncoding.Encode("UTF-8", subject)
	msg := fmt.Sprintf(
		"From: %s <%s>\r\nTo: %s\r\nSubject: %s\r\nMIME-Version: 1.0\r\nContent-Type: multipart/alternative; boundary=%q\r\n\r\n"+
			"--%s\r\nContent-Type: text/plain; charset=\"utf-8\"\r\nContent-Transfer-Encoding: base64\r\n\r\n%s\r\n"+
			"--%s\r\nContent-Type: text/html; charset=\"utf-8\"\r\nContent-Transfer-Encoding: base64\r\n\r\n%s\r\n--%s--\r\n",
		encodedFromName, s.cfg.SMTPFromEmail, to, encodedSubject, boundary,
		boundary, encodeBase64Body(textBody),
		boundary, encodeBase64Body(htmlBody),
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
