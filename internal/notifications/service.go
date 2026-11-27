package notifications

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/smtp"
	"strings"
	"time"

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

type Service struct {
	pool   *pgxpool.Pool
	cfg    *config.Config
	logger *slog.Logger
}

func NewService(pool *pgxpool.Pool, cfg *config.Config, logger *slog.Logger) *Service {
	return &Service{pool: pool, cfg: cfg, logger: logger}
}

func (s *Service) SendTemplate(ctx context.Context, recipientEmail, recipientName string, key TemplateKey, vars map[string]string) SendResult {
	subject, textBody := renderTemplate(key, recipientName, vars)
	metaBytes, _ := json.Marshal(vars)

	provider := s.cfg.EmailProvider
	if provider != "smtp" {
		provider = "console"
	}

	status := "LOGGED_DEV"
	var errMsg *string
	var sentAt *time.Time

	if provider == "smtp" && s.cfg.SMTPHost != "" && s.cfg.SMTPFromEmail != "" {
		if err := s.sendSMTP(recipientEmail, subject, textBody); err != nil {
			status = "FAILED"
			msg := err.Error()
			errMsg = &msg
			s.logger.Error("smtp send failed", "template", key, "recipient", recipientEmail, "error", err)
		} else {
			status = "SENT"
			now := time.Now().UTC()
			sentAt = &now
		}
	} else {
		// Never claim an email was sent when it was only logged locally.
		s.logger.Info("dev_email_logged_only",
			"template", key,
			"recipient", recipientEmail,
			"subject", subject,
			"delivery_status", "LOGGED_DEV",
		)
	}

	_, err := s.pool.Exec(ctx, `
		INSERT INTO notifications (
			recipient_email, recipient_name, template_key, subject, body_text,
			provider, delivery_status, error_message, metadata, sent_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
	`, strings.ToLower(strings.TrimSpace(recipientEmail)), recipientName, string(key), subject, textBody,
		provider, status, errMsg, metaBytes, sentAt)
	if err != nil {
		s.logger.Error("failed to persist notification log", "error", err)
	}

	return SendResult{
		Provider:       provider,
		DeliveryStatus: status,
	}
}

func (s *Service) sendSMTP(to, subject, body string) error {
	addr := fmt.Sprintf("%s:%d", s.cfg.SMTPHost, s.cfg.SMTPPort)
	var auth smtp.Auth
	if s.cfg.SMTPUsername != "" {
		auth = smtp.PlainAuth("", s.cfg.SMTPUsername, s.cfg.SMTPPassword, s.cfg.SMTPHost)
	}
	msg := fmt.Sprintf("From: %s <%s>\r\nTo: %s\r\nSubject: %s\r\nMIME-Version: 1.0\r\nContent-Type: text/plain; charset=\"utf-8\"\r\n\r\n%s",
		s.cfg.SMTPFromName, s.cfg.SMTPFromEmail, to, subject, body)
	return smtp.SendMail(addr, auth, s.cfg.SMTPFromEmail, []string{to}, []byte(msg))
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
